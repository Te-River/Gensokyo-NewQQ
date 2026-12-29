import { createApp, computed } from './vendor/vue.esm-browser.prod.js';
import { store, initTheme, applyTheme, loadUin, bumpRefresh, startLogStream } from './store.js';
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
import DataPage from './pages/data.js';

const PAGES = {
  login: LoginPage,
  status: StatusPage,
  data: DataPage,
  config: ConfigPage,
  logs: LogsPage,
  monitor: MonitorPage,
  device: DevicePage,
  session: SessionPage,
};

const NAV = [
  { path: '/status', label: '总览', icon: 'status' },
  { path: '/data', label: '数据', icon: 'data' },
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
    DataPage,
  },
  setup() {
    return {
      store,
      route,
      icons,
      nav: NAV,
      page: computed(() => PAGES[route.page]),
      themeMeta: computed(() => THEME_META[store.theme]),
      spinning: false,
    };
  },
  methods: {
    toggleTheme() {
      applyTheme(store.theme === 'dark' ? 'light' : 'dark');
    },
    onRefresh() {
      bumpRefresh();
      // 图标转一圈；animationend 落回静止（reduced-motion 下动画被禁，这里直接复位）
      this.spinning = true;
      if (matchMedia('(prefers-reduced-motion: reduce)').matches) this.spinning = false;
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
          class="btn btn--ghost topbar__refresh"
          type="button"
          @click="onRefresh"
          title="刷新全部数据"
          aria-label="刷新全部数据"
        >
          <span class="icon" :class="{ 'icon--spin': spinning }" v-html="icons.refresh" @animationend="spinning = false"></span>
        </button>
        <button
          class="btn btn--ghost topbar__theme"
          type="button"
          @click="toggleTheme"
          title="切换亮色/暗色"
          aria-label="切换亮色/暗色"
        >
          <span class="icon" v-html="icons[themeMeta.icon]"></span>
        </button>
        <span class="topbar__attr">基于 Gensokyo · Apache-2.0 · Te-River</span>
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
    startLogStream();
  }
  store.auth.checked = true;
  if (store.auth.isLoggedIn) {
    if (route.path === '/login') location.replace('#/status');
  } else if (route.path !== '/login') {
    location.replace('#/login');
  }
}
boot();