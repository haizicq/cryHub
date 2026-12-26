/**
 * Emoji 数据与纯函数插入工具（移动端 ComposerToolbar / EmojiPicker 复用；不依赖 DOM）。
 */

export interface EmojiItem {
  emoji: string;
  /** 中文名称（用于提示与检索）。 */
  name: string;
  /** 英文/别名关键词。 */
  keywords: string[];
}

export interface EmojiCategory {
  id: string;
  label: string;
  icon: string;
  items: EmojiItem[];
}

function group(id: string, label: string, icon: string, rows: Array<[string, string, string?]>): EmojiCategory {
  return {
    id,
    label,
    icon,
    items: rows.map(([emoji, name, extra]) => ({
      emoji,
      name,
      keywords: [name, ...(extra ? extra.split(/\s+/) : [])],
    })),
  };
}

export const EMOJI_CATEGORIES: EmojiCategory[] = [
  group('smileys', '表情', '😊', [
    ['😀', '开心', 'grin smile'],
    ['😁', '咧嘴笑', 'beaming'],
    ['😂', '笑哭', 'joy laugh tears'],
    ['🤣', '笑翻', 'rofl'],
    ['😊', '微笑', 'blush smile'],
    ['😇', '天使', 'innocent angel'],
    ['🙂', '轻微微笑', 'slight smile'],
    ['😉', '眨眼', 'wink'],
    ['😍', '花痴', 'heart eyes love'],
    ['🥰', '喜爱', 'smiling hearts'],
    ['😘', '飞吻', 'kiss'],
    ['😜', '吐舌眨眼', 'wink tongue'],
    ['🤔', '思考', 'thinking'],
    ['🤗', '拥抱', 'hug'],
    ['🤭', '偷笑', 'giggle'],
    ['😅', '尴尬笑', 'sweat smile'],
    ['😢', '伤心', 'cry sad'],
    ['😭', '大哭', 'sob'],
    ['😡', '生气', 'angry'],
    ['😴', '睡觉', 'sleep'],
    ['🥳', '庆祝', 'party'],
    ['😎', '酷', 'cool sunglasses'],
    ['🤯', '震惊', 'mind blown'],
    ['😱', '惊恐', 'scream'],
    ['🙄', '无语', 'eye roll'],
    ['😬', '尴尬', 'grimace'],
    ['🫡', '敬礼', 'salute'],
    ['🥹', '感动', 'holding tears'],
    ['😋', '好吃', 'yum'],
    ['😎', '酷', 'cool'],
    ['🤓', '书呆子', 'nerd'],
    ['😇', '天使', 'angel'],
    ['🤠', '牛仔', 'cowboy'],
    ['🥳', '派对', 'party'],
    ['😏', '得意', 'smirk'],
    ['😶', '无语', 'speechless'],
    ['🙂‍↔️', '摇头', 'head shake'],
    ['🙃', '倒脸', 'upside down'],
  ]),
  group('gestures', '手势', '👍', [
    ['👍', '赞', 'thumbs up like'],
    ['👎', '踩', 'thumbs down'],
    ['👏', '鼓掌', 'clap'],
    ['🙏', '拜托', 'pray thanks'],
    ['🤝', '握手', 'handshake'],
    ['👌', '好的', 'ok'],
    ['✌️', '胜利', 'victory peace'],
    ['👋', '挥手', 'wave'],
    ['💪', '加油', 'muscle'],
    ['🙌', '举手', 'raise hands'],
    ['👀', '围观', 'eyes look'],
    ['🤔', '思考', 'think'],
    ['👌', 'OK', 'ok hand'],
    ['🤞', '祈祷好运', 'fingers crossed'],
    ['💅', '涂指甲', 'nail polish'],
    ['👊', '碰拳', 'fist bump'],
    ['🫶', '比心', 'heart hands'],
    ['🙆', '同意', 'ok person'],
    ['🙅', '拒绝', 'no person'],
    ['💁', '须知', 'tipping hand'],
  ]),
  group('hearts', '心形', '❤️', [
    ['❤️', '红心', 'heart love'],
    ['🧡', '橙心', 'orange heart'],
    ['💛', '黄心', 'yellow heart'],
    ['💚', '绿心', 'green heart'],
    ['💙', '蓝心', 'blue heart'],
    ['💜', '紫心', 'purple heart'],
    ['🖤', '黑心', 'black heart'],
    ['🤍', '白心', 'white heart'],
    ['💔', '心碎', 'broken heart'],
    ['💕', '两颗心', 'two hearts'],
    ['💯', '满分', 'hundred'],
    ['✨', '闪光', 'sparkles'],
    ['💖', '闪亮心', 'sparkling heart'],
    ['💗', '成长心', 'growing heart'],
    ['💓', '跳动心', 'beating heart'],
    ['💞', '旋转心', 'revolving hearts'],
    ['💘', '一箭穿心', 'cupid'],
    ['💝', '带结心', 'gift heart'],
    ['❤️‍🔥', '燃烧心', 'heart on fire'],
    ['💙', '蓝心', 'blue'],
  ]),
  group('objects', '物件', '🎉', [
    ['🎉', '庆祝', 'tada party'],
    ['🎊', '彩球', 'confetti'],
    ['🎁', '礼物', 'gift'],
    ['🔥', '火', 'fire hot'],
    ['💡', '灵感', 'idea bulb'],
    ['📌', '置顶', 'pin'],
    ['📎', '回形针', 'paperclip'],
    ['✅', '完成', 'check done'],
    ['❌', '错误', 'cross no'],
    ['⚠️', '警告', 'warning'],
    ['🔒', '锁定', 'lock'],
    ['🔑', '钥匙', 'key'],
    ['⏰', '闹钟', 'alarm clock'],
    ['⏳', '沙漏', 'hourglass'],
    ['📝', '笔记', 'memo note'],
    ['📷', '相机', 'camera'],
    ['📚', '书籍', 'books'],
    ['💻', '电脑', 'laptop'],
    ['📱', '手机', 'phone'],
    ['🔔', '铃铛', 'bell'],
    ['🎯', '靶心', 'target'],
    ['🚀', '火箭', 'rocket'],
    ['⚡', '闪电', 'zap'],
    ['🏆', '奖杯', 'trophy'],
    ['🎵', '音符', 'music'],
    ['💎', '钻石', 'gem'],
  ]),
  group('animals', '动物', '🐱', [
    ['🐱', '猫', 'cat'],
    ['🐶', '狗', 'dog'],
    ['🐼', '熊猫', 'panda'],
    ['🦊', '狐狸', 'fox'],
    ['🐻', '熊', 'bear'],
    ['🐰', '兔子', 'rabbit'],
    ['🐯', '老虎', 'tiger'],
    ['🦁', '狮子', 'lion'],
    ['🐸', '青蛙', 'frog'],
    ['🐵', '猴子', 'monkey'],
    ['🐧', '企鹅', 'penguin'],
    ['🦄', '独角兽', 'unicorn'],
    ['🐨', '考拉', 'koala'],
    ['🐷', '猪', 'pig'],
    ['🐮', '牛', 'cow'],
    ['🐔', '鸡', 'chicken'],
    ['🦋', '蝴蝶', 'butterfly'],
    ['🐢', '乌龟', 'turtle'],
    ['🐬', '海豚', 'dolphin'],
    ['🦊', '狐狸', 'fox'],
  ]),
  group('food', '食物', '🍔', [
    ['🍎', '苹果', 'apple'],
    ['🍊', '橙子', 'orange'],
    ['🍓', '草莓', 'strawberry'],
    ['🍉', '西瓜', 'watermelon'],
    ['☕', '咖啡', 'coffee'],
    ['🍵', '茶', 'tea'],
    ['🍺', '啤酒', 'beer'],
    ['🍰', '蛋糕', 'cake'],
    ['🍕', '披萨', 'pizza'],
    ['🍔', '汉堡', 'burger'],
    ['🍜', '面条', 'noodles'],
    ['🍚', '米饭', 'rice'],
    ['🍩', '甜甜圈', 'donut'],
    ['🍪', '饼干', 'cookie'],
    ['🍫', '巧克力', 'chocolate'],
    ['🍷', '红酒', 'wine'],
    ['🍵', '茶', 'tea'],
    ['🍟', '薯条', 'fries'],
    ['🍗', '鸡腿', 'chicken leg'],
    ['🥟', '饺子', 'dumpling'],
  ]),
];

/** 扁平全部 emoji（按分类顺序）。 */
export const EMOJI_LIST: EmojiItem[] = EMOJI_CATEGORIES.flatMap((c) => c.items);

/**
 * 供 EmojiPicker 直接消费的静态分组（6 组，120–200 个 Unicode emoji；无图片/无网络）。
 * 形状：{ key, label, emojis: string[] }[]。
 */
export const EMOJI_GROUPS: Array<{ key: string; label: string; emojis: string[] }> = EMOJI_CATEGORIES.map((c) => ({
  key: c.id,
  label: c.label,
  emojis: c.items.map((it) => it.emoji),
}));

const EMOJI_BY_CHAR = new Map<string, EmojiItem>();
for (const item of EMOJI_LIST) if (!EMOJI_BY_CHAR.has(item.emoji)) EMOJI_BY_CHAR.set(item.emoji, item);

export const EMOJI_RECENT_MAX = 24;

export interface InsertResult {
  /** 插入后的完整文本。 */
  text: string;
  /** 插入后光标位置（UTF-16 code unit，可直接赋给 textarea selectionStart）。 */
  cursor: number;
}

/**
 * 在光标/选区位置插入文本（默认 emoji）；选中文本会被替换。
 * 越界/未提供选区时追加到末尾。
 */
export function insertTextAtCursor(
  text: string,
  insert: string,
  selectionStart?: number | null,
  selectionEnd?: number | null,
): InsertResult {
  const src = String(text ?? '');
  const len = src.length;
  const hasStart = typeof selectionStart === 'number' && Number.isFinite(selectionStart);
  const hasEnd = typeof selectionEnd === 'number' && Number.isFinite(selectionEnd);
  let start = hasStart ? Math.min(len, Math.max(0, Math.trunc(selectionStart as number))) : len;
  let end = hasEnd ? Math.min(len, Math.max(0, Math.trunc(selectionEnd as number))) : start;
  if (start > end) [start, end] = [end, start];
  const next = src.slice(0, start) + insert + src.slice(end);
  return { text: next, cursor: start + insert.length };
}

/** 在光标处插入 emoji（Composer 工具栏调用）。 */
export function insertEmoji(
  text: string,
  emoji: string,
  selectionStart?: number | null,
  selectionEnd?: number | null,
): InsertResult {
  return insertTextAtCursor(text, emoji, selectionStart, selectionEnd);
}

/** 按名称/关键词检索 emoji（空查询返回全部）。 */
export function searchEmoji(query: string, limit = 80): EmojiItem[] {
  const terms = String(query ?? '')
    .trim()
    .toLowerCase()
    .split(/\s+/)
    .filter(Boolean);
  const max = Math.max(1, Math.min(500, Math.trunc(limit) || 80));
  if (terms.length === 0) return EMOJI_LIST.slice(0, max);
  const out: EmojiItem[] = [];
  const seen = new Set<string>();
  for (const item of EMOJI_LIST) {
    if (seen.has(item.emoji)) continue;
    const hay = `${item.emoji} ${item.name} ${item.keywords.join(' ')}`.toLowerCase();
    if (terms.every((t) => hay.includes(t))) {
      out.push(item);
      seen.add(item.emoji);
      if (out.length >= max) break;
    }
  }
  return out;
}

/** 维护最近使用列表（去重、最新在前、限制长度）。 */
export function pushRecentEmoji(recent: readonly string[], emoji: string, max = EMOJI_RECENT_MAX): string[] {
  if (!emoji) return [...recent].slice(0, max);
  const next = [emoji, ...recent.filter((e) => e !== emoji)];
  return next.slice(0, Math.max(1, max));
}

/** 判断某字符串是否为已知 emoji（用于测试/辅助）。 */
export function isKnownEmoji(value: string): boolean {
  return EMOJI_BY_CHAR.has(value);
}

const EMOJI_USAGE_KEY = 'cryhub.emoji.usage.v1';

type EmojiUsageMap = Record<string, number>;

function readEmojiUsage(): EmojiUsageMap {
  try {
    const uniApi = (globalThis as { uni?: { getStorageSync?: (key: string) => unknown } }).uni;
    let raw: unknown = '';
    if (uniApi?.getStorageSync) raw = uniApi.getStorageSync(EMOJI_USAGE_KEY);
    else if (typeof localStorage !== 'undefined') raw = localStorage.getItem(EMOJI_USAGE_KEY) ?? '';
    if (typeof raw === 'string' && raw.trim()) {
      const parsed = JSON.parse(raw) as unknown;
      if (parsed && typeof parsed === 'object') {
        const out: EmojiUsageMap = {};
        for (const [key, value] of Object.entries(parsed as Record<string, unknown>)) {
          if (typeof value === 'number' && Number.isFinite(value) && value > 0) out[key] = value;
        }
        return out;
      }
    }
  } catch {
    // 存储损坏时退回空统计
  }
  return {};
}

function writeEmojiUsage(usage: EmojiUsageMap): void {
  try {
    const serialized = JSON.stringify(usage);
    const uniApi = (globalThis as { uni?: { setStorageSync?: (key: string, value: unknown) => void } }).uni;
    if (uniApi?.setStorageSync) uniApi.setStorageSync(EMOJI_USAGE_KEY, serialized);
    else if (typeof localStorage !== 'undefined') localStorage.setItem(EMOJI_USAGE_KEY, serialized);
  } catch {
    // 存储不可用时仅本次会话不持久化
  }
}

/** 累计一次 emoji 使用次数（全局，不区分信道）。 */
export function recordEmojiUsage(emoji: string): void {
  if (!emoji) return;
  const usage = readEmojiUsage();
  usage[emoji] = (usage[emoji] ?? 0) + 1;
  writeEmojiUsage(usage);
}

/** 按累计使用次数降序返回最常用的 emoji（最多 limit 个）。 */
export function topEmoji(limit = 10): string[] {
  const max = Math.max(1, Math.min(50, Math.trunc(limit) || 10));
  const usage = readEmojiUsage();
  return Object.entries(usage)
    .filter(([emoji, count]) => emoji !== '' && count > 0)
    .sort((a, b) => b[1] - a[1] || a[0].localeCompare(b[0]))
    .slice(0, max)
    .map(([emoji]) => emoji);
}
