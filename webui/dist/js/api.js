// 相对基址：页面挂在 /webui/ 下，api/* 解析到 /webui/api/*。
// 兼容 /webui（无尾斜杠）与 /webui/index.html 两种访问形态，
// 避免相对路径在缺尾斜杠时解析到站点根目录。
function resolveBase() {
  const p = location.pathname;
  if (p.endsWith('/')) return p;
  const i = p.lastIndexOf('/');
  return p.slice(i + 1).includes('.') ? p.slice(0, i + 1) : p + '/';
}
const BASE = resolveBase();

export function apiUrl(path) {
  return BASE + path;
}

// 读非 HttpOnly 的 csrf_token cookie，供非幂等请求回传到 X-CSRF-Token 头
function readCookie(name) {
  const prefix = name + '=';
  for (const part of document.cookie.split(';')) {
    const s = part.trim();
    if (s.startsWith(prefix)) return decodeURIComponent(s.slice(prefix.length));
  }
  return '';
}

async function request(path, { method = 'GET', body } = {}) {
  const headers = {};
  if (body !== undefined) headers['Content-Type'] = 'application/json';
  if (method !== 'GET' && method !== 'HEAD') {
    const csrf = readCookie('csrf_token');
    if (csrf) headers['X-CSRF-Token'] = csrf;
  }
  let res;
  try {
    res = await fetch(apiUrl(path), {
      method,
      headers: Object.keys(headers).length ? headers : undefined,
      body: body === undefined ? undefined : JSON.stringify(body),
      credentials: 'same-origin',
    });
  } catch {
    throw Object.assign(new Error('连不上后端，确认服务还在跑'), { network: true });
  }
  if (res.status === 401) {
    location.hash = '#/login';
    throw Object.assign(new Error('登录态失效，请重新登录'), { status: 401 });
  }
  if (!res.ok) {
    let msg = '';
    try {
      const j = await res.json();
      msg = j.message || j.error || '';
    } catch { /* 非 JSON 错误体，用兜底文案 */ }
    throw Object.assign(new Error(msg || `请求失败（HTTP ${res.status}）`), { status: res.status });
  }
  if (res.status === 204) return null;
  const text = await res.text();
  // android 下 /api/status 是 200 空体，parse 会炸，这里容忍
  return text ? JSON.parse(text) : null;
}

export const api = {
  login: (username, password) => request('api/login', { method: 'POST', body: { username, password } }),
  logout: () => request('api/logout', { method: 'POST' }),
  checkLogin: () => request('api/check-login-status'),
  accounts: () => request('api/accounts'),
  devices: (uin) => request(`api/${encodeURIComponent(uin)}/devices`),
  sessions: (uin) => request(`api/${encodeURIComponent(uin)}/sessions`),
  deleteSession: (uin, id) => request(`api/${encodeURIComponent(uin)}/sessions/${encodeURIComponent(id)}`, { method: 'DELETE' }),
  reconnectSession: (uin, id) => request(`api/${encodeURIComponent(uin)}/sessions/${encodeURIComponent(id)}/reconnect`, { method: 'POST' }),
  getConfig: (uin) => request(`api/${encodeURIComponent(uin)}/config`),
  saveConfig: (uin, content) => request(`api/${encodeURIComponent(uin)}/config`, { method: 'PATCH', body: { content } }),
  sysinfo: () => request('api/status'),
  dataIdmap: (uin, { page = 1, size = 50, q = '' } = {}) =>
    request(`api/${encodeURIComponent(uin)}/data/idmap?page=${page}&size=${size}${q ? `&q=${encodeURIComponent(q)}` : ''}`),
  dataEcho: (uin, { category, page = 1, size = 50, q = '' } = {}) =>
    request(`api/${encodeURIComponent(uin)}/data/echo?category=${encodeURIComponent(category)}&page=${page}&size=${size}${q ? `&q=${encodeURIComponent(q)}` : ''}`),
  dataBotstats: (uin) => request(`api/${encodeURIComponent(uin)}/data/botstats`),
  sendMessage: (uin, body) => request(`api/${encodeURIComponent(uin)}/messages`, { method: 'POST', body }),
  contacts: (uin) => request(`api/${encodeURIComponent(uin)}/contacts`),
  messageHistory: (uin, { target_type, target, limit } = {}) => {
    const q = new URLSearchParams({ target_type, target });
    if (limit) q.set('limit', String(limit));
    return request(`api/${encodeURIComponent(uin)}/messages/history?${q}`);
  },
};