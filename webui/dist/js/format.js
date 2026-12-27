// 人类可读格式化：字节/时长/百分比/整数/时间戳，全站统一带单位输出。
// 无效输入（undefined/null/NaN/负数）一律返回 '—'，调用方不必判空。

const BYTE_UNITS = ['B', 'KB', 'MB', 'GB', 'TB'];

export function fmtBytes(n) {
  if (typeof n !== 'number' || !isFinite(n) || n < 0) return '—';
  if (n < 1024) return `${Math.round(n)} B`;
  let v = n;
  let i = 0;
  while (v >= 1024 && i < BYTE_UNITS.length - 1) {
    v /= 1024;
    i += 1;
  }
  return `${v.toFixed(1)} ${BYTE_UNITS[i]}`;
}

// 秒 → "5m 43s" / "2h 14m" / "3d 4h"；不足 1 分钟只显秒
function fmtDuration(sec) {
  if (typeof sec !== 'number' || !isFinite(sec) || sec < 0) return '—';
  const s = Math.floor(sec);
  const d = Math.floor(s / 86400);
  const h = Math.floor((s % 86400) / 3600);
  const m = Math.floor((s % 3600) / 60);
  const rs = s % 60;
  if (d > 0) return `${d}d ${h}h`;
  if (h > 0) return `${h}h ${m}m`;
  if (m > 0) return `${m}m ${rs}s`;
  return `${rs}s`;
}

export const fmtUptime = fmtDuration;

export function fmtPercent(v) {
  if (typeof v !== 'number' || !isFinite(v)) return '—';
  return `${v.toFixed(1)}%`;
}

// 千分位整数
export function fmtInt(n) {
  if (typeof n !== 'number' || !isFinite(n)) return '—';
  return Math.round(n).toLocaleString('zh-CN');
}

// unix 时间戳 → 本地化时间字符串；0/缺失 → '—'（title 放原值由调用方负责）
// 量级自动识别：≥1e12 视为毫秒（如 gopsutil 进程启动时间），否则按秒 ×1000
export function fmtTime(unix) {
  if (typeof unix !== 'number' || !isFinite(unix) || unix <= 0) return '—';
  const ms = unix >= 1e12 ? unix : unix * 1000;
  return new Date(ms).toLocaleString('zh-CN');
}
