/**
 * CryHub 客户端 bridge 契约 v1.1.0 —— 前端唯一权威类型定义。
 *
 * 对应文档：docs/09-client-contract.md（本文件与文档同步演进，只增不改）。
 * 边界规则：
 *  - 过桥数据只允许：string、number、boolean、null 及其 DTO 数组/对象。
 *  - 密钥、channelKey、MasterKey、私钥、DEK、完整密文、SQLite 行一律不过桥。
 *  - 所有 ID 为字符串；所有时间为 Unix 毫秒 number；可空字段用 null，不用 undefined。
 *  - 方法返回 Promise；失败 reject AppError（见 errors.ts / types.ts §5）。
 */

export const CONTRACT_VERSION = '1.1.0' as const;

/* ------------------------------------------------------------------ */
/* §2 服务接口                                                          */
/* ------------------------------------------------------------------ */

export interface CryHubBridge {
  app: AppApi;
  vault: VaultApi;
  channels: ChannelApi;
  messages: MessageApi;
  transfers: TransferApi;
  relay: RelayApi;
  events: EventBus;
}

export interface AppApi {
  info(): Promise<AppInfo>;
  /** 首屏一次：vault + channels + relay */
  bootstrap(): Promise<Bootstrap>;
}

export interface VaultApi {
  status(): Promise<VaultState>;
  create(password: string): Promise<VaultState>;
  unlock(password: string): Promise<VaultState>;
  lock(): Promise<void>;
  changePassword(oldPassword: string, newPassword: string): Promise<void>;
  setAutoLock(minutes: AutoLockMinutes): Promise<VaultState>;
}

export interface ChannelApi {
  list(): Promise<Channel[]>;
  create(name: string): Promise<Channel>;
  importInvite(invite: string): Promise<Channel>;
  leave(channelId: string): Promise<void>;
  members(channelId: string): Promise<Member[]>;
  rotateKey(channelId: string): Promise<Channel>;
  rename(channelId: string, name: string): Promise<Channel>;
  /** 1.1 增补：移除成员并强制轮换（仅 Owner）。 */
  removeMember(channelId: string, memberId: string): Promise<Channel>;
  /** 1.1 增补：计算当前成员集合的 SAS，不改变核对状态。 */
  sas(channelId: string): Promise<ChannelSAS>;
  /** 1.1 增补：核对 SAS；不一致时 state=conflict 并触发 MEMBER_CONFLICT 告警。 */
  verifySas(channelId: string, code: string): Promise<ChannelSAS>;
}

export interface MessageApi {
  history(channelId: string, before: string | null, limit: number): Promise<MessagePage>;
  send(channelId: string, text: string, replyTo: string | null): Promise<Message>;
  recall(channelId: string, messageId: string): Promise<void>;
  markRead(channelId: string, messageId: string): Promise<void>;
  search(query: string, limit: number): Promise<MessageHit[]>;
}

export interface TransferApi {
  send(channelId: string, paths: string[]): Promise<Transfer[]>;
  list(channelId: string): Promise<Transfer[]>;
  accept(transferId: string): Promise<void>;
  reject(transferId: string): Promise<void>;
  cancel(transferId: string): Promise<void>;
  saveAs(transferId: string, destPath: string): Promise<string>;
}

export interface RelayApi {
  status(): Promise<RelayState>;
  reconnect(): Promise<void>;
}

/* ------------------------------------------------------------------ */
/* §3 DTO                                                              */
/* ------------------------------------------------------------------ */

export interface AppInfo {
  version: string;
  contractVersion: string;
  platform: 'windows' | 'linux' | 'darwin';
  wailsVersion: string;
}

export interface Bootstrap {
  vault: VaultState;
  channels: Channel[];
  relay: RelayState;
}

export type VaultStateName = 'uninitialized' | 'locked' | 'unlocking' | 'unlocked' | 'error';

export type AutoLockMinutes = 1 | 5 | 10 | 30;

export interface VaultState {
  state: VaultStateName;
  autoLockMinutes: AutoLockMinutes;
  vaultVersion: number;
  lastError: AppError | null;
}

export type ChannelRole = 'owner' | 'member';

export interface Channel {
  id: string;
  name: string;
  role: ChannelRole;
  keyId: string;
  memberCount: number;
  onlineCount: number;
  unread: number;
  muted: boolean;
  archived: boolean;
  relayAddr: string;
  lastMessage: MessagePreview | null;
  createdAt: number;
  lastActiveAt: number;
}

export interface MessagePreview {
  id: string;
  senderId: string;
  kind: number;
  text: string | null;
  ts: number;
}

export type MemberStatus = 'online' | 'away' | 'offline';
export type TrustState = 'tofu' | 'verified' | 'conflict';

export interface Member {
  id: string;
  fingerprint: string;
  displayName: string;
  status: MemberStatus;
  isSelf: boolean;
  trust: TrustState;
  keyChanged: boolean;
  lastSeen: number | null;
}

/** 1.1 增补：SAS 核对状态。 */
export type SASState = 'unverified' | 'verified' | 'conflict';

/** 1.1 增补：信道 SAS（6 组 4 位数字，人工带外比对）。 */
export interface ChannelSAS {
  channelId: string;
  code: string;
  state: SASState;
  keyId: string;
  memberCount: number;
  verifiedAt: number | null;
}

export type MessageState =
  | 'received'
  | 'sending'
  | 'sent'
  | 'delivered'
  | 'failed'
  | 'recalled'
  | 'undecryptable';

export interface FileInfo {
  id: string;
  name: string;
  size: number;
  mime: string | null;
  blake3: string;
  totalChunks: number;
}

export interface Message {
  id: string;
  channelId: string;
  senderId: string;
  senderName: string;
  /** 1..11，见 docs/03 §4 */
  kind: number;
  ts: number;
  state: MessageState;
  mine: boolean;
  text: string | null;
  file: FileInfo | null;
  replyTo: string | null;
  recalled: boolean;
}

export interface MessagePage {
  items: Message[];
  nextCursor: string | null;
  hasMore: boolean;
}

export interface MessageHit {
  message: Message;
  snippet: string;
}

export type TransferState =
  | 'queued'
  | 'offering'
  | 'transferring'
  | 'paused'
  | 'verifying'
  | 'done'
  | 'failed'
  | 'canceled';

export interface Transfer {
  id: string;
  channelId: string;
  messageId: string;
  file: FileInfo;
  direction: 'in' | 'out';
  state: TransferState;
  bytesDone: number;
  bytesTotal: number;
  chunksDone: number;
  chunksTotal: number;
  error: AppError | null;
}

export type RelayStateName = 'disconnected' | 'connecting' | 'handshaking' | 'active' | 'backoff';

export interface RelayState {
  state: RelayStateName;
  addr: string;
  tlsFingerprint: string | null;
  since: number;
  attempt: number;
  nextRetryMs: number;
  lastError: AppError | null;
}

/* ------------------------------------------------------------------ */
/* §4 事件                                                             */
/* ------------------------------------------------------------------ */

export interface EventMap {
  'vault:state': VaultState;
  'channel:update': Channel;
  'channel:removed': { channelId: string; reason: 'left' | 'kicked' | 'dissolved' };
  'message:new': Message;
  'message:state': {
    channelId: string;
    messageId: string;
    state: MessageState;
    error: AppError | null;
  };
  'transfer:progress': Transfer;
  'relay:state': RelayState;
  'member:presence': { channelId: string; member: Member };
  'error:toast': AppError;
  // 可选扩展（v1 可实现可不实现；实现则形状固定）
  'key:rotated': { channelId: string; keyId: string; epoch: number; reason?: number };
  'typing:update': { channelId: string; memberId: string; until: number };
  'read:update': { channelId: string; memberId: string; messageId: string; ts: number };
  'member:removed': { channelId: string; memberId: string; reason: 'removed' };
  'sas:state': ChannelSAS;
}

export type EventName = keyof EventMap;

export interface EventBus {
  on<K extends keyof EventMap>(name: K, handler: (payload: EventMap[K]) => void): () => void;
  once<K extends keyof EventMap>(name: K, handler: (payload: EventMap[K]) => void): () => void;
  off<K extends keyof EventMap>(name: K, handler: (payload: EventMap[K]) => void): void;
}

/* ------------------------------------------------------------------ */
/* §5 错误                                                             */
/* ------------------------------------------------------------------ */

/** docs/03 §6 的 20 个错误码名称，顺序与表格一致（1000→4001）。 */
export type ErrorCode =
  | 'CHANNEL_INVALID'
  | 'VERIFIER_REJECT'
  | 'MEMBER_CONFLICT'
  | 'SESSION_REPLACED'
  | 'VERSION_UNSUPPORTED'
  | 'IDENTITY_MISMATCH'
  | 'CHANNEL_LOCKED'
  | 'TOO_MANY_DEVICES'
  | 'FRAME_TOO_LARGE'
  | 'RATE_LIMITED'
  | 'QUEUE_FULL'
  | 'CHANNEL_FULL'
  | 'EMPTY_BODY'
  | 'TARGET_FORBIDDEN'
  | 'NOT_REGISTERED'
  | 'INTERNAL'
  | 'ALREADY_JOINED'
  | 'CHALLENGE_EXPIRED'
  | 'CHALLENGE_REQUIRED'
  | 'SERVER_SHUTDOWN';

/** Go 侧 error 必须是 JSON AppError；前端 parseAppError 统一归一化（见 errors.ts）。 */
export interface AppError {
  code: ErrorCode;
  message: string;
  retryable: boolean;
  retryAfterMs: number | null;
}
