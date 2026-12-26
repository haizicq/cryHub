/**
 * 静态 emoji 数据（PC 端自包含；无图片、无网络、无外部依赖）。
 * 6 组，共 180 个 Unicode emoji；与移动端同组但文件独立。
 */

export interface EmojiGroup {
  key: 'smileys' | 'gestures' | 'symbols' | 'objects' | 'nature' | 'other';
  label: string;
  emojis: string[];
}

export const EMOJI_GROUPS: readonly EmojiGroup[] = [
  {
    key: 'smileys',
    label: '表情',
    emojis: [
      '😀',
      '😃',
      '😄',
      '😁',
      '😆',
      '😅',
      '🤣',
      '😂',
      '🙂',
      '🙃',
      '😉',
      '😊',
      '😇',
      '🥰',
      '😍',
      '🤩',
      '😘',
      '😗',
      '😙',
      '😚',
      '😋',
      '😛',
      '😜',
      '🤪',
      '😝',
      '🤗',
      '🤭',
      '🤫',
      '🤔',
      '😌',
    ],
  },
  {
    key: 'gestures',
    label: '手势',
    emojis: [
      '👍',
      '👎',
      '👌',
      '✌️',
      '🤞',
      '🤟',
      '🤘',
      '🤙',
      '👈',
      '👉',
      '👆',
      '👇',
      '☝️',
      '👋',
      '🤚',
      '🖐️',
      '✋',
      '🖖',
      '👏',
      '🙌',
      '🤝',
      '🙏',
      '💪',
      '🦾',
      '✍️',
      '🤳',
      '💅',
      '👀',
      '👁️',
      '🧠',
    ],
  },
  {
    key: 'symbols',
    label: '符号',
    emojis: [
      '❤️',
      '🧡',
      '💛',
      '💚',
      '💙',
      '💜',
      '🖤',
      '🤍',
      '💔',
      '❣️',
      '💕',
      '💞',
      '💓',
      '💗',
      '💖',
      '💘',
      '💝',
      '✨',
      '⭐',
      '🌟',
      '💫',
      '🔥',
      '💯',
      '✅',
      '❌',
      '❗',
      '❓',
      '⚠️',
      '♻️',
      '🔔',
    ],
  },
  {
    key: 'objects',
    label: '物品',
    emojis: [
      '📎',
      '📌',
      '📍',
      '📝',
      '📄',
      '📑',
      '📁',
      '📂',
      '🗂️',
      '📅',
      '📆',
      '📊',
      '📈',
      '📉',
      '📋',
      '📦',
      '💡',
      '🔒',
      '🔓',
      '🔑',
      '🛡️',
      '⚙️',
      '🔧',
      '🔨',
      '🖥️',
      '💻',
      '⌨️',
      '🖱️',
      '📱',
      '☎️',
    ],
  },
  {
    key: 'nature',
    label: '自然',
    emojis: [
      '🌱',
      '🌿',
      '🍀',
      '🌳',
      '🌲',
      '🌴',
      '🌵',
      '🌷',
      '🌹',
      '🌻',
      '🌼',
      '🌸',
      '🌺',
      '🍁',
      '🍂',
      '🍃',
      '🌞',
      '🌝',
      '🌛',
      '🌙',
      '⭐',
      '🌈',
      '☁️',
      '🌧️',
      '⛈️',
      '❄️',
      '🔥',
      '🌊',
      '🐾',
      '🦋',
    ],
  },
  {
    key: 'other',
    label: '其他',
    emojis: [
      '☕',
      '🍵',
      '🍎',
      '🍊',
      '🍋',
      '🍇',
      '🍉',
      '🍓',
      '🍒',
      '🥝',
      '🍞',
      '🥐',
      '🍰',
      '🎂',
      '🍪',
      '🍫',
      '🎉',
      '🎊',
      '🎁',
      '🎈',
      '🏆',
      '🥇',
      '⚽',
      '🏀',
      '🎯',
      '🎨',
      '🎵',
      '🎧',
      '🎮',
      '🤖',
    ],
  },
] as const;

export const ALL_EMOJIS: readonly string[] = EMOJI_GROUPS.flatMap((group) => group.emojis);

const EMOJI_USAGE_KEY = 'cryhub.emoji.usage.v1';

type EmojiUsageMap = Record<string, number>;

function readUsage(): EmojiUsageMap {
  try {
    if (typeof localStorage === 'undefined') return {};
    const raw = localStorage.getItem(EMOJI_USAGE_KEY);
    if (!raw) return {};
    const parsed = JSON.parse(raw) as unknown;
    if (!parsed || typeof parsed !== 'object') return {};
    const out: EmojiUsageMap = {};
    for (const [key, value] of Object.entries(parsed as Record<string, unknown>)) {
      if (typeof value === 'number' && Number.isFinite(value) && value > 0) out[key] = value;
    }
    return out;
  } catch {
    return {};
  }
}

function writeUsage(usage: EmojiUsageMap): void {
  try {
    if (typeof localStorage !== 'undefined') localStorage.setItem(EMOJI_USAGE_KEY, JSON.stringify(usage));
  } catch {
    // 忽略存储异常
  }
}

/** 累计一次 emoji 使用次数（全局，不区分信道）。 */
export function recordEmojiUsage(emoji: string): void {
  if (!emoji) return;
  const usage = readUsage();
  usage[emoji] = (usage[emoji] ?? 0) + 1;
  writeUsage(usage);
}

/** 按累计使用次数降序返回最常用 emoji（最多 limit 个）。 */
export function topEmoji(limit = 10): string[] {
  const max = Math.max(1, Math.min(50, Math.trunc(limit) || 10));
  return Object.entries(readUsage())
    .filter(([emoji, count]) => emoji !== '' && count > 0)
    .sort((a, b) => b[1] - a[1] || a[0].localeCompare(b[0]))
    .slice(0, max)
    .map(([emoji]) => emoji);
}
