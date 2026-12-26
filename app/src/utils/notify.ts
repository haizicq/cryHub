/**
 * 新消息通知层的纯逻辑（不依赖 DOM / uni API / Pinia，便于单测覆盖）。
 * 口径见 docs 契约 §1.1 / §2 / §3：通知内容不得包含消息正文、文件名或发送者昵称。
 */
import type { Message, NotifyRequest } from '@/api/types';
import { locale } from '@/i18n';

export const KIND_GROUP_TEXT = 1;
export const KIND_DIRECT_TEXT = 12;

export interface NotifyPayload {
  channelId: string | null;
  peerId: string | null;
  messageId: string | null;
}

export type IncomingAlertMode = 'none' | 'sound-toast' | 'system-notify';

export function isEnglishLocale(): boolean {
  return locale.value === 'en';
}

/** 产品名：zh「归墟」/ en「CryHub」。 */
export function appDisplayName(): string {
  return isEnglishLocale() ? 'CryHub' : '归墟';
}

export function isGroupTextKind(kind: number): boolean {
  return kind === KIND_GROUP_TEXT;
}

export function isDirectTextKind(kind: number): boolean {
  return kind === KIND_DIRECT_TEXT;
}

/** 只有他人文本消息（群聊 kind=1 / 单聊 kind=12）才产生通知/提示音。 */
export function isTextNotifyKind(kind: number): boolean {
  return kind === KIND_GROUP_TEXT || kind === KIND_DIRECT_TEXT;
}

/** 单聊取发送者为对端；群聊 peerId=null。 */
export function peerIdOfMessage(message: Pick<Message, 'kind' | 'senderId'>): string | null {
  if (!isDirectTextKind(message.kind)) return null;
  const sender = (message.senderId ?? '').trim().toLowerCase();
  return sender || null;
}

/** 系统通知固定通用文案（不含正文/发送者昵称/文件名）。 */
export function genericNotifyBody(kind: number): string {
  if (isDirectTextKind(kind)) return isEnglishLocale() ? 'New private message' : '收到一条新私聊';
  return isEnglishLocale() ? 'New message' : '收到一条新消息';
}

export interface IncomingAlertContext {
  unlocked: boolean;
  notificationsEnabled: boolean;
  muted: boolean;
  /** 应用当前是否正在可见地停留在该消息所属会话。 */
  visible: boolean;
  mine: boolean;
  kind: number;
  /** 应用是否处于前台可见（document.visibilityState === 'visible'）。 */
  appVisible: boolean;
}

/**
 * 新消息提醒决策：
 * - 锁定 / 总开关关闭 / 本人 / 非文本 / 静音 / 当前可见会话 → none；
 * - 前台其他会话/页面 → 提示音 + 应用内 Toast；
 * - 后台/息屏 → 系统通知（不播 Web 提示音）。
 */
export function decideIncomingAlert(ctx: IncomingAlertContext): IncomingAlertMode {
  if (!ctx.unlocked || !ctx.notificationsEnabled) return 'none';
  if (ctx.mine || !isTextNotifyKind(ctx.kind)) return 'none';
  if (ctx.muted) return 'none';
  if (ctx.visible) return 'none';
  return ctx.appVisible ? 'sound-toast' : 'system-notify';
}

export function buildNotifyRequest(
  message: Pick<Message, 'id' | 'channelId' | 'kind' | 'senderId'>,
): NotifyRequest {
  return {
    title: appDisplayName(),
    body: genericNotifyBody(message.kind),
    channelId: message.channelId,
    peerId: peerIdOfMessage(message),
    messageId: message.id,
  };
}

/** 应用内 Toast 文案（可使用本地会话名/成员名，不属于系统通知隐私范围）。 */
export function toastTextForMessage(
  message: Pick<Message, 'kind'>,
  channelName?: string | null,
  peerName?: string | null,
): string {
  const direct = isDirectTextKind(message.kind);
  const name = direct
    ? (peerName ?? '').trim() || (channelName ?? '').trim() || appDisplayName()
    : (channelName ?? '').trim() || appDisplayName();
  if (isEnglishLocale()) return direct ? `New private message · ${name}` : `New message · ${name}`;
  return direct ? `新私聊 · ${name}` : `新消息 · ${name}`;
}

export function toastTextForNotifyRequest(
  request: Pick<NotifyRequest, 'body' | 'channelId' | 'peerId'>,
  channelName?: string | null,
): string {
  const name = (channelName ?? '').trim() || appDisplayName();
  if (isEnglishLocale()) return `${request.peerId ? 'New private message' : 'New message'} · ${name}`;
  return `${request.peerId ? '新私聊' : '新消息'} · ${name}`;
}

export function notifyDedupeKey(req: { channelId?: string | null; peerId?: string | null; messageId?: string | null }): string {
  return `${(req.channelId ?? '').toUpperCase()}:${(req.peerId ?? '').toLowerCase()}:${req.messageId ?? ''}`;
}
