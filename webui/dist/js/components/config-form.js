// 图形化配置表单：把 config.yml 中 settings: 段的常见键解析成分组控件，
// 改动按行合并回 YAML 原文（标量行替换、已知列表键整块替换），
// 只写 settings: 块内的行，其余行与注释原样保留；未知/高级键到源码模式编辑。
// 解析用 vendored js-yaml（只 load 不 dump）。

import { load } from '../vendor/js-yaml.esm.js';

// 表单只覆盖 settings: 段下的这些键。type 决定控件：
// bool→开关，number→数字框，text→文本框，password→密码框（遮罩），list→逐行编辑。
const GROUPS = [
  {
    title: '反向 WS',
    hint: '本服务主动连出去的下游框架地址，可以配多条，令牌与地址按顺序对应。',
    fields: [
      { key: 'ws_address', label: 'WS 地址', type: 'list', hint: '每行一个 ws:// 或 wss:// 地址' },
      { key: 'ws_token', label: 'WS 令牌', type: 'list' },
      { key: 'reconnect_times', label: '断线重连次数', type: 'number' },
      { key: 'heart_beat_interval', label: '心跳间隔（秒）', type: 'number' },
      { key: 'launch_reconnect_times', label: '启动重连次数', type: 'number' },
    ],
  },
  {
    title: '基础配置',
    fields: [
      { key: 'app_id', label: 'App ID', type: 'number' },
      { key: 'uin', label: 'Uin', type: 'number' },
      { key: 'use_uin', label: '用 Uin 登录', type: 'bool' },
      { key: 'token', label: 'Token', type: 'password' },
      { key: 'client_secret', label: 'Client Secret', type: 'password' },
    ],
  },
  {
    title: '消息行为',
    hint: '入站事件的常见开关，关掉某项就恢复默认行为。',
    fields: [
      { key: 'lazy_message_id', label: '被动转主动消息', type: 'bool' },
      { key: 'remove_at', label: '群 @ 事件剥离 @bot', type: 'bool' },
      { key: 'convert_other_at', label: '@ 其他人转 CQ 码', type: 'bool' },
      { key: 'add_at_group', label: '出站群消息自动 @bot', type: 'bool' },
      { key: 'twoway_echo', label: '双向 echo', type: 'bool' },
      { key: 'array', label: '消息段数组上报', type: 'bool' },
      { key: 'string_ob11', label: '字符串形式 ID', type: 'bool' },
      { key: 'hash_id', label: '哈希 ID', type: 'bool' },
    ],
  },
  {
    title: '图床',
    hint: '选后端编号即可，具体凭据（COS / Bilibili 等）在源码模式里填。',
    fields: [
      { key: 'oss_type', label: '图床后端编号', type: 'number', hint: '0 默认；4~10 对应 COS、Bilibili、QQ 频道、ChatGLM、Ukaka、星野、Nature' },
    ],
  },
  {
    title: '数据库',
    fields: [
      { key: 'custom_db_enabled', label: '自定义数据库目录', type: 'bool' },
      { key: 'custom_db_path', label: '目录路径', type: 'text' },
    ],
  },
];

function escRe(s) {
  return s.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
}

