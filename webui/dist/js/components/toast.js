import { reactive } from '../vendor/vue.esm-browser.prod.js';

const toasts = reactive([]);
let seq = 0;

export function toast(message, type = 'info') {
  const id = ++seq;
  toasts.push({ id, message, type });
  setTimeout(() => {
    const i = toasts.findIndex((t) => t.id === id);
    if (i >= 0) toasts.splice(i, 1);
  }, 4200);
}

export const ToastHost = {
  setup: () => ({ toasts }),
  template: `
    <div class="toast-host" aria-live="polite">
      <div v-for="t in toasts" :key="t.id" class="toast" :class="'toast--' + t.type">{{ t.message }}</div>
    </div>`,
};