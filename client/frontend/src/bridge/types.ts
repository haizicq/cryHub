/**
 * CryHub / 归墟 客户端 bridge 契约 v2.0.0 —— 前端唯一权威类型定义。
 *
 * 对应文档：docs/09-client-contract.md（本文件与文档同步演进，只增不改）。
 * 边界规则：
 *  - 过桥数据只允许：string、number、boolean、null 及其 DTO 数组/对象。
 *  - 密钥、channelKey、MasterKey、私钥、DEK、完整密文、SQLite 行一律不过桥。
 *  - 所有 ID 为字符串；所有时间为 Unix 毫秒 number；可空字段用 null，不用 undefined。
 *  - 方法返回 Promise；失败 reject AppError（见 errors.ts / types.ts §5）。
 */

export const CONTRACT_VERSION = '2.0.0' as const;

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
  /** 1.2 增补：剪贴板、截屏防护、系统通知。 */
  system: SystemApi;
  /** 2.5 增补：个人文件加密存储（目录/上传/转存/预览）。 */
  personalFiles: PersonalFilesApi;
  events: EventBus;
}

export interface AppApi {
  info(): Promise<AppInfo>;
  /** 首屏一次：vault + channels + relay */
  bootstrap(): Promise<Bootstrap>;
}

export interface VaultApi {
  status(): Promise<VaultState>;
  /** 1.6：hint 为必填的密码提示词（明文元数据，遗忘密码时可供查看）。 */
  create(password: string, hint: string): Promise<VaultState>;
  /** 2.4 增补：首次建库并应用昵称/聊天数据目录/文件数据目录（空串走默认）。 */
  createWithOptions(password: string, hint: string, options: VaultCreateOptions): Promise<VaultState>;
  /** 2.4 增补：建库前读取当前空间的默认目录（无需解锁）。 */
  setupDefaults(): Promise<VaultSetupDefaults>;
  /** 2.4 增补：当前空间目录设置与保留的旧目录（需解锁）。 */
  storageSettings(): Promise<StorageSettings>;
  /** 2.4 增补：复制迁移聊天/附件目录并保留原目录数据（需解锁）。 */
  migrateStorage(request: StorageMigrationRequest): Promise<StorageMigrationResult>;
  unlock(password: string): Promise<VaultState>;
  lock(): Promise<void>;
  changePassword(oldPassword: string, newPassword: string): Promise<void>;
  setAutoLock(minutes: AutoLockMinutes): Promise<VaultState>;
  /** 1.2 增补：导出加密备份（需解锁）。 */
  exportBackup(destPath: string): Promise<BackupInfo>;
  /** 1.2 增补：导入加密备份（需锁定），成功后返回 locked 状态。 */
  importBackup(path: string, password: string): Promise<VaultState>;
  /** 1.6 增补：本地数据空间（独立目录/密码/提示词，互不共享）。 */
  listSpaces(): Promise<SpaceInfo[]>;
  /** 1.6 增补：新建独立空间并切换过去（需锁定），返回 uninitialized 状态。 */
  createSpace(name: string): Promise<VaultState>;
  /** 1.6 增补：切换到指定空间（需锁定）。 */
  switchSpace(id: string): Promise<VaultState>;
}

export interface ChannelApi {
  list(): Promise<Channel[]>;
  /** 新增信道并绑定已有网络（networkId 必须是网络列表中的已有网络）。 */
  create(name: string, networkId: string): Promise<Channel>;
  /** 新增信道（可提交新建窗口预生成的聊天 RSA 密钥对与初始水印开关）。 */
  createWithOptions(
    name: string,
    networkId: string,
    chatPrivatePem: string,
    chatPublicPem: string,
    watermarkEnabled: boolean,
  ): Promise<Channel>;
  /** 为新建信道窗口生成一对新的聊天 RSA 密钥（不落盘）。 */
  generateRSAKeys(): Promise<ChannelRSAKeys>;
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
  /** 2.1 增补：导出同信道邀请（含 channelId/密钥，仅在桥接瞬间返回；File 为 .cryhub 内容）。 */
  exportInvite(channelId: string): Promise<InviteExport>;
  /** 2.3 增补：导出邀请并写入指定文件（.cryhub 内容）；返回本次导出结果。 */
  exportInviteFile(channelId: string, destPath: string): Promise<InviteExport>;
  /** 水印增补：切换当前信道水印开关（本地策略 + 邀请携带；任意成员可设）。 */
  setWatermark(channelId: string, enabled: boolean): Promise<Channel>;
}

export interface ChannelRSAKeys {
  privateKeyPem: string;
  publicKeyPem: string;
}

/** 2.1 增补：导出邀请过桥 DTO（不单独暴露 channelKey；network 为随信道导出的绑定网络）。 */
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
  /** 群聊历史（只含 peer_id='' 的群消息，不含单聊）。 */
  history(channelId: string, before: string | null, limit: number): Promise<MessagePage>;
  send(channelId: string, text: string, replyTo: string | null): Promise<Message>;
  /** 阅后即焚：等价 send + TTL（1..30 秒，整数；越界 INTERNAL）。 */
  sendEphemeral(
    channelId: string,
    text: string,
    replyTo: string | null,
    ttlSec: number,
  ): Promise<Message>;
  recall(channelId: string, messageId: string): Promise<void>;
  markRead(channelId: string, messageId: string): Promise<void>;
  search(query: string, limit: number): Promise<MessageHit[]>;
  /** 2.5 增补：当前会话内模糊搜索（peerId=null 群聊，否则指定单聊对端）。 */
  searchInConversation(
    channelId: string,
    peerId: string | null,
    query: string,
    limit: number,
  ): Promise<MessageHit[]>;
  /** 2.1 增补：单聊历史（同一信道内与 peerId 的 1:1 会话，独立于群聊）。 */
  dmHistory(channelId: string, peerId: string, before: string | null, limit: number): Promise<MessagePage>;
  /** 2.1 增补：发送单聊文本（targetId 为目标 memberID；附件走 transfers.sendDirect）。 */
  sendDirect(
    channelId: string,
    targetId: string,
    text: string,
    replyTo: string | null,
  ): Promise<Message>;
  /** 阅后即焚（单聊）：等价 sendDirect + TTL（1..30 秒，整数）。 */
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
  send(channelId: string, paths: string[]): Promise<Transfer[]>;
  list(channelId: string): Promise<Transfer[]>;
  accept(transferId: string): Promise<void>;
  reject(transferId: string): Promise<void>;
  cancel(transferId: string): Promise<void>;
  saveAs(transferId: string, destPath: string): Promise<string>;
  /** 1.2 增补：把已完成传输转发到其他信道（内存重加密，无明文临时文件）。 */
  forward(transferId: string, targetChannelId: string): Promise<Transfer>;
  /** 2.2 增补：单聊发送附件到 channelId 内的 peerId（16 hex memberID）。 */
  sendDirect(channelId: string, peerId: string, paths: string[]): Promise<Transfer[]>;
  /** 2.3 增补：当前会话附件列表（按 createdAt 降序）；peerId=null 表示群聊，非 null 按对端过滤。 */
  attachments(channelId: string, peerId: string | null): Promise<Attachment[]>;
  /** 2.5 增补：跨信道群聊+单聊的全量聊天附件（createdAt DESC）。 */
  allAttachments(): Promise<GlobalAttachment[]>;
  /** 2.3 增补：内联预览内容（图片/文本/CSV/Markdown）；仅 state=done 且 ≤20 MiB。 */
  previewContent(transferId: string): Promise<PreviewContent>;
  /** 2.3 增补：解密到临时目录（入站）或直接打开源文件（出站）并调用本地默认软件。 */
  openLocal(transferId: string): Promise<OpenLocalResult>;
  /** 2.3 增补：清理过期临时预览文件；olderThanMs 为 null/省略按默认 TTL(30 分钟)。 */
  cleanupPreviewCache(olderThanMs?: number | null): Promise<PreviewCacheCleanup>;
}

/** 1.2 增补：系统能力（剪贴板清除 / 截屏防护 / 通知）。 */
export interface SystemApi {
  /** 写入剪贴板并启动自动清除（普通 30s / 敏感 60s，内容未变才清空）。 */
  clipboardCopy(text: string, sensitive: boolean): Promise<ClipboardState>;
  /** 撤销本次自动清除。 */
  clipboardCancel(): Promise<ClipboardState>;
  clipboardState(): Promise<ClipboardState>;
  screenshotProtection(): Promise<ScreenshotProtectionState>;
  setScreenshotProtection(enabled: boolean): Promise<ScreenshotProtectionState>;
  /** 2.8 增补：保存剪贴板粘贴的图片（data URL + mime）到预览缓存临时文件，返回本地路径供附件发送。 */
  savePastedImage(dataBase64: string, mime: string, name: string): Promise<PickedFile>;
  /** 原生通知不可用时返回 transport="in-app" 并触发 notify:show 事件。 */
  notify(request: NotifyRequest): Promise<NotifyResult>;
  /** 任务栏/原生注意态（best-effort）。active=false 时清除；unread 仅用于提示信息。 */
  setAttention(active: boolean, unread: number): Promise<void>;
  notifications(): Promise<NotificationSettings>;
  setNotificationsEnabled(enabled: boolean): Promise<NotificationSettings>;
  /** 1.4 增补：界面语言（中文 utf-8 / English）。 */
  language(): Promise<LanguageState>;
  setLanguage(language: Language): Promise<LanguageState>;
  /** 2.2 增补：打开原生多选文件对话框；用户取消返回 []。 */
  pickFiles(): Promise<PickedFile[]>;
  /** 2.2 增补：打开原生保存对话框；用户取消返回 null。 */
  pickSaveFile(defaultName: string): Promise<string | null>;
  /** 2.4 增补：打开原生目录选择对话框；用户取消返回 null。 */
  pickDirectory(initialDir: string): Promise<string | null>;
  /** 2.2 增补：个人昵称配置（全局 + 按信道覆盖）。 */
  profile(): Promise<ProfileSettings>;
  setProfile(nickname: string): Promise<ProfileSettings>;
  /** nickname 传 '' 表示清除该信道覆盖。 */
  setChannelNickname(channelId: string, nickname: string): Promise<ProfileSettings>;
  /** 2.6 增补：查询 Gitee 仓库最新发行版；只返回版本信息，不返回令牌或下载地址。 */
  checkUpdate(): Promise<UpdateInfo>;
  /** 2.6 增补：下载最新安装包并启动静默安装（成功后客户端会退出）。 */
  downloadUpdate(): Promise<void>;
  /** 2.7 增补：密文调试开关（默认关闭，仅实时消息显示密文）。 */
  debugCiphertext(): Promise<CiphertextDebugState>;
  setDebugCiphertext(enabled: boolean): Promise<CiphertextDebugState>;
  /** 自动接收图片/文件的大小上限（字节；默认 10 MiB，超出需手动点击接收）。 */
  autoReceiveLimit(): Promise<AutoReceiveSettings>;
  setAutoReceiveLimit(maxBytes: number): Promise<AutoReceiveSettings>;
}

export interface AutoReceiveSettings {
  maxBytes: number;
}

/** 2.2 增补：原生文件选择对话框返回的本地文件（只含路径/名称/大小，不含内容）。 */
export interface PickedFile {
  path: string; // 绝对路径，非空
  name: string; // 文件名
  size: number; // 字节数（>=0）
}

/** 2.2 增补：个人昵称配置（全局 + 按信道覆盖）。 */
export interface ProfileSettings {
  nickname: string; // 全局昵称，trim 后；空=未设置
  channelNicknames: Record<string, string>; // key=16 位大写 channelId，value=该信道覆盖昵称
}

/* 2.4 增补：首次建库与存储目录迁移（只过路径/计数，不含密钥或文件内容）。 */

export interface VaultSetupDefaults {
  chatDir: string; // 当前空间默认聊天/数据目录
  filesDir: string; // 默认附件目录（通常为 <chatDir>/files）
  nickname: string; // 固定 ''（占位）
}

export interface VaultCreateOptions {
  nickname: string; // trim 后 ≤32，可 ''
  chatDir: string; // '' = 默认；否则绝对路径
  filesDir: string; // '' = 默认（<chatDir>/files）；否则绝对路径
}

export interface RetainedStorageDir {
  kind: 'chat' | 'files';
  path: string; // 迁移后保留的旧目录绝对路径（不删除/不改名）
  migratedAt: number; // Unix ms
  reason: 'migration';
}

export interface StorageSettings {
  spaceId: string;
  spaceName: string;
  chatDir: string;
  filesDir: string;
  defaultChatDir: string;
  defaultFilesDir: string;
  /** 从未迁移时为 []（不为 null）。 */
  retained: RetainedStorageDir[];
}

export interface StorageMigrationRequest {
  chatDir?: string; // 省略或与当前相同 = 不迁移聊天目录
  filesDir?: string; // 省略 = chatDir 变化时推导 <newChatDir>/files，否则保持当前
}

export interface StorageMigrationResult {
  chatDir: string;
  filesDir: string;
  chatMigrated: boolean;
  filesMigrated: boolean;
  migratedBlobs: number;
  migratedBytes: number;
  retained: RetainedStorageDir[]; // 旧目录路径（已保留未删除）
  warnings: string[];
}

/** 1.4 增补：界面语言状态。 */
export type Language = 'zh-CN' | 'en';

export interface LanguageState {
  language: Language;
}

export interface RelayApi {
  status(): Promise<RelayState>;
  reconnect(): Promise<void>;
  /** 1.3 增补：本地网络配置（可添加多个，不固化地址）。 */
  networks(): Promise<NetworkProfile[]>;
  upsertNetwork(profile: NetworkProfileInput): Promise<NetworkProfile>;
  removeNetwork(id: string): Promise<void>;
  /** 切换前会校验信道连通性，成功后返回信道与在线成员快照。 */
  switchNetwork(id: string): Promise<RelaySwitchResult>;
  /** 1.5 增补：只测试地址/端口/TLS 连通性，不切换当前网络。 */
  testNetwork(profile: NetworkProfileInput): Promise<NetworkTestResult>;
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
  /** 1.3 增补：网络配置与当前活动网络。 */
  networks: NetworkProfile[];
  activeNetworkId: string;
  /** 1.4 增补：当前界面语言。 */
  language: Language;
}

export type VaultStateName = 'uninitialized' | 'locked' | 'unlocking' | 'unlocked' | 'error';

export type AutoLockMinutes = 1 | 5 | 10 | 30;

export interface VaultState {
  state: VaultStateName;
  autoLockMinutes: AutoLockMinutes;
  vaultVersion: number;
  lastError: AppError | null;
  /** 1.6 增补：当前数据空间与密码提示词（非敏感，锁定状态也可读）。 */
  spaceId: string;
  spaceName: string;
  passwordHint: string;
  /** 空闲自动锁屏：界面锁定但中继连接保持在线，解锁无需重连。 */
  softLocked?: boolean;
}

/** 1.6 增补：本地数据空间列表项（不含密钥）。 */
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
  /** 2.1 增补：该信道所有单聊未读合计（unread 仍只表示群未读）。 */
  dmUnread?: number;
  muted: boolean;
  archived: boolean;
  relayAddr: string;
  /** 绑定的网络（每个信道必须依赖一个网络）。 */
  networkId?: string;
  networkName?: string;
  lastMessage: MessagePreview | null;
  createdAt: number;
  lastActiveAt: number;
  /** 水印增补：信道水印开关（缺省视为 true；本地策略，随邀请携带）。 */
  watermarkEnabled?: boolean;
  /** 水印增补：当前成员追溯码（8 位大写 hex；不可得时 ""）。 */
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
/** 2.7 增补：终端类型；手机端与电脑端是独立成员（各自独立 memberID）。 */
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
  /** 2.1 增补：与该成员的单聊未读数（默认 0）。 */
  unread?: number;
  /** 2.7 增补：终端类型（默认 desktop）。 */
  terminalType?: TerminalType;
}

/** 1.1 增补：SAS 核对状态；2.1 新增 waiting（等待成员/同步收敛，不展示假配对码）。 */
export type SASState = 'waiting' | 'unverified' | 'verified' | 'conflict';

/** 1.1 增补：信道 SAS（6 组 4 位数字，人工带外比对）；waiting 时 code 为空串。 */
export interface ChannelSAS {
  channelId: string;
  code: string;
  state: SASState;
  keyId: string;
  memberCount: number;
  verifiedAt: number | null;
  /** 2.1 增补：成员/公钥/会话是否已收敛（waiting 时为 false）；Go 始终返回。 */
  ready: boolean;
  /** 2.1 增补：仍在等待公钥同步的成员数（收敛时为 0）；Go 始终返回。 */
  pendingMembers: number;
}

/** 阅后即焚状态（缺省视为 'none'）。 */
export type BurnState = 'none' | 'counting' | 'burned';

export type MessageState =
  | 'received'
  | 'sending'
  | 'pending'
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
  /** 本机收发时间（ms）：自己发送=本地发送时间，收到=本地接收时间；排序与底部时间用。 */
  localTs?: number;
  state: MessageState;
  mine: boolean;
  text: string | null;
  file: FileInfo | null;
  replyTo: string | null;
  recalled: boolean;
  /** 2.1 增补：单聊消息为帧目标 memberID（群聊为 null/缺省）。 */
  targetId?: string | null;
  /** 群聊发送回执：服务端 Ack 中已入队接收的在线成员 ID 列表（不含自身）。 */
  deliveredTo?: string[];
  /** 阅后即焚：TTL 秒（0/缺省=普通；1..30）。 */
  ttlSec?: number;
  /** 阅后即焚：状态（缺省视为 'none'）。 */
  burnState?: BurnState;
  /** 阅后即焚：counting 时为截止 ms；其余为 null。 */
  burnAt?: number | null;
}

export interface MessagePage {
  items: Message[];
  nextCursor: string | null;
  hasMore: boolean;
}

export interface MessageHit {
  message: Message;
  snippet: string;
  /** 2.5 增补：会话类型（Go 恒返回；旧 mock/旧数据可缺省）。 */
  conversation?: ConversationKind;
  /** 2.5 增补：单聊对端 16hex；群聊 null。 */
  peerId?: string | null;
  /** 2.5 增补：单聊对端显示名；群聊 null。 */
  peerName?: string | null;
  /** 2.5 增补：消息所属信道名（Go 恒返回）。 */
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
  bytesDone: number;
  bytesTotal: number;
  chunksDone: number;
  chunksTotal: number;
  error: AppError | null;
  /** 2.2 新增：单聊归属对端 memberID；群聊为 null/缺省。 */
  peerId?: string | null;
  /** 2.3 新增：创建时间 Unix 毫秒（Go 始终返回；旧 mock/旧数据可缺省）。 */
  createdAt?: number;
  /** 2.3 新增：发送者 memberID（16 hex；出站为自己）。 */
  senderId?: string;
  /** 3.0 新增：图片缩略图 data URL（大图接收完成前先行展示）。 */
  thumbnail?: string | null;
}

/** 2.3 增补：可内联预览的类型。 */
export type AttachmentPreviewKind = 'image' | 'text' | 'csv' | 'markdown' | 'unsupported';

/** 2.3 增补：文件加密状态展示说明。 */
export interface EncryptionState {
  /** 传输全程端到端加密。 */
  transport: 'e2ee';
  /** 入站=本地密文 blob；出站=用户原始明文源文件。 */
  atRest: 'encrypted' | 'plaintext-source';
  /** 入站预览/打开=临时明文副本；出站=直接打开源文件。 */
  preview: 'plaintext-temp' | 'plaintext-source';
}

/** 2.3 增补：会话附件列表项（与 Transfer 同源，不含密钥/密文）。 */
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

/** 2.3 增补：内联预览内容。 */
export interface PreviewContent {
  transferId: string;
  kind: 'image' | 'text' | 'csv' | 'markdown';
  fileName: string;
  mime: string | null;
  size: number;
  /** 文本/CSV/MD：UTF-8，≤1 MiB；图片为 null。 */
  text: string | null;
  /** 图片：data:image/...;base64；文本类为 null。 */
  dataUrl: string | null;
  truncated: boolean;
  encryption: EncryptionState;
  /** 若内部生成临时文件则为过期时间 ms，否则 null（内联预览为内存读取）。 */
  cacheExpiresAt: number | null;
}

/** 2.3 增补：调用本地软件打开的结果。 */
export interface OpenLocalResult {
  transferId: string;
  opened: boolean;
  /** 展示用：入站=临时解密副本路径；出站=源文件路径。 */
  tempPath: string;
  /** 入站临时副本过期 ms；出站 null。 */
  expiresAt: number | null;
  encryption: EncryptionState;
}

/** 2.3 增补：清理过期临时预览文件的统计。 */
export interface PreviewCacheCleanup {
  removedFiles: number;
  freedBytes: number;
  remainingFiles: number;
  remainingBytes: number;
  ttlMs: number;
  cleanedAt: number;
}

/** 2.5 增补：会话类型（群聊 / 单聊）。 */
export type ConversationKind = 'group' | 'direct';

/** 2.5 增补：个人文件加密目录（扁平返回，含直接子项计数）。 */
export interface PersonalDir {
  id: string;
  parentId: string | null;
  name: string;
  createdAt: number;
  updatedAt: number;
  fileCount: number;
  dirCount: number;
}

/** 2.5 增补：个人文件加密状态（落盘密文，预览仅内存）。 */
export interface PersonalEncryptionState {
  atRest: 'encrypted';
  preview: 'memory-only';
}

/** 2.5 增补：个人文件条目（不含密钥/密文）。 */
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

/** 2.5 增补：个人文件内联预览（仅内存读取，不写临时文件）。 */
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

/** 2.5 增补：个人文件加密存储 API。 */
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
}

/** 2.5 增补：全量聊天附件（跨信道群聊+单聊）。 */
export interface GlobalAttachment {
  id: string;
  channelId: string;
  channelName: string;
  conversation: ConversationKind;
  peerId: string | null;
  peerName: string | null;
  /** 带连字符 UUID；无关联消息 ''。 */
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
  /** 1.3 增补：当前活动网络与信道（空字符串表示未选择）。 */
  networkId: string;
  networkName: string;
  channelId: string;
}

/** 1.3 增补：本地网络连接配置（不含密钥）。port=桌面端 gRPC 端口；wsPort=移动端 WebSocket 网关端口。 */
export interface NetworkProfile {
  id: string;
  name: string;
  host: string;
  port: number;
  wsPort: number;
  channelId: string;
  insecure: boolean;
  serverName: string;
  tlsCaFile: string;
  createdAt: number;
  updatedAt: number;
  /** 私密连接：仅创建者可查看地址/端口、修改及在其下新建信道。 */
  private?: boolean;
  ownerFingerprint?: string;
  /** DTO 计算字段：当前成员是否可管理该连接。 */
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

/** 1.3 增补：切换网络后的完整快照。 */
export interface RelaySwitchResult {
  network: NetworkProfile;
  relay: RelayState;
  channel: Channel;
  members: Member[];
}

/** 1.5 增补：网络连通性测试结果（不登录信道）。 */
export interface NetworkTestResult {
  ok: boolean;
  latencyMs: number;
  message: string;
  tlsFingerprint: string;
}

/** 1.2 增补：加密备份导出结果（path 仅用于 UI 展示，不写日志）。 */
export interface BackupInfo {
  path: string;
  sizeBytes: number;
  createdAt: number;
  totalChunks: number;
}

/** 1.2 增补：剪贴板自动清除状态（不含剪贴板内容）。 */
export interface ClipboardState {
  pending: boolean;
  sensitive: boolean;
  clearAt: number | null;
}

/** 1.2 增补：截屏防护开关与平台能力。 */
export interface ScreenshotProtectionState {
  enabled: boolean;
  supported: boolean;
}

/** 1.2 增补：通知请求（不得包含消息正文或密钥）。 */
export interface NotifyRequest {
  title: string;
  body: string;
  channelId: string | null;
  /** 单聊对端 memberID；群聊为 null/缺省（旧宿主可省略）。 */
  peerId?: string | null;
  messageId: string | null;
}

/** 1.2 增补：通知实际通道。 */
export interface NotifyResult {
  shown: boolean;
  transport: 'native' | 'in-app' | 'none';
  reason: string | null;
}

/** 1.2 增补：通知总开关。 */
export interface NotificationSettings {
  enabled: boolean;
}

/** 2.6 增补：版本更新检查结果（不含令牌/下载地址）。 */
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
}

/** 2.6 增补：更新下载/安装进度事件。 */
export interface UpdateProgress {
  phase: 'downloading' | 'installing';
  downloaded: number;
  total: number;
  percent: number;
}

/** 2.7 增补：密文调试开关状态。 */
export interface CiphertextDebugState {
  enabled: boolean;
}

/** 2.7 增补：开启密文调试时，实时消息附带的发送/接收密文（Base64）。 */
export interface MessageDebug {
  channelId: string;
  messageId: string;
  senderId: string;
  peerId: string | null;
  direction: 'in' | 'out';
  ciphertext: string;
  ts: number;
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
  /** 1.2 增补：仅在 state 变化时触发。 */
  'transfer:state': Transfer;
  'relay:state': RelayState;
  'member:presence': { channelId: string; member: Member };
  'error:toast': AppError;
  /** 1.2 增补：剪贴板自动清除结果。 */
  'clipboard:cleared': { cleared: boolean; reason: 'timeout' | 'canceled' | 'content-changed' };
  /** 1.2 增补：原生通知不可用时的应用内降级。 */
  'notify:show': NotifyRequest;
  // 可选扩展（v1 可实现可不实现；实现则形状固定）
  'key:rotated': { channelId: string; keyId: string; epoch: number; reason?: number };
  'typing:update': { channelId: string; memberId: string; until: number };
  'read:update': { channelId: string; memberId: string; messageId: string; ts: number };
  'member:removed': { channelId: string; memberId: string; reason: 'removed' };
  'sas:state': ChannelSAS;
  /** 2.2 增补：宿主原生文件拖放回调转发的真实本地文件。 */
  'files:dropped': PickedFile[];
  /** 2.4 增补：迁移成功/空间位置变化后触发（payload 为当前空间目录设置）。 */
  'storage:changed': StorageSettings;
  /** 2.6 增补：更新安装包下载/安装进度。 */
  'update:progress': UpdateProgress;
  /** 2.7 增补：密文调试记录（仅调试开关开启时触发）。 */
  'message:debug': MessageDebug;
  /** 群聊发送回执：Ack 里的已入队接收成员列表。 */
  'message:receipt': { channelId: string; messageId: string; deliveredTo: string[]; status: number };
  /** 阅后即焚：到期销毁（群聊 peerId=null；单聊=对端 memberID）。 */
  'message:burned': { channelId: string; messageId: string; peerId: string | null };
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
  | 'SERVER_SHUTDOWN'
  /** 2.1 增补：本地 DTO 错误码（非线上 wire 码）——SAS 尚未收敛不可核对。 */
  | 'SAS_NOT_READY'
  /** 2.1 增补：本地 DTO 错误码——单聊目标不在线或公钥未同步。 */
  | 'TARGET_OFFLINE';

/** Go 侧 error 必须是 JSON AppError；前端 parseAppError 统一归一化（见 errors.ts）。 */
export interface AppError {
  code: ErrorCode;
  message: string;
  retryable: boolean;
  retryAfterMs: number | null;
}