// 值写成 YAML 标量：能裸写就裸写，有歧义（数字样、布尔样、含 : # 等）就双引号
function fmtScalar(v) {
  const s = v == null ? '' : String(v);
  if (s === '') return '""';
  if (/^-?\d+(\.\d+)?$/.test(s)) return `"${s}"`;
  if (/^(true|false|yes|no|null|~)$/i.test(s)) return `"${s}"`;
  if (/^[-?:,\[\]{}#&*!|>'"%@`]/.test(s) || /:(\s|$)/.test(s) || /\s#/.test(s) || /^\s|\s$/.test(s)) {
    return JSON.stringify(s);
  }
  return s;
}

// 数字框里的值：空串写 null（Go 侧零值），数字裸写，其余按字符串兜底
function fmtNumber(s) {
  const t = String(s == null ? '' : s).trim();
  if (t === '') return '';
  return /^-?\d+(\.\d+)?$/.test(t) ? t : fmtScalar(t);
}

// 拆一行尾部的注释（引号内的 # 不算）
function splitComment(rest) {
  let quote = null;
  for (let k = 0; k < rest.length; k++) {
    const c = rest[k];
    if (quote) {
      if (c === '\\') k++;
      else if (c === quote) quote = null;
      continue;
    }
    if (c === '"' || c === "'") { quote = c; continue; }
    if (c === '#' && (k === 0 || /\s/.test(rest[k - 1]))) {
      return [rest.slice(0, k).trimEnd(), rest.slice(k)];
    }
  }
  return [rest.trim(), ''];
}

// 定位 settings: 块：返回块缩进、块内首行号与块结束行号（不含）；
// 没有根级 settings: 时返回 null
function findSettingsBlock(lines) {
  const si = lines.findIndex((l) => /^settings\s*:/.test(l));
  if (si === -1) return null;
  // 块缩进取 settings 行后第一个非空行；块为空时默认两格
  let indent = null;
  for (let j = si + 1; j < lines.length; j++) {
    const l = lines[j];
    if (l.trim() === '') continue;
    indent = l.match(/^ */)[0];
    break;
  }
  if (indent === '' || indent === null) indent = '  ';
  const indentLen = indent.length;
  let end = lines.length;
  for (let j = si + 1; j < lines.length; j++) {
    const l = lines[j];
    if (l.trim() === '') continue;
    if (l.match(/^ */)[0].length < indentLen) { end = j; break; }
  }
  return { start: si + 1, end, indent };
}

// 新增键的插入点：块内最后一个非空行之后；块为空时紧跟 settings 行
function insertPos(lines, block) {
  for (let j = block.end - 1; j >= block.start; j--) {
    if (lines[j].trim() !== '') return j + 1;
  }
  return block.start;
}

// 把 base→form 的差异逐行合回 YAML 文本，只动 settings: 块内的已知键，
// 其余行与注释原样保留
function mergeText(text, base, form) {
  const changes = [];
  for (const g of GROUPS) {
    for (const f of g.fields) {
      const cur = form[f.key];
      const old = base[f.key];
      const same = Array.isArray(cur) && Array.isArray(old)
        ? cur.length === old.length && cur.every((v, i) => v === old[i])
        : cur === old;
      if (!same) changes.push({ key: f.key, type: f.type, value: cur });
    }
  }
  if (!changes.length) return text;

  const trailingNewline = text.endsWith('\n');
  const lines = text.split('\n');
  const block = findSettingsBlock(lines);
  // 没有 settings: 块时 sync 已给 parseError、表单不可用，不写任何键
  if (!block) return text;
  const indent = block.indent;
  for (const ch of changes) {
    const keyRe = new RegExp('^' + escRe(indent) + escRe(ch.key) + '\\s*:');
    let i = -1;
    for (let j = block.start; j < block.end; j++) {
      if (keyRe.test(lines[j])) { i = j; break; }
    }
    if (ch.type === 'list') {
      const items = Array.isArray(ch.value) ? ch.value : [];
      const rendered = [`${indent}${ch.key}:`, ...items.map((it) => `${indent}  - ${fmtScalar(it)}`)];
      if (i === -1) {
        lines.splice(insertPos(lines, block), 0, ...rendered);
        continue;
      }
      // 行内写法 ws_address: [a, b] 整行换掉；块写法从键行往下吃到列表结束
      const inline = new RegExp('^' + escRe(indent) + escRe(ch.key) + '\\s*:\\s*\\[').test(lines[i]);
      if (inline) {
        // 同行注释回填到键行：列表项行下次整块替换会被吃掉，键行才稳定
        const [, comment] = splitComment(lines[i].replace(keyRe, ''));
        rendered[0] = `${indent}${ch.key}:${comment ? ' ' + comment : ''}`;
        lines[i] = rendered.join('\n');
        continue;
      }
      const [, comment] = splitComment(lines[i].replace(keyRe, ''));
      let end = i;
      let j = i + 1;
      while (j < block.end) {
        const l = lines[j];
        if (/^\s*-\s/.test(l)) { end = j; j++; continue; }
        // # 行与空行仅当后面（忽略空行与注释）还有 - 项才计入块体，
        // 否则停止，避免吞掉下一个键的注释
        if (/^\s*#/.test(l) || l.trim() === '') {
          let k = j + 1;
          while (k < lines.length && (lines[k].trim() === '' || /^\s*#/.test(lines[k]))) k++;
          if (k < lines.length && /^\s*-\s/.test(lines[k])) {
            if (l.trim() !== '') end = j;
            j++;
            continue;
          }
        }
        break;
      }
      lines[i] = `${indent}${ch.key}:${comment ? ' ' + comment : ''}`;
      lines.splice(i + 1, end - i, ...rendered.slice(1));
      continue;
    }
    // 标量
    const val = ch.type === 'bool' ? (ch.value ? 'true' : 'false') : ch.type === 'number' ? fmtNumber(ch.value) : fmtScalar(ch.value);
    if (i === -1) {
      lines.splice(insertPos(lines, block), 0, val === '' ? `${indent}${ch.key}:` : `${indent}${ch.key}: ${val}`);
      continue;
    }
    const [, comment] = splitComment(lines[i].replace(keyRe, ''));
    lines[i] = val === '' ? `${indent}${ch.key}:` : `${indent}${ch.key}: ${val}${comment ? ' ' + comment : ''}`;
  }
  const out = lines.join('\n');
  return trailingNewline && !out.endsWith('\n') ? out + '\n' : out;
}

// 解析后的值归一成表单表示：bool→布尔，number/text→字符串，list→字符串数组
function normalize(type, raw) {
  switch (type) {
    case 'bool': return raw === true;
    case 'number': case 'text': case 'password': return raw == null ? '' : String(raw);
    case 'list': return Array.isArray(raw) ? raw.map((v) => String(v)) : [];
    default: return '';
  }
}

export const ConfigForm = {
  props: { modelValue: { type: String, default: '' } },
  emits: ['update:modelValue'],
  data: () => ({ form: {}, base: {}, parseError: '', lastEmitted: null }),
  computed: { groups() { return GROUPS; } },
  watch: {
    modelValue(v) {
      // 自己刚合并出去的内容不必回头重建表单，否则会打断输入
      if (v === this.lastEmitted) return;
      this.sync(v);
    },
  },
  created() { this.sync(this.modelValue); },
  methods: {
    sync(text) {
      this.parseError = '';
      let doc;
      try {
        doc = load(text);
      } catch (e) {
        this.parseError = '这份 YAML 解析不了：' + (e && e.message ? e.message : String(e));
        this.form = {};
        this.base = {};
        return;
      }
      if (doc == null) doc = {};
      if (typeof doc !== 'object' || Array.isArray(doc)) {
        this.parseError = '顶层不是键值对，图形模式用不了';
        this.form = {};
        this.base = {};
        return;
      }
      // 真实 config.yml 的键全部嵌套在 settings: 下，从该子树读取
      const settings = doc.settings;
      if (settings == null || typeof settings !== 'object' || Array.isArray(settings)) {
        this.parseError = '缺少 settings: 段（或不是键值对），图形模式用不了';
        this.form = {};
        this.base = {};
        return;
      }
      const form = {};
      const base = {};
      for (const g of GROUPS) {
        for (const f of g.fields) {
          form[f.key] = normalize(f.type, settings[f.key]);
          // 列表必须拷贝：base 与 form 共享引用会让列表改动互相吞掉
          base[f.key] = Array.isArray(form[f.key]) ? [...form[f.key]] : form[f.key];
        }
      }
      this.form = form;
      this.base = base;
    },
    setField(key, value) {
      this.form[key] = value;
      this.emit();
    },
    addListItem(key) {
      this.form[key].push('');
      this.emit();
    },
    removeListItem(key, i) {
      this.form[key].splice(i, 1);
      this.emit();
    },
    setListItem(key, i, v) {
      this.form[key][i] = v;
      this.emit();
    },
    emit() {
      const merged = mergeText(this.modelValue, this.base, this.form);
      this.lastEmitted = merged;
      this.$emit('update:modelValue', merged);
    },
  },
  template: `
    <div class="notice notice--error" v-if="parseError" role="alert">
      <p>{{ parseError }}</p>
      <p>先到「源码」把 YAML 改对，再回图形模式。</p>
    </div>
    <div class="cfg-grid" v-else>
      <section class="card" v-for="g in groups" :key="g.title">
        <h3 class="card__title">{{ g.title }}</h3>
        <p class="cfg-group__hint" v-if="g.hint">{{ g.hint }}</p>
        <template v-for="f in g.fields" :key="f.key">
          <div class="cfg-row" v-if="f.type === 'bool'">
            <span class="cfg-row__label">{{ f.label }}<span class="cfg-row__code">{{ f.key }}</span></span>
            <label class="switch">
              <input type="checkbox" :checked="!!form[f.key]" :aria-label="f.label" @change="setField(f.key, $event.target.checked)">
              <span class="switch__track" aria-hidden="true"></span>
            </label>
          </div>
          <div class="field" v-else-if="f.type !== 'list'">
            <label class="field__label" :for="'cfg-' + f.key">{{ f.label }}<span class="cfg-row__code">{{ f.key }}</span></label>
            <input
              :id="'cfg-' + f.key"
              :type="f.type === 'password' ? 'password' : f.type === 'number' ? 'number' : 'text'"
              :value="form[f.key]"
              autocomplete="off"
              @input="setField(f.key, $event.target.value)"
            >
            <p class="cfg-row__hint" v-if="f.hint">{{ f.hint }}</p>
          </div>
          <div class="field" v-else>
            <span class="field__label">{{ f.label }}<span class="cfg-row__code">{{ f.key }}</span></span>
            <div class="listedit">
              <div class="listedit__row" v-for="(item, i) in form[f.key]" :key="i">
                <input
                  type="text"
                  :value="item"
                  :aria-label="f.label + ' 第 ' + (i + 1) + ' 行'"
                  autocomplete="off"
                  @input="setListItem(f.key, i, $event.target.value)"
                >
                <button class="btn btn--danger-ghost" type="button" @click="removeListItem(f.key, i)">删除</button>
              </div>
              <button class="btn" type="button" @click="addListItem(f.key)">添加一行</button>
            </div>
            <p class="cfg-row__hint" v-if="f.hint">{{ f.hint }}</p>
          </div>
        </template>
      </section>
      <p class="page-foot cfg-grid__foot">图形模式只改这些常见项，改动会按行合回 YAML，其余键和注释原样保留；要动别的请切「源码」。</p>
    </div>`,
};