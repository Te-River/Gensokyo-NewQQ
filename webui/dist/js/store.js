import { reactive } from './vendor/vue.esm-browser.prod.js';
import { api } from './api.js';

// 日志环形缓冲上限：超出丢最旧的，长时间挂机不涨内存
export const LOG_LIMIT = 500;

export const store = reactive({
  auth: { isLoggedIn: false, checked: false },
  uin: '',
  theme: 'light', // light / dark，initTheme() 挂载前校正为实际值
  logs: [],
  logConnected: false,
});

// 日志页专用入口：追加一条日志，超出 LOG_LIMIT 时从头部裁掉最旧的
export function pushLog(entry) {
  store.logs.push(entry);
  if (store.logs.length > LOG_LIMIT) {
    store.logs.splice(0, store.logs.length - LOG_LIMIT);
  }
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