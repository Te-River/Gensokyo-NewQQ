import { store } from '../store.js';
import { fmtInt, fmtLogTime } from '../format.js';

const LEVELS = ['DEBUG', 'INFO', 'WARN', 'ERROR', 'FATAL'];

export default {
  data: () => ({
    filter: 'ALL',
    // 自动滚动默认开：新日志进来跟随到底部；关掉后翻历史不被打断
    autoScroll: true,
    store,
  }),
  computed: {
    levels() {
      return LEVELS;
    },
    levelCounts() {
      const c = {};
      for (const l of store.logs) c[l.level] = (c[l.level] || 0) + 1;
      return c;
    },
    visible() {
      if (this.filter === 'ALL') return store.logs;
      return store.logs.filter((l) => l.level === this.filter);
    },
  },
  watch: {
    visible() {
      if (!this.autoScroll) return;
      this.$nextTick(() => {
        const box = this.$refs.box;
        if (box) box.scrollTop = box.scrollHeight;
      });
    },
  },
  methods: {
    fmtInt,
    fmtLogTime,
    // 级别徽标与日志行级别字同色（参考站语义色板）：DEBUG 灰 / INFO 蓝 / WARN 琥珀 / ERROR 红 / FATAL 深红
    levelBadgeClass(lv) {
      if (lv === 'WARN') return 'badge--warn';
      if (lv === 'ERROR') return 'badge--off';
      if (lv === 'FATAL') return 'badge--fatal';
      if (lv === 'INFO') return 'badge--info';
      return 'badge--mute';
    },
    // 点级别徽标过滤；再点一次回到全部
    setFilter(lv) {
      this.filter = this.filter === lv ? 'ALL' : lv;
    },
  },
  template: `
    <div>
      <div class="page-head">
        <h2>日志</h2>
        <div class="page-head__actions">
          <span class="badge" :class="store.logConnected ? 'badge--ok' : 'badge--off'" role="status">
            {{ store.logConnected ? '已连接' : '连接断开，自动重试中' }}
          </span>
          <label class="field field--inline">
            <span class="field__label">自动滚动</span>
            <span class="switch">
              <input type="checkbox" v-model="autoScroll" aria-label="自动滚动到最新日志" />
              <span class="switch__track"></span>
            </span>
          </label>
        </div>
      </div>
      <div class="logstats">
        <button
          class="badge badge--mute"
          type="button"
          :aria-pressed="filter === 'ALL'"
          @click="setFilter('ALL')"
        >全部 {{ fmtInt(store.logs.length) }}</button>
        <button
          v-for="lv in levels"
          :key="lv"
          class="badge"
          :class="levelBadgeClass(lv)"
          type="button"
          :aria-pressed="filter === lv"
          @click="setFilter(lv)"
        >{{ lv }} {{ fmtInt(levelCounts[lv] || 0) }}</button>
      </div>
      <div class="logbox card" ref="box">
        <p class="empty" v-if="!visible.length">
          {{ store.logConnected ? '这个级别暂时没有日志' : '连上之后这里会滚动显示运行日志' }}
        </p>
        <div class="logrow" v-for="(l, i) in visible" :key="i">
          <span class="logrow__time mono" :title="fmtLogTime(l.time)">{{ fmtLogTime(l.time) }}</span>
          <span class="logrow__level" :class="'lvl--' + l.level">{{ l.level }}</span>
          <span class="logrow__msg truncate" :title="l.message">{{ l.message }}</span>
        </div>
      </div>
    </div>`,
};
