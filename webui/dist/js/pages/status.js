import { api } from '../api.js';
import { store } from '../store.js';
import { Card } from '../components/card.js';
import { Skeleton } from '../components/skeleton.js';
import { StatCard, DotMatrix } from '../components/chart.js';
import { fmtUptime, fmtInt, fmtPercent, fmtTime, fmtLogTime } from '../format.js';

const CONN_LABELS = {
  reverse_ws: '反向 WS',
  forward_ws: '正向 WS',
  http_api: 'HTTP API',
  webui: 'Web 控制台',
};

export default {
  components: { Card, Skeleton, StatCard, DotMatrix },
  data: () => ({ device: null, reverse: null, accountCount: 0, sysinfo: null, loading: true, error: '', store }),
  computed: {
    counters() {
      return (this.sysinfo && this.sysinfo.counters) || null;
    },
    dotItems() {
      if (!this.device || !this.device.connections) return [];
      return Object.entries(this.device.connections).map(([key, c]) => {
        let label = CONN_LABELS[key] || key;
        let tone = c.enabled ? 'ok' : 'off';
        let pulse = false;
        if (key === 'reverse_ws' && c.enabled) {
          // c.count 是已配置的 ws_address 条数（含重连中），连接数取 sessions（与设备页同口径）
          if (!this.reverse) {
            label += ` · 已配置 ${c.count} 条`;
          } else {
            label += ` · 已配置 ${c.count} 条 · 已连接 ${this.reverse.connected} 条`;
            if (this.reverse.reconnecting) label += ` · 重连中 ${this.reverse.reconnecting} 条`;
            tone = this.reverse.connected > 0 ? 'ok' : this.reverse.reconnecting > 0 ? 'warn' : 'off';
            pulse = this.reverse.connected === 0 && this.reverse.reconnecting > 0;
          }
        }
        return { label, tone, pulse };
      });
    },
    recentLogs() {
      return store.logs.slice(-20).reverse();
    },
    eventTotal() {
      const c = this.counters;
      if (!c) return 0;
      return (c.received || 0) + (c.sent || 0) + (c.errors || 0);
    },
    errorRate() {
      if (!this.counters) return null;
      return this.eventTotal > 0 ? (this.counters.errors || 0) / this.eventTotal : 0;
    },
    errorTone() {
      const r = this.errorRate;
      if (r === null) return 'default';
      if (r > 0.05) return 'danger';
      if (r > 0.01) return 'warn';
      return 'default';
    },
    errorSegments() {
      const c = this.counters;
      if (!c || this.eventTotal === 0) return null;
      return [
        { value: c.errors || 0, colorToken: 'danger' },
        { value: Math.max(this.eventTotal - (c.errors || 0), 0), colorToken: 'chart-2' },
      ];
    },
    sendSegments() {
      const c = this.counters;
      if (!c || !(c.received || c.sent)) return null;
      return [
        { value: c.received || 0, colorToken: 'chart-2' },
        { value: c.sent || 0, colorToken: 'chart-1' },
      ];
    },
    botFields() {
      const d = this.device || {};
      return [
        { zh: 'QQ 号', key: 'uin', value: d.uin, mono: true },
        { zh: 'App ID', key: 'appid', value: d.appid, mono: true },
        { zh: 'Bot ID', key: 'bot_id', value: d.bot_id, mono: true },
        { zh: 'UIN 模式', key: 'use_uin', value: d.use_uin ? '使用 UIN' : '使用 OpenID', mono: false },
        { zh: '平台', key: 'platform', value: d.platform, mono: false },
        { zh: '版本', key: 'version', value: d.version, mono: true },
        { zh: '账号数', key: 'accounts', value: this.accountCount, mono: false },
      ];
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
    // 顶栏刷新：加载中的点击跳过（数据本来就在拉），其余重拉
    'store.refreshNonce'() {
      if (!this.loading) this.load();
    },
  },
  methods: {
    fmtUptime,
    fmtInt,
    fmtPercent,
    fmtTime,
    fmtLogTime,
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
        // android 下 /api/status 是 200 空体，sysinfo 可能为 null，字段全部走 '—'
        const [devRes, accounts, sysinfo, sess] = await Promise.all([
          api.devices(store.uin),
          api.accounts(),
          api.sysinfo(),
          api.sessions(store.uin).catch(() => null),
        ]);
        const list = devRes && devRes.devices ? devRes.devices : [];
        this.device = list.length ? list[0] : null;
        this.accountCount = Array.isArray(accounts) ? accounts.length : 0;
        this.sysinfo = sysinfo;
        // sessions 与 /readyz reverse_ws_sessions 同源（wsclient.Default.List），区分已连接/重连中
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
        <h2>总览</h2>
        <span class="page-head__hint">刷新请用顶栏刷新按钮</span>
      </div>
      <Skeleton v-if="loading" :rows="4" />
      <div class="notice" v-else-if="error" role="alert">
        <p>{{ error }}</p>
        <button class="btn btn--ghost" type="button" @click="load">重试</button>
      </div>
      <template v-else>
        <div class="grid grid--cards">
          <StatCard
            label="运行时长"
            :value="fmtUptime(sysinfo ? sysinfo.uptime_seconds : null)"
            :sub="sysinfo && sysinfo.process ? '启动于 ' + fmtTime(sysinfo.process.start_time) : ''"
          />
          <StatCard
            label="收到消息"
            :value="counters ? fmtInt(counters.received) : '—'"
            :segments="sendSegments"
            :sub="counters ? '已发出 ' + fmtInt(counters.sent) + ' 条' : ''"
          />
          <StatCard
            label="发出消息"
            :value="counters ? fmtInt(counters.sent) : '—'"
          />
          <StatCard
            label="错误事件"
            :value="counters ? fmtInt(counters.errors) : '—'"
            :tone="errorTone"
            :segments="errorSegments"
            :sub="errorRate !== null ? '错误率 ' + fmtPercent(errorRate * 100) : ''"
          />
          <StatCard
            label="慢事件"
            :value="counters ? fmtInt(counters.slow_events) : '—'"
          />
        </div>
        <div class="grid grid--cards grid--cards--top">
          <Card title="机器人">
            <dl class="kv">
              <div v-for="f in botFields" :key="f.key">
                <dt>
                  <span class="label-bi">
                    <span class="label-bi__zh">{{ f.zh }}</span>
                    <span class="label-bi__key">{{ f.key }}</span>
                  </span>
                </dt>
                <dd :class="{ mono: f.mono }">{{ f.value }}</dd>
              </div>
            </dl>
          </Card>
          <Card title="连接状态">
            <DotMatrix v-if="dotItems.length" :items="dotItems" />
            <p class="empty" v-else>还没有连接信息</p>
          </Card>
        </div>
        <Card title="最近事件">
          <div class="logbox logbox--compact" v-if="recentLogs.length">
            <div class="logrow" v-for="(l, i) in recentLogs" :key="i">
              <span class="logrow__time mono" :title="fmtLogTime(l.time)">{{ fmtLogTime(l.time) }}</span>
              <span class="logrow__level" :class="'lvl--' + l.level">{{ l.level }}</span>
              <span class="logrow__msg truncate" :title="l.message">{{ l.message }}</span>
            </div>
          </div>
          <p class="empty" v-else>还没有日志——等下游框架连进来或发条消息，这里就会有动静</p>
        </Card>
      </template>
    </div>`,
};
