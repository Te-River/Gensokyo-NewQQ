import { api } from '../api.js';
import { toast } from './toast.js';

// 消息台（QQ 式）：左侧私聊/群聊联系人列表，右侧对话 pane。
// 联系人来自 GET /webui/api/{uin}/contacts（只读导出）；发送仅纯文本 POST /webui/api/{uin}/messages；
// 对话记录来自 GET /webui/api/{uin}/messages/history（收发持久化），选中联系人期间每 5 秒增量轮询。
const CONTENT_LIMIT = 2000;
const HISTORY_POLL_MS = 5000;
const HISTORY_LIMIT = 100; // 服务端默认 100、上限 200
const MSG_WINDOW_LIMIT = 200; // msgs 滑动窗口上限，与服务端每联系人环容量一致
const PENDING_MATCH_MS = 30000; // 本地待同步条目与服务端 out 记录的匹配窗口，容忍主机时钟偏差

// djb2 哈希 → 色相角：头像底色由 openid 派生，刷新前后稳定
function hueOf(seed) {
  let h = 5381;
  const s = String(seed);
  for (let i = 0; i < s.length; i += 1) h = ((h << 5) + h + s.charCodeAt(i)) >>> 0;
  return h % 360;
}

// 待同步本地条目的 id 是字符串 'pN'；同毫秒时排到服务端条目之后
function sortKey(m) {
  return m.pending ? Number.MAX_SAFE_INTEGER : m.id;
}
function compareMsg(a, b) {
  if (a.ts !== b.ts) return a.ts - b.ts;
  return sortKey(a) - sortKey(b);
}

