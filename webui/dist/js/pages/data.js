import { api } from '../api.js';
import { store } from '../store.js';
import { Card } from '../components/card.js';
import { Skeleton } from '../components/skeleton.js';
import { StatCard } from '../components/chart.js';
import { fmtInt, fmtTime } from '../format.js';

const ECHO_CATEGORIES = [
  { id: 'cache', zh: '消息 ID 缓存' },
  { id: 'lazy', zh: '被动回复缓存' },
  { id: 'refidx', zh: '回复引用索引' },
  { id: 'counter', zh: '递归/序列计数' },
  { id: 'routing', zh: '消息路由映射' },
];

// 逐类别空状态：写清这个缓存里本来会放什么，不是一句「暂无数据」
const ECHO_EMPTY = {
  cache: '还没有消息 ID 缓存——机器人收到消息后，真实 ID 与虚拟 ID 的映射会积累在这里',
  lazy: '还没有被动回复缓存——需要把被动回复转成主动消息时才会写入',
  refidx: '还没有回复引用——消息被回复时才会生成',
  counter: '还没有递归计数——回复链里发消息时才会累计',
  routing: '还没有路由映射——机器人发出消息后才会登记',
};

export default {
  components: { Card, Skeleton, StatCard },
  data: () => ({
    tab: 'idmap',
    echoCategories: ECHO_CATEGORIES,
    echoEmpty: ECHO_EMPTY,
    idmap: { page: 1, size: 50, q: '', items: [], total: 0, loading: false, error: '' },
    echo: { category: 'cache', page: 1, size: 50, q: '', items: [], total: 0, loading: false, error: '' },
    echoTotals: {},
    botstats: { data: null, loading: false, error: '' },
    searchTimer: null,
  }),
  computed: {
    idmapPages() {
      return Math.max(1, Math.ceil(this.idmap.total / this.idmap.size));
    },
    echoPages() {
      return Math.max(1, Math.ceil(this.echo.total / this.echo.size));
    },
    botSegments() {
      const d = this.botstats.data;
      if (!d || !(d.received || d.sent)) return null;
      return [
        { value: d.received || 0, colorToken: 'chart-2' },
        { value: d.sent || 0, colorToken: 'chart-1' },
      ];
    },
    botEmpty() {
      const d = this.botstats.data;
      return !!d && !d.received && !d.sent;
    },
    botTotal() {
      const d = this.botstats.data;
      return d ? (d.received || 0) + (d.sent || 0) : 0;
    },
  },
  created() {
    this.loadTab(this.tab);
  },
  beforeUnmount() {
    clearTimeout(this.searchTimer);
  },
  watch: {
    'store.uin'(v) {
      if (v) this.loadTab(this.tab);
    },
    'store.refreshNonce'() {
      this.loadTab(this.tab);
      if (this.tab === 'echo') this.loadEchoTotals();
    },
  },
  methods: {
    fmtInt,
    fmtTime,
    setTab(t) {
      this.tab = t;
      this.loadTab(t);
    },
    loadTab(t) {
      if (!store.uin) return; // uin 就绪后由 watcher 再拉
      if (t === 'idmap') this.loadIdmap(true);
      else if (t === 'echo') {
        this.loadEcho(true);
        this.loadEchoTotals();
      } else this.loadBotstats();
    },
    async loadIdmap(resetPage) {
      if (!store.uin) return;
      if (resetPage) this.idmap.page = 1;
      const st = this.idmap;
      st.loading = true;
      st.error = '';
      try {
        const res = await api.dataIdmap(store.uin, { page: st.page, size: st.size, q: st.q.trim() });
        st.items = res && res.items ? res.items : [];
        st.total = res && typeof res.total === 'number' ? res.total : 0;
        if (res && res.page) st.page = res.page;
      } catch (e) {
        st.error = e.message;
      } finally {
        st.loading = false;
      }
    },
    async loadEcho(resetPage) {
      if (!store.uin) return;
      if (resetPage) this.echo.page = 1;
      const st = this.echo;
      st.loading = true;
      st.error = '';
      try {
        const res = await api.dataEcho(store.uin, { category: st.category, page: st.page, size: st.size, q: st.q.trim() });
        st.items = res && res.items ? res.items : [];
        st.total = res && typeof res.total === 'number' ? res.total : 0;
        if (res && res.page) st.page = res.page;
      } catch (e) {
        st.error = e.message;
      } finally {
        st.loading = false;
      }
    },
    // 摘要行的各类别计数：每类只要 total，size=1 拿最轻的响应
    async loadEchoTotals() {
      if (!store.uin) return;
      try {
        const results = await Promise.all(
          ECHO_CATEGORIES.map((c) => api.dataEcho(store.uin, { category: c.id, page: 1, size: 1 })),
        );
        const totals = {};
        ECHO_CATEGORIES.forEach((c, i) => {
          totals[c.id] = results[i] && typeof results[i].total === 'number' ? results[i].total : 0;
        });
        this.echoTotals = totals;
      } catch {
        // 摘要拉取失败不阻塞表格，计数卡显示 '—'
      }
    },
    async loadBotstats() {
      if (!store.uin) return;
      const st = this.botstats;
      st.loading = true;
      st.error = '';
      try {
        st.data = await api.dataBotstats(store.uin);
      } catch (e) {
        st.error = e.message;
      } finally {
        st.loading = false;
      }
    },
    onIdmapSearch() {
      clearTimeout(this.searchTimer);
      this.searchTimer = setTimeout(() => this.loadIdmap(true), 300);
    },
    onEchoSearch() {
      clearTimeout(this.searchTimer);
      this.searchTimer = setTimeout(() => this.loadEcho(true), 300);
    },
    onEchoCategory() {
      clearTimeout(this.searchTimer);
      this.loadEcho(true);
    },
    prevIdmap() {
      if (this.idmap.page > 1) {
        this.idmap.page -= 1;
        this.loadIdmap(false);
      }
    },
    nextIdmap() {
      if (this.idmap.page < this.idmapPages) {
        this.idmap.page += 1;
        this.loadIdmap(false);
      }
    },
    prevEcho() {
      if (this.echo.page > 1) {
        this.echo.page -= 1;
        this.loadEcho(false);
      }
    },
    nextEcho() {
      if (this.echo.page < this.echoPages) {
        this.echo.page += 1;
        this.loadEcho(false);
      }
    },
  },
  template: `
    <div>
      <div class="page-head">
        <h2>数据</h2>
        <div class="seg" aria-label="数据类别">
          <button
            class="seg__btn"
            :class="{ 'seg__btn--active': tab === 'idmap' }"
            :aria-pressed="tab === 'idmap'"
            type="button"
            @click="setTab('idmap')"
          >ID 映射</button>
          <button
            class="seg__btn"
            :class="{ 'seg__btn--active': tab === 'echo' }"
            :aria-pressed="tab === 'echo'"
            type="button"
            @click="setTab('echo')"
          >消息缓存</button>
          <button
            class="seg__btn"
            :class="{ 'seg__btn--active': tab === 'botstats' }"
            :aria-pressed="tab === 'botstats'"
            type="button"
            @click="setTab('botstats')"
          >Bot 统计</button>
        </div>
      </div>

      <!-- ID 映射 -->
      <template v-if="tab === 'idmap'">
        <div class="grid grid--cards">
          <StatCard
            label="映射"
            :value="idmap.loading && !idmap.items.length ? '—' : fmtInt(idmap.total)"
            :sub="idmap.q ? '当前搜索的匹配数' : '虚拟 ID ↔ OpenID 双向映射'"
          />
        </div>
        <Card>
          <div class="page-head" style="margin-bottom: var(--sp-4);">
            <label class="field field--inline data-search">
              <span class="field__label">搜索</span>
              <input type="search" v-model="idmap.q" @input="onIdmapSearch" placeholder="OpenID / 虚拟 ID / 用户名" aria-label="搜索 ID 映射" />
            </label>
            <span class="badge badge--mute">只读</span>
          </div>
          <div class="notice notice--error" v-if="idmap.error" role="alert">
            <p>{{ idmap.error }}</p>
            <button class="btn btn--ghost" type="button" @click="loadIdmap(true)">重试</button>
          </div>
          <Skeleton v-else-if="idmap.loading && !idmap.items.length" :rows="3" />
          <template v-else>
            <table class="table" v-if="idmap.items.length">
              <thead>
                <tr><th class="num">虚拟 ID</th><th>OpenID</th><th>用户名</th></tr>
              </thead>
              <tbody>
                <tr v-for="it in idmap.items" :key="it.virtual_id">
                  <td class="num mono">{{ fmtInt(it.virtual_id) }}</td>
                  <td class="mono truncate" :title="it.openid">{{ it.openid }}</td>
                  <td class="truncate" :title="it.username || ''">{{ it.username || '—' }}</td>
                </tr>
              </tbody>
            </table>
            <p class="empty" v-else>{{ idmap.q ? '没有匹配的映射——换个关键词试试' : '还没有映射——机器人收发消息后这里会有数据' }}</p>
            <div class="pager" v-if="idmap.total > 0">
              <button class="btn" type="button" :disabled="idmap.page <= 1" @click="prevIdmap">上一页</button>
              <span class="pager__info">第 {{ idmap.page }} / {{ idmapPages }} 页 · 共 {{ fmtInt(idmap.total) }} 条</span>
              <button class="btn" type="button" :disabled="idmap.page >= idmapPages" @click="nextIdmap">下一页</button>
            </div>
          </template>
        </Card>
      </template>

      <!-- 消息缓存 -->
      <template v-else-if="tab === 'echo'">
        <div class="grid grid--cards">
          <StatCard
            v-for="c in echoCategories"
            :key="c.id"
            :label="c.zh"
            :value="echoTotals[c.id] !== undefined ? fmtInt(echoTotals[c.id]) : '—'"
          />
        </div>
        <Card>
          <div class="page-head" style="margin-bottom: var(--sp-4);">
            <label class="field field--inline">
              <span class="field__label">类别</span>
              <select v-model="echo.category" @change="onEchoCategory" aria-label="缓存类别">
                <option v-for="c in echoCategories" :key="c.id" :value="c.id">{{ c.zh }}（{{ c.id }}）</option>
              </select>
            </label>
            <label class="field field--inline data-search">
              <span class="field__label">搜索</span>
              <input type="search" v-model="echo.q" @input="onEchoSearch" placeholder="key / value" aria-label="搜索缓存" />
            </label>
            <span class="badge badge--mute">只读</span>
          </div>
          <p class="cfg-group__hint">内存缓存，重启清空。</p>
          <div class="notice notice--error" v-if="echo.error" role="alert">
            <p>{{ echo.error }}</p>
            <button class="btn btn--ghost" type="button" @click="loadEcho(true)">重试</button>
          </div>
          <Skeleton v-else-if="echo.loading && !echo.items.length" :rows="3" />
          <template v-else>
            <table class="table" v-if="echo.items.length">
              <thead>
                <tr><th>key</th><th>value</th><th>时间</th><th class="num">usage</th></tr>
              </thead>
              <tbody>
                <tr v-for="(it, index) in echo.items" :key="it.key + '_' + index">
                  <td class="mono truncate" :title="it.key">{{ it.key }}</td>
                  <td class="mono truncate" :title="it.value">{{ it.value }}</td>
                  <td :title="it.timestamp ? String(it.timestamp) : ''">{{ fmtTime(it.timestamp) }}</td>
                  <td class="num mono">{{ fmtInt(it.usage) }}</td>
                </tr>
              </tbody>
            </table>
            <p class="empty" v-else>{{ echo.q ? '没有匹配的缓存——换个关键词试试' : echoEmpty[echo.category] }}</p>
            <div class="pager" v-if="echo.total > 0">
              <button class="btn" type="button" :disabled="echo.page <= 1" @click="prevEcho">上一页</button>
              <span class="pager__info">第 {{ echo.page }} / {{ echoPages }} 页 · 共 {{ fmtInt(echo.total) }} 条</span>
              <button class="btn" type="button" :disabled="echo.page >= echoPages" @click="nextEcho">下一页</button>
            </div>
          </template>
        </Card>
      </template>

      <!-- Bot 统计 -->
      <template v-else>
        <div class="grid grid--cards">
          <StatCard
            label="今日收到"
            :value="botstats.loading && !botstats.data ? '—' : botstats.data ? fmtInt(botstats.data.received) : '—'"
            :segments="botSegments"
            :sub="botstats.data ? '今日收发合计 ' + fmtInt(botTotal) + ' 条' : ''"
          />
          <StatCard
            label="今日发出"
            :value="botstats.loading && !botstats.data ? '—' : botstats.data ? fmtInt(botstats.data.sent) : '—'"
          />
        </div>
        <Card>
          <div class="notice notice--error" v-if="botstats.error" role="alert">
            <p>{{ botstats.error }}</p>
            <button class="btn btn--ghost" type="button" @click="loadBotstats">重试</button>
          </div>
          <Skeleton v-else-if="botstats.loading && !botstats.data" :rows="2" />
          <template v-else-if="botstats.data">
            <dl class="kv">
              <div>
                <dt>最后一条消息</dt>
                <dd class="mono" :title="botstats.data.last_message_time ? String(botstats.data.last_message_time) : ''">
                  {{ fmtTime(botstats.data.last_message_time) }}
                </dd>
              </div>
            </dl>
            <p class="cfg-group__hint" style="margin-top: var(--sp-4); margin-bottom: 0;">
              今日计数为惰性重置：每天的第一条消息到达时才清零，跨天后看到的仍是上一天的累计。
            </p>
            <p class="empty" v-if="botEmpty" style="padding-bottom: 0;">今天还没有收发消息——机器人收发后这里会有计数</p>
          </template>
        </Card>
      </template>
    </div>`,
};
