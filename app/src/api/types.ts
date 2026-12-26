/**
 * CryHub 移动端 bridge 契约（与桌面 client/frontend/src/bridge/types.ts v2.7 同形，
 * 按移动端能力裁剪并增补少量上传/备份文本方法）。页面/组件只依赖本文件与 @/api。
 */
import type { NotificationSoundId } from '../utils/sound';
export type { NotificationSoundId };

export const CONTRACT_VERSION = '2.0.0' as const;

export interface CryHubBridge {
  app: AppApi;
  vault: VaultApi;
  channels: ChannelApi;
  messages: MessageApi;
  transfers: TransferApi;
  relay: RelayApi;
  system: SystemApi;
  personalFiles: PersonalFilesApi;
  events: EventBus;
}

export interface AppApi {
  info(): Promise<AppInfo>;
  bootstrap(): Promise<Bootstrap>;
}

export interface VaultApi {
  status(): Promise<VaultState>;
  create(password: string, hint: string): Promise<VaultState>;
  createWithOptions(password: string, hint: string, options: VaultCreateOptions): Promise<VaultState>;
  setupDefaults(): Promise<VaultSetupDefaults>;
  storageSettings(): Promise<StorageSettings>;
  migrateStorage(request: StorageMigrationRequest): Promise<StorageMigrationResult>;
  unlock(password: string): Promise<VaultState>;
  lock(): Promise<void>;
  changePassword(oldPassword: string, newPassword: string): Promise<void>;
  setAutoLock(minutes: AutoLockMinutes): Promise<VaultState>;
  exportBackup(destPath: string): Promise<BackupInfo>;
  importBackup(path: string, password: string): Promise<VaultState>;
  /** 移动端增补：导出加密备份文本（需解锁；UI 可自行下载/分享/保存）。 */
  exportBackupText(): Promise<string>;
  /** 移动端增补：从备份文本导入（需锁定），成功后返回 locked 状态。 */
  importBackupText(password: string, text: string): Promise<VaultState>;
  listSpaces(): Promise<SpaceInfo[]>;
  createSpace(name: string): Promise<VaultState>;
  switchSpace(id: string): Promise<VaultState>;
}

export interface ChannelApi {
  list(): Promise<Channel[]>;
  create(name: string, networkId: string, options?: ChannelCreateOptions): Promise<Channel>;
  /** 生成一对新的聊天 RSA 密钥（新建信道弹窗预览/重随机，不落盘）。 */
  generateRSAKeys(): Promise<ChannelRSAKeys>;
  importInvite(invite: string): Promise<Channel>;
  leave(channelId: string): Promise<void>;
  members(channelId: string): Promise<Member[]>;
  rotateKey(channelId: string): Promise<Channel>;
  rename(channelId: string, name: string): Promise<Channel>;
  removeMember(channelId: string, memberId: string): Promise<Channel>;
  sas(channelId: string): Promise<ChannelSAS>;
  verifySas(channelId: string, code: string): Promise<ChannelSAS>;
  exportInvite(channelId: string): Promise<InviteExport>;
  exportInviteFile(channelId: string, destPath: string): Promise<InviteExport>;
  /** 设置信道水印开关（默认 true，本地持久化并随邀请包导出）。 */
  setWatermark(channelId: string, enabled: boolean): Promise<Channel>;
}

export interface ChannelRSAKeys {
  privateKeyPem: string;
  publicKeyPem: string;
}

export interface ChannelCreateOptions {
  privateKeyPem?: string;
  publicKeyPem?: string;
  watermarkEnabled?: boolean;
}

export interface InviteExport {
  channelId: string;
  relayAddr: string;
  link: string;
  file: string;
  expiresAt: number | null;
  ownerFingerprint: string;
  network: NetworkProfile;
}

export interface MessageApi {
  history(channelId: string, before: string | null, limit: number): Promise<MessagePage>;
  send(channelId: string, text: string, replyTo: string | null): Promise<Message>;
  /** 阅后即焚群聊消息：ttlSec 为 1–30 整数，非法 → INTERNAL；其余校验同 send。 */
  sendEphemeral(channelId: string, text: string, replyTo: string | null, ttlSec: number): Promise<Message>;
  recall(channelId: string, messageId: string): Promise<void>;
  markRead(channelId: string, messageId: string): Promise<void>;
  search(query: string, limit: number): Promise<MessageHit[]>;
  searchInConversation(
    channelId: string,
    peerId: string | null,
    query: string,
    limit: number,
  ): Promise<MessageHit[]>;
  dmHistory(channelId: string, peerId: string, before: string | null, limit: number): Promise<MessagePage>;
  sendDirect(channelId: string, targetId: string, text: string, replyTo: string | null): Promise<Message>;
  /** 阅后即焚单聊消息：ttlSec 为 1–30 整数；其余校验同 sendDirect。 */
  sendDirectEphemeral(
    channelId: string,
    targetId: string,
    text: string,
    replyTo: string | null,
    ttlSec: number,
  ): Promise<Message>;
  /** 发送失败消息列表（跨信道/单聊，按时间倒序；供铃铛徽标与失败列表展示）。 */
  failed(): Promise<FailedMessage[]>;
  /** 清理单条发送失败记录。 */
  deleteFailed(channelId: string, messageId: string): Promise<void>;
  /** 一键清理全部发送失败记录。 */
  clearFailed(): Promise<void>;
}

/** 发送失败消息列表项（含信道与会话信息）。 */
export interface FailedMessage {
  id: string;
  channelId: string;
  channelName: string;
  conversation: 'group' | 'direct';
  peerId?: string | null;
  peerName?: string | null;
  kind: number;
  text: string | null;
  ts: number;
  reason: string;
}

export interface TransferApi {
  /** 桌面兼容：paths 为 system.pickFiles() 返回的 path（移动端映射到内存暂存文件）。 */
  send(channelId: string, paths: string[]): Promise<Transfer[]>;
  list(channelId: string): Promise<Transfer[]>;
  accept(transferId: string): Promise<void>;
  reject(transferId: string): Promise<void>;
  cancel(transferId: string): Promise<void>;
  saveAs(transferId: string, destPath: string): Promise<string>;
  /** 转发到其他信道（可指定单聊目标 peerId）；内存解密→重加密，无明文落盘。 */
  forward(transferId: string, targetChannelId: string, targetPeerId?: string | null): Promise<Transfer>;
  sendDirect(channelId: string, peerId: string, paths: string[]): Promise<Transfer[]>;
  /** 移动端增补：直接以内存文件内容发送（群聊 peerId 省略/null；单聊传 peerId）。 */
  sendUploads(channelId: string, files: UploadFileInput[], peerId?: string | null): Promise<Transfer[]>;
  attachments(channelId: string, peerId: string | null): Promise<Attachment[]>;
  allAttachments(): Promise<GlobalAttachment[]>;
  previewContent(transferId: string): Promise<PreviewContent>;
  openLocal(transferId: string): Promise<OpenLocalResult>;
  cleanupPreviewCache(olderThanMs?: number | null): Promise<PreviewCacheCleanup>;
}

export interface UploadFileInput {
  name: string;
  mime?: string | null;
  bytes: Uint8Array;
  /** 可选图片缩略图（JPEG 字节，抢先展示）。 */
  thumbnail?: Uint8Array | null;
}

export interface SystemApi {
  clipboardCopy(text: string, sensitive: boolean): Promise<ClipboardState>;
  clipboardCancel(): Promise<ClipboardState>;
  clipboardState(): Promise<ClipboardState>;
  screenshotProtection(): Promise<ScreenshotProtectionState>;
  setScreenshotProtection(enabled: boolean): Promise<ScreenshotProtectionState>;
  notify(request: NotifyRequest): Promise<NotifyResult>;
  notifications(): Promise<NotificationSettings>;
  setNotificationsEnabled(enabled: boolean): Promise<NotificationSettings>;
  /** 设置内置消息提示音（chime/ding/pop/soft/marimba）。 */
  setNotificationSound(sound: NotificationSoundId): Promise<NotificationSettings>;
  language(): Promise<LanguageState>;
  setLanguage(language: Language): Promise<LanguageState>;
  /** 移动端：H5 文件选择 / App 原生选择；返回文件含内存 bytes（不落明文）。 */
  pickFiles(): Promise<PickedFile[]>;
  /** 仅选择图片（多选）。 */
  pickImages(): Promise<PickedFile[]>;
  /** 最近使用的文件（不含图片，内存缓存）。 */
  recentFiles(): Promise<PickedFile[]>;
  pickSaveFile(defaultName: string): Promise<string | null>;
  pickDirectory(initialDir: string): Promise<string | null>;
  profile(): Promise<ProfileSettings>;
  setProfile(nickname: string): Promise<ProfileSettings>;
  setChannelNickname(channelId: string, nickname: string): Promise<ProfileSettings>;
  checkUpdate(): Promise<UpdateInfo>;
  downloadUpdate(): Promise<void>;
  debugCiphertext(): Promise<CiphertextDebugState>;
  setDebugCiphertext(enabled: boolean): Promise<CiphertextDebugState>;
  /** 自动接收图片/文件的大小上限（字节；默认移动端 2 MiB，超出需手动点击接收）。 */
  autoReceiveLimit(): Promise<AutoReceiveSettings>;
  setAutoReceiveLimit(maxBytes: number): Promise<AutoReceiveSettings>;
}

export interface AutoReceiveSettings {
  maxBytes: number;
}

export interface PickedFile {
  path: string;
  name: string;
  size: number;
  /** 移动端增补：内存文件内容（H5/App 选择后读取；不作为持久化依据）。 */
  bytes?: Uint8Array;
  mime?: string | null;
}

export interface ProfileSettings {
  nickname: string;
  channelNicknames: Record<string, string>;
}

export interface VaultSetupDefaults {
  chatDir: string;
  filesDir: string;
  nickname: string;
}

export interface VaultCreateOptions {
  nickname: string;
  chatDir: string;
  filesDir: string;
}

export interface RetainedStorageDir {
  kind: 'chat' | 'files';
  path: string;
  migratedAt: number;
  reason: 'migration';
}

export interface StorageSettings {
  spaceId: string;
  spaceName: string;
  chatDir: string;
  filesDir: string;
  defaultChatDir: string;
  defaultFilesDir: string;
  retained: RetainedStorageDir[];
}

export interface StorageMigrationRequest {
  chatDir?: string;
  filesDir?: string;
}

export interface StorageMigrationResult {
  chatDir: string;
  filesDir: string;
  chatMigrated: boolean;
  filesMigrated: boolean;
  migratedBlobs: number;
  migratedBytes: number;
  retained: RetainedStorageDir[];
  warnings: string[];
}

export type Language = 'zh-CN' | 'en';

export interface LanguageState {
  language: Language;
}

export interface RelayApi {
  status(): Promise<RelayState>;
  reconnect(): Promise<void>;
  networks(): Promise<NetworkProfile[]>;
  upsertNetwork(profile: NetworkProfileInput): Promise<NetworkProfile>;
  removeNetwork(id: string): Promise<void>;
  switchNetwork(id: string): Promise<RelaySwitchResult>;
  testNetwork(profile: NetworkProfileInput): Promise<NetworkTestResult>;
}

export interface AppInfo {
  version: string;
  contractVersion: string;
  platform: 'android' | 'ios' | 'h5' | string;
  wailsVersion: string;
}

export interface Bootstrap {
  vault: VaultState;
  channels: Channel[];
  relay: RelayState;
  networks: NetworkProfile[];
  activeNetworkId: string;
  language: Language;
}

export type VaultStateName = 'uninitialized' | 'locked' | 'unlocking' | 'unlocked' | 'error';
export type AutoLockMinutes = 1 | 5 | 10 | 30;

export interface VaultState {
  state: VaultStateName;
  autoLockMinutes: AutoLockMinutes;
  vaultVersion: number;
  lastError: AppError | null;
  spaceId: string;
  spaceName: string;
  passwordHint: string;
  softLocked?: boolean;
}

export interface SpaceInfo {
  id: string;
  name: string;
  initialized: boolean;
  active: boolean;
  createdAt: number;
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
  dmUnread?: number;
  muted: boolean;
  archived: boolean;
  relayAddr: string;
  networkId?: string;
  networkName?: string;
  lastMessage: MessagePreview | null;
  createdAt: number;
  lastActiveAt: number;
  /** 信道水印开关（缺省/旧数据视为 true）。 */
  watermarkEnabled?: boolean;
  /** 当前成员的可追溯水印码（8 位大写 HEX，由信道密钥 HKDF 派生）。 */
  watermarkCode?: string;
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
export type TerminalType = 'desktop' | 'mobile';

export interface Member {
  id: string;
  fingerprint: string;
  displayName: string;
  status: MemberStatus;
  isSelf: boolean;
  trust: TrustState;
  keyChanged: boolean;
  lastSeen: number | null;
  unread?: number;
  terminalType?: TerminalType;
}

export type SASState = 'waiting' | 'unverified' | 'verified' | 'conflict';

export interface ChannelSAS {
  channelId: string;
  code: string;
  state: SASState;
  keyId: string;
  memberCount: number;
  verifiedAt: number | null;
  ready: boolean;
  pendingMembers: number;
}

export type MessageState =
  | 'received'
  | 'sending'
  | 'pending'
  | 'sent'
  | 'delivered'
  | 'failed'
  | 'recalled'
  | 'undecryptable';

/** 阅后即焚状态：缺省/旧数据视为 'none'。 */
export type BurnState = 'none' | 'counting' | 'burned';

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
  kind: number;
  ts: number;
  /** 本机收发时间（ms）：自己发送=本地发送时间，收到=本地接收时间；排序与底部时间用。 */
  localTs?: number;
  state: MessageState;
  mine: boolean;
  text: string | null;
  file: FileInfo | null;
  replyTo: string | null;
  recalled: boolean;
  targetId?: string | null;
  /** 群聊发送回执：服务端 Ack 中已入队接收的在线成员 ID 列表（不含自身）。 */
  deliveredTo?: string[];
  /** 阅后即焚时长（秒）：0/缺省=普通；1..30。 */
  ttlSec?: number;
  /** 阅后即焚状态：缺省视为 'none'。 */
  burnState?: BurnState;
  /** counting 时为到期时间戳（ms）；其余为 null。 */
  burnAt?: number | null;
}

export interface MessagePage {
  items: Message[];
  nextCursor: string | null;
  hasMore: boolean;
}

export type ConversationKind = 'group' | 'direct';

export interface MessageHit {
  message: Message;
  snippet: string;
  conversation?: ConversationKind;
  peerId?: string | null;
  peerName?: string | null;
  channelName?: string;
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
  /** 图片缩略图 data URL（大图未完成前先行展示）。 */
  thumbnail?: string | null;
  bytesDone: number;
  bytesTotal: number;
  chunksDone: number;
  chunksTotal: number;
  error: AppError | null;
  peerId?: string | null;
  createdAt?: number;
  senderId?: string;
}

export type AttachmentPreviewKind = 'image' | 'text' | 'csv' | 'markdown' | 'unsupported';

export interface EncryptionState {
  transport: 'e2ee';
  atRest: 'encrypted' | 'plaintext-source';
  preview: 'plaintext-temp' | 'plaintext-source';
}

export interface Attachment {
  id: string;
  channelId: string;
  peerId: string | null;
  messageId: string;
  senderId: string;
  direction: 'in' | 'out';
  state: TransferState;
  file: FileInfo;
  createdAt: number;
  previewKind: AttachmentPreviewKind;
  previewable: boolean;
  openable: boolean;
  encryption: EncryptionState;
}

export interface PreviewContent {
  transferId: string;
  kind: 'image' | 'text' | 'csv' | 'markdown';
  fileName: string;
  mime: string | null;
  size: number;
  text: string | null;
  dataUrl: string | null;
  truncated: boolean;
  encryption: EncryptionState;
  cacheExpiresAt: number | null;
}

export interface OpenLocalResult {
  transferId: string;
  opened: boolean;
  tempPath: string;
  expiresAt: number | null;
  encryption: EncryptionState;
}

export interface PreviewCacheCleanup {
  removedFiles: number;
  freedBytes: number;
  remainingFiles: number;
  remainingBytes: number;
  ttlMs: number;
  cleanedAt: number;
}

export interface PersonalDir {
  id: string;
  parentId: string | null;
  name: string;
  createdAt: number;
  updatedAt: number;
  fileCount: number;
  dirCount: number;
}

export interface PersonalEncryptionState {
  atRest: 'encrypted';
  preview: 'memory-only';
}

export interface PersonalFile {
  id: string;
  dirId: string | null;
  name: string;
  size: number;
  mime: string | null;
  blake3: string;
  totalChunks: number;
  createdAt: number;
  updatedAt: number;
  sourceKind: 'upload' | 'attachment';
  sourceChannelId: string | null;
  sourcePeerId: string | null;
  sourceMessageId: string | null;
  previewKind: AttachmentPreviewKind;
  previewable: boolean;
  encryption: PersonalEncryptionState;
}

export interface PersonalPreview {
  fileId: string;
  kind: 'image' | 'text' | 'csv' | 'markdown';
  fileName: string;
  mime: string | null;
  size: number;
  text: string | null;
  dataUrl: string | null;
  truncated: boolean;
  encryption: PersonalEncryptionState;
}

export interface PersonalFilesApi {
  dirs(): Promise<PersonalDir[]>;
  createDir(name: string, parentId: string | null): Promise<PersonalDir>;
  renameDir(dirId: string, name: string): Promise<PersonalDir>;
  moveDir(dirId: string, parentId: string | null): Promise<PersonalDir>;
  deleteDir(dirId: string, recursive: boolean): Promise<void>;
  listFiles(dirId: string | null): Promise<PersonalFile[]>;
  uploadFiles(dirId: string | null, paths: string[]): Promise<PersonalFile[]>;
  renameFile(fileId: string, name: string): Promise<PersonalFile>;
  moveFile(fileId: string, dirId: string | null): Promise<PersonalFile>;
  deleteFile(fileId: string): Promise<void>;
  previewFile(fileId: string): Promise<PersonalPreview>;
  importAttachment(transferId: string, dirId: string | null): Promise<PersonalFile>;
  /** 移动端增补：直接用内存字节上传（来自 pickFiles 的 PickedFile.bytes）。 */
  uploadBytes(dirId: string | null, files: UploadFileInput[]): Promise<PersonalFile[]>;
}

export interface GlobalAttachment {
  id: string;
  channelId: string;
  channelName: string;
  conversation: ConversationKind;
  peerId: string | null;
  peerName: string | null;
  messageId: string;
  senderId: string;
  senderName: string;
  direction: 'in' | 'out';
  state: TransferState;
  file: FileInfo;
  createdAt: number;
  previewKind: AttachmentPreviewKind;
  previewable: boolean;
  openable: boolean;
  encryption: EncryptionState;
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
  networkId: string;
  networkName: string;
  channelId: string;
}

export interface NetworkProfile {
  id: string;
  name: string;
  host: string;
  /** 桌面端 gRPC 端口。 */
  port: number;
  /** 移动端 WebSocket 网关端口（/ws/relay）。 */
  wsPort: number;
  channelId: string;
  insecure: boolean;
  serverName: string;
  tlsCaFile: string;
  createdAt: number;
  updatedAt: number;
  private?: boolean;
  ownerFingerprint?: string;
  owned?: boolean;
}

export interface NetworkProfileInput {
  id: string;
  name: string;
  host: string;
  port: number;
  wsPort: number;
  channelId: string;
  insecure: boolean;
  serverName: string;
  tlsCaFile: string;
  private?: boolean;
  ownerFingerprint?: string;
}

export interface RelaySwitchResult {
  network: NetworkProfile;
  relay: RelayState;
  channel: Channel;
  members: Member[];
}

export interface NetworkTestResult {
  ok: boolean;
  latencyMs: number;
  message: string;
  tlsFingerprint: string;
}

export interface BackupInfo {
  path: string;
  sizeBytes: number;
  createdAt: number;
  totalChunks: number;
}

export interface ClipboardState {
  pending: boolean;
  sensitive: boolean;
  clearAt: number | null;
}

export interface ScreenshotProtectionState {
  enabled: boolean;
  supported: boolean;
}

export interface NotifyRequest {
  title: string;
  body: string;
  channelId: string | null;
  /** 单聊对端 memberID；群聊为 null。用于点击路由。 */
  peerId?: string | null;
  messageId: string | null;
}

export interface NotifyResult {
  shown: boolean;
  transport: 'native' | 'in-app' | 'none';
  reason: string | null;
}

export interface NotificationSettings {
  enabled: boolean;
  sound: NotificationSoundId;
}

export interface UpdateInfo {
  currentVersion: string;
  latestVersion: string;
  hasUpdate: boolean;
  title: string;
  notes: string;
  publishedAt: string;
  assetName: string;
  assetSize: number;
  canInstall: boolean;
  checkedAt: number;
  /** 发行页地址（H5 手动下载跳转用）。 */
  releaseUrl?: string | null;
}

export interface UpdateProgress {
  phase: 'downloading' | 'installing';
  downloaded: number;
  total: number;
  percent: number;
}

export interface CiphertextDebugState {
  enabled: boolean;
}

export interface MessageDebug {
  channelId: string;
  messageId: string;
  senderId: string;
  peerId: string | null;
  direction: 'in' | 'out';
  ciphertext: string;
  ts: number;
}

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
  'transfer:state': Transfer;
  'relay:state': RelayState;
  'member:presence': { channelId: string; member: Member };
  'error:toast': AppError;
  'clipboard:cleared': { cleared: boolean; reason: 'timeout' | 'canceled' | 'content-changed' };
  'notify:show': NotifyRequest;
  'key:rotated': { channelId: string; keyId: string; epoch: number; reason?: number };
  'typing:update': { channelId: string; memberId: string; until: number };
  'read:update': { channelId: string; memberId: string; messageId: string; ts: number };
  'member:removed': { channelId: string; memberId: string; reason: 'removed' };
  'sas:state': ChannelSAS;
  'files:dropped': PickedFile[];
  'storage:changed': StorageSettings;
  'update:progress': UpdateProgress;
  'message:debug': MessageDebug;
  /** 群聊发送回执：Ack 里的已入队接收成员列表。 */
  'message:receipt': { channelId: string; messageId: string; deliveredTo: string[]; status: number };
  /** 阅后即焚到期销毁：正文已清除，仅保留销毁标记。 */
  'message:burned': { channelId: string; messageId: string; peerId: string | null };
}

export type EventName = keyof EventMap;

export interface EventBus {
  on<K extends keyof EventMap>(name: K, handler: (payload: EventMap[K]) => void): () => void;
  once<K extends keyof EventMap>(name: K, handler: (payload: EventMap[K]) => void): () => void;
  off<K extends keyof EventMap>(name: K, handler: (payload: EventMap[K]) => void): void;
}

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
  | 'SERVER_SHUTDOWN'
  | 'SAS_NOT_READY'
  | 'TARGET_OFFLINE';

export interface AppError {
  code: ErrorCode;
  message: string;
  retryable: boolean;
  retryAfterMs: number | null;
}
