// 轻量 YAML 编辑器：textarea + pre 叠层。textarea 只负责输入与光标，
// pre 在底层渲染高亮，两层同字体同行高同内边距，滚动同步。
// 不做完整 YAML 解析，只按行着色（键/值/注释/列表项），够 config.yml 用。

const ESCAPES = { '&': '&amp;', '<': '&lt;', '>': '&gt;' };
function esc(s) {
  return s.replace(/[&<>]/g, (c) => ESCAPES[c]);
}

function highlightLine(line) {
  const comment = line.match(/^(\s*)#(.*)$/);
  if (comment) {
    return esc(comment[1]) + '<span class="tok-com">#' + esc(comment[2]) + '</span>';
  }
  const kv = line.match(/^(\s*)(-\s+)?([\w.\-/]+)(:\s*)(.*)$/);
  if (kv) {
    const [, indent, dash, key, sep, rest] = kv;
    const trimmed = rest.trim();
    let value = esc(rest);
    if (/^(true|false|yes|no|null|~)\s*$/i.test(trimmed)) {
      value = `<span class="tok-kw">${esc(rest)}</span>`;
    } else if (/^-?\d+(\.\d+)?$/.test(trimmed)) {
      value = `<span class="tok-num">${esc(rest)}</span>`;
    } else if (trimmed.length > 1 && /^["'].*["']$/.test(trimmed)) {
      value = `<span class="tok-str">${esc(rest)}</span>`;
    } else if (trimmed && !trimmed.startsWith('#')) {
      value = `<span class="tok-val">${esc(rest)}</span>`;
    }
    return (
      esc(indent) +
      (dash ? `<span class="tok-punc">${esc(dash)}</span>` : '') +
      // 冒号后的空格原样保留，高亮层与 textarea 必须逐字符对齐
      `<span class="tok-key">${esc(key)}</span><span class="tok-punc">:</span>${esc(sep.slice(1))}` +
      value
    );
  }
  const item = line.match(/^(\s*)(-\s+)(.*)$/);
  if (item) {
    return esc(item[1]) + '<span class="tok-punc">-</span>' + esc(item[2].slice(1)) + esc(item[3]);
  }
  return esc(line);
}

export const YamlEditor = {
  props: { modelValue: { type: String, default: '' } },
  emits: ['update:modelValue'],
  data: () => ({ focused: false }),
  computed: {
    highlighted() {
      return this.modelValue.split('\n').map(highlightLine).join('\n');
    },
  },
  methods: {
    onScroll(e) {
      const hl = this.$refs.hl;
      hl.scrollTop = e.target.scrollTop;
      hl.scrollLeft = e.target.scrollLeft;
    },
    onKeydown(e) {
      if (e.key !== 'Tab') return;
      e.preventDefault();
      const ta = e.target;
      const { selectionStart: s, selectionEnd: en, value } = ta;
      this.$emit('update:modelValue', value.slice(0, s) + '  ' + value.slice(en));
      this.$nextTick(() => {
        ta.selectionStart = ta.selectionEnd = s + 2;
      });
    },
  },
  template: `
    <div class="yaml" :class="{ 'yaml--focused': focused }">
      <pre class="yaml__hl" ref="hl" aria-hidden="true" v-html="highlighted + '\\n'"></pre>
      <textarea
        class="yaml__input"
        :value="modelValue"
        spellcheck="false"
        wrap="off"
        autocomplete="off"
        autocapitalize="off"
        aria-label="config.yml 内容"
        @input="$emit('update:modelValue', $event.target.value)"
        @scroll="onScroll"
        @keydown="onKeydown"
        @focus="focused = true"
        @blur="focused = false"
      ></textarea>
    </div>`,
};