import { api } from '../api.js';
import { Card } from '../components/card.js';
import { Sparkline } from '../components/sparkline.js';
import { Skeleton } from '../components/skeleton.js';

const WINDOW = 60; // 保留最近 60 个采样点（5s 一次 = 5 分钟窗口）
const POLL_MS = 5000;

function fmtGB(bytes) {
  if (typeof bytes !== 'number' || bytes <= 0) return '—';
  return (bytes / 1024 ** 3).toFixed(1) + ' GB';
}

export default {
  components: { Card, Sparkline, Skeleton },
  data: () => ({
    series: { cpu: [], memory: [], disk: [] },
    latest: null,
    stub: false,
    empty: false,
    loading: true,
    error: '',
    timer: null,
  }),
  created() {
    this.start();
  },
  beforeUnmount() {
    clearInterval(this.timer);
    this.timer = null;
  },
  methods: {
    fmtGB,
    async tick() {
      try {
        const d = await api.sysinfo();
        if (!d) {
          // android 下 /api/status 是 200 空体
          this.empty = true;
          this.loading = false;
          return;
        }
        this.empty = false;
        this.error = '';
        // small 构建返回全 0 占位（memory.total=0 是真机不可能出现的值）
        this.stub = !!(d.memory && d.memory.total === 0);
        this.latest = d;
        this.push('cpu', d.cpu_percent);
        this.push('memory', d.memory && d.memory.percent);
        this.push('disk', d.disk && d.disk.percent);
        this.loading = false;
      } catch (e) {
        this.error = e.message;
        this.loading = false;
      }
    },
    push(key, v) {
      if (typeof v !== 'number') return;
      const arr = this.series[key];
      arr.push(v);
      if (arr.length > WINDOW) arr.shift();
    },
    start() {
      this.tick();
      this.timer = setInterval(() => this.tick(), POLL_MS);
    },
    bootText() {
      const d = this.latest;
      if (!d || !d.boot_time) return '—';
      return new Date(d.boot_time * 1000).toLocaleString();
    },
  },
  template: `
    <div>
      <div class="page-head">
        <h2>监控</h2>
        <span class="page-head__hint">每 5 秒采样一次，保留最近 5 分钟</span>
      </div>
      <div class="notice notice--error" v-if="error" role="alert">{{ error }}</div>
      <div class="notice" v-else-if="empty" role="status">
        <p>这个平台不提供监控数据（Android 下接口返回空）。</p>
      </div>
      <template v-else>
        <div class="notice" v-if="stub" role="status">
          <p>当前是精简构建（small 标签），监控数据是占位值，不是真实占用。</p>
        </div>
        <Skeleton v-if="loading" :rows="4" />
        <div class="grid grid--cards" v-else>
          <Card title="CPU">
            <p class="metric mono">{{ latest ? latest.cpu_percent.toFixed(1) + '%' : '—' }}</p>
            <Sparkline :values="series.cpu" />
          </Card>
          <Card title="内存">
            <p class="metric mono">{{ latest && latest.memory ? latest.memory.percent.toFixed(1) + '%' : '—' }}</p>
            <Sparkline :values="series.memory" />
            <p class="metric-note" v-if="latest && latest.memory">
              已用 {{ fmtGB(latest.memory.used) }} / 共 {{ fmtGB(latest.memory.total) }}
            </p>
          </Card>
          <Card title="磁盘">
            <p class="metric mono">{{ latest && latest.disk ? latest.disk.percent.toFixed(1) + '%' : '—' }}</p>
            <Sparkline :values="series.disk" />
            <p class="metric-note" v-if="latest && latest.disk">
              剩余 {{ fmtGB(latest.disk.free) }} / 共 {{ fmtGB(latest.disk.total) }}
            </p>
          </Card>
          <Card title="进程">
            <dl class="kv" v-if="latest && latest.process">
              <div><dt>PID</dt><dd class="mono">{{ latest.process.pid }}</dd></div>
              <div><dt>进程 CPU</dt><dd class="mono">{{ typeof latest.process.cpu_percent === 'number' ? latest.process.cpu_percent.toFixed(1) + '%' : '—' }}</dd></div>
              <div><dt>进程内存</dt><dd class="mono">{{ fmtGB(latest.process.memory_used) }}</dd></div>
              <div><dt>系统启动时间</dt><dd>{{ bootText() }}</dd></div>
            </dl>
          </Card>
        </div>
      </template>
    </div>`,
};