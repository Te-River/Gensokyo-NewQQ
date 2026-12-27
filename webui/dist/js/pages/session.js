import { api } from '../api.js';
import { store } from '../store.js';
import { Card } from '../components/card.js';
import { toast } from '../components/toast.js';
import { Skeleton } from '../components/skeleton.js';

export default {
  components: { Card, Skeleton },
  data: () => ({
    list: [],
    loading: true,
    error: '',
    store,
    target: null,
    busy: false,
    // 发送消息表单：target_type 按契约只认 c2c / group
    msgType: 'c2c',
    msgTarget: '',
    msgContent: '',
    msgBusy: false,
  }),
  computed: {
    msgCharCount() {
      return Array.from(this.msgContent).length;
    },
    msgReady() {
      return this.msgTarget.trim() !== '' && this.msgContent !== '' && !this.msgBusy;
    },
  },
  created() {
    this.load();
  },
  watch: {
    // uin 尚未就绪时等它就绪再初始化，避免骨架永久转
    'store.uin'(v) {
      if (v) this.load();
    },
    'store.refreshNonce'() {
      if (!this.loading) this.load();
    },
  },
  methods: {
    kindLabel(kind) {
      return kind === 'reverse_ws' ? '反向 WS' : '正向 WS';
    },
    address(s) {
      return s.kind === 'reverse_ws' ? s.endpoint : s.remote_addr;
    },
    statusText(s) {
      if (s.connected) return '已连接';
      if (s.reconnecting) return '重连中';
      return '已断开';
    },
    statusDotClass(s) {
      if (s.connected) return 'dot dot--ok';
      if (s.reconnecting) return 'dot dot--warn dot--pulse';
      return 'dot dot--danger';
    },
    detail(s) {
      return s.kind === 'reverse_ws' ? 'Gensokyo 主动连下游框架' : `下游从 ${this.address(s)} 连入`;
    },
    async load() {
      if (!store.uin) {
        this.loading = false;
        this.error = '拿不到账号信息，检查后端配置后刷新页面';
        return;
      }
      this.loading = true;
      this.error = '';
      try {
        const res = await api.sessions(store.uin);
        this.list = res && res.sessions ? res.sessions : [];
      } catch (e) {
        this.error = e.message;
      } finally {
        this.loading = false;
      }
    },
    askDelete(s) {
      this.target = s;
      this.$nextTick(() => {
        const btn = this.$refs.cancelBtn;
        if (btn) btn.focus();
      });
    },
    cancelDelete() {
      this.target = null;
    },
    async confirmDelete() {
      const s = this.target;
      if (!s || this.busy) return;
      this.busy = true;
      try {
        await api.deleteSession(store.uin, s.id);
        toast(s.kind === 'reverse_ws' ? '已断开' : '连接已关闭');
        this.target = null;
        await this.load();
      } catch (e) {
        if (e.status === 404) {
          toast('这条会话已经不在了', 'error');
          this.target = null;
          await this.load();
        } else {
          toast(e.message, 'error');
        }
      } finally {
        this.busy = false;
      }
    },
    async sendMsg() {
      if (!this.msgReady) return;
      this.msgBusy = true;
      try {
        const res = await api.sendMessage(store.uin, {
          target_type: this.msgType,
          target: this.msgTarget.trim(),
          content: this.msgContent,
        });
        const msgId = res && res.data && res.data.msg_id;
        toast(msgId ? `已发送（msg_id ${msgId}）` : '已发送');
        this.msgContent = '';
      } catch (e) {
        // 502 频控等上游文案原样展示，不包装
        toast(e.message, 'error');
      } finally {
        this.msgBusy = false;
      }
    },
  },
  template: `
    <div>
      <div class="page-head">
        <h2>会话</h2>
      </div>
      <Skeleton v-if="loading" :rows="3" />
      <div class="notice" v-else-if="error" role="alert">
        <p>{{ error }}</p>
        <button class="btn btn--ghost" type="button" @click="load">重试</button>
      </div>
      <template v-else>
        <Card title="下游框架连接">
          <p class="empty" v-if="!list.length">
            当前没有会话。下游框架通过反向或正向 WS 连进来后，会出现在这里。
          </p>
          <table class="table" v-else>
            <thead>
              <tr><th>类型</th><th>地址</th><th>Bot ID</th><th>状态</th><th>详情</th><th><span class="sr-only">操作</span></th></tr>
            </thead>
            <tbody>
              <tr v-for="s in list" :key="s.id">
                <td>{{ kindLabel(s.kind) }}</td>
                <td class="mono truncate" :title="address(s)">{{ address(s) }}</td>
                <td class="mono">{{ s.kind === 'reverse_ws' ? s.bot_id : '—' }}</td>
                <td>
                  <span class="status-cell">
                    <span class="dot" :class="statusDotClass(s)"></span>
                    {{ statusText(s) }}
                  </span>
                </td>
                <td class="table__desc">{{ detail(s) }}</td>
                <td>
                  <button class="btn btn--danger-ghost" type="button" @click="askDelete(s)">断开</button>
                </td>
              </tr>
            </tbody>
          </table>
        </Card>

        <Card title="发送消息">
          <div class="label-bi" style="margin-bottom: var(--sp-3);">
            <span class="label-bi__zh">发送机器人（单实例，即当前登录账号）</span>
            <span class="label-bi__key">uin {{ store.uin }}</span>
          </div>
          <fieldset class="field">
            <legend class="field__label">目标类型</legend>
            <label class="field field--inline">
              <input type="radio" value="c2c" v-model="msgType" />
              <span class="field__label">私聊（C2C）</span>
            </label>
            <label class="field field--inline">
              <input type="radio" value="group" v-model="msgType" />
              <span class="field__label">群聊</span>
            </label>
          </fieldset>
          <label class="field">
            <span class="field__label">目标</span>
            <input type="text" v-model.trim="msgTarget" placeholder="OpenID 或纯数字虚拟 ID" />
            <span class="field__hint">OpenID 或纯数字虚拟 ID，虚拟 ID 会自动解析</span>
          </label>
          <label class="field">
            <span class="field__label">内容</span>
            <textarea v-model="msgContent" rows="3" placeholder="纯文本消息"></textarea>
            <span class="field__hint">{{ msgCharCount }} / 2000 字 · 纯文本直发，不解析 CQ 码和 Markdown，不支持回复/媒体/卡片</span>
          </label>
          <button class="btn btn--primary" type="button" @click="sendMsg" :disabled="!msgReady">
            {{ msgBusy ? '发送中…' : '发送' }}
          </button>
        </Card>
      </template>

      <!-- 断开确认：反向 WS 断开后不会自动重连，必须重启进程才能恢复，文案写明 -->
      <div class="modal-mask" v-if="target" @click.self="cancelDelete" @keydown.escape="cancelDelete">
        <div class="modal card" role="dialog" aria-modal="true" aria-labelledby="sess-del-title">
          <h3 id="sess-del-title">断开这条连接？</h3>
          <p v-if="target.kind === 'reverse_ws'">
            这是反向 WS 连接（Gensokyo 主动连出去的）。断开后
            <strong>不会自动重连，要恢复得重启 Gensokyo 进程</strong>。
          </p>
          <p v-else>这是正向 WS 客户端连进来。关闭后，对方会不会重连由它的客户端决定。</p>
          <div class="modal__actions">
            <button ref="cancelBtn" class="btn" type="button" @click="cancelDelete">再想想</button>
            <button class="btn btn--danger" type="button" @click="confirmDelete" :disabled="busy">
              {{ busy ? '断开中…' : '确认断开' }}
            </button>
          </div>
        </div>
      </div>
    </div>`,
};
