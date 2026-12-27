import { apiUrl } from '../api.js';
import { store, pushLog } from '../store.js';

const LEVELS = ['DEBUG', 'INFO', 'WARN', 'ERROR', 'FATAL'];
// 断线重连退避：1s → 2s → 5s 封顶（与设计一致）
const BACKOFF_STEPS = [1000, 2000, 5000];

export default {
  data: () => ({
    filter: 'ALL',
    store,
    ws: null,
    heartbeatTimer: null,
    reconnectTimer: null,
    backoffIdx: 0,
    leaving: false,
  }),
  computed: {
    levels() {
      return LEVELS;
    },
    visible() {
      if (this.filter === 'ALL') return store.logs;
      return store.logs.filter((l) => l.level === this.filter);
    },
  },
  mounted() {
    this.connect();
  },
  beforeUnmount() {
    this.leaving = true;
    this.cleanup();
  },
  watch: {
    // 新日志进来时，若用户停在底部就跟随滚动；翻历史则不打扰
    visible() {
      this.$nextTick(() => {
        const box = this.$refs.box;
        if (!box) return;
        const nearBottom = box.scrollHeight - box.scrollTop - box.clientHeight < 80;
        if (nearBottom) box.scrollTop = box.scrollHeight;
      });
    },
  },
  methods: {
    wsUrl() {
      // 页面在 /webui/ 下，相对解析到 /webui/api/logs，再换成 ws/wss
      const u = new URL(apiUrl('api/logs'), location.href);
      u.protocol = u.protocol === 'https:' ? 'wss:' : 'ws:';
      return u.toString();
    },
    connect() {
      if (this.ws || this.leaving) return;
      store.logConnected = false;
      let ws;
      try {
        ws = new WebSocket(this.wsUrl());
      } catch {
        this.scheduleReconnect();
        return;
      }
      this.ws = ws;
      ws.onopen = () => {
        store.logConnected = true;
        this.backoffIdx = 0;
        // 服务端读超时 60s，每 25s 发一次 heartbeat 字符串保活；
        // 服务端每 10s 的 PingMessage 由浏览器自动回 Pong，无需处理
        this.heartbeatTimer = setInterval(() => {
          if (ws.readyState === WebSocket.OPEN) ws.send('heartbeat');
        }, 25000);
      };
      ws.onmessage = (ev) => {
        try {
          const entry = JSON.parse(ev.data);
          if (entry && typeof entry.message === 'string') {
            pushLog({
              time: entry.time || '',
              level: String(entry.level || '').toUpperCase(),
              message: entry.message,
            });
          }
        } catch { /* 非 JSON 帧，忽略 */ }
      };
      ws.onclose = () => {
        store.logConnected = false;
        this.ws = null;
        clearInterval(this.heartbeatTimer);
        this.heartbeatTimer = null;
        if (!this.leaving) this.scheduleReconnect();
      };
      // onerror 后必然触发 onclose，重连统一放在 onclose
      ws.onerror = () => {};
    },
    scheduleReconnect() {
      if (this.reconnectTimer || this.leaving) return;
      const delay = BACKOFF_STEPS[Math.min(this.backoffIdx, BACKOFF_STEPS.length - 1)];
      this.backoffIdx += 1;
      this.reconnectTimer = setTimeout(() => {
        this.reconnectTimer = null;
        this.connect();
      }, delay);
    },
    cleanup() {
      clearTimeout(this.reconnectTimer);
      this.reconnectTimer = null;
      clearInterval(this.heartbeatTimer);
      this.heartbeatTimer = null;
      if (this.ws) {
        const w = this.ws;
        this.ws = null;
        w.onclose = null;
        w.onerror = null;
        w.close();
      }
    },
  },
  template: `
    <div>
      <div class="page-head">
        <h2>日志</h2>
        <div class="page-head__actions">
          <span class="badge" :class="store.logConnected ? 'badge--ok' : 'badge--off'" role="status">
            {{ store.logConnected ? '已连接' : '连接断开，自动重试中' }}
          </span>
          <label class="field field--inline">
            <span class="field__label">级别</span>
            <select v-model="filter" aria-label="按级别过滤日志">
              <option value="ALL">全部</option>
              <option v-for="lv in levels" :key="lv" :value="lv">{{ lv }}</option>
            </select>
          </label>
        </div>
      </div>
      <div class="logbox card" ref="box">
        <p class="empty" v-if="!visible.length">
          {{ store.logConnected ? '这个级别暂时没有日志' : '连上之后这里会滚动显示运行日志' }}
        </p>
        <div class="logrow" v-for="(l, i) in visible" :key="i">
          <span class="logrow__time mono">{{ l.time }}</span>
          <span class="logrow__level" :class="'lvl--' + l.level">{{ l.level }}</span>
          <span class="logrow__msg">{{ l.message }}</span>
        </div>
      </div>
    </div>`,
};