/**
 * UI 层纯函数：时间/大小格式化、头像配色、搜索高亮、预览错误归一化、标签映射。
 * 不依赖 DOM / uni API，便于单测覆盖。
 */
import { locale, t } from '@/i18n';
import { PREVIEW_MAX_BYTES } from '@/core/crypto/constants';

export function uiLabel(zh: string, en: string): string {
  return locale.value === 'en' ? en : zh;
}

export function isEnglish(): boolean {
  return locale.value === 'en';
}

export function formatBytes(bytes: number): string {
  const n = Number.isFinite(bytes) ? Math.max(0, bytes) : 0;
  if (n < 1024) return `${Math.round(n)} B`;
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(n < 10 * 1024 ? 1 : 0)} KB`;
  if (n < 1024 * 1024 * 1024) return `${(n / (1024 * 1024)).toFixed(n < 10 * 1024 * 1024 ? 1 : 0)} MB`;
  return `${(n / (1024 * 1024 * 1024)).toFixed(2)} GB`;
}

function pad2(n: number): string {
  return n < 10 ? `0${n}` : String(n);
}

function startOfDay(ts: number): number {
  const d = new Date(ts);
  d.setHours(0, 0, 0, 0);
  return d.getTime();
}

export function formatTime(ts: number): string {
  if (!ts) return '';
  const d = new Date(ts);
  return `${pad2(d.getHours())}:${pad2(d.getMinutes())}`;
}

export function formatDate(ts: number): string {
  if (!ts) return '';
  const d = new Date(ts);
  return `${d.getFullYear()}-${pad2(d.getMonth() + 1)}-${pad2(d.getDate())}`;
}

export function formatDateTime(ts: number | null | undefined): string {
  if (!ts) return '';
  const d = new Date(ts);
  return `${formatDate(ts)} ${pad2(d.getHours())}:${pad2(d.getMinutes())}`;
}

/** 消息时间分割：今天 HH:mm / 昨天 HH:mm / MM-DD HH:mm / YYYY-MM-DD HH:mm（跨年）。 */
export function formatDivider(ts: number, now: number = Date.now()): string {
  if (!ts) return '';
  const d = new Date(ts);
  const today = startOfDay(now);
  const day = startOfDay(ts);
  const diffDays = Math.round((today - day) / 86_400_000);
  const hm = `${pad2(d.getHours())}:${pad2(d.getMinutes())}`;
  if (diffDays === 0) {
    return `${uiLabel('今天', 'Today')} ${hm}`;
  }
  if (diffDays === 1) {
    return `${uiLabel('昨天', 'Yesterday')} ${hm}`;
  }
  if (d.getFullYear() === new Date(now).getFullYear()) {
    return `${pad2(d.getMonth() + 1)}-${pad2(d.getDate())} ${hm}`;
  }
  return `${formatDate(ts)} ${hm}`;
}

export function shortId(id: string | null | undefined, len = 4): string {
  const clean = (id ?? '').trim();
  if (!clean) return '—';
  return clean.length <= len * 2 ? clean : `${clean.slice(0, len)}…${clean.slice(-len)}`;
}

export function initialOf(name: string | null | undefined): string {
  const clean = (name ?? '').trim();
  if (!clean) return '?';
  const first = Array.from(clean)[0] ?? '?';
  return first.toUpperCase();
}

const AVATAR_TOKENS = [
  'var(--avatar-1)',
  'var(--avatar-2)',
  'var(--avatar-3)',
  'var(--avatar-4)',
  'var(--avatar-5)',
  'var(--avatar-6)',
  'var(--avatar-7)',
  'var(--avatar-8)',
];

/** 头像纯色（走 tokens.css 的 --avatar-1..8，随主题保持对比度）。函数名保留以兼容既有调用。 */
export function avatarGradient(seed: string | null | undefined): string {
  const s = (seed ?? '').trim().toLowerCase();
  let hash = 0;
  for (let i = 0; i < s.length; i += 1) hash = (hash * 31 + s.charCodeAt(i)) % 100000;
  return AVATAR_TOKENS[hash % AVATAR_TOKENS.length] ?? AVATAR_TOKENS[0]!;
}

/** 头像纯色（语义别名，与 avatarGradient 相同）。 */
export const avatarColor = avatarGradient;

export function statusDotClass(status: string | null | undefined): string {
  if (status === 'online') return 'badge-dot badge-dot--online';
  if (status === 'away') return 'badge-dot badge-dot--away';
  return 'badge-dot badge-dot--offline';
}

export function memberStatusText(status: string | null | undefined): string {
  if (status === 'online') return t('connect.online');
  if (status === 'away') return uiLabel('离开', 'Away');
  return t('connect.offline');
}

export function previewUnsupportedText(): string {
  return uiLabel('该格式暂不支持在线查看', 'Online preview is not supported for this format');
}

export function previewTooLargeText(): string {
  return uiLabel('文件超过 20 MiB，暂不支持在线预览', 'File exceeds 20 MiB; online preview is unavailable');
}

/** 依据文件信息给出不可预览原因；可预览时返回 null。 */
export function previewBlockedReason(
  previewable: boolean,
  previewKind: string | null | undefined,
  size: number,
): string | null {
  if (previewable) return null;
  if (previewKind === 'unsupported' || previewKind == null) return previewUnsupportedText();
  if (size > PREVIEW_MAX_BYTES) return previewTooLargeText();
  return previewUnsupportedText();
}

/** 把 bridge/内核返回的预览错误归一化为界面文案（格式不支持统一显示“该格式暂不支持在线查看”）。 */
export function normalizePreviewError(message: string | null | undefined): string {
  const raw = (message ?? '').trim();
  if (!raw) return previewUnsupportedText();
  if (/20\s*MiB|20\s*MB|exceeds|too\s*large/i.test(raw)) return previewTooLargeText();
  if (/不支持在线|preview.*(not|un)support|unsupported/i.test(raw)) return previewUnsupportedText();
  if (/尚未完成|未完成|not\s+complete|not\s+finished|尚未就绪/i.test(raw)) return t('preview.notDone');
  return raw;
}

export function msgStateKey(state: string): string {
  const allowed = ['sending', 'pending', 'sent', 'delivered', 'failed', 'recalled', 'received', 'undecryptable'];
  return allowed.includes(state) ? `chat.msgState.${state}` : 'chat.msgState.received';
}

export function transferStateKey(state: string): string {
  const allowed = ['queued', 'offering', 'transferring', 'paused', 'verifying', 'done', 'failed', 'canceled'];
  return allowed.includes(state) ? `attachments.state.${state}` : 'attachments.state.queued';
}

export function fileKindIcon(kind: string | null | undefined): string {
  switch (kind) {
    case 'image':
      return 'image';
    case 'csv':
      return 'table';
    case 'markdown':
      return 'file-text';
    case 'text':
      return 'file';
    default:
      return 'file';
  }
}

export function percentOf(done: number, total: number): number {
  if (!Number.isFinite(total) || total <= 0) return 0;
  const p = Math.floor((Math.max(0, done) / total) * 100);
  return Math.max(0, Math.min(100, p));
}

export interface HighlightSegment {
  text: string;
  match: boolean;
}

function escapeRegExp(s: string): string {
  return s.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
}

/** 把搜索词按空白拆分后做不区分大小写高亮分段（全部关键词都会高亮）。 */
export function highlightSegments(text: string, query: string): HighlightSegment[] {
  const source = text ?? '';
  const terms = Array.from(new Set((query ?? '').trim().toLowerCase().split(/\s+/).filter(Boolean)));
  if (!source || terms.length === 0) return [{ text: source, match: false }];
  const re = new RegExp(`(${terms.map(escapeRegExp).join('|')})`, 'gi');
  const out: HighlightSegment[] = [];
  let last = 0;
  let m: RegExpExecArray | null;
  while ((m = re.exec(source)) !== null) {
    if (m.index > last) out.push({ text: source.slice(last, m.index), match: false });
    if (m[0].length > 0) out.push({ text: m[0], match: true });
    last = m.index + m[0].length;
    if (m[0].length === 0) re.lastIndex += 1;
  }
  if (last < source.length) out.push({ text: source.slice(last), match: false });
  return out.length > 0 ? out : [{ text: source, match: false }];
}

/** 未读徽标展示：<=0 不显示；>99 显示 99+；其余原样数字。 */
export function formatUnread(count: number | null | undefined): string {
  const n = Number.isFinite(count) ? Math.trunc(count as number) : 0;
  if (n <= 0) return '';
  if (n > 99) return '99+';
  return String(n);
}

export function sanitizeFileNamePart(name: string, fallback = 'file'): string {
  const cleaned = (name ?? '')
    .replace(/[\\/:*?"<>|\u0000-\u001f]/g, '_')
    .replace(/\s+/g, ' ')
    .trim();
  return cleaned.slice(0, 80) || fallback;
}
