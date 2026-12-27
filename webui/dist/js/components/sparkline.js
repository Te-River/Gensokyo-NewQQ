// 内联 SVG 折线图：values 为百分比序列（0~max），无第三方图表库
export const Sparkline = {
  props: {
    values: { type: Array, default: () => [] },
    max: { type: Number, default: 100 },
  },
  computed: {
    points() {
      const vs = this.values;
      if (vs.length < 2) return '';
      const n = vs.length - 1;
      return vs
        .map((v, i) => {
          const x = (i / n) * 100;
          const y = 30 - (Math.min(Math.max(v, 0), this.max) / this.max) * 28;
          return `${x.toFixed(1)},${y.toFixed(1)}`;
        })
        .join(' ');
    },
  },
  template: `
    <svg class="sparkline" viewBox="0 0 100 32" preserveAspectRatio="none" aria-hidden="true">
      <line x1="0" y1="31" x2="100" y2="31" class="sparkline__base" />
      <polyline v-if="points" :points="points" fill="none" stroke="currentColor" stroke-width="1.5"
        vector-effect="non-scaling-stroke" stroke-linecap="round" stroke-linejoin="round" />
    </svg>`,
};