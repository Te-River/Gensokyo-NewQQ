import { reactive } from './vendor/vue.esm-browser.prod.js';
import { api, apiUrl } from './api.js';

// 日志环形缓冲上限：超出丢最旧的，长时间挂机不涨内存
export const LOG_LIMIT = 500;

export const store = reactive({
  auth: { isLoggedIn: false, checked: false },
  uin: '',
  theme: 'light', // light / dark，initTheme() 挂载前校正为实际值
  logs: [],
  logConnected: false,
  // 顶栏刷新nonce：各页 watch 它重新拉取，替代页内刷新按钮
  refreshNonce: 0,
});

export function bumpRefresh() {
  store.refreshNonce += 1;
}

// 日志页专用入口：追加一条日志，超出 LOG_LIMIT 时从头部裁掉最旧的
export function pushLog(entry) {
  store.logs.push(entry);
  if (store.logs.length > LOG_LIMIT) {
    store.logs.splice(0, store.logs.length - LOG_LIMIT);
  }
}

// ---------- 日志流（会话级）：登录后启动一条 WS，logs 页与 status 页共用 ----------
const LOG_BACKOFF = [1000, 2000, 5000]; // 断线重连退避，5s 封顶
let logWs = null;
let logHeartbeat = null;
let logReconnectTimer = null;
let logBackoffIdx = 0;

function logWsUrl() {
  // 页面在 /webui/ 下，相对解析到 /webui/api/logs，再换成 ws/wss
  const u = new URL(apiUrl('api/logs'), location.href);
  u.protocol = u.protocol === 'https:' ? 'wss:' : 'ws:';
  return u.toString();
}

function scheduleLogReconnect() {
  if (logReconnectTimer) return;
  const delay = LOG_BACKOFF[Math.min(logBackoffIdx, LOG_BACKOFF.length - 1)];
  logBackoffIdx += 1;
  logReconnectTimer = setTimeout(() => {
    logReconnectTimer = null;
    connectLogStream();
  }, delay);
}

function connectLogStream() {
  if (logWs) return;
  store.logConnected = false;
  let ws;
  try {
    ws = new WebSocket(logWsUrl());
  } catch {
    scheduleLogReconnect();
    return;
  }
  logWs = ws;
  ws.onopen = () => {
    store.logConnected = true;
    logBackoffIdx = 0;
    // 服务端读超时 60s，每 25s 发一次 heartbeat 字符串保活；
    // 服务端每 10s 的 PingMessage 由浏览器自动回 Pong，无需处理
    logHeartbeat = setInterval(() => {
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
    logWs = null;
    clearInterval(logHeartbeat);
    logHeartbeat = null;
    scheduleLogReconnect();
  };
  // onerror 后必然触发 onclose，重连统一放在 onclose
  ws.onerror = () => {};
}

export function startLogStream() {
  connectLogStream();
}

const mq = matchMedia('(prefers-color-scheme: dark)');
const systemTheme = () => (mq.matches ? 'dark' : 'light');

function paint() {
  document.documentElement.setAttribute('data-theme', store.theme);
}

export function applyTheme(mode) {
  store.theme = mode;
  localStorage.setItem('gsk-theme', mode);
  paint();
}

export function initTheme() {
  const saved = localStorage.getItem('gsk-theme');
  // 旧版可能存过 'auto'，不再持久化该档，按未选择处理并顺手清掉
  if (saved === 'auto') localStorage.removeItem('gsk-theme');
  store.theme = saved === 'light' || saved === 'dark' ? saved : systemTheme();
  paint();
  // 用户未手动选择时才跟随系统配色实时变
  mq.addEventListener('change', () => {
    if (localStorage.getItem('gsk-theme')) return;
    store.theme = systemTheme();
    paint();
  });
}

// uin 来自 /api/accounts，其余页面拿它拼 devices / sessions / config 的路径
export async function loadUin() {
  try {
    const list = await api.accounts();
    store.uin = Array.isArray(list) && list.length ? String(list[0].uin) : '';
  } catch {
    store.uin = '';
  }
}