export default {
  props: {
    uin: { type: String, default: '' },
    refreshNonce: { type: Number, default: 0 },
  },
  data: () => ({
    loading: true,
    error: '',
    users: [],
    groups: [],
    usersTotal: 0,
    groupsTotal: 0,
    query: '',
    // selected: { type: 'c2c'|'group', name, target, manual }；target 为联系人 openid 或手动输入值
    selected: null,
    manualUser: '',
    manualGroup: '',
    content: '',
    sending: false,
    msgs: [], // 当前会话气泡（服务端记录 + 待同步本地条目），ts 升序
    histLoaded: false,
    histError: '',
    pendingSeq: 0,
  }),
  computed: {
    // users 与 groups 共用身份桶：剔除出现在 groups 里的 virtual_id，避免群身份混进私聊列表
    pureUsers() {
      const groupIds = new Set(this.groups.map((g) => String(g.virtual_id)));
      return this.users.filter((u) => !groupIds.has(String(u.virtual_id)));
    },
    filteredUsers() {
      return this.matchList(this.pureUsers);
    },
    filteredGroups() {
      return this.matchList(this.groups);
    },
    charCount() {
      return Array.from(this.content).length;
    },
    canSend() {
      return !!this.selected && this.content !== '' && this.charCount <= CONTENT_LIMIT && !this.sending;
    },
    hasSelection() {
      return !!this.selected;
    },
  },
  created() {
    // 页面从隐藏切回可见时立刻补一次，不等下一个 5 秒 tick
    this.onVisibility = () => {
      if (document.visibilityState !== 'hidden' && this.selected) this.fetchHistory();
    };
    document.addEventListener('visibilitychange', this.onVisibility);
    this.load();
  },
  beforeUnmount() {
    this.stopPolling();
    document.removeEventListener('visibilitychange', this.onVisibility);
  },
  watch: {
    uin() {
      this.resetConversation();
      this.load();
    },
    refreshNonce() {
      this.load();
    },
  },
  methods: {
    async load() {
      if (!this.uin) {
        this.loading = false;
        this.error = '拿不到账号信息，检查后端配置后刷新页面';
        return;
      }
      this.loading = true;
      this.error = '';
      try {
        const res = await api.contacts(this.uin);
        this.users = res && res.users ? res.users : [];
        this.groups = res && res.groups ? res.groups : [];
        this.usersTotal = res && res.users_total ? res.users_total : 0;
        this.groupsTotal = res && res.groups_total ? res.groups_total : 0;
      } catch (e) {
        this.error = e.message;
      } finally {
        this.loading = false;
      }
    },
    matchList(list) {
      const q = this.query.trim().toLowerCase();
      if (!q) return list;
      return list.filter(
        (it) =>
          String(it.name || '').toLowerCase().includes(q) ||
          String(it.virtual_id).toLowerCase().includes(q) ||
          String(it.openid || '').toLowerCase().includes(q),
      );
    },
    displayName(it) {
      return it.name || String(it.virtual_id);
    },
    initialOf(it) {
      const chars = Array.from(this.displayName(it));
      return chars.length ? chars[0] : '?';
    },
    avatarStyle(it) {
      return { background: `oklch(62% 0.13 ${hueOf(it.openid || it.virtual_id || it.target || '')})` };
    },
    isSel(it, type) {
      const s = this.selected;
      return !!s && !s.manual && s.type === type && s.target === it.openid;
    },
    select(it, type) {
      this.selected = { type, name: this.displayName(it), target: it.openid, manual: false };
      this.startPolling();
    },
    back() {
      this.resetConversation();
    },
    submitManual(type) {
      const raw = (type === 'group' ? this.manualGroup : this.manualUser).trim();
      if (!raw) return;
      this.selected = { type, name: raw, target: raw, manual: true };
      this.startPolling();
    },
    resetConversation() {
      this.stopPolling();
      this.selected = null;
      this.msgs = [];
      this.histLoaded = false;
      this.histError = '';
    },
    startPolling() {
      this.stopPolling();
      this.msgs = [];
      this.histLoaded = false;
      this.histError = '';
      this.fetchHistory();
      this.pollTimer = setInterval(() => this.tickHistory(), HISTORY_POLL_MS);
    },
    stopPolling() {
      if (this.pollTimer) {
        clearInterval(this.pollTimer);
        this.pollTimer = null;
      }
      // 代数递增作废在途请求：切联系人后迟到的响应按代数丢弃
      this.histGen = (this.histGen || 0) + 1;
      this.histInflight = false;
      this.histDirty = false;
    },
    tickHistory() {
      // 页面隐藏时暂停轮询；切回可见由 visibilitychange 立刻补拉
      if (!this.selected || document.visibilityState === 'hidden') return;
      this.fetchHistory();
    },
    async fetchHistory() {
      if (!this.selected) return;
      if (this.histInflight) {
        this.histDirty = true;
        return;
      }
      const gen = this.histGen || 0;
      const s = this.selected;
      this.histInflight = true;
      try {
        const res = await api.messageHistory(this.uin, { target_type: s.type, target: s.target, limit: HISTORY_LIMIT });
        if (gen !== (this.histGen || 0)) return;
        const items = res && res.data && Array.isArray(res.data.items) ? res.data.items : [];
        const first = !this.histLoaded;
        this.histLoaded = true;
        this.histError = '';
        const changed = this.mergeItems(items);
        if (first || changed) this.scrollBottom();
      } catch (e) {
        if (gen !== (this.histGen || 0)) return;
        this.histLoaded = true;
        this.histError = e.message;
      } finally {
        if (gen === (this.histGen || 0)) {
          this.histInflight = false;
          if (this.histDirty) {
            this.histDirty = false;
            this.fetchHistory();
          }
        }
      }
    },
    // 按 id 去重并入服务端记录；本地待同步条目遇到服务端同内容 out 记录时让位（服务端为准）
    mergeItems(items) {
      let changed = false;
      const ids = new Set();
      for (const m of this.msgs) if (!m.pending) ids.add(m.id);
      for (const it of items) {
        if (!it || ids.has(it.id)) continue;
        ids.add(it.id);
        this.msgs.push({
          id: it.id,
          ts: Number(it.ts) || 0,
          direction: it.direction === 'out' ? 'out' : 'in',
          content: String(it.content == null ? '' : it.content),
          pending: false,
        });
        changed = true;
      }
      if (this.msgs.some((m) => m.pending)) {
        const outs = this.msgs.filter((m) => !m.pending && m.direction === 'out');
        const used = new Set();
        const kept = [];
        for (const m of this.msgs) {
          if (!m.pending) {
            kept.push(m);
            continue;
          }
          const hit = outs.find(
            (o) => !used.has(o.id) && o.content === m.content && Math.abs(o.ts - m.ts) <= PENDING_MATCH_MS,
          );
          if (hit) {
            used.add(hit.id);
            changed = true;
          } else {
            kept.push(m);
          }
        }
        this.msgs = kept;
      }
      if (changed) {
        this.msgs.sort(compareMsg);
        this.trimMsgs();
      }
      return changed;
    },
    // 滑动窗口：msgs 只留最近 MSG_WINDOW_LIMIT 条（与服务端环一致），防止只增不裁
    trimMsgs() {
      if (this.msgs.length > MSG_WINDOW_LIMIT) {
        this.msgs = this.msgs.slice(this.msgs.length - MSG_WINDOW_LIMIT);
      }
    },
    scrollBottom() {
      this.$nextTick(() => {
        const el = this.$refs && this.$refs.hist;
        if (el) el.scrollTop = el.scrollHeight;
      });
    },
    // 人话时间：今天只给时分，昨天带前缀，跨年补年份
    fmtWhen(ts) {
      const d = new Date(ts);
      if (Number.isNaN(d.getTime())) return '';
      const now = new Date();
      const hm = `${String(d.getHours()).padStart(2, '0')}:${String(d.getMinutes()).padStart(2, '0')}`;
      const today = new Date(now.getFullYear(), now.getMonth(), now.getDate()).getTime();
      const yesterday = new Date(now.getFullYear(), now.getMonth(), now.getDate() - 1).getTime();
      if (d.getTime() >= today) return hm;
      if (d.getTime() >= yesterday) return `昨天 ${hm}`;
      const md = `${d.getMonth() + 1}月${d.getDate()}日 ${hm}`;
      return d.getFullYear() === now.getFullYear() ? md : `${d.getFullYear()}年${md}`;
    },
    async sendMsg() {
      if (!this.canSend) return;
      const sel = this.selected;
      const text = this.content;
      this.sending = true;
      try {
        const res = await api.sendMessage(this.uin, {
          target_type: sel.type,
          target: sel.target,
          content: text,
        });
        const msgId = res && res.data && res.data.msg_id;
        toast(msgId ? `已发送（msg_id ${msgId}）` : '已发送');
        const cur = this.selected;
        if (cur && cur.type === sel.type && cur.target === sel.target) {
          // 先并入本地条目即时显示，再拉服务端记录收敛
          this.pendingSeq += 1;
          this.msgs.push({
            id: `p${this.pendingSeq}`,
            ts: Date.now(),
            direction: 'out',
            content: text,
            pending: true,
          });
          this.msgs.sort(compareMsg);
          this.trimMsgs();
          this.scrollBottom();
          this.fetchHistory();
        }
        this.content = '';
      } catch (e) {
        // 502 频控等上游文案原样展示，不包装
        toast(e.message, 'error');
      } finally {
        this.sending = false;
      }
    },
  },
  template: `
    <section class="mq" :class="{ 'mq--has-sel': hasSelection }" aria-label="消息台">
      <aside class="mq__side">
        <div class="mq__side-head">
          <div class="mq__side-title">
            <span class="mq__title">消息台</span>
            <span class="mq__uin mono">uin {{ uin }}</span>
          </div>
          <label class="sr-only" for="mq-search">搜索联系人</label>
          <input id="mq-search" type="search" v-model="query" placeholder="搜名字或 ID" />
        </div>
        <div class="mq__list">
          <p class="mq__loading" v-if="loading">联系人加载中…</p>
          <div class="notice notice--error" v-else-if="error" role="alert">
            <p>{{ error }}</p>
            <button class="btn" type="button" @click="load">重试</button>
          </div>
          <template v-else>
            <div class="mq__group">
              <div class="mq__group-head"><span>私聊</span><span class="mq__count">{{ pureUsers.length }}</span></div>
              <button
                v-for="u in filteredUsers" :key="'u' + u.virtual_id" type="button"
                class="mq-item" :class="{ 'mq-item--on': isSel(u, 'c2c') }" :aria-pressed="isSel(u, 'c2c')"
                @click="select(u, 'c2c')"
              >
                <span class="mq-avatar" :style="avatarStyle(u)">{{ initialOf(u) }}</span>
                <span class="mq-item__body">
                  <span class="mq-item__name truncate">{{ displayName(u) }}</span>
                  <span class="mq-item__id mono truncate">{{ u.virtual_id }}</span>
                </span>
                <span class="badge badge--ok">私聊</span>
              </button>
              <div class="mq__empty" v-if="!filteredUsers.length && !pureUsers.length">
                <p>还没有私聊对象。对方给机器人发条消息，这里就会出现。</p>
                <div class="mq__manual">
                  <label class="sr-only" for="mq-manual-c2c">手动输入私聊目标</label>
                  <input id="mq-manual-c2c" type="text" v-model="manualUser" placeholder="输入 OpenID 或虚拟 ID" @keydown.enter="submitManual('c2c')" />
                  <button class="btn" type="button" @click="submitManual('c2c')">使用</button>
                </div>
              </div>
              <p class="mq__nomatch" v-else-if="!filteredUsers.length">没有匹配的私聊联系人</p>
              <p class="mq__trunc" v-if="users.length && usersTotal > users.length">只返回了前 {{ users.length }} 个联系人（共 {{ usersTotal }}）</p>
            </div>
            <div class="mq__group">
              <div class="mq__group-head"><span>群聊</span><span class="mq__count">{{ groups.length }}</span></div>
              <button
                v-for="g in filteredGroups" :key="'g' + g.virtual_id" type="button"
                class="mq-item" :class="{ 'mq-item--on': isSel(g, 'group') }" :aria-pressed="isSel(g, 'group')"
                @click="select(g, 'group')"
              >
                <span class="mq-avatar" :style="avatarStyle(g)">{{ initialOf(g) }}</span>
                <span class="mq-item__body">
                  <span class="mq-item__name truncate">{{ displayName(g) }}</span>
                  <span class="mq-item__id mono truncate">{{ g.virtual_id }}</span>
                </span>
                <span class="badge badge--info">群聊</span>
              </button>
              <div class="mq__empty" v-if="!filteredGroups.length && !groups.length">
                <p>还没有群。新安装时这里通常是空的，等群消息进来，或手动输入。</p>
                <div class="mq__manual">
                  <label class="sr-only" for="mq-manual-group">手动输入群聊目标</label>
                  <input id="mq-manual-group" type="text" v-model="manualGroup" placeholder="输入群 OpenID 或虚拟 ID" @keydown.enter="submitManual('group')" />
                  <button class="btn" type="button" @click="submitManual('group')">使用</button>
                </div>
              </div>
              <p class="mq__nomatch" v-else-if="!filteredGroups.length">没有匹配的群聊</p>
              <p class="mq__trunc" v-if="groups.length && groupsTotal > groups.length">只返回了前 {{ groups.length }} 个群（共 {{ groupsTotal }}）</p>
            </div>
          </template>
        </div>
      </aside>

      <div class="mq__chat">
        <template v-if="hasSelection">
          <header class="mq__chat-head">
            <button class="btn mq__back" type="button" @click="back">← 返回</button>
            <span class="mq-avatar mq-avatar--lg" :style="avatarStyle(selected)">{{ initialOf(selected) }}</span>
            <div class="mq__chat-meta">
              <div class="mq__chat-name">
                <span class="truncate">{{ selected.name }}</span>
                <span class="badge" :class="selected.type === 'group' ? 'badge--info' : 'badge--ok'">{{ selected.type === 'group' ? '群聊' : '私聊' }}</span>
                <span class="badge badge--mute" v-if="selected.manual">手动</span>
              </div>
              <div class="mq__chat-id mono truncate" :title="selected.target">{{ selected.target }}</div>
            </div>
          </header>
          <div class="mq__history" ref="hist">
            <p class="mq__history-empty" v-if="!histLoaded && !histError">记录加载中…</p>
            <div class="notice notice--error" v-else-if="histError && !msgs.length" role="alert">
              <p>{{ histError }}</p>
              <button class="btn" type="button" @click="fetchHistory">重试</button>
            </div>
            <p class="mq__history-empty" v-else-if="!msgs.length">还没有消息记录</p>
            <template v-else>
              <p class="mq__hist-err" v-if="histError" role="status">同步失败：{{ histError }}</p>
              <div
                v-for="m in msgs" :key="m.id"
                class="mq-bubble-row" :class="m.direction === 'out' ? 'mq-bubble-row--out' : 'mq-bubble-row--in'"
              >
                <span class="mq-bubble-meta">
                  <span class="mq-bubble-who">{{ m.direction === 'out' ? '我' : '对方' }}</span>
                  <span class="mq-bubble-time mono">{{ fmtWhen(m.ts) }}</span>
                  <span class="mq-bubble-pend" v-if="m.pending">待同步</span>
                </span>
                <div class="mq-bubble">{{ m.content }}</div>
              </div>
            </template>
          </div>
          <footer class="mq__composer">
            <label class="sr-only" for="mq-input">消息内容</label>
            <textarea id="mq-input" v-model="content" rows="3" placeholder="输入消息。纯文本直发，不解析 CQ 码和 Markdown"></textarea>
            <div class="mq__composer-bar">
              <span class="field__hint">{{ charCount }} / 2000 字</span>
              <button class="btn btn--primary" type="button" @click="sendMsg" :disabled="!canSend">
                {{ sending ? '发送中…' : '发送' }}
              </button>
            </div>
          </footer>
        </template>
        <div class="mq__placeholder" v-else>
          <p class="mq__placeholder-main">从左边选一个人，就能发消息</p>
          <p class="mq__placeholder-hint">只支持纯文本，不支持回复、图片和卡片</p>
        </div>
      </div>
    </section>`,
};