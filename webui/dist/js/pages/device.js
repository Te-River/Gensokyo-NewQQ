import { api } from '../api.js';
import { store } from '../store.js';
import { Card } from '../components/card.js';
import { Skeleton } from '../components/skeleton.js';

const CONN_META = {
  reverse_ws: { label: '反向 WS', key: 'ws_address', desc: 'Gensokyo 主动连下游框架' },
  forward_ws: { label: '正向 WS', key: 'enable_ws_server', desc: 'Gensokyo 当 WS 服务端等下游接入' },
  http_api: { label: 'HTTP API', key: 'http_address', desc: '独立端口的正向 HTTP 接口' },
  webui: { label: 'Web 控制台', key: 'disable_webui', desc: '当前这个页面本身' },
};

export default {
  components: { Card, Skeleton },
  data: () => ({ device: null, reverse: null, loading: true, error: '', store }),
  computed: {
    consoleUrl() {
      return location.origin + '/webui/';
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
    meta(key) {
      return CONN_META[key] || { label: key, key: '', desc: '' };
    },
    detail(key, c) {
      if (key === 'reverse_ws') {
        if (!c.enabled) return '未配置 ws_address';
        // c.count 是已配置的 ws_address 条数（含重连中），不能当已连接数
        if (!this.reverse) return `已配置 ${c.count} 条`;
        const parts = [`已配置 ${c.count} 条`, `已连接 ${this.reverse.connected} 条`];
        if (this.reverse.reconnecting) parts.push(`重连中 ${this.reverse.reconnecting} 条`);
        return parts.join(' · ');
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
      this.reverse = null;
      try {
        // sessions 与 /readyz reverse_ws_sessions 同源（wsclient.Default.List），区分已连接/重连中
        const [res, sess] = await Promise.all([
          api.devices(store.uin),
          api.sessions(store.uin).catch(() => null),
        ]);
        const list = res && res.devices ? res.devices : [];
        this.device = list.length ? list[0] : null;
        const sessions = sess && Array.isArray(sess.sessions) ? sess.sessions : null;
        if (sessions) {
          const rws = sessions.filter((s) => s.kind === 'reverse_ws');
          this.reverse = {
            connected: rws.filter((s) => s.connected).length,
            reconnecting: rws.filter((s) => s.reconnecting).length,
          };
        }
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
                <td>
                  <span class="label-bi">
                    <span class="label-bi__zh">{{ meta(key).label }}</span>
                    <span class="label-bi__key" v-if="meta(key).key">{{ meta(key).key }}</span>
                  </span>
                </td>
                <td>
                  <span class="status-cell">
                    <span class="dot" :class="c.enabled ? 'dot dot--ok' : 'dot dot--off'"></span>
                    {{ c.enabled ? '已启用' : '未启用' }}
                  </span>
                </td>
                <td class="table__desc">{{ meta(key).desc }}</td>
                <td class="table__desc">{{ detail(key, c) }}</td>
              </tr>
            </tbody>
          </table>
        </Card>
        <Card title="控制台地址">
          <dl class="kv">
            <div>
              <dt>
                <span class="label-bi">
                  <span class="label-bi__zh">当前控制台</span>
                  <span class="label-bi__key">frp_port</span>
                </span>
              </dt>
              <dd class="mono truncate" :title="consoleUrl">{{ consoleUrl }}</dd>
            </div>
          </dl>
          <p class="cfg-row__hint">通过 frp 内网穿透对外访问时，外部地址由 frp_port 决定。</p>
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
