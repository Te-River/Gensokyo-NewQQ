import { api } from '../api.js';
import { toast } from './toast.js';

// 消息台（QQ 式）：左侧私聊/群聊联系人列表，右侧对话 pane。
// 联系人来自 GET /webui/api/{uin}/contacts（只读导出）；发送仅纯文本 POST /webui/api/{uin}/messages。
const RECENT_LIMIT = 5;
const CONTENT_LIMIT = 2000;

// djb2 哈希 → 色相角：头像底色由 openid 派生，刷新前后稳定
function hueOf(seed) {
  let h = 5381;
  const s = String(seed);
  for (let i = 0; i < s.length; i += 1) h = ((h << 5) + h + s.charCodeAt(i)) >>> 0;
  return h % 360;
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
    recent: [], // 最近发送记录（内存态，离开页面即清空）
    recentSeq: 0,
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
    this.load();
  },
  watch: {
    uin() {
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
    },
    back() {
      this.selected = null;
    },
    submitManual(type) {
      const raw = (type === 'group' ? this.manualGroup : this.manualUser).trim();
      if (!raw) return;
      this.selected = { type, name: raw, target: raw, manual: true };
    },
    recentFor() {
      if (!this.selected) return [];
      const s = this.selected;
      return this.recent.filter((r) => r.type === s.type && r.target === s.target);
    },
    async sendMsg() {
      if (!this.canSend) return;
      this.sending = true;
      try {
        const res = await api.sendMessage(this.uin, {
          target_type: this.selected.type,
          target: this.selected.target,
          content: this.content,
        });
        const msgId = res && res.data && res.data.msg_id;
        toast(msgId ? `已发送（msg_id ${msgId}）` : '已发送');
        this.recentSeq += 1;
        this.recent.unshift({
          id: this.recentSeq,
          time: new Date().toLocaleTimeString('zh-CN', { hour12: false }),
          text: this.content,
          type: this.selected.type,
          target: this.selected.target,
        });
        if (this.recent.length > RECENT_LIMIT) this.recent.length = RECENT_LIMIT;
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
          <div class="mq__history">
            <p class="mq__history-empty" v-if="!recentFor().length">还没有发送记录，发出第一条会留在这里。</p>
            <div class="mq__hist" v-for="r in recentFor()" :key="r.id">
              <span class="mq__hist-time mono">{{ r.time }}</span>
              <span class="mq__hist-text">{{ r.text }}</span>
            </div>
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