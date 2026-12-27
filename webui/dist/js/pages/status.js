import { api } from '../api.js';
import { store } from '../store.js';
import { Card } from '../components/card.js';
import { Skeleton } from '../components/skeleton.js';
import { icons } from '../icons.js';

const CONN_LABELS = {
  reverse_ws: '反向 WS',
  forward_ws: '正向 WS',
  http_api: 'HTTP API',
  webui: 'Web 控制台',
};

export default {
  components: { Card, Skeleton },
  data: () => ({ device: null, accountCount: 0, loading: true, error: '', icons, store }),
  created() {
    this.load();
  },
  watch: {
    // uin 尚未就绪时等它就绪再初始化，避免骨架永久转
    'store.uin'(v) {
      if (v) this.load();
    },
  },
  methods: {
    connLabel(key) {
      return CONN_LABELS[key] || key;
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
        const [devRes, accounts] = await Promise.all([api.devices(store.uin), api.accounts()]);
        const list = devRes && devRes.devices ? devRes.devices : [];
        this.device = list.length ? list[0] : null;
        this.accountCount = Array.isArray(accounts) ? accounts.length : 0;
        if (!this.device) this.error = '后端没返回设备信息';
      } catch (e) {
        this.error = e.message;
      } finally {
        this.loading = false;
      }
    },
  },
  template: `
    <div>
      <div class="page-head">
        <h2>总览</h2>
        <button class="btn btn--ghost" type="button" @click="load" :disabled="loading">
          <span class="icon" v-html="icons.refresh"></span>刷新
        </button>
      </div>
      <Skeleton v-if="loading" :rows="4" />
      <div class="notice" v-else-if="error" role="alert">
        <p>{{ error }}</p>
        <button class="btn btn--ghost" type="button" @click="load">重试</button>
      </div>
      <div class="grid grid--cards" v-else>
        <Card title="机器人">
          <dl class="kv">
            <div><dt>QQ 号</dt><dd class="mono">{{ device.uin }}</dd></div>
            <div><dt>App ID</dt><dd class="mono">{{ device.appid }}</dd></div>
            <div><dt>Bot ID</dt><dd class="mono">{{ device.bot_id }}</dd></div>
            <div><dt>UIN 模式</dt><dd>{{ device.use_uin ? '使用 UIN' : '使用 OpenID' }}</dd></div>
            <div><dt>平台</dt><dd>{{ device.platform }}</dd></div>
            <div><dt>版本</dt><dd class="mono">{{ device.version }}</dd></div>
            <div><dt>账号数</dt><dd>{{ accountCount }}</dd></div>
          </dl>
        </Card>
        <Card title="连接方式">
          <ul class="conn-list">
            <li v-for="(c, key) in device.connections" :key="key">
              <span class="badge" :class="c.enabled ? 'badge--ok' : 'badge--mute'">
                {{ c.enabled ? '已启用' : '未启用' }}
              </span>
              <span class="conn-list__name">{{ connLabel(key) }}</span>
              <span class="conn-list__count" v-if="key === 'reverse_ws' && c.count > 1">{{ c.count }} 条连接</span>
            </li>
          </ul>
        </Card>
      </div>
    </div>`,
};