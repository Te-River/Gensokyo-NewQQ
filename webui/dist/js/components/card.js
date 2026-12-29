export const Card = {
  props: { title: { type: String, default: '' } },
  template: `
    <section class="card">
      <h3 class="card__title" v-if="title">{{ title }}</h3>
      <slot />
    </section>`,
};