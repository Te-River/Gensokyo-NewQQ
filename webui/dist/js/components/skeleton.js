export const Skeleton = {
  props: { rows: { type: Number, default: 3 } },
  template: `
    <div class="skeleton" role="status" aria-label="加载中">
      <div class="skeleton__bar" v-for="n in rows" :key="n"></div>
    </div>`,
};