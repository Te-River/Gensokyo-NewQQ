import { api } from '../api.js';
import { store } from '../store.js';
import { Card } from '../components/card.js';
import { Skeleton } from '../components/skeleton.js';
import { AreaLineChart, StatCard } from '../components/chart.js';
import { fmtBytes, fmtPercent, fmtTime } from '../format.js';

const POLL_MS = 5000;

// 字节曲线的 y 轴上限取整到 1/2/5 × 10^k，刻度标签才可读
function niceMax(v) {
  if (!(v > 0)) return 1024;
  const pow = 10 ** Math.floor(Math.log10(v));
  const norm = v / pow;
  const nice = norm <= 1 ? 1 : norm <= 2 ? 2 : norm <= 5 ? 5 : 10;
  return nice * pow;
}

export default {
  components: { Card, Skeleton, AreaLineChart, StatCard },
  data: () => ({
    latest: null,
    history: [],
    showProc: false,
    stub: false,
    empty: false,
    loading: true,
    error: '',
    timer: null,
  }),
  computed: {
    pctSeries() {
      const h = this.history;
      return [
        { name: 'CPU', points: h.map((p) => ({ t: p.t, v: p.cpu })) },
        { name: '内存', points: h.map((p) => ({ t: p.t, v: p.mem })) },
        { name: '磁盘', points: h.map((p) => ({ t: p.t, v: p.disk })) },
      ];
    },
    procSeries() {
      return [{ name: '进程内存', points: this.history.map((p) => ({ t: p.t, v: p.proc_rss })) }];
    },
    procYMax() {
      let m = 0;
      for (const p of this.history) {
        if (typeof p.proc_rss === 'number' && p.proc_rss > m) m = p.proc_rss;
      }
      return niceMax(m);
    },
  },
  created() {
    this.start();
  },
  beforeUnmount() {
    clearInterval(this.timer);
    this.timer = null;
  },
  watch: {
    // 顶栏刷新：立即拉一次（轮询照常）
    'store.refreshNonce'() {
      this.tick();
    },
  },
  methods: {
    fmtBytes,
    fmtPercent,
    fmtTime,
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
        // 历史序列由服务端环形缓冲提供（≤60 条 = 5 分钟），前端不再自建缓冲
        this.history = Array.isArray(d.history) ? d.history : [];
        this.loading = false;
      } catch (e) {
        this.error = e.message;
        this.loading = false;
      }
    },
    start() {
      this.tick();
      this.timer = setInterval(() => this.tick(), POLL_MS);
    },
  },
  template: `
    <div>
      <div class="page-head">
        <h2>监控</h2>
        <span class="page-head__hint">服务端每 5 秒采样，保留最近 5 分钟，切页不丢</span>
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
        <template v-else>
          <div class="grid grid--cards">
            <StatCard label="CPU" :value="latest ? fmtPercent(latest.cpu_percent) : '—'" />
            <StatCard
              label="内存"
              :value="latest && latest.memory ? fmtPercent(latest.memory.percent) : '—'"
              :sub="latest && latest.memory ? '已用 ' + fmtBytes(latest.memory.used) + ' / 共 ' + fmtBytes(latest.memory.total) : ''"
            />
            <StatCard
              label="磁盘"
              :value="latest && latest.disk ? fmtPercent(latest.disk.percent) : '—'"
              :sub="latest && latest.disk ? '剩余 ' + fmtBytes(latest.disk.free) + ' / 共 ' + fmtBytes(latest.disk.total) : ''"
            />
            <StatCard
              label="进程内存"
              :value="latest && latest.process ? fmtBytes(latest.process.memory_used) : '—'"
              :sub="latest && latest.process ? 'PID ' + latest.process.pid + ' · 进程 CPU ' + fmtPercent(latest.process.cpu_percent) : ''"
            />
          </div>
          <Card title="占用趋势（最近 5 分钟）">
            <AreaLineChart
              :series="pctSeries"
              :y-max="100"
              :empty-text="stub ? '精简构建不提供历史序列' : '还没有采样数据——等几秒再来看看'"
            />
          </Card>
          <Card title="进程内存（字节）">
            <label class="field field--inline">
              <span class="field__label">显示曲线</span>
              <span class="switch">
                <input type="checkbox" v-model="showProc" aria-label="显示进程内存曲线" />
                <span class="switch__track"></span>
              </span>
            </label>
            <AreaLineChart
              v-if="showProc"
              :series="procSeries"
              axis-type="bytes"
              :y-max="procYMax"
              empty-text="还没有采样数据——等几秒再来看看"
            />
            <p class="empty" v-else>打开上面的开关，这里显示进程内存曲线。</p>
          </Card>
          <p class="page-foot" v-if="latest">系统启动时间：{{ fmtTime(latest.boot_time) }}</p>
        </template>
      </template>
    </div>`,
};
