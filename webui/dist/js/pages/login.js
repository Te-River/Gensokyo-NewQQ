import { api } from '../api.js';
import { store, loadUin, startLogStream } from '../store.js';
import { toast } from '../components/toast.js';

export default {
  data: () => ({ username: '', password: '', busy: false, error: '' }),
  methods: {
    async submit() {
      if (this.busy) return;
      this.busy = true;
      this.error = '';
      try {
        const res = await api.login(this.username, this.password);
        store.auth.isLoggedIn = !!(res && res.isLoggedIn);
        store.auth.checked = true;
        if (!store.auth.isLoggedIn) {
          this.error = '没登进去，再看看用户名和密码';
          return;
        }
        await loadUin();
        startLogStream();
        toast('登录成功');
        location.hash = '#/status';
      } catch (e) {
        this.error = e.status === 401 ? '用户名或密码不对' : e.message;
      } finally {
        this.busy = false;
      }
    },
  },
  template: `
    <div class="login">
      <form class="card login__card" @submit.prevent="submit">
        <h1 class="login__title">Gensokyo 控制台</h1>
        <p class="login__hint">输入控制台的用户名和密码</p>
        <label class="field">
          <span class="field__label">用户名</span>
          <input v-model.trim="username" type="text" autocomplete="username" />
        </label>
        <label class="field">
          <span class="field__label">密码</span>
          <input v-model="password" type="password" autocomplete="current-password" />
        </label>
        <p class="login__error" v-if="error" role="alert">{{ error }}</p>
        <button class="btn btn--primary login__submit" type="submit" :disabled="busy">
          {{ busy ? '登录中…' : '登录' }}
        </button>
      </form>
      <p class="login__attr">基于 Gensokyo · Apache-2.0 · Te-River</p>
    </div>`,
};