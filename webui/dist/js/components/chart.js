// 手写 SVG 图表组件（R2 §7）：AreaLineChart / DotMatrix / StatCard。
// 零第三方图表库；序列色走 CSS var(--chart-1..4)，随主题切换自动变色。
import { fmtBytes } from '../format.js';

const VB_W = 640;
// 左边距须容纳最宽 bytes 轴刻度（如 "95.4 MB"，8 个等宽字符）；44 会让 SVG 视口裁掉首位数字（用户截图 95.4→5.4）
const PAD_L = 64;
const PAD_R = 12;
const PAD_T = 10;
const PAD_B = 22;

function hhmm(t) {
  if (typeof t !== 'number' || !isFinite(t)) return '';
  const d = new Date(t * 1000);
  return `${String(d.getHours()).padStart(2, '0')}:${String(d.getMinutes()).padStart(2, '0')}`;
}

export const AreaLineChart = {
  props: {
    // series: [{ name, points: [{ t, v }] }]，v 非数字的点跳过绘制
    series: { type: Array, default: () => [] },
    yMax: { type: Number, default: 100 },
    height: { type: Number, default: 180 },
    unit: { type: String, default: '%' },
    axisType: { type: String, default: 'percent' }, // 'percent' | 'bytes'
    emptyText: { type: String, default: '还没有数据' },
  },
  data: () => ({ VB_W, PAD_L, PAD_R, PAD_T, PAD_B, hoverIdx: null, tooltipPos: null }),
  computed: {
    plotW() { return VB_W - PAD_L - PAD_R; },
    plotH() { return this.height - PAD_T - PAD_B; },
    hasData() {
      return this.series.some((s) => s.points && s.points.some((p) => typeof p.v === 'number'));
    },
    n() {
      return this.series.reduce((m, s) => Math.max(m, s.points ? s.points.length : 0), 0);
    },
    paths() {
      const denom = Math.max(this.n - 1, 1);
      return this.series.map((s) => {
        const coords = [];
        (s.points || []).forEach((p, i) => {
          if (typeof p.v !== 'number') return;
          const x = PAD_L + (i / denom) * this.plotW;
          const clamped = Math.min(Math.max(p.v, 0), this.yMax);
          const y = PAD_T + (1 - clamped / this.yMax) * this.plotH;
          coords.push({ x, y });
        });
        // 最新有效数据点：右端常驻端点圆点取这里
        const end = coords.length ? coords[coords.length - 1] : null;
        if (coords.length < 2) return { line: '', area: '', end };
        const xy = coords.map((c) => `${c.x.toFixed(1)},${c.y.toFixed(1)}`);
        const base = (PAD_T + this.plotH).toFixed(1);
        const first = xy[0].split(',')[0];
        const last = xy[xy.length - 1].split(',')[0];
        return {
          line: `M${xy.join(' L')}`,
          area: `M${xy[0]} L${xy.slice(1).join(' L')} L${last},${base} L${first},${base} Z`,
          end,
        };
      });
    },
    yTicks() {
      return [0, 25, 50, 75, 100].map((p) => ({
        p,
        y: PAD_T + (1 - p / 100) * this.plotH,
        label: this.axisType === 'bytes' ? fmtBytes((this.yMax * p) / 100) : `${p}${this.unit}`,
      }));
    },
    xTicks() {
      const pts = this.series.length ? this.series[0].points || [] : [];
      if (!pts.length) return [];
      const denom = Math.max(this.n - 1, 1);
      const mid = Math.floor((this.n - 1) / 2);
      return [0, mid, this.n - 1]
        .filter((i, k, arr) => arr.indexOf(i) === k && i < pts.length)
        .map((i) => ({
          i,
          x: PAD_L + (i / denom) * this.plotW,
          anchor: i === 0 ? 'start' : i === this.n - 1 ? 'end' : 'middle',
          label: hhmm(pts[i] ? pts[i].t : 0),
        }))
        .filter((tk) => tk.label);
    },
    tooltip() {
      if (this.hoverIdx === null) return null;
      const pts = this.series.length ? this.series[0].points || [] : [];
      const p = pts[this.hoverIdx];
      return {
        time: p && typeof p.t === 'number' ? hhmm(p.t) : '',
        vals: this.series.map((s) => this.fmtVal((s.points || [])[this.hoverIdx])),
      };
    },
    tooltipStyle() {
      if (!this.tooltipPos) return {};
      return { left: `${this.tooltipPos.left}px`, top: `${this.tooltipPos.top}px` };
    },
    srSummary() {
      return `最新值：${this.series
        .map((s) => `${s.name} ${this.fmtVal((s.points || [])[this.n - 1])}`)
        .join('，')}`;
    },
  },
  methods: {
    fmtVal(p) {
      if (!p || typeof p.v !== 'number') return '—';
      if (this.axisType === 'bytes') return fmtBytes(p.v);
      return `${p.v.toFixed(1)}${this.unit}`;
    },
    hoverPoint(s) {
      const p = (s.points || [])[this.hoverIdx];
      if (!p || typeof p.v !== 'number') return null;
      const clamped = Math.min(Math.max(p.v, 0), this.yMax);
      return PAD_T + (1 - clamped / this.yMax) * this.plotH;
    },
    hoverX() {
      const denom = Math.max(this.n - 1, 1);
      return PAD_L + (this.hoverIdx / denom) * this.plotW;
    },
    onMove(e) {
      const svg = this.$refs.svg;
      const chart = this.$refs.chart;
      if (!svg || !chart || !this.n) return;
      const src = e.touches && e.touches.length ? e.touches[0] : e;
      const svgRect = svg.getBoundingClientRect();
      const chartRect = chart.getBoundingClientRect();
      const vx = ((src.clientX - svgRect.left) / svgRect.width) * VB_W;
      const denom = Math.max(this.n - 1, 1);
      const idx = Math.min(Math.max(Math.round(((vx - PAD_L) / this.plotW) * denom), 0), this.n - 1);
      this.hoverIdx = idx;
      const relX = src.clientX - chartRect.left;
      const relY = src.clientY - chartRect.top;
      const left = relX + 260 > chartRect.width ? relX - 252 : relX + 12;
      const top = Math.min(relY + 12, Math.max(0, chartRect.height - 110));
      this.tooltipPos = { left: Math.max(0, left), top: Math.max(0, top) };
    },
    onLeave() {
      this.hoverIdx = null;
      this.tooltipPos = null;
    },
  },
  template: `
    <div class="chart" ref="chart" @mouseleave="onLeave" @pointerleave="onLeave" @touchcancel="onLeave">
      <ul class="chart__legend" v-if="hasData">
        <li v-for="(s, i) in series" :key="s.name" :class="'chart-series-' + (i % 4)">
          <span class="chart__legend-item"><span class="chart__swatch"></span>{{ s.name }}</span>
        </li>
      </ul>
      <p class="empty" v-else>{{ emptyText }}</p>
      <svg
        v-if="hasData"
        ref="svg"
        class="chart__svg"
        :viewBox="'0 0 ' + VB_W + ' ' + height"
        aria-hidden="true"
        @mousemove="onMove"
        @mouseleave="onLeave"
        @touchmove="onMove"
        @touchend="onLeave"
      >
        <g v-for="tk in yTicks" :key="'y' + tk.p">
          <line class="chart-grid-line" :x1="PAD_L" :y1="tk.y" :x2="VB_W - PAD_R" :y2="tk.y" />
          <text class="chart-axis-label" :x="PAD_L - 6" :y="tk.y + 4" text-anchor="end">{{ tk.label }}</text>
        </g>
        <text
          v-for="tk in xTicks"
          :key="'x' + tk.i"
          class="chart-axis-label"
          :x="tk.x"
          :y="height - 6"
          :text-anchor="tk.anchor"
        >{{ tk.label }}</text>
        <g v-for="(s, i) in series" :key="'s' + i" :class="'chart-series-' + (i % 4)">
          <path v-if="paths[i].area" class="chart-area" :d="paths[i].area" />
          <path v-if="paths[i].line" class="chart-line" :d="paths[i].line" />
          <circle v-if="paths[i].end" class="chart-end-dot" :cx="paths[i].end.x" :cy="paths[i].end.y" r="3.5" />
        </g>
        <template v-if="hoverIdx !== null">
          <line class="chart-crosshair" :x1="hoverX()" :y1="PAD_T" :x2="hoverX()" :y2="PAD_T + plotH" />
          <g v-for="(s, i) in series" :key="'h' + i" :class="'chart-series-' + (i % 4)">
            <circle v-if="hoverPoint(s) !== null" class="chart-hover-dot" :cx="hoverX()" :cy="hoverPoint(s)" r="3.5" />
          </g>
        </template>
      </svg>
      <p class="sr-only" v-if="hasData">{{ srSummary }}</p>
      <div class="chart-tooltip" v-if="tooltip" :style="tooltipStyle">
        <p class="chart-tooltip__time">{{ tooltip.time }}</p>
        <p class="chart-tooltip__row" v-for="(s, i) in series" :key="'t' + i">
          <span :class="'chart-series-' + (i % 4)"><span class="chart__swatch"></span></span>
          {{ s.name }}
          <span class="chart-tooltip__val">{{ tooltip.vals[i] }}</span>
        </p>
      </div>
    </div>`,
};

// items: [{ label, tone: 'ok'|'warn'|'danger'|'off', pulse }]
export const DotMatrix = {
  props: { items: { type: Array, default: () => [] } },
  methods: {
    dotClass(item) {
      const tone = ['ok', 'warn', 'danger', 'off'].includes(item.tone) ? item.tone : 'off';
      return item.pulse ? `dot dot--${tone} dot--pulse` : `dot dot--${tone}`;
    },
  },
  template: `
    <ul class="dotmatrix">
      <li v-for="item in items" :key="item.label" class="dotmatrix__item">
        <span class="dot" :class="dotClass(item)"></span>
        <span class="dotmatrix__label">{{ item.label }}</span>
      </li>
    </ul>`,
};

// segments: [{ value, colorToken }]（colorToken 如 'chart-1'），value 为堆叠条权重
export const StatCard = {
  props: {
    label: { type: String, default: '' },
    value: { type: [String, Number], default: '—' },
    sub: { type: String, default: '' },
    tone: { type: String, default: 'default' },
    segments: { type: Array, default: null },
  },
  template: `
    <div class="stat" :class="tone !== 'default' ? 'stat--' + tone : ''">
      <p class="stat__label"><slot name="label">{{ label }}</slot></p>
      <p class="stat__value">{{ value }}</p>
      <p class="stat__sub" v-if="sub">{{ sub }}</p>
      <div class="stat__bar" v-if="segments">
        <span
          v-for="(sg, i) in segments"
          :key="i"
          class="stat__seg"
          :style="{ flexGrow: sg.value, background: 'var(--' + sg.colorToken + ')' }"
        ></span>
      </div>
    </div>`,
};
