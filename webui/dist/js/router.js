import { reactive } from './vendor/vue.esm-browser.prod.js';

// hash 路由：静态服务没有 history fallback（未命中即 404），必须走 hash
const pages = {
  '/login': 'login',
  '/status': 'status',
  '/data': 'data',
  '/config': 'config',
  '/logs': 'logs',
  '/monitor': 'monitor',
  '/device': 'device',
  '/session': 'session',
};
const publicRoutes = new Set(['/login']);

export const route = reactive({ path: '/status', page: 'status' });

function resolve() {
  const hash = location.hash.slice(1);
  const path = pages[hash] ? hash : '/status';
  route.path = path;
  route.page = pages[path];
}

export function initRouter(store) {
  addEventListener('hashchange', () => {
    resolve();
    // 鉴权守卫：登录态确认且未登录时，受保护页一律弹回登录页
    if (!publicRoutes.has(route.path) && store.auth.checked && !store.auth.isLoggedIn) {
      location.replace('#/login');
    }
  });
  resolve();
}