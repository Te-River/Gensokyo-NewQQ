import { api } from '../api.js';
import { store } from '../store.js';
import { Card } from '../components/card.js';
import { Skeleton } from '../components/skeleton.js';
import { icons } from '../icons.js';

const CONN_META = {
  reverse_ws: { label: '反向 WS', desc: 'Gensokyo 主动连下游框架（ws_address）' },
  forward_ws: { label: '正向 WS', desc: 'Gensokyo 当 WS 服务端等下游接入（enable_ws_server）' },
  http_api: { label: 'HTTP API', desc: '独立端口的正向 HTTP 接口（http_address）' },
  webui: { label: 'Web 控制台', desc: '当前这个页面本身' },
};

export default {
  components: { Card, Skeleton },
  data: () => ({ device: null, loading: true, error: '', icons, store }),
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
    meta(key) {
      return CONN_META[key] || { label: key, desc: '' };
    },
    detail(key, c) {
      if (key === 'reverse_ws') {
        return c.enabled ? (c.count ? `当前 ${c.count} 条下游连接` : '已配置，暂无下游连入') : '未配置 ws_address';
      }
      if (key === 'forward_ws') return c.enabled ? '等待下游接入' : '未启用';
      if (key === 'http_api') return c.enabled ? '已配置 http_address' : '未配置';
      return c.enabled ? '可用' : '已禁用';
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
        const res = await api.devices(store.uin);
        const list = res && res.devices ? res.devices : [];
        this.device = list.length ? list[0] : null;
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
        <h2>连接</h2>
        <button class="btn btn--ghost" type="button" @click="load" :disabled="loading">
          <span class="icon" v-html="icons.refresh"></span>刷新
        </button>
      </div>
      <Skeleton v-if="loading" :rows="4" />
      <div class="notice" v-else-if="error" role="alert">
        <p>{{ error }}</p>
        <button class="btn btn--ghost" type="button" @click="load">重试</button>
      </div>
      <template v-else>
        <Card title="连接矩阵">
          <table class="table">
            <thead>
              <tr><th>连接</th><th>状态</th><th>说明</th><th>详情</th></tr>
            </thead>
            <tbody>
              <tr v-for="(c, key) in device.connections" :key="key">
                <td>{{ meta(key).label }}</td>
                <td>
                  <span class="badge" :class="c.enabled ? 'badge--ok' : 'badge--mute'">
                    {{ c.enabled ? '已启用' : '未启用' }}
                  </span>
                </td>
                <td class="table__desc">{{ meta(key).desc }}</td>
                <td class="table__desc">{{ detail(key, c) }}</td>
              </tr>
            </tbody>
          </table>
        </Card>
        <Card title="设备">
          <dl class="kv">
            <div><dt>QQ 号</dt><dd class="mono">{{ device.uin }}</dd></div>
            <div><dt>App ID</dt><dd class="mono">{{ device.appid }}</dd></div>
            <div><dt>Bot ID</dt><dd class="mono">{{ device.bot_id }}</dd></div>
            <div><dt>UIN 模式</dt><dd>{{ device.use_uin ? '使用 UIN' : '使用 OpenID' }}</dd></div>
            <div><dt>平台</dt><dd>{{ device.platform }}</dd></div>
            <div><dt>版本</dt><dd class="mono">{{ device.version }}</dd></div>
          </dl>
        </Card>
      </template>
    </div>`,
};