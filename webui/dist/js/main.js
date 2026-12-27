import { createApp, computed } from './vendor/vue.esm-browser.prod.js';
import { store, initTheme, applyTheme, loadUin } from './store.js';
import { initRouter, route } from './router.js';
import { api } from './api.js';
import { icons } from './icons.js';
import { ToastHost } from './components/toast.js';
import { Skeleton } from './components/skeleton.js';
import LoginPage from './pages/login.js';
import StatusPage from './pages/status.js';
import ConfigPage from './pages/config.js';
import LogsPage from './pages/logs.js';
import MonitorPage from './pages/monitor.js';
import DevicePage from './pages/device.js';
import SessionPage from './pages/session.js';

const PAGES = {
  login: LoginPage,
  status: StatusPage,
  config: ConfigPage,
  logs: LogsPage,
  monitor: MonitorPage,
  device: DevicePage,
  session: SessionPage,
};

const NAV = [
  { path: '/status', label: '总览', icon: 'status' },
  { path: '/config', label: '配置', icon: 'config' },
  { path: '/logs', label: '日志', icon: 'logs' },
  { path: '/monitor', label: '监控', icon: 'monitor' },
  { path: '/device', label: '连接', icon: 'device' },
  { path: '/session', label: '会话', icon: 'session' },
];

const THEME_META = {
  light: { icon: 'sun' },
  dark: { icon: 'moon' },
};

const App = {
  components: {
    ToastHost,
    Skeleton,
    LoginPage,
    StatusPage,
    ConfigPage,
    LogsPage,
    MonitorPage,
    DevicePage,
    SessionPage,
  },
  setup() {
    return {
      store,
      route,
      icons,
      nav: NAV,
      page: computed(() => PAGES[route.page]),
      themeMeta: computed(() => THEME_META[store.theme]),
    };
  },
  methods: {
    toggleTheme() {
      applyTheme(store.theme === 'dark' ? 'light' : 'dark');
    },
  },
  template: `
    <login-page v-if="route.page === 'login'" />
    <div class="app" v-else>
      <header class="topbar">
        <span class="topbar__brand">Gensokyo</span>
        <nav class="topbar__nav" aria-label="主导航">
          <a
            v-for="n in nav"
            :key="n.path"
            :href="'#' + n.path"
            class="topbar__link"
            :class="{ 'topbar__link--active': route.path === n.path }"
          >
            <span class="icon" v-html="icons[n.icon]"></span><span>{{ n.label }}</span>
          </a>
        </nav>
        <button
          class="btn btn--ghost topbar__theme"
          type="button"
          @click="toggleTheme"
          title="切换亮色/暗色"
          aria-label="切换亮色/暗色"
        >
          <span class="icon" v-html="icons[themeMeta.icon]"></span>
        </button>
      </header>
      <main class="main">
        <component :is="page" v-if="store.auth.checked" />
        <Skeleton v-else :rows="4" />
      </main>
    </div>
    <ToastHost />`,
};

initTheme();
initRouter(store);
createApp(App).mount('#app');

// 启动鉴权：check-login-status 恒 200，据此决定进主壳还是登录页
async function boot() {
  try {
    const res = await api.checkLogin();
    store.auth.isLoggedIn = !!(res && res.isLoggedIn);
  } catch {
    store.auth.isLoggedIn = false;
  }
  // 先解析 uin 再放行路由，避免保护页 created 时撞到空 uin
  if (store.auth.isLoggedIn) {
    await loadUin();
  }
  store.auth.checked = true;
  if (store.auth.isLoggedIn) {
    if (route.path === '/login') location.replace('#/status');
  } else if (route.path !== '/login') {
    location.replace('#/login');
  }
}
boot();