/** 展示层格式化工具：只读当前界面语言，不产生副作用。 */

import { language } from '@/i18n/language';

const DAY = 86_400_000;

function isEnglish(): boolean {
  return language.value === 'en';
}

function startOfDay(ts: number): number {
  const date = new Date(ts);
  date.setHours(0, 0, 0, 0);
  return date.getTime();
}

function pad(value: number): string {
  return value.toString().padStart(2, '0');
}

/** 列表用：今天 HH:mm / 昨天 HH:mm / M月D日 / YYYY/M/D */
export function formatListTime(ts: number, now = Date.now()): string {
  const today = startOfDay(now);
  const target = startOfDay(ts);
  const date = new Date(ts);

  if (target === today) return `${pad(date.getHours())}:${pad(date.getMinutes())}`;
  if (target === today - DAY) {
    return `${isEnglish() ? 'Yesterday' : '昨天'} ${pad(date.getHours())}:${pad(date.getMinutes())}`;
  }
  if (date.getFullYear() === new Date(now).getFullYear()) {
    return isEnglish()
      ? `${date.getMonth() + 1}/${date.getDate()}`
      : `${date.getMonth() + 1}月${date.getDate()}日`;
  }
  return `${date.getFullYear()}/${date.getMonth() + 1}/${date.getDate()}`;
}

/** 气泡右下角：HH:mm */
export function formatClock(ts: number): string {
  const date = new Date(ts);
  return `${pad(date.getHours())}:${pad(date.getMinutes())}`;
}

/** 消息流按天分隔：今天 / 昨天 / M月D日 */
export function formatDay(ts: number, now = Date.now()): string {
  const today = startOfDay(now);
  const target = startOfDay(ts);
  const date = new Date(ts);

  if (target === today) return isEnglish() ? 'Today' : '今天';
  if (target === today - DAY) return isEnglish() ? 'Yesterday' : '昨天';
  if (date.getFullYear() === new Date(now).getFullYear()) {
    return isEnglish()
      ? `${date.getMonth() + 1}/${date.getDate()}`
      : `${date.getMonth() + 1}月${date.getDate()}日`;
  }
  return isEnglish()
    ? `${date.getMonth() + 1}/${date.getDate()}/${date.getFullYear()}`
    : `${date.getFullYear()}年${date.getMonth() + 1}月${date.getDate()}日`;
}

/** 12.5 MB / 892 KB / 12 B */
export function formatBytes(bytes: number): string {
  if (bytes < 1024) return `${bytes} B`;
  const units = ['KB', 'MB', 'GB', 'TB'];
  let value = bytes / 1024;
  let index = 0;
  while (value >= 1024 && index < units.length - 1) {
    value /= 1024;
    index += 1;
  }
  return `${value < 10 ? value.toFixed(1) : Math.round(value)} ${units[index]}`;
}

/** 指纹缩写：取指纹首 4 位（成员面板显示 3f9a 这种，与 docs/06 §3 线框图一致）。 */
export function shortFingerprint(fingerprint: string): string {
  const compact = fingerprint.replace(/-/g, '');
  return compact.slice(0, 4).toLowerCase();
}

/** 未读角标：>99 显示 99+ */
export function formatUnread(count: number): string {
  return count > 99 ? '99+' : String(count);
}
