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

function pad2(n) {
  return String(n).padStart(2, '0');
}

// unix 时间戳 → "YYYY-MM-DD HH:mm:ss" 本地时间；0/缺失 → '—'（title 放原值由调用方负责）
// 量级自动识别：≥1e12 视为毫秒（如 gopsutil 进程启动时间），否则按秒 ×1000
export function fmtTime(unix) {
  if (typeof unix !== 'number' || !isFinite(unix) || unix <= 0) return '—';
  const ms = unix >= 1e12 ? unix : unix * 1000;
  const d = new Date(ms);
  if (Number.isNaN(d.getTime())) return '—';
  return (
    `${d.getFullYear()}-${pad2(d.getMonth() + 1)}-${pad2(d.getDate())} ` +
    `${pad2(d.getHours())}:${pad2(d.getMinutes())}:${pad2(d.getSeconds())}`
  );
}

const LOG_MONTHS = ['JAN', 'FEB', 'MAR', 'APR', 'MAY', 'JUN', 'JUL', 'AUG', 'SEP', 'OCT', 'NOV', 'DEC'];

// 后端日志时间 "2026/DEC/29 AM 08:26:57"（12 小时制英文月份）→ "2026-12-29 08:26:57"；
// 已是别格式则原样返回，避免吞掉未识别的时间文本
export function fmtLogTime(raw) {
  if (typeof raw !== 'string') return '';
  const s = raw.trim();
  const m = s.match(/^(\d{4})[/-]([A-Za-z]{3})[/-](\d{1,2})\s+(AM|PM)\s+(\d{1,2}):(\d{2}):(\d{2})$/i);
  if (!m) return s;
  const mon = LOG_MONTHS.indexOf(m[2].toUpperCase()) + 1;
  if (!mon) return s;
  let h = Number(m[5]) % 12;
  if (m[4].toUpperCase() === 'PM') h += 12;
  return `${m[1]}-${pad2(mon)}-${pad2(Number(m[3]))} ${pad2(h)}:${m[6]}:${m[7]}`;
}
