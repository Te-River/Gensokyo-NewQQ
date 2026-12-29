import { api } from '../api.js';
import { store } from '../store.js';
import { YamlEditor } from '../components/yaml-editor.js';
import { ConfigForm } from '../components/config-form.js';
import { Skeleton } from '../components/skeleton.js';
import { toast } from '../components/toast.js';

export default {
  components: { YamlEditor, ConfigForm, Skeleton },
  data: () => ({
    original: '',
    content: '',
    loading: true,
    saving: false,
    error: '',
    // 默认图形模式；content 是唯一真源，两种模式改的都是它
    mode: 'form',
  }),
  computed: {
    dirty() {
      return this.content !== this.original;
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
  },
  methods: {
    async load() {
      if (!store.uin) {
        this.loading = false;
        this.error = '拿不到账号信息，检查后端配置后刷新页面';
        return;
      }
      this.loading = true;
      this.error = '';
      try {
        const res = await api.getConfig(store.uin);
        this.original = res && res.content ? res.content : '';
        this.content = this.original;
      } catch (e) {
        this.error = e.message;
      } finally {
        this.loading = false;
      }
    },
    async save() {
      if (!this.dirty || this.saving || this.loading) return;
      this.saving = true;
      this.error = '';
      try {
        await api.saveConfig(store.uin, this.content);
        this.original = this.content;
        toast('已保存，配置会自动重载');
      } catch (e) {
        // 后端解析/迁移/校验的错误原文直接展示，不包装
        this.error = e.message;
        toast('保存失败', 'error');
      } finally {
        this.saving = false;
      }
    },
    reload() {
      if (this.dirty && !confirm('有改动还没保存，确定丢弃并重新读取？')) return;
      this.load();
    },
    onKeydown(e) {
      if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 's') {
        e.preventDefault();
        this.save();
      }
    },
  },
  template: `
    <div @keydown="onKeydown">
      <div class="page-head">
        <h2>配置</h2>
        <div class="page-head__actions">
          <div class="seg" aria-label="编辑方式">
            <button
              class="seg__btn"
              :class="{ 'seg__btn--active': mode === 'form' }"
              :aria-pressed="mode === 'form'"
              type="button"
              @click="mode = 'form'"
            >图形</button>
            <button
              class="seg__btn"
              :class="{ 'seg__btn--active': mode === 'source' }"
              :aria-pressed="mode === 'source'"
              type="button"
              @click="mode = 'source'"
            >源码</button>
          </div>
          <span class="dirty-tag" v-if="dirty">有未保存改动</span>
          <button class="btn btn--ghost" type="button" @click="reload" :disabled="loading || saving">重新读取</button>
          <button class="btn btn--primary" type="button" @click="save" :disabled="!dirty || saving || loading">
            {{ saving ? '保存中…' : '保存更改' }}
          </button>
        </div>
      </div>
      <div class="notice notice--error" v-if="error" role="alert">{{ error }}</div>
      <Skeleton v-if="loading" :rows="8" />
      <ConfigForm v-else-if="mode === 'form'" v-model="content" />
      <YamlEditor v-else v-model="content" />
      <p class="page-foot">Ctrl+S 保存。保存不会重启进程，热重载会接管新配置。</p>
    </div>`,
};