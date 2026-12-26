/**
 * 真实模式 CryHubBridge：本地加密 IndexedDB + 中继 WS 会话 + 文件传输引擎。
 */
import { normalizeNotificationSound } from '../utils/sound';
import {
  KindDirectText,
  KindFileChunk,
  KindFileCtrl,
  KindFileEnd,
  KindFileOffer,
  KindRead,
  KindRecall,
  KindText,
  MAX_FILE_BYTES,
  MAX_MESSAGE_BYTES,
  MOBILE_CAPABILITIES,
  base64Decode,
  base64Encode,
  blake3Bytes,
  blake3Hex,
  bytesToHex,
  channelId as deriveChannelId,
  dataAAD,
  dmKey,
  fingerprint,
  fromUtf8,
  hexToBytes,
  initCrypto,
  isValidChannelId,
  isValidMemberId,
  keyId as deriveKeyId,
  keyIdHex,
  memberId,
  msgKey,
  newChannelKey,
  newDataHeader,
  open,
  randomBytes,
  seal,
  shortFingerprint,
  signData,
  uuidString,
  uuidV7Bytes,
  utf8,
  verifyData,
  sas as computeSas,
  watermarkCode as deriveWatermarkCode,
  zeroize,
  type Bytes,
  type Identity,
} from '../core/crypto/index';
import {
  openChannelBundle,
  sealChannelBundle,
  type ChannelExportBundle,
} from '../core/crypto/invite';
import {
  decryptChatText,
  encryptChatText,
  generateChatRSAKeyPair,
  isChatEnvelope,
} from '../core/crypto/rsa';
import { decodeTextBody, encodeTextBody, marshalReceipt, parseReceipt } from '../core/protocol/frames';
import { WireError, WIRE_CODE, wireCodeName } from '../core/protocol/errors';
import type { DataFrame } from '../core/protocol/relayProto';
import {
  RelaySession,
  type RelayConnState,
  relayWsUrl,
  defaultSocketFactory,
  type SocketFactory,
  type SocketLike,
} from '../core/net/index';
import { TransferEngine, type TransferChannelContext, type TransferRecord } from '../core/transfer/engine';
import { classifyPreview, buildPreviewFromBytes, previewKindOf } from '../utils/preview';
import {
  MetaStorage,
  SpaceStorage,
  DEFAULT_SPACE_ID,
  createVaultHeadForMasterKey,
  defaultSettings,
  deriveVaultKeys,
  rewrapVaultHead,
  unlockVaultHead,
  type SpaceSettingsRecord,
  type VaultHeadRecord,
  type VaultKeys,
} from '../core/storage/index';
import { PersonalFileStore, PersonalError } from '../core/personal/personal';
import { searchMessages } from '../core/search/search';
import {
  checkForUpdate,
  parseUpdateRepo,
  withAccessToken,
  UPDATE_MESSAGES,
  type UpdateCheckResult,
} from '../core/update/update';
import { sealBackup, openBackup, BackupError, type BackupDump } from '../core/backup/backup';
import { UPDATE_CONFIG } from '../config/update';
import { createDefaultPlatform, sanitizeFileName, type PlatformAdapter } from '../net/platform';
import type {
  AppInfo,
  AppError,
  Attachment,
  AutoLockMinutes,
  BackupInfo,
  Bootstrap,
  Channel,
  ChannelSAS,
  CryHubBridge,
  GlobalAttachment,
  InviteExport,
  Language,
  LanguageState,
  Member,
  Message,
  FailedMessage,
  MessageHit,
  NotificationSettings,
  NotificationSoundId,
  MessagePage,
  MessageState,
  NetworkProfile,
  NetworkProfileInput,
  NetworkTestResult,
  PickedFile,
  PreviewCacheCleanup,
  RelayState,
  RelaySwitchResult,
  SASState,
  SpaceInfo,
  Transfer,
  TransferState,
  UploadFileInput,
  VaultState,
} from './types';
import { CONTRACT_VERSION } from './types';
import { BridgeError, codeNameOf, parseAppError, toBridgeError } from './errors';
import { InMemoryEventBus } from './events';

export interface RealBridgeOptions {
  platform?: PlatformAdapter;
  socketFactory?: SocketFactory;
  fetchImpl?: typeof fetch;
  indexedDBFactory?: IDBFactory;
  dbPrefix?: string;
  now?: () => number;
  /** 测试可调低 Argon2 参数（生产默认 64MiB/3/2）。 */
  argon?: { memoryKiB: number; time: number; threads: number };
  autoConnect?: boolean;
}

interface ChannelRecord {
  id: string;
  name: string;
  role: 'owner' | 'member';
  keyId: number;
  channelKey: string;
  joinKey: string;
  chatPrivatePem: string;
  chatPublicPem: string;
  ownerFingerprint: string;
  networkId: string;
  createdAt: number;
  muted: boolean;
  archived: boolean;
  /** 信道水印开关（缺省/旧记录视为 true）。 */
  watermarkEnabled?: boolean;
}

interface StoredMember {
  id: string;
  edPub: string;
  xPub: string;
  status: number;
  terminalType: string;
  /** 对端在 Hello/Roster 上报的展示昵称（缺省时界面回退短指纹）。 */
  displayName?: string;
  joinedAt: number;
  lastSeen: number | null;
}

interface StoredSasState {
  state: SASState;
  code: string;
  verifiedAt: number | null;
  keyId: string;
}

const APP_VERSION = '0.1.0';
const RELAY_STATES: readonly RelayConnState[] = ['disconnected', 'connecting', 'handshaking', 'active', 'backoff'];

function isRelayState(v: string): v is RelayConnState {
  return (RELAY_STATES as readonly string[]).includes(v);
}

function cleanName(raw: string, field: string, max = 64): string {
  const name = (raw ?? '').trim();
  if (!name) throw new BridgeError('INTERNAL', `${field}不能为空`);
  if (name.length > max) throw new BridgeError('INTERNAL', `${field}过长`);
  return name;
}

function shortId(id: string): string {
  return (id ?? '').slice(0, 8).toUpperCase();
}

/** 默认 gRPC（桌面端）端口与相邻的 WebSocket（移动端）网关端口。 */
export const DEFAULT_GRPC_PORT = 9443;
export const DEFAULT_WS_PORT = 9444;

/** 推导缺省 WS 端口：9443 → 9444，其余取相邻端口（+1）。 */
export function defaultWsPortFor(grpcPort: number): number {
  const port = Number(grpcPort);
  if (!Number.isInteger(port) || port < 1 || port > 65535) return DEFAULT_WS_PORT;
  if (port === DEFAULT_GRPC_PORT) return DEFAULT_WS_PORT;
  return port < 65535 ? port + 1 : DEFAULT_WS_PORT;
}

/** 取一条网络配置实际应使用的 WS 网关端口（而后端统一保证 wsPort 有值）。 */
export function effectiveWsPort(net: { port: number; wsPort?: number }): number {
  const ws = Number(net.wsPort);
  if (Number.isInteger(ws) && ws >= 1 && ws <= 65535) return ws;
  return defaultWsPortFor(net.port);
}

/**
 * 移动端导入信道包时的双端口解析：network.port 是桌面 gRPC 端口、network.wsPort 是移动 WS 网关端口。
 * 新版导出包两个端口齐全直接沿用；旧包缺 wsPort 时按约定推导（默认 9443 → 9444，其余 gRPC+1）。
 */
export function resolveMobileImportPorts(net: { port: number; wsPort?: number }): { port: number; wsPort: number } {
  const rawPort = Number(net.port);
  const grpcPort = Number.isInteger(rawPort) && rawPort >= 1 && rawPort <= 65535 ? rawPort : DEFAULT_GRPC_PORT;
  return { port: grpcPort, wsPort: effectiveWsPort({ port: grpcPort, wsPort: net.wsPort }) };
}

/** 兼容旧导出：返回移动端导入后应使用的 WS 端口。 */
export function resolveMobileImportPort(net: { port: number; wsPort?: number }): number {
  return resolveMobileImportPorts(net).wsPort;
}

const OUTBOX_TIMEOUT_MS = 72 * 3600 * 1000;
const OUTBOX_TICK_MS = 1500;
/** 待发送消息两次重复发送的最小间隔（≥30 秒，避免频繁请求）。 */
const OUTBOX_RETRY_MS = 30 * 1000;

/** 消息本地时间：优先本机收发时间，旧数据/合成记录回退 ts。 */
export function messageLocalTs(m: { ts: number; localTs?: number }): number {
  return m.localTs && m.localTs > 0 ? m.localTs : m.ts;
}

/** 生成默认昵称：匿名用户 + 4 位随机数字（首次设置界面预填，可手动修改）。 */
function randomDefaultNickname(): string {
  const bytes = randomBytes(2);
  const n = (((bytes[0] ?? 0) << 8) | (bytes[1] ?? 0)) % 10000;
  return `匿名用户${String(n).padStart(4, '0')}`;
}

/** 清洗对端 Roster 上报昵称：去控制字符，最长 32 字符。 */
function sanitizeRemoteNickname(raw: string | undefined | null): string {
  let value = (raw ?? '').replace(/[\u0000-\u001f\u007f]/g, '').trim();
  const chars = Array.from(value);
  if (chars.length > 32) value = chars.slice(0, 32).join('');
  return value.trim();
}

/** 解析服务端 Ack.detail 中的逗号分隔成员 ID（16 hex），去重保序。 */
export function parseReceiptMembers(detail: string): string[] {
  const raw = (detail ?? '').trim();
  if (!raw) return [];
  const seen = new Set<string>();
  const out: string[] = [];
  for (const part of raw.split(',')) {
    const id = part.trim().toLowerCase();
    if (!/^[0-9a-f]{16}$/.test(id) || seen.has(id)) continue;
    seen.add(id);
    out.push(id);
  }
  return out;
}

/** 迁移旧版移动端已保存的网络记录：旧记录只有 port（含义为 WS 端口），拆分出 gRPC 端口与 wsPort。 */
function migrateStoredNetwork(raw: NetworkProfile): { network: NetworkProfile; changed: boolean } {
  const oldPort = Number(raw.port);
  const rawWs = Number((raw as NetworkProfile & { wsPort?: unknown }).wsPort);
  const hasWs = Number.isInteger(rawWs) && rawWs >= 1 && rawWs <= 65535;
  if (hasWs) {
    const portOk = Number.isInteger(oldPort) && oldPort >= 1 && oldPort <= 65535;
    if (portOk) return { network: { ...raw, port: oldPort, wsPort: rawWs }, changed: false };
    return { network: { ...raw, port: DEFAULT_GRPC_PORT, wsPort: rawWs }, changed: true };
  }
  const legacyWs = Number.isInteger(oldPort) && oldPort >= 1 && oldPort <= 65535 ? oldPort : DEFAULT_WS_PORT;
  const wsPort = legacyWs === DEFAULT_GRPC_PORT ? DEFAULT_WS_PORT : legacyWs;
  const port = legacyWs === DEFAULT_GRPC_PORT
    ? DEFAULT_GRPC_PORT
    : legacyWs > 1
      ? legacyWs - 1
      : DEFAULT_GRPC_PORT;
  return { network: { ...raw, port, wsPort }, changed: true };
}

export class RealBridge implements CryHubBridge {
  private readonly platform: PlatformAdapter;
  private readonly socketFactory: SocketFactory;
  private readonly fetchImpl: typeof fetch | undefined;
  private readonly idbFactory: IDBFactory | undefined;
  private readonly dbPrefix: string;
  private readonly now: () => number;
  private readonly argonOverride: { memoryKiB: number; time: number; threads: number } | null;
  private readonly autoConnect: boolean;

  private readonly meta: MetaStorage;
  private readonly bus = new InMemoryEventBus();
  private readonly ready: Promise<void>;

  private spaceId: string = DEFAULT_SPACE_ID;
  private spaceName = '默认空间';
  private state: 'uninitialized' | 'locked' | 'unlocking' | 'unlocked' | 'error' = 'uninitialized';
  private lastError: AppError | null = null;
  private head: VaultHeadRecord | null = null;
  private keys: VaultKeys | null = null;
  private space: SpaceStorage | null = null;
  private settings: SpaceSettingsRecord = defaultSettings();
  private passwordHint = '';
  private deviceIdB64 = '';
  private autoLockTimer: ReturnType<typeof setTimeout> | null = null;
  /** 空闲自动锁屏：界面隐藏但中继连接、会话与密钥保持可用，解锁无需重连。 */
  private softLocked = false;

  private channelRecords: ChannelRecord[] = [];
  private networks: NetworkProfile[] = [];
  private activeNetworkId = '';
  private readonly sessions = new Map<string, RelaySession>();
  private readonly joined = new Set<string>();
  private readonly rawMembers = new Map<string, Map<string, StoredMember>>();
  private readonly sasStates = new Map<string, StoredSasState>();
  private readonly unreadGroup = new Map<string, number>();
  private readonly unreadDm = new Map<string, Record<string, number>>();
  private readonly lastMsg = new Map<string, Message>();
  private readonly relayInfo = new Map<string, { state: RelayConnState; since: number; attempt: number; nextRetryMs: number; error: AppError | null }>();
  private primaryChannelId = '';

  private engine: TransferEngine | null = null;
  private personal: PersonalFileStore | null = null;
  private readonly transferStates = new Map<string, TransferState>();
  private readonly pendingOutgoing = new Map<string, { channelId: string; peerId: string | null; messageId: string }>();
  private readonly burnTimers = new Map<string, ReturnType<typeof setTimeout>>();
  private readonly burnInFlight = new Set<string>();
  private readonly stagedFiles = new Map<string, PickedFile>();
  private recentFilesList: PickedFile[] = [];
  private outboxTimer: ReturnType<typeof setInterval> | null = null;
  private outboxKickTimer: ReturnType<typeof setTimeout> | null = null;
  private outboxBusy = false;

  private clipboardTimer: ReturnType<typeof setTimeout> | null = null;
  private clipboard: { pending: boolean; sensitive: boolean; clearAt: number | null; digest: string | null } = {
    pending: false,
    sensitive: false,
    clearAt: null,
    digest: null,
  };

  private pendingUpdate: { result: UpdateCheckResult; infoToken: string } | null = null;
  private updateBusy = false;

  constructor(options: RealBridgeOptions = {}) {
    this.platform = options.platform ?? createDefaultPlatform();
    this.socketFactory = options.socketFactory ?? defaultSocketFactory;
    this.fetchImpl = options.fetchImpl;
    this.idbFactory = options.indexedDBFactory;
    this.dbPrefix = options.dbPrefix ?? 'cryhub-mobile';
    this.now = options.now ?? (() => Date.now());
    this.argonOverride = options.argon ?? null;
    this.autoConnect = options.autoConnect ?? true;
    this.meta = new MetaStorage(this.idbFactory, options.dbPrefix ? `${options.dbPrefix}-meta` : undefined);
    this.ready = this.init();
    this.wireApis();
    if (typeof document !== 'undefined' && typeof document.addEventListener === 'function') {
      document.addEventListener('visibilitychange', () => {
        if (document.visibilityState === 'visible' && this.state === 'unlocked') {
          void this.sweepExpiredBurns();
        }
      });
    }
  }

  /* ------------------------------------------------------------------ */
  /* 公共 CryHubBridge 门面（字段在 wireApis 中绑定）                        */
  /* ------------------------------------------------------------------ */

  app!: CryHubBridge['app'];
  vault!: CryHubBridge['vault'];
  channels!: CryHubBridge['channels'];
  messages!: CryHubBridge['messages'];
  transfers!: CryHubBridge['transfers'];
  relay!: CryHubBridge['relay'];
  system!: CryHubBridge['system'];
  personalFiles!: CryHubBridge['personalFiles'];
  events: CryHubBridge['events'] = this.bus;

  private wireApis(): void {
    this.app = {
      info: () => this.appInfo(),
      bootstrap: () => this.bootstrap(),
    };
    this.vault = {
      status: () => this.vaultStatus(),
      create: (password, hint) => this.vaultCreate(password, hint, { nickname: '', chatDir: '', filesDir: '' }),
      createWithOptions: (password, hint, options) => this.vaultCreate(password, hint, options),
      setupDefaults: async () => this.setupDefaults(),
      storageSettings: async () => this.storageSettings(),
      migrateStorage: async () => this.migrateStorage(),
      unlock: (password) => this.vaultUnlock(password),
      lock: () => this.vaultLock(),
      changePassword: (oldPassword, newPassword) => this.vaultChangePassword(oldPassword, newPassword),
      setAutoLock: (minutes) => this.vaultSetAutoLock(minutes),
      exportBackup: (destPath) => this.vaultExportBackup(destPath),
      importBackup: (path, password) => this.vaultImportBackup(path, password),
      exportBackupText: () => this.exportBackupText(),
      importBackupText: (password, text) => this.importBackupText(password, text),
      listSpaces: async () => this.listSpaces(),
      createSpace: (name) => this.createSpace(name),
      switchSpace: (id) => this.switchSpace(id),
    };
    this.channels = {
      list: async () => this.channelList(),
      create: (name, networkId, options) => this.channelCreate(name, networkId, options),
      generateRSAKeys: () => this.channelGenerateRSAKeys(),
      importInvite: (invite) => this.channelImportInvite(invite),
      leave: (channelId) => this.channelLeave(channelId),
      members: (channelId) => this.channelMembers(channelId),
      rotateKey: (channelId) => this.channelRotateKey(channelId),
      rename: (channelId, name) => this.channelRename(channelId, name),
      removeMember: (channelId, memberIdValue) => this.channelRemoveMember(channelId, memberIdValue),
      sas: (channelId) => this.channelSas(channelId),
      verifySas: (channelId, code) => this.channelVerifySas(channelId, code),
      exportInvite: (channelId) => this.channelExportInvite(channelId),
      exportInviteFile: (channelId, destPath) => this.channelExportInviteFile(channelId, destPath),
      setWatermark: (channelId, enabled) => this.channelSetWatermark(channelId, enabled),
    };
    this.messages = {
      history: (channelId, before, limit) => this.messageHistory(channelId, null, before, limit),
      send: (channelId, text, replyTo) => this.messageSend(channelId, text, replyTo),
      sendEphemeral: (channelId, text, replyTo, ttlSec) => this.messageSend(channelId, text, replyTo, ttlSec, true),
      recall: (channelId, messageId) => this.messageRecall(channelId, messageId),
      markRead: (channelId, messageId) => this.messageMarkRead(channelId, messageId),
      search: (query, limit) => this.messageSearch(query, limit),
      searchInConversation: (channelId, peerId, query, limit) => this.messageSearchInConversation(channelId, peerId, query, limit),
      dmHistory: (channelId, peerId, before, limit) => this.messageHistory(channelId, peerId, before, limit),
      sendDirect: (channelId, targetId, text, replyTo) => this.messageSendDirect(channelId, targetId, text, replyTo),
      sendDirectEphemeral: (channelId, targetId, text, replyTo, ttlSec) =>
        this.messageSendDirect(channelId, targetId, text, replyTo, ttlSec, true),
      failed: () => this.messagesFailed(),
      deleteFailed: (channelId, messageId) => this.messageDeleteFailed(channelId, messageId),
      clearFailed: () => this.messagesClearFailed(),
    };
    this.transfers = {
      send: (channelId, paths) => this.transferSend(channelId, paths, null),
      list: (channelId) => this.transferList(channelId),
      accept: (transferId) => this.transferAction('accept', transferId),
      reject: (transferId) => this.transferAction('reject', transferId),
      cancel: (transferId) => this.transferAction('cancel', transferId),
      saveAs: (transferId, destPath) => this.transferSaveAs(transferId, destPath),
      forward: (transferId, targetChannelId, targetPeerId) => this.transferForward(transferId, targetChannelId, targetPeerId ?? null),
      sendDirect: (channelId, peerId, paths) => this.transferSend(channelId, paths, peerId),
      sendUploads: (channelId, files, peerId) => this.transferSendUploads(channelId, files, peerId ?? null),
      attachments: (channelId, peerId) => this.transferAttachments(channelId, peerId),
      allAttachments: async () => this.transferAllAttachments(),
      previewContent: (transferId) => this.transferPreviewContent(transferId),
      openLocal: async () => {
        throw new BridgeError('INTERNAL', '移动端不支持调用本地应用打开文件，请使用在线预览');
      },
      cleanupPreviewCache: async (olderThanMs) => this.cleanupPreviewCache(olderThanMs ?? null),
    };
    this.relay = {
      status: async () => this.relayStatus(),
      reconnect: () => this.relayReconnect(),
      networks: async () => this.listNetworks(),
      upsertNetwork: (profile) => this.upsertNetwork(profile),
      removeNetwork: (id) => this.removeNetwork(id),
      switchNetwork: (id) => this.switchNetwork(id),
      testNetwork: (profile) => this.testNetwork(profile),
    };
    this.system = {
      clipboardCopy: (text, sensitive) => this.clipboardCopy(text, sensitive),
      clipboardCancel: async () => this.clipboardCancel(),
      clipboardState: async () => this.clipboardState(),
      screenshotProtection: async () => this.screenshotState(),
      setScreenshotProtection: (enabled) => this.setScreenshotProtection(enabled),
      notify: (request) => this.notify(request),
      notifications: async () => ({
        enabled: this.settings.notificationsEnabled,
        sound: normalizeNotificationSound((this.settings as { notificationSound?: string }).notificationSound),
      }),
      setNotificationsEnabled: (enabled) => this.setNotificationsEnabled(enabled),
      setNotificationSound: (sound) => this.setNotificationSound(sound),
      language: async () => ({ language: this.settings.language }),
      setLanguage: (language) => this.setLanguage(language),
      pickFiles: () => this.pickFiles(),
      pickImages: () => this.pickImages(),
      recentFiles: () => this.recentFiles(),
      pickSaveFile: (defaultName) => this.platform.pickSaveFile(defaultName),
      pickDirectory: (initialDir) => this.platform.pickDirectory(initialDir),
      profile: async () => this.profile(),
      setProfile: (nickname) => this.setProfile(nickname),
      setChannelNickname: (channelId, nickname) => this.setChannelNickname(channelId, nickname),
      checkUpdate: () => this.checkUpdate(),
      downloadUpdate: () => this.downloadUpdate(),
      debugCiphertext: async () => ({ enabled: this.settings.debugCiphertext }),
      setDebugCiphertext: (enabled) => this.setDebugCiphertext(enabled),
      autoReceiveLimit: async () => ({ maxBytes: this.autoReceiveMaxBytes() }),
      setAutoReceiveLimit: (maxBytes) => this.setAutoReceiveLimit(maxBytes),
    };
    this.personalFiles = {
      dirs: async () => (await this.requirePersonal()).dirs(),
      createDir: (name, parentId) => this.personalCall((p) => p.createDir(name, parentId)),
      renameDir: (dirId, name) => this.personalCall((p) => p.renameDir(dirId, name)),
      moveDir: (dirId, parentId) => this.personalCall((p) => p.moveDir(dirId, parentId)),
      deleteDir: (dirId, recursive) => this.personalCall((p) => p.deleteDir(dirId, recursive)),
      listFiles: (dirId) => this.personalCall((p) => p.listFiles(dirId)),
      uploadFiles: (dirId, paths) => this.personalUpload(dirId, paths),
      renameFile: (fileId, name) => this.personalCall((p) => p.renameFile(fileId, name)),
      moveFile: (fileId, dirId) => this.personalCall((p) => p.moveFile(fileId, dirId)),
      deleteFile: (fileId) => this.personalCall((p) => p.deleteFile(fileId)),
      previewFile: (fileId) => this.personalCall((p) => p.previewFile(fileId)),
      importAttachment: (transferId, dirId) => this.personalImportAttachment(transferId, dirId),
      uploadBytes: (dirId, files) => this.personalUploadBytes(dirId, files),
    };
  }

  /* ------------------------------------------------------------------ */
  /* 初始化 / 错误映射 / 状态                                             */
  /* ------------------------------------------------------------------ */

  private async init(): Promise<void> {
    await initCrypto();
    await this.meta.init();
    const def = await this.meta.ensureDefaultSpace(this.now());
    const activeId = await this.meta.getActiveSpaceId();
    this.spaceId = activeId || def.id;
    await this.loadSpaceMeta();
  }

  private async loadSpaceMeta(): Promise<void> {
    const space = (await this.meta.getSpace(this.spaceId)) ?? (await this.meta.ensureDefaultSpace(this.now()));
    this.spaceName = space.name;
    this.head = (await this.meta.getVaultHead(this.spaceId)) ?? null;
    this.passwordHint = await this.meta.getHint(this.spaceId);
    this.settings = await this.meta.getSettings(this.spaceId);
    this.state = this.head ? 'locked' : 'uninitialized';
    this.lastError = null;
  }

  private mapError(err: unknown): BridgeError {
    if (err instanceof BridgeError) return err;
    if (err instanceof WireError) {
      const name = wireCodeName(err.code) ?? 'INTERNAL';
      return new BridgeError(name, err.message || name, { retryAfterMs: err.retryAfterMs || null });
    }
    if (err instanceof PersonalError) {
      return new BridgeError('INTERNAL', err.message);
    }
    if (err instanceof BackupError) {
      return new BridgeError('INTERNAL', err.message);
    }
    const normalized = parseAppError(err);
    return new BridgeError(normalized.code, normalized.message, {
      retryable: normalized.retryable,
      retryAfterMs: normalized.retryAfterMs,
    });
  }

  private async guard<T>(fn: () => Promise<T>): Promise<T> {
    await this.ready;
    try {
      return await fn();
    } catch (err) {
      throw this.mapError(err);
    }
  }

  private requireUnlocked(): { space: SpaceStorage; keys: VaultKeys; spaceId: string } {
    if (this.state !== 'unlocked' || !this.space || !this.keys) {
      throw new BridgeError('INTERNAL', '保险库已锁定');
    }
    return { space: this.space, keys: this.keys, spaceId: this.spaceId };
  }

  private selfMemberIdHex(): string {
    if (!this.keys) return '';
    return bytesToHex(memberId(this.keys.identity.ed25519Pub));
  }

  private selfDisplayName(channelId?: string): string {
    if (channelId) {
      const override = this.settings.channelNicknames[channelId.toUpperCase()];
      if (override && override.trim()) return override.trim();
    }
    const nick = (this.settings.nickname ?? '').trim();
    return nick || '我';
  }

  private touch(): void {
    if (this.state !== 'unlocked' || this.softLocked) return;
    this.armAutoLock();
  }

  private armAutoLock(): void {
    if (this.autoLockTimer) clearTimeout(this.autoLockTimer);
    const minutes = this.settings.autoLockMinutes;
    if (!Number.isFinite(minutes) || minutes <= 0) return;
    this.autoLockTimer = setTimeout(() => {
      this.autoLockTimer = null;
      void this.vaultSoftLock();
    }, minutes * 60_000);
  }

  /** 空闲自动锁屏：不清会话/密钥/数据，继续在线接收消息与提醒；解锁只需重新校验密码。 */
  private async vaultSoftLock(): Promise<void> {
    if (this.state !== 'unlocked' || this.softLocked) return;
    this.softLocked = true;
    this.emitVaultState();
  }

  private vaultStateDTO(): VaultState {
    return {
      state: this.state,
      autoLockMinutes: (this.settings.autoLockMinutes as AutoLockMinutes) ?? 5,
      vaultVersion: this.head?.version ?? 1,
      lastError: this.lastError,
      spaceId: this.spaceId,
      spaceName: this.spaceName,
      passwordHint: this.passwordHint,
      softLocked: this.softLocked,
    };
  }

  private emitVaultState(): void {
    this.bus.emit('vault:state', this.vaultStateDTO());
  }

  /* ------------------------------------------------------------------ */
  /* App / Vault / Spaces                                                */
  /* ------------------------------------------------------------------ */

  private async appInfo(): Promise<AppInfo> {
    return this.guard(async () => ({
      version: APP_VERSION,
      contractVersion: CONTRACT_VERSION,
      platform: this.platform.platform === 'android' ? 'android' : this.platform.platform === 'ios' ? 'ios' : 'h5',
      wailsVersion: 'mobile',
    }));
  }

  private async bootstrap(): Promise<Bootstrap> {
    return this.guard(async () => {
      const channels = this.state === 'unlocked' ? await this.channelList() : [];
      const networks = this.state === 'unlocked' ? this.networks.map((n) => this.networkDTO(n)) : [];
      return {
        vault: this.vaultStateDTO(),
        channels,
        relay: this.relaySnapshot(),
        networks,
        activeNetworkId: this.activeNetworkId,
        language: this.settings.language,
      };
    });
  }

  private async vaultStatus(): Promise<VaultState> {
    return this.guard(async () => this.vaultStateDTO());
  }

  private async vaultCreate(
    password: string,
    hint: string,
    options: { nickname: string; chatDir: string; filesDir: string },
  ): Promise<VaultState> {
    return this.guard(async () => {
      if (!password) throw new BridgeError('INTERNAL', '密码不能为空');
      if (this.head) throw new BridgeError('INTERNAL', '保险库已初始化');
      const cleanHint = (hint ?? '').trim();
      if (!cleanHint) throw new BridgeError('INTERNAL', '必须填写密码提示词');
      if (cleanHint.length > 120) throw new BridgeError('INTERNAL', '密码提示词最多 120 字符');
      const nickname = (options.nickname ?? '').trim();
      if (nickname.length > 32 || /[\u0000-\u001f\u007f]/.test(nickname)) {
        throw new BridgeError('INTERNAL', '昵称最多 32 字符且不得包含控制字符');
      }
      const argon = this.argonOverride ?? { memoryKiB: 64 * 1024, time: 3, threads: 2 };
      const masterKey = randomBytes(32);
      const salt = randomBytes(32);
      const head = await createVaultHeadForMasterKey(masterKey, password, this.spaceId, {
        argon,
        createdAt: this.now(),
        salt,
      });
      const keys = deriveVaultKeys(masterKey);
      await this.meta.putVaultHead(this.spaceId, head);
      await this.meta.setHint(this.spaceId, cleanHint);
      const spaceRec = await this.meta.getSpace(this.spaceId);
      if (spaceRec && !spaceRec.initialized) {
        await this.meta.putSpace({ ...spaceRec, initialized: true });
      }
      if (nickname) {
        await this.meta.setSettings(this.spaceId, { nickname });
      }
      this.head = head;
      this.keys = keys;
      this.passwordHint = cleanHint;
      this.space = await SpaceStorage.open(this.spaceId, { storeKey: keys.storeKey, blobKey: keys.blobKey }, {
        factory: this.idbFactory,
        dbPrefix: this.dbPrefix,
      });
      this.settings = await this.meta.getSettings(this.spaceId);
      // 初始化空间基础 kv。
      this.deviceIdB64 = base64Encode(randomBytes(16));
      await this.space.kvSet('deviceId', this.deviceIdB64);
      await this.space.kvSet('networks', []);
      await this.space.kvSet('channels', []);
      await this.space.kvSet('activeNetworkId', '');
      await this.loadWorkspace();
      this.state = 'unlocked';
      this.lastError = null;
      this.armAutoLock();
      this.emitVaultState();
      this.startAutoConnections();
      return this.vaultStateDTO();
    });
  }

  private async vaultUnlock(password: string): Promise<VaultState> {
    return this.guard(async () => {
      if (!this.head) throw new BridgeError('INTERNAL', '保险库尚未初始化');
      if (this.state === 'unlocked' && !this.softLocked) return this.vaultStateDTO();
      if (!password) throw new BridgeError('INTERNAL', '请输入密码');
      // 自动锁屏解除：只校验密码，沿用现有会话与密钥，无需重新连接中继。
      if (this.state === 'unlocked' && this.softLocked) {
        const verified = await unlockVaultHead(this.head, password, this.spaceId);
        zeroize(verified.masterKey);
        zeroize(verified.storeKey);
        zeroize(verified.blobKey);
        zeroize(verified.backupKey);
        zeroize(verified.identity.ed25519Priv);
        zeroize(verified.identity.x25519Priv);
        this.softLocked = false;
        this.lastError = null;
        this.armAutoLock();
        this.emitVaultState();
        return this.vaultStateDTO();
      }
      this.state = 'unlocking';
      this.lastError = null;
      this.emitVaultState();
      try {
        const keys = await unlockVaultHead(this.head, password, this.spaceId);
        const space = await SpaceStorage.open(this.spaceId, { storeKey: keys.storeKey, blobKey: keys.blobKey }, {
          factory: this.idbFactory,
          dbPrefix: this.dbPrefix,
        });
        this.keys = keys;
        this.space = space;
        this.settings = await this.meta.getSettings(this.spaceId);
        this.state = 'unlocked';
        this.softLocked = false;
        await this.loadWorkspace();
        this.lastError = null;
        this.armAutoLock();
        this.emitVaultState();
        this.startAutoConnections();
        return this.vaultStateDTO();
      } catch (err) {
        this.state = 'locked';
        const mapped = this.mapError(
          err instanceof Error && !(err instanceof WireError) ? err : err,
        );
        this.lastError = { ...mapped.toJSON(), message: err instanceof Error && err.name === 'VaultError' && (err as { code?: string }).code === 'INVALID_PASSWORD' ? '密码错误' : mapped.message };
        this.emitVaultState();
        throw this.lastError;
      }
    });
  }

  private async vaultLock(): Promise<void> {
    await this.ready;
    if (this.autoLockTimer) {
      clearTimeout(this.autoLockTimer);
      this.autoLockTimer = null;
    }
    this.clipboardCancelSync();
    this.stopOutboxWorker();
    for (const [, sess] of this.sessions) {
      try {
        sess.stop({ leave: true });
        sess.destroy();
      } catch {
        // ignore
      }
    }
    this.sessions.clear();
    this.joined.clear();
    this.rawMembers.clear();
    this.sasStates.clear();
    this.unreadGroup.clear();
    this.unreadDm.clear();
    this.lastMsg.clear();
    this.relayInfo.clear();
    this.transferStates.clear();
    this.pendingOutgoing.clear();
    this.clearBurnTimers();
    this.stagedFiles.clear();
    this.recentFilesList = [];
    this.channelRecords = [];
    this.networks = [];
    this.activeNetworkId = '';
    this.primaryChannelId = '';
    if (this.engine) {
      this.engine = null;
    }
    this.personal = null;
    try {
      this.space?.close();
    } catch {
      // ignore
    }
    this.space = null;
    if (this.keys) {
      zeroize(this.keys.masterKey);
      zeroize(this.keys.storeKey);
      zeroize(this.keys.blobKey);
      zeroize(this.keys.backupKey);
      zeroize(this.keys.identity.ed25519Priv);
      zeroize(this.keys.identity.x25519Priv);
    }
    this.keys = null;
    this.state = this.head ? 'locked' : 'uninitialized';
    this.softLocked = false;
    this.lastError = null;
    this.emitVaultState();
  }

  private async vaultChangePassword(oldPassword: string, newPassword: string): Promise<void> {
    return this.guard(async () => {
      const { keys } = this.requireUnlocked();
      if (!this.head) throw new BridgeError('INTERNAL', '保险库尚未初始化');
      if (!newPassword) throw new BridgeError('INTERNAL', '新密码不能为空');
      // 校验旧密码（重新派生 KEK 并解包，确保旧密码正确）。
      try {
        const verify = await unlockVaultHead(this.head, oldPassword, this.spaceId);
        zeroize(verify.masterKey);
        zeroize(verify.storeKey);
        zeroize(verify.blobKey);
        zeroize(verify.backupKey);
      } catch {
        throw new BridgeError('INTERNAL', '原密码错误');
      }
      const argon = this.argonOverride ?? this.head.argon;
      const nextHead = await rewrapVaultHead(this.head, keys.masterKey, newPassword, this.spaceId, {
        argon,
        salt: randomBytes(32),
      });
      await this.meta.putVaultHead(this.spaceId, nextHead);
      this.head = nextHead;
      this.touch();
    });
  }

  private async vaultSetAutoLock(minutes: AutoLockMinutes): Promise<VaultState> {
    return this.guard(async () => {
      if (![1, 5, 10, 30].includes(minutes)) throw new BridgeError('INTERNAL', '自动锁定时间无效');
      this.settings = await this.meta.setSettings(this.spaceId, { autoLockMinutes: minutes });
      this.touch();
      return this.vaultStateDTO();
    });
  }

  private spaceDirs(spaceId: string): { chatDir: string; filesDir: string } {
    return { chatDir: `app://spaces/${spaceId}/data`, filesDir: `app://spaces/${spaceId}/files` };
  }

  private async setupDefaults(): Promise<{ chatDir: string; filesDir: string; nickname: string }> {
    await this.ready;
    const d = this.spaceDirs(this.spaceId);
    return { ...d, nickname: randomDefaultNickname() };
  }

  private async storageSettings(): Promise<import('./types').StorageSettings> {
    return this.guard(async () => {
      this.requireUnlocked();
      const d = this.spaceDirs(this.spaceId);
      return {
        spaceId: this.spaceId,
        spaceName: this.spaceName,
        chatDir: d.chatDir,
        filesDir: d.filesDir,
        defaultChatDir: d.chatDir,
        defaultFilesDir: d.filesDir,
        retained: [],
      };
    });
  }

  private async migrateStorage(): Promise<import('./types').StorageMigrationResult> {
    return this.guard(async () => {
      this.requireUnlocked();
      const d = this.spaceDirs(this.spaceId);
      return {
        chatDir: d.chatDir,
        filesDir: d.filesDir,
        chatMigrated: false,
        filesMigrated: false,
        migratedBlobs: 0,
        migratedBytes: 0,
        retained: [],
        warnings: ['移动端使用 IndexedDB 本地加密存储，无需目录迁移'],
      };
    });
  }

  private async listSpaces(): Promise<SpaceInfo[]> {
    return this.guard(async () => {
      const list = await this.meta.listSpaces();
      return list.map((s) => ({
        id: s.id,
        name: s.name,
        initialized: s.initialized,
        active: s.id === this.spaceId,
        createdAt: s.createdAt,
      }));
    });
  }

  private async createSpace(name: string): Promise<VaultState> {
    return this.guard(async () => {
      if (this.state === 'unlocked') throw new BridgeError('INTERNAL', '请先锁定保险库再管理数据空间');
      const clean = cleanName(name, '空间名称', 32);
      const id = `s${bytesToHex(randomBytes(6))}`;
      const rec = { id, name: clean, initialized: false, active: false, createdAt: this.now() };
      await this.meta.putSpace(rec);
      await this.meta.setActiveSpaceId(id);
      this.spaceId = id;
      this.spaceName = clean;
      this.head = null;
      this.passwordHint = '';
      this.settings = defaultSettings();
      this.state = 'uninitialized';
      this.lastError = null;
      this.emitVaultState();
      return this.vaultStateDTO();
    });
  }

  private async switchSpace(id: string): Promise<VaultState> {
    return this.guard(async () => {
      if (this.state === 'unlocked' || this.state === 'unlocking') {
        throw new BridgeError('INTERNAL', '请先锁定保险库再切换数据空间');
      }
      const rec = await this.meta.getSpace(id);
      if (!rec) throw new BridgeError('INTERNAL', '数据空间不存在');
      const oldId = this.spaceId;
      const oldName = this.spaceName;
      const oldHead = this.head;
      const oldHint = this.passwordHint;
      const oldSettings = this.settings;
      try {
        await this.meta.setActiveSpaceId(id);
        this.spaceId = id;
        await this.loadSpaceMeta();
        this.lastError = null;
        this.emitVaultState();
        return this.vaultStateDTO();
      } catch (err) {
        // 失败保持当前空间不变
        await this.meta.setActiveSpaceId(oldId).catch(() => undefined);
        this.spaceId = oldId;
        this.spaceName = oldName;
        this.head = oldHead;
        this.passwordHint = oldHint;
        this.settings = oldSettings;
        throw err;
      }
    });
  }

  /* ------------------------------------------------------------------ */
  /* 备份                                                                */
  /* ------------------------------------------------------------------ */

  private async buildBackupDump(): Promise<BackupDump> {
    const { space, spaceId } = this.requireUnlocked();
    const stores: BackupDump['stores'] = {
      kv: [],
      messages: [],
      outbox: [],
      dedupe: [],
      transfers: [],
      personal_meta: [],
      blobs: [],
      personal_blobs: [],
    };
    for (const name of ['kv', 'messages', 'outbox', 'dedupe', 'transfers', 'personal_meta'] as const) {
      const entries = await space.rawEntries(name);
      stores[name] = entries.map((e) => [e.key, e.value]);
    }
    for (const name of ['blobs', 'personal_blobs'] as const) {
      const entries = await space.rawEntries(name);
      stores[name] = entries.map((e) => [e.key, base64Encode(e.value as Uint8Array)]);
    }
    return {
      format: 1,
      spaceId,
      spaceName: this.spaceName,
      hint: this.passwordHint,
      settings: this.settings,
      createdAt: this.now(),
      stores,
    };
  }

  private async exportBackupText(): Promise<string> {
    return this.guard(async () => {
      const { keys } = this.requireUnlocked();
      if (!this.head) throw new BridgeError('INTERNAL', '保险库尚未初始化');
      const dump = await this.buildBackupDump();
      this.touch();
      return sealBackup(keys.masterKey, this.head, dump, this.now());
    });
  }

  private async vaultExportBackup(destPath: string): Promise<BackupInfo> {
    return this.guard(async () => {
      const text = await this.exportBackupText();
      const fileName = sanitizeFileName(destPath || `cryhub-${this.spaceId}-${this.now()}.crybak`);
      const path = await this.platform.saveTextFile(fileName, text, 'application/octet-stream');
      const bytes = utf8(text);
      return {
        path,
        sizeBytes: bytes.length,
        createdAt: this.now(),
        totalChunks: Math.max(1, Math.ceil(bytes.length / (4 * 1024 * 1024))),
      };
    });
  }

  private async importBackupText(password: string, text: string): Promise<VaultState> {
    return this.guard(async () => {
      if (this.state === 'unlocked' || this.state === 'unlocking') {
        throw new BridgeError('INTERNAL', '导入备份前请先锁定保险库');
      }
      const opened = await openBackup(password, text);
      const targetSpaceId = opened.spaceId || DEFAULT_SPACE_ID;
      let targetRec = await this.meta.getSpace(targetSpaceId);
      if (!targetRec) {
        targetRec = {
          id: targetSpaceId,
          name: opened.spaceName || '恢复的空间',
          initialized: true,
          active: false,
          createdAt: this.now(),
        };
        await this.meta.putSpace(targetRec);
      }
      const keys = deriveVaultKeys(opened.masterKey);
      const space = await SpaceStorage.open(targetSpaceId, { storeKey: keys.storeKey, blobKey: keys.blobKey }, {
        factory: this.idbFactory,
        dbPrefix: this.dbPrefix,
      });
      try {
        await space.clearAllStores();
        for (const name of ['kv', 'messages', 'outbox', 'dedupe', 'transfers', 'personal_meta'] as const) {
          for (const [key, sealed] of opened.dump.stores[name] ?? []) {
            await space.putSealedRecordRaw(name, key, sealed as { n: string; ct: string });
          }
        }
        for (const name of ['blobs', 'personal_blobs'] as const) {
          for (const [key, b64] of opened.dump.stores[name] ?? []) {
            await space.putRawBlob(name, key, base64Decode(b64));
          }
        }
      } finally {
        space.close();
      }
      // 用用户输入的备份密码重建目标空间 Vault 头（AAD 绑定目标 spaceId）。
      const argon = this.argonOverride ?? { memoryKiB: 64 * 1024, time: 3, threads: 2 };
      const newHead = await createVaultHeadForMasterKey(opened.masterKey, password, targetSpaceId, {
        argon,
        salt: randomBytes(32),
        createdAt: this.now(),
      });
      zeroize(opened.masterKey);
      await this.meta.putVaultHead(targetSpaceId, newHead);
      await this.meta.setHint(targetSpaceId, (opened.hint ?? '').slice(0, 120));
      if (opened.dump.settings && typeof opened.dump.settings === 'object') {
        await this.meta.setSettings(targetSpaceId, opened.dump.settings as Partial<SpaceSettingsRecord>);
      }
      if (!targetRec.initialized) await this.meta.putSpace({ ...targetRec, initialized: true });
      await this.meta.setActiveSpaceId(targetSpaceId);
      this.spaceId = targetSpaceId;
      await this.loadSpaceMeta();
      this.state = 'locked';
      this.lastError = null;
      this.emitVaultState();
      return this.vaultStateDTO();
    });
  }

  private async vaultImportBackup(path: string, password: string): Promise<VaultState> {
    // 移动端无稳定文件路径：H5 场景请使用 importBackupText；App 场景尝试以 path 作为文件名读取暂存文本。
    return this.guard(async () => {
      const staged = this.stagedFiles.get(path);
      if (staged?.bytes) {
        return this.importBackupText(password, fromUtf8(staged.bytes));
      }
      throw new BridgeError('INTERNAL', '移动端请使用 importBackupText 或选择备份文件后导入');
    });
  }

  /* ------------------------------------------------------------------ */
  /* Workspace / 通道 / 网络                                              */
  /* ------------------------------------------------------------------ */

  private async loadWorkspace(): Promise<void> {
    // 解锁流程中 loadWorkspace 会在状态置为 unlocked 之前调用（state='unlocking'），因此只校验句柄。
    if (!this.space || !this.keys) throw new BridgeError('INTERNAL', '保险库已锁定');
    const space = this.space;
    this.channelRecords = (await space.kvGet<ChannelRecord[]>('channels')) ?? [];
    const storedNetworks = (await space.kvGet<NetworkProfile[]>('networks')) ?? [];
    let needsNetworkMigration = false;
    this.networks = storedNetworks.map((raw) => {
      const migrated = migrateStoredNetwork(raw);
      if (migrated.changed) needsNetworkMigration = true;
      return migrated.network;
    });
    if (needsNetworkMigration) await space.kvSet('networks', this.networks);
    this.activeNetworkId = (await space.kvGet<string>('activeNetworkId')) ?? '';
    this.deviceIdB64 = (await space.kvGet<string>('deviceId')) ?? '';
    if (!this.deviceIdB64) {
      this.deviceIdB64 = base64Encode(randomBytes(16));
      await space.kvSet('deviceId', this.deviceIdB64);
    }
    this.rawMembers.clear();
    this.sasStates.clear();
    this.unreadGroup.clear();
    this.unreadDm.clear();
    this.lastMsg.clear();
    for (const rec of this.channelRecords) {
      const members = (await space.kvGet<StoredMember[]>(`members:${rec.id}`)) ?? [];
      const map = new Map<string, StoredMember>();
      for (const m of members) map.set(m.id.toLowerCase(), m);
      this.ensureSelfRawMember(map);
      this.rawMembers.set(rec.id, map);
      const sas = await space.kvGet<StoredSasState>(`sas:${rec.id}`);
      if (sas) this.sasStates.set(rec.id, sas);
      const ug = await space.kvGet<number>(`unread:${rec.id}`);
      if (typeof ug === 'number') this.unreadGroup.set(rec.id, ug);
      const dm = await space.kvGet<Record<string, number>>(`dmUnread:${rec.id}`);
      if (dm) this.unreadDm.set(rec.id, dm);
      const msgs = await space.listMessages(rec.id, null);
      if (msgs.length > 0) this.lastMsg.set(rec.id, this.toMessageDTO(msgs[0]!));
    }
    this.primaryChannelId = this.channelRecords[0]?.id ?? '';
    await this.resumeBurnTimers(space);
    if (this.keys) {
      this.engine = new TransferEngine({
        storage: space,
        selfMemberId: this.selfMemberIdHex(),
        resolveChannel: async (channelId) => this.transferContext(channelId),
        onTransfer: (record) => {
          void this.handleTransferUpdate(record);
        },
        onMessageState: (channelId, messageId, state) => {
          void this.updateMessageStateById(channelId, messageId, state);
        },
        peerAvailable: (channelId, peerId) => {
          const map = this.rawMembers.get(channelId.toUpperCase());
          if (!map) return false;
          if (peerId) return map.get(peerId.toLowerCase())?.status === 1;
          const self = this.selfMemberIdHex();
          for (const [id, member] of map) {
            if (id !== self && member.status === 1) return true;
          }
          return false;
        },
        autoReceiveMaxBytes: () => this.autoReceiveMaxBytes(),
        now: this.now,
      });
      this.personal = new PersonalFileStore(space);
    }
    this.startOutboxWorker();
  }

  private ensureSelfRawMember(map: Map<string, StoredMember>): void {
    if (!this.keys) return;
    const selfId = this.selfMemberIdHex();
    if (!map.has(selfId)) {
      map.set(selfId, {
        id: selfId,
        edPub: base64Encode(this.keys.identity.ed25519Pub),
        xPub: base64Encode(this.keys.identity.x25519Pub),
        status: 1,
        terminalType: 'mobile',
        joinedAt: this.now(),
        lastSeen: this.now(),
      });
    }
  }

  private findChannelRecord(channelId: string): ChannelRecord | undefined {
    const upper = (channelId ?? '').toUpperCase();
    return this.channelRecords.find((c) => c.id.toUpperCase() === upper);
  }

  private needChannel(channelId: string): ChannelRecord {
    if (!isValidChannelId(channelId ?? '')) throw new BridgeError('CHANNEL_INVALID', '信道 ID 无效');
    const rec = this.findChannelRecord(channelId);
    if (!rec) throw new BridgeError('INTERNAL', '信道不存在');
    return rec;
  }

  private async saveChannels(): Promise<void> {
    const { space } = this.requireUnlocked();
    await space.kvSet('channels', this.channelRecords);
  }

  private async saveNetworks(): Promise<void> {
    const { space } = this.requireUnlocked();
    await space.kvSet('networks', this.networks);
    await space.kvSet('activeNetworkId', this.activeNetworkId);
  }

  private networkNameFor(networkId: string | undefined): string {
    if (!networkId) return '';
    return this.networks.find((n) => n.id === networkId)?.name ?? '';
  }

  private relayAddrFor(networkId: string | undefined): string {
    if (!networkId) return '';
    const net = this.networks.find((n) => n.id === networkId);
    return net ? `${net.host}:${effectiveWsPort(net)}` : '';
  }

  private channelDTO(rec: ChannelRecord): Channel {
    const members = this.rawMembers.get(rec.id);
    const selfId = this.selfMemberIdHex();
    const list = members ? Array.from(members.values()) : [];
    const online = list.filter((m) => m.status === 1).length;
    const dm = this.unreadDm.get(rec.id) ?? {};
    const dmUnread = Object.values(dm).reduce((a, b) => a + (b || 0), 0);
    const last = this.lastMsg.get(rec.id) ?? null;
    return {
      id: rec.id,
      name: rec.name,
      role: rec.role,
      keyId: keyIdHex(rec.keyId),
      memberCount: list.length,
      onlineCount: online,
      unread: this.unreadGroup.get(rec.id) ?? 0,
      dmUnread,
      muted: rec.muted,
      archived: rec.archived,
      relayAddr: this.relayAddrFor(rec.networkId),
      networkId: rec.networkId,
      networkName: this.networkNameFor(rec.networkId),
      lastMessage: last
        ? { id: last.id, senderId: last.senderId, kind: last.kind, text: last.text, ts: last.ts }
        : null,
      createdAt: rec.createdAt,
      lastActiveAt: last?.ts ?? rec.createdAt,
      watermarkEnabled: rec.watermarkEnabled !== false,
      watermarkCode: this.watermarkCodeFor(rec),
    };
  }

  /** 当前成员在该信道的水印追溯码（8 位大写 HEX）；旧/非法数据回退空串。 */
  private watermarkCodeFor(rec: ChannelRecord): string {
    try {
      const key = base64Decode(rec.channelKey);
      const selfId = this.selfMemberIdHex();
      if (!selfId) return '';
      return deriveWatermarkCode(key, rec.id, selfId);
    } catch {
      return '';
    }
  }

  private async channelList(): Promise<Channel[]> {
    return this.channelRecords.map((r) => this.channelDTO(r));
  }

  private async channelGenerateRSAKeys(): Promise<{ privateKeyPem: string; publicKeyPem: string }> {
    await this.ready;
    const pair = await generateChatRSAKeyPair();
    return { privateKeyPem: pair.privatePem, publicKeyPem: pair.publicPem };
  }

  private async channelCreate(
    name: string,
    networkId: string,
    options?: { privateKeyPem?: string; publicKeyPem?: string; watermarkEnabled?: boolean },
  ): Promise<Channel> {
    return this.guard(async () => {
      const { space } = this.requireUnlocked();
      const clean = cleanName(name, '信道名称', 64);
      const network = this.networks.find((n) => n.id === networkId);
      if (!network) throw new BridgeError('INTERNAL', '网络不存在，请先创建网络');
      if (network.private && !this.isNetworkOwned(network)) {
        throw new BridgeError('CHANNEL_INVALID', '私密连接仅创建者可新建信道');
      }
      let key = newChannelKey();
      let id = deriveChannelId(key);
      for (let i = 0; i < 3 && this.findChannelRecord(id); i += 1) {
        key = newChannelKey();
        id = deriveChannelId(key);
      }
      const chatKeys = options?.privateKeyPem && options?.publicKeyPem
        ? { privatePem: options.privateKeyPem, publicPem: options.publicKeyPem }
        : await generateChatRSAKeyPair();
      const rec: ChannelRecord = {
        id,
        name: clean,
        role: 'owner',
        keyId: deriveKeyId(key),
        channelKey: base64Encode(key),
        joinKey: base64Encode(key),
        chatPrivatePem: chatKeys.privatePem,
        chatPublicPem: chatKeys.publicPem,
        ownerFingerprint: fingerprint(this.keys!.identity.ed25519Pub),
        networkId: network.id,
        createdAt: this.now(),
        muted: false,
        archived: false,
        watermarkEnabled: options?.watermarkEnabled !== false,
      };
      this.channelRecords.push(rec);
      await this.saveChannels();
      const netIdx = this.networks.findIndex((n) => n.id === network.id);
      if (netIdx >= 0) {
        const updated = { ...this.networks[netIdx]!, channelId: rec.id, updatedAt: this.now() };
        this.networks[netIdx] = updated;
        await this.saveNetworks();
      }
      const map = new Map<string, StoredMember>();
      this.ensureSelfRawMember(map);
      this.rawMembers.set(rec.id, map);
      await space.kvSet(`members:${rec.id}`, Array.from(map.values()));
      this.bus.emit('channel:update', this.channelDTO(rec));
      this.startAutoConnections();
      this.touch();
      return this.channelDTO(rec);
    });
  }

  private async channelImportInvite(invite: string): Promise<Channel> {
    return this.guard(async () => {
      const { space } = this.requireUnlocked();
      let bundle;
      try {
        bundle = openChannelBundle(invite, Math.floor(this.now() / 1000));
      } catch (err) {
        throw new BridgeError('CHANNEL_INVALID', (err as Error).message || '邀请无效或已过期');
      }
      const existing = this.findChannelRecord(bundle.channel.id);
      if (existing) {
        const existingKey = base64Decode(existing.channelKey);
        const same = existingKey.length === bundle.channel.channelKey.length && existingKey.every((b, i) => b === bundle.channel.channelKey[i]);
        if (same) throw new BridgeError('ALREADY_JOINED', '已加入该信道');
        throw new BridgeError('CHANNEL_INVALID', '信道密钥不一致，无法导入');
      }
      const netIn = bundle.network;
      const importPorts = resolveMobileImportPorts(netIn);
      let network = this.networks.find((n) => n.id === netIn.id);
      if (!network) {
        network = {
          id: netIn.id || `net-${bytesToHex(randomBytes(6))}`,
          name: (netIn.name ?? '').trim() || `${netIn.host}:${importPorts.wsPort}`,
          host: netIn.host,
          port: importPorts.port,
          wsPort: importPorts.wsPort,
          channelId: bundle.channel.id,
          insecure: !!netIn.insecure,
          serverName: netIn.serverName ?? '',
          tlsCaFile: netIn.tlsCaFile ?? '',
          private: netIn.private === true,
          ownerFingerprint: netIn.private === true
            ? (netIn.ownerFingerprint ?? bundle.channel.ownerFingerprint ?? '')
            : (netIn.ownerFingerprint ?? ''),
          createdAt: this.now(),
          updatedAt: this.now(),
        };
        this.networks.push(network);
      }
      if (!this.activeNetworkId) this.activeNetworkId = network.id;
      const key = bundle.channel.channelKey;
      const rec: ChannelRecord = {
        id: bundle.channel.id.toUpperCase(),
        name: (bundle.channel.name ?? '').trim() || `信道 ${bundle.channel.id.slice(-4)}`,
        role: 'member',
        keyId: deriveKeyId(key),
        channelKey: base64Encode(key),
        joinKey: base64Encode(key),
        chatPrivatePem: bundle.chatKeys.privateKey,
        chatPublicPem: bundle.chatKeys.publicKey,
        ownerFingerprint: bundle.channel.ownerFingerprint || '',
        networkId: network.id,
        createdAt: this.now(),
        muted: false,
        archived: false,
        watermarkEnabled: bundle.watermarkEnabled,
      };
      this.channelRecords.push(rec);
      await this.saveChannels();
      await this.saveNetworks();
      const map = new Map<string, StoredMember>();
      this.ensureSelfRawMember(map);
      this.rawMembers.set(rec.id, map);
      await space.kvSet(`members:${rec.id}`, Array.from(map.values()));
      this.bus.emit('channel:update', this.channelDTO(rec));
      this.startAutoConnections();
      this.touch();
      return this.channelDTO(rec);
    });
  }

  private async channelLeave(channelId: string): Promise<void> {
    return this.guard(async () => {
      const { space } = this.requireUnlocked();
      const rec = this.needChannel(channelId);
      const sess = this.sessions.get(rec.id);
      if (sess) {
        sess.stop({ leave: true });
        sess.destroy();
        this.sessions.delete(rec.id);
      }
      this.joined.delete(rec.id);
      this.channelRecords = this.channelRecords.filter((c) => c.id !== rec.id);
      this.rawMembers.delete(rec.id);
      this.sasStates.delete(rec.id);
      this.unreadGroup.delete(rec.id);
      this.unreadDm.delete(rec.id);
      this.lastMsg.delete(rec.id);
      this.relayInfo.delete(rec.id);
      await this.saveChannels();
      await space.kvDelete(`members:${rec.id}`);
      await space.kvDelete(`sas:${rec.id}`);
      await space.kvDelete(`unread:${rec.id}`);
      await space.kvDelete(`dmUnread:${rec.id}`);
      if (this.primaryChannelId === rec.id) this.primaryChannelId = this.channelRecords[0]?.id ?? '';
      this.bus.emit('channel:removed', { channelId: rec.id, reason: 'left' });
      this.emitRelayState();
      this.touch();
    });
  }

  private async channelMembers(channelId: string): Promise<Member[]> {
    return this.guard(async () => {
      const rec = this.needChannel(channelId);
      const map = await this.ensureMembersLoaded(rec.id);
      const selfId = this.selfMemberIdHex();
      const dm = this.unreadDm.get(rec.id) ?? {};
      return Array.from(map.values())
        .map((m) => this.memberDTO(rec.id, m, m.id === selfId, dm[m.id] ?? 0))
        .sort((a, b) => (a.isSelf ? -1 : b.isSelf ? 1 : a.displayName.localeCompare(b.displayName)));
    });
  }

  private memberDTO(channelId: string, m: StoredMember, isSelf: boolean, unread: number): Member {
    const id = m.id.toLowerCase();
    let fp: string;
    if (m.edPub) {
      try {
        fp = fingerprint(base64Decode(m.edPub));
      } catch {
        fp = fingerprint(hexToBytes(id));
      }
    } else {
      fp = fingerprint(hexToBytes(id));
    }
    return {
      id,
      fingerprint: fp,
      displayName: isSelf ? this.selfDisplayName(channelId) : m.displayName || shortFingerprint(hexToBytes(id)),
      status: m.status === 1 ? 'online' : m.status === 2 ? 'away' : 'offline',
      isSelf,
      trust: isSelf ? 'verified' : 'tofu',
      keyChanged: false,
      lastSeen: m.lastSeen,
      unread,
      terminalType: m.terminalType === 'mobile' ? 'mobile' : 'desktop',
    };
  }

  private async ensureMembersLoaded(channelId: string): Promise<Map<string, StoredMember>> {
    let map = this.rawMembers.get(channelId);
    if (map) return map;
    const { space } = this.requireUnlocked();
    const stored = (await space.kvGet<StoredMember[]>(`members:${channelId}`)) ?? [];
    map = new Map(stored.map((m) => [m.id.toLowerCase(), m]));
    this.ensureSelfRawMember(map);
    this.rawMembers.set(channelId, map);
    return map;
  }

  private async channelRotateKey(channelId: string): Promise<Channel> {
    return this.guard(async () => {
      const { space } = this.requireUnlocked();
      const rec = this.needChannel(channelId);
      const oldId = rec.keyId;
      const key = newChannelKey();
      rec.channelKey = base64Encode(key);
      rec.keyId = deriveKeyId(key);
      await this.saveChannels();
      await space.kvDelete(`sas:${rec.id}`);
      this.sasStates.delete(rec.id);
      // 重新握手（joinKey 保持初始密钥不变；数据密钥使用新版本）。
      const sess = this.sessions.get(rec.id);
      if (sess) {
        try {
          sess.stop({ leave: true });
          sess.destroy();
        } catch {
          // ignore
        }
        this.sessions.delete(rec.id);
      }
      this.joined.delete(rec.id);
      const updated = this.channelDTO(rec);
      this.bus.emit('channel:update', updated);
      this.bus.emit('key:rotated', {
        channelId: rec.id,
        keyId: keyIdHex(rec.keyId),
        epoch: oldId,
        reason: 0,
      });
      this.startAutoConnections();
      this.touch();
      return updated;
    });
  }

  private async channelRename(channelId: string, name: string): Promise<Channel> {
    return this.guard(async () => {
      const rec = this.needChannel(channelId);
      rec.name = cleanName(name, '信道名称', 64);
      await this.saveChannels();
      const dto = this.channelDTO(rec);
      this.bus.emit('channel:update', dto);
      this.touch();
      return dto;
    });
  }

  private async channelRemoveMember(channelId: string, memberIdValue: string): Promise<Channel> {
    return this.guard(async () => {
      const { space } = this.requireUnlocked();
      const rec = this.needChannel(channelId);
      if (rec.role !== 'owner') throw new BridgeError('INTERNAL', '仅信道所有者可移除成员');
      if (!isValidMemberId(memberIdValue)) throw new BridgeError('INTERNAL', '成员 ID 无效');
      const target = memberIdValue.toLowerCase();
      if (target === this.selfMemberIdHex()) throw new BridgeError('INTERNAL', '不能移除自己');
      const map = await this.ensureMembersLoaded(rec.id);
      if (!map.has(target)) throw new BridgeError('INTERNAL', '成员不存在');
      map.delete(target);
      await space.kvSet(`members:${rec.id}`, Array.from(map.values()));
      const updated = await this.channelRotateKey(channelId);
      this.bus.emit('member:removed', { channelId: rec.id, memberId: target, reason: 'removed' });
      this.touch();
      return updated;
    });
  }

  private currentSas(rec: ChannelRecord): ChannelSAS {
    const map = this.rawMembers.get(rec.id) ?? new Map<string, StoredMember>();
    const selfId = this.selfMemberIdHex();
    const stored = this.sasStates.get(rec.id);
    const keyIdStr = keyIdHex(rec.keyId);
    const base: ChannelSAS = {
      channelId: rec.id,
      code: '',
      state: stored && stored.keyId === keyIdStr ? stored.state : 'unverified',
      keyId: keyIdStr,
      memberCount: map.size,
      verifiedAt: stored && stored.keyId === keyIdStr ? stored.verifiedAt : null,
      ready: false,
      pendingMembers: 0,
    };
    const sess = this.sessions.get(rec.id);
    const joined = this.joined.has(rec.id) && sess?.isActive();
    if (!joined) {
      return { ...base, state: 'waiting', pendingMembers: map.size, ready: false };
    }
    const members: Array<{ memberId: Uint8Array; ed25519Pub: Uint8Array }> = [];
    let pending = 0;
    let hasSelf = false;
    for (const m of map.values()) {
      if (!m.edPub) {
        pending += 1;
        continue;
      }
      let edBytes: Uint8Array;
      try {
        edBytes = base64Decode(m.edPub);
      } catch {
        pending += 1;
        continue;
      }
      if (edBytes.length !== 32) {
        pending += 1;
        continue;
      }
      const mid = memberId(edBytes);
      if (bytesToHex(mid) !== m.id.toLowerCase()) {
        pending += 1;
        continue;
      }
      if (m.id.toLowerCase() === selfId) hasSelf = true;
      members.push({ memberId: mid, ed25519Pub: edBytes });
    }
    if (map.size < 2 || pending > 0 || !hasSelf) {
      return { ...base, state: 'waiting', pendingMembers: pending, ready: false };
    }
    let code = '';
    try {
      // 延迟读取 sas 以保持模块边界清晰
      code = computeSas(rec.id, rec.keyId, members);
    } catch {
      return { ...base, state: 'waiting', pendingMembers: pending, ready: false };
    }
    return {
      ...base,
      code,
      state: base.state === 'verified' || base.state === 'conflict' ? base.state : 'unverified',
      verifiedAt: base.verifiedAt,
      ready: true,
      pendingMembers: 0,
    };
  }

  private async channelSas(channelId: string): Promise<ChannelSAS> {
    return this.guard(async () => {
      const rec = this.needChannel(channelId);
      return this.currentSas(rec);
    });
  }

  private async channelVerifySas(channelId: string, code: string): Promise<ChannelSAS> {
    return this.guard(async () => {
      const { space } = this.requireUnlocked();
      const rec = this.needChannel(channelId);
      if (!this.joined.has(rec.id) || !this.sessions.get(rec.id)?.isActive()) {
        throw new BridgeError('SAS_NOT_READY', '会话尚未收敛，无法核对 SAS');
      }
      const current = this.currentSas(rec);
      if (!current.ready) throw new BridgeError('SAS_NOT_READY', '成员公钥尚未同步，无法核对 SAS');
      const digits = (code ?? '').replace(/[^0-9]/g, '');
      if (digits.length !== 24) throw new BridgeError('INTERNAL', '核对码应为 6 组 4 位数字');
      const normalized = digits.match(/.{1,4}/g)!.join('-');
      let nextState: SASState;
      if (normalized === current.code) {
        nextState = 'verified';
      } else {
        nextState = 'conflict';
      }
      const stored: StoredSasState = {
        state: nextState,
        code: current.code,
        verifiedAt: nextState === 'verified' ? this.now() : current.verifiedAt,
        keyId: current.keyId,
      };
      this.sasStates.set(rec.id, stored);
      await space.kvSet(`sas:${rec.id}`, stored);
      const result: ChannelSAS = {
        ...current,
        state: nextState,
        verifiedAt: stored.verifiedAt,
      };
      this.bus.emit('sas:state', result);
      if (nextState === 'conflict') {
        const err = new BridgeError('MEMBER_CONFLICT', 'SAS 核对不一致，请通过其他可信渠道确认成员身份');
        this.bus.emit('error:toast', err.toJSON());
      }
      this.touch();
      return result;
    });
  }

  private async channelExportInvite(channelId: string): Promise<InviteExport> {
    return this.guard(async () => {
      const rec = this.needChannel(channelId);
      const network = this.networks.find((n) => n.id === rec.networkId);
      if (!network) throw new BridgeError('INTERNAL', '中继地址未配置，无法导出邀请');
      const relayAddr = `${network.host}:${network.port}`;
      const exp = Math.floor(this.now() / 1000) + 24 * 3600;
      const netCopy: NetworkProfile = { ...network, channelId: '' };
      const bundle: ChannelExportBundle = {
        version: 1,
        expiresAt: exp,
        relayAddr,
        network: { ...netCopy, wsPort: effectiveWsPort(network) },
        channel: {
          id: rec.id,
          name: rec.name,
          keyId: keyIdHex(rec.keyId),
          channelKey: rec.channelKey,
          ownerFingerprint: fingerprint(this.keys!.identity.ed25519Pub),
          watermark: { enabled: rec.watermarkEnabled !== false },
        },
        chatKeys: { privateKey: rec.chatPrivatePem, publicKey: rec.chatPublicPem },
      };
      const sealed = sealChannelBundle(bundle);
      this.touch();
      return {
        channelId: rec.id,
        relayAddr,
        link: `cryhub://invite/${sealed}`,
        file: sealed,
        expiresAt: exp * 1000,
        ownerFingerprint: bundle.channel.ownerFingerprint,
        network: netCopy,
      };
    });
  }

  private async channelExportInviteFile(channelId: string, destPath: string): Promise<InviteExport> {
    return this.guard(async () => {
      if (!(destPath ?? '').trim()) throw new BridgeError('INTERNAL', '保存路径为空');
      const exp = await this.channelExportInvite(channelId);
      await this.platform.saveTextFile(sanitizeFileName(destPath), exp.file, 'application/octet-stream');
      return exp;
    });
  }

  private async channelSetWatermark(channelId: string, enabled: boolean): Promise<Channel> {
    return this.guard(async () => {
      const { space } = this.requireUnlocked();
      const rec = this.needChannel(channelId);
      if (typeof enabled !== 'boolean') throw new BridgeError('INTERNAL', '水印开关无效');
      rec.watermarkEnabled = enabled;
      await space.kvSet('channels', this.channelRecords);
      const dto = this.channelDTO(rec);
      this.bus.emit('channel:update', dto);
      this.touch();
      return dto;
    });
  }

  /* ------------------------------------------------------------------ */
  /* 网络与中继                                                           */
  /* ------------------------------------------------------------------ */

  private selfFingerprint(): string {
    return this.keys ? fingerprint(this.keys.identity.ed25519Pub) : '';
  }

  private isNetworkOwned(n: NetworkProfile): boolean {
    return !n.private || n.ownerFingerprint === this.selfFingerprint();
  }

  private networkDTO(n: NetworkProfile): NetworkProfile {
    const owned = this.isNetworkOwned(n);
    const out: NetworkProfile = { ...n, owned };
    if (n.private && !owned) {
      out.host = '';
      out.port = 0;
      out.wsPort = 0;
      out.serverName = '';
      out.tlsCaFile = '';
      out.insecure = false;
    }
    return out;
  }

  private async listNetworks(): Promise<NetworkProfile[]> {
    return this.guard(async () => {
      this.requireUnlocked();
      return this.networks.map((n) => this.networkDTO(n));
    });
  }

  private validateNetworkInput(input: NetworkProfileInput): NetworkProfileInput {
    const id = (input.id ?? '').trim() || `net-${bytesToHex(randomBytes(6))}`;
    const name = cleanName(input.name, '网络名称', 64);
    const host = (input.host ?? '').trim();
    if (!host) throw new BridgeError('INTERNAL', '服务器地址不能为空');
    const port = Number(input.port);
    if (!Number.isInteger(port) || port < 1 || port > 65535) throw new BridgeError('INTERNAL', 'gRPC 端口无效');
    const rawWs = Number(input.wsPort);
    const wsPort = Number(input.wsPort) === 0 || input.wsPort === undefined || input.wsPort === null
      ? defaultWsPortFor(port)
      : rawWs;
    if (!Number.isInteger(wsPort) || wsPort < 1 || wsPort > 65535) {
      throw new BridgeError('INTERNAL', 'WebSocket 端口无效');
    }
    const channelId = (input.channelId ?? '').trim().toUpperCase();
    if (channelId && !isValidChannelId(channelId)) throw new BridgeError('CHANNEL_INVALID', '信道 ID 无效');
    return {
      id,
      name,
      host,
      port,
      wsPort,
      channelId,
      insecure: !!input.insecure,
      serverName: (input.serverName ?? '').trim(),
      tlsCaFile: (input.tlsCaFile ?? '').trim(),
      private: !!input.private,
    };
  }

  private async upsertNetwork(input: NetworkProfileInput): Promise<NetworkProfile> {
    return this.guard(async () => {
      this.requireUnlocked();
      const clean = this.validateNetworkInput(input);
      const idx = this.networks.findIndex((n) => n.id === clean.id);
      const existing = idx >= 0 ? this.networks[idx]! : null;
      const selfFp = this.selfFingerprint();
      if (existing && existing.private && existing.ownerFingerprint !== selfFp) {
        throw new BridgeError('INTERNAL', '私密连接仅创建者可修改');
      }
      const ts = this.now();
      let profile: NetworkProfile;
      if (existing) {
        profile = {
          ...existing,
          ...clean,
          ownerFingerprint: existing.ownerFingerprint || selfFp,
          owned: false,
          updatedAt: ts,
        };
        this.networks[idx] = profile;
      } else {
        profile = { ...clean, ownerFingerprint: selfFp, owned: false, createdAt: ts, updatedAt: ts };
        this.networks.push(profile);
      }
      await this.saveNetworks();
      this.touch();
      return this.networkDTO(profile);
    });
  }

  private async removeNetwork(id: string): Promise<void> {
    return this.guard(async () => {
      this.requireUnlocked();
      if (this.channelRecords.some((c) => c.networkId === id)) {
        throw new BridgeError('INTERNAL', '存在绑定该网络的信道，无法删除');
      }
      this.networks = this.networks.filter((n) => n.id !== id);
      if (this.activeNetworkId === id) this.activeNetworkId = '';
      await this.saveNetworks();
      this.touch();
    });
  }

  private async switchNetwork(id: string): Promise<RelaySwitchResult> {
    return this.guard(async () => {
      this.requireUnlocked();
      const network = this.networks.find((n) => n.id === id);
      if (!network) throw new BridgeError('INTERNAL', '网络不存在');
      const channelRec =
        this.channelRecords.find((c) => c.networkId === network.id) ??
        this.channelRecords.find((c) => c.id === network.channelId);
      if (!channelRec) throw new BridgeError('CHANNEL_INVALID', '该网络尚未绑定信道，请先创建或导入信道');
      const prevActive = this.activeNetworkId;
      const prevPrimary = this.primaryChannelId;
      this.activeNetworkId = network.id;
      this.primaryChannelId = channelRec.id;
      this.touch();
      try {
        const sess = this.sessions.get(channelRec.id) ?? this.ensureSession(channelRec);
        if (!sess.isActive()) await sess.start();
        await this.saveNetworks();
      } catch (err) {
        // 回滚到原网络；其它连接/信道的会话保持不变。
        this.activeNetworkId = prevActive;
        this.primaryChannelId = prevPrimary;
        await this.saveNetworks().catch(() => undefined);
        throw new BridgeError('INTERNAL', `切换网络失败：${(err as Error).message}`);
      }
      const members = await this.channelMembers(channelRec.id);
      return {
        network: this.networkDTO(network),
        relay: this.relaySnapshot(),
        channel: this.channelDTO(channelRec),
        members,
      };
    });
  }

  private async testNetwork(input: NetworkProfileInput): Promise<NetworkTestResult> {
    return this.guard(async () => {
      const clean = this.validateNetworkInput(input);
      const url = relayWsUrl(clean.host, clean.wsPort, clean.insecure);
      const started = this.now();
      return new Promise<NetworkTestResult>((resolve) => {
        let settled = false;
        const finish = (ok: boolean, message: string): void => {
          if (settled) return;
          settled = true;
          clearTimeout(timer);
          try {
            sock.close(1000, 'test');
          } catch {
            // ignore
          }
          resolve({
            ok,
            latencyMs: Math.max(0, this.now() - started),
            message,
            tlsFingerprint: '',
          });
        };
        let sock: SocketLike;
        try {
          sock = this.socketFactory(url);
        } catch (err) {
          resolve({ ok: false, latencyMs: 0, message: (err as Error).message || '无法连接中继', tlsFingerprint: '' });
          return;
        }
        const timer = setTimeout(() => finish(false, '连接超时'), 5000);
        sock.onopen = () => finish(true, '连接成功');
        sock.onerror = () =>
          finish(false, '无法连接中继，请检查地址与 WebSocket 网关端口（移动端用 WS 端口，默认 9444）');
        sock.onclose = (ev) => finish(false, `连接已关闭（${ev.code}）`);
      });
    });
  }

  private relaySnapshot(): RelayState {
    const channelId = this.primaryChannelId || this.channelRecords[0]?.id || '';
    const rec = channelId ? this.findChannelRecord(channelId) : undefined;
    const info = channelId ? this.relayInfo.get(channelId) : undefined;
    const network = rec ? this.networks.find((n) => n.id === rec.networkId) : undefined;
    const state = info?.state ?? 'disconnected';
    const hidden = !!network && network.private && !this.isNetworkOwned(network);
    return {
      state,
      addr: network && !hidden ? `${network.host}:${effectiveWsPort(network)}` : '',
      tlsFingerprint: null,
      since: info?.since ?? this.now(),
      attempt: info?.attempt ?? 0,
      nextRetryMs: info?.nextRetryMs ?? 0,
      lastError: info?.error ?? null,
      networkId: network?.id ?? this.activeNetworkId ?? '',
      networkName: network?.name ?? '',
      channelId: rec?.id ?? '',
    };
  }

  private emitRelayState(): void {
    this.bus.emit('relay:state', this.relaySnapshot());
  }

  private async relayStatus(): Promise<RelayState> {
    return this.guard(async () => this.relaySnapshot());
  }

  private async relayReconnect(): Promise<void> {
    return this.guard(async () => {
      this.requireUnlocked();
      this.stopSessions();
      const primary = this.primaryChannelId || this.channelRecords[0]?.id;
      if (!primary) return;
      const rec = this.findChannelRecord(primary);
      if (!rec) return;
      const sess = this.ensureSession(rec);
      try {
        await sess.start();
      } catch (err) {
        throw this.mapError(err);
      }
      this.touch();
    });
  }

  private stopSessions(): void {
    for (const [, sess] of this.sessions) {
      try {
        sess.stop({ leave: true });
        sess.destroy();
      } catch {
        // ignore
      }
    }
    this.sessions.clear();
    this.joined.clear();
    this.relayInfo.clear();
  }

  private startAutoConnections(): void {
    if (!this.autoConnect || this.state !== 'unlocked') return;
    // 启动/解锁后连接全部已配置网络下的所有信道，不局限于当前活动连接/信道。
    for (const rec of this.channelRecords) {
      const network = this.networks.find((n) => n.id === rec.networkId);
      if (!network) continue;
      let sess: RelaySession;
      try {
        sess = this.ensureSession(rec);
      } catch {
        continue;
      }
      if (!sess.isActive() && sess.getState() === 'disconnected') {
        void sess.start().catch(() => {
          // 状态由 session 回调处理
        });
      }
    }
    this.kickOutbox();
  }

  private ensureSession(rec: ChannelRecord): RelaySession {
    const existing = this.sessions.get(rec.id);
    if (existing) return existing;
    if (!this.keys) throw new BridgeError('INTERNAL', '保险库已锁定');
    const network = this.networks.find((n) => n.id === rec.networkId);
    if (!network) throw new BridgeError('INTERNAL', '中继地址未配置');
    const channelKey = base64Decode(rec.channelKey);
    const joinKey = base64Decode(rec.joinKey || rec.channelKey);
    const deviceId = base64Decode(this.deviceIdB64);
    const identityCopy: Identity = {
      ed25519Pub: this.keys.identity.ed25519Pub.slice(),
      ed25519Priv: this.keys.identity.ed25519Priv.slice(),
      x25519Pub: this.keys.identity.x25519Pub.slice(),
      x25519Priv: this.keys.identity.x25519Priv.slice(),
    };
    const url = relayWsUrl(network.host, effectiveWsPort(network), network.insecure);
    const session = new RelaySession({
      channelId: rec.id,
      channelKey,
      joinKey,
      keyId: rec.keyId,
      identity: identityCopy,
      deviceId,
      memberId: memberId(identityCopy.ed25519Pub),
      nickname: this.selfDisplayName(rec.id),
      url,
      socketFactory: this.socketFactory,
      now: this.now,
    });
    session.handlers = {
      onState: (st, info) => {
        this.relayInfo.set(rec.id, {
          state: st,
          since: this.now(),
          attempt: info.attempt,
          nextRetryMs: info.nextRetryMs,
          error: info.error ? this.mapError(info.error).toJSON() : null,
        });
        if (st !== 'active') this.joined.delete(rec.id);
        if (st === 'active') {
          this.kickOutbox();
          this.kickPendingTransfers();
        }
        this.emitRelayState();
      },
      onJoined: (joined) => {
        this.joined.add(rec.id);
        this.applyRoster(rec.id, joined.roster ?? []);
        this.kickPendingTransfers();
        this.emitRelayState();
      },
      onRoster: (roster) => {
        this.applyRoster(rec.id, roster);
      },
      onPresence: (memberIdValue, status, ts) => {
        const map = this.rawMembers.get(rec.id);
        if (!map) return;
        const existing = map.get(memberIdValue.toLowerCase());
        if (!existing) return;
        existing.status = status;
        existing.lastSeen = ts || this.now();
        const dto = this.memberDTO(rec.id, existing, existing.id === this.selfMemberIdHex(), 0);
        this.bus.emit('member:presence', { channelId: rec.id, member: dto });
        this.bus.emit('channel:update', this.channelDTO(rec));
        void this.requireSpaceQuiet()?.kvSet(`members:${rec.id}`, Array.from(map.values())).catch(() => undefined);
        if (status === 1) {
          this.kickOutbox();
          this.kickPendingTransfers();
        }
      },
      onData: (frame) => {
        void this.handleIncomingData(rec.id, frame).catch(() => undefined);
      },
      onAck: (msgIdValue, status, detail) => {
        void this.handleDataAck(rec.id, msgIdValue, status, detail).catch(() => undefined);
      },
      onError: (err) => {
        this.relayInfo.set(rec.id, {
          state: session.getState(),
          since: this.now(),
          attempt: session.getAttempt(),
          nextRetryMs: session.getNextRetryMs(),
          error: this.mapError(err).toJSON(),
        });
        this.emitRelayState();
      },
    };
    this.sessions.set(rec.id, session);
    this.primaryChannelId = this.primaryChannelId || rec.id;
    return session;
  }

  private requireSpaceQuiet(): SpaceStorage | null {
    return this.state === 'unlocked' ? this.space : null;
  }

  private applyRoster(channelId: string, roster: Array<{ member_id?: Uint8Array; ed25519_pub?: Uint8Array; x25519_pub?: Uint8Array; status?: number; joined_at?: number; terminal_type?: string; display_name?: string }>): void {
    if (this.state !== 'unlocked') return;
    const rec = this.findChannelRecord(channelId);
    if (!rec) return;
    const map = this.rawMembers.get(rec.id) ?? new Map<string, StoredMember>();
    this.ensureSelfRawMember(map);
    const selfId = this.selfMemberIdHex();
    let changed = false;
    for (const rm of roster) {
      if (!rm || !rm.member_id || rm.member_id.length !== 8 || !rm.ed25519_pub || rm.ed25519_pub.length !== 32) continue;
      if (bytesToHex(memberId(rm.ed25519_pub)) !== bytesToHex(rm.member_id)) continue;
      const id = bytesToHex(rm.member_id);
      const xPub = rm.x25519_pub && rm.x25519_pub.length === 32 ? base64Encode(rm.x25519_pub) : '';
      const existing = map.get(id);
      const terminal = rm.terminal_type === 'mobile' ? 'mobile' : rm.terminal_type === 'desktop' ? 'desktop' : (existing?.terminalType ?? 'desktop');
      const remoteName = sanitizeRemoteNickname(rm.display_name);
      const displayName = remoteName || existing?.displayName || '';
      const next: StoredMember = {
        id,
        edPub: base64Encode(rm.ed25519_pub),
        xPub: xPub || existing?.xPub || '',
        status: rm.status ?? (existing?.status ?? 1),
        terminalType: terminal,
        displayName,
        joinedAt: rm.joined_at ?? existing?.joinedAt ?? this.now(),
        lastSeen: this.now(),
      };
      if (
        !existing ||
        existing.edPub !== next.edPub ||
        existing.xPub !== next.xPub ||
        existing.status !== next.status ||
        (existing.displayName ?? '') !== next.displayName
      ) {
        changed = true;
      }
      map.set(id, next);
      if (id === selfId) continue;
      if (!existing || existing.status !== next.status || (existing.displayName ?? '') !== next.displayName) {
        const dto = this.memberDTO(rec.id, next, false, (this.unreadDm.get(rec.id) ?? {})[id] ?? 0);
        this.bus.emit('member:presence', { channelId: rec.id, member: dto });
      }
    }
    this.rawMembers.set(rec.id, map);
    if (changed || !map.has(selfId)) {
      const space = this.requireSpaceQuiet();
      if (space) void space.kvSet(`members:${rec.id}`, Array.from(map.values())).catch(() => undefined);
      this.bus.emit('channel:update', this.channelDTO(rec));
    }
    this.kickOutbox();
    this.kickPendingTransfers();
  }

  private kickPendingTransfers(): void {
    if (!this.engine) return;
    void this.engine.resendPendingOffers().catch(() => undefined);
  }

  private async ensureSessionActive(rec: ChannelRecord): Promise<RelaySession> {
    let sess = this.sessions.get(rec.id);
    if (!sess) sess = this.ensureSession(rec);
    if (sess.isActive()) return sess;
    try {
      await sess.start();
    } catch (err) {
      throw this.mapError(err);
    }
    if (!sess.isActive()) throw new BridgeError('NOT_REGISTERED', '中继未连接，消息无法送达');
    return sess;
  }

  private memberRaw(map: Map<string, StoredMember>, id: string): StoredMember | undefined {
    return map.get(id.toLowerCase());
  }

  /* ------------------------------------------------------------------ */
  /* 入站 Data / Ack                                                     */
  /* ------------------------------------------------------------------ */

  private async handleIncomingData(channelId: string, frame: DataFrame): Promise<void> {
    if (this.state !== 'unlocked' || !this.keys || !this.space) return;
    let rec: ChannelRecord | undefined;
    try {
      rec = this.findChannelRecord(channelId);
      if (!rec) return;
      const senderIdBytes = frame.sender_id ?? new Uint8Array(0);
      const msgIdBytes = frame.msg_id ?? new Uint8Array(0);
      const ciphertext = frame.ciphertext ?? new Uint8Array(0);
      const sig = frame.sig ?? new Uint8Array(0);
      if (senderIdBytes.length !== 8 || msgIdBytes.length !== 16 || ciphertext.length === 0 || sig.length !== 64) return;
      const senderId = bytesToHex(senderIdBytes);
      if (senderId === this.selfMemberIdHex()) return;
      const kind = frame.kind ?? 0;
      const msgIdHex = bytesToHex(msgIdBytes);
      if (await this.space.hasDedupe(senderId, msgIdHex)) return;
      const map = await this.ensureMembersLoaded(rec.id);
      const sender = this.memberRaw(map, senderId);
      if (!sender || !sender.edPub) return;
      let senderEdPub: Uint8Array;
      try {
        senderEdPub = base64Decode(sender.edPub);
      } catch {
        return;
      }
      const targetBytes = frame.target_id ?? new Uint8Array(0);
      const keyIdValue = frame.key_id ?? rec.keyId;
      if (keyIdValue !== rec.keyId) return; // 历史密钥版本不处理
      const header = newDataHeader(rec.id, senderIdBytes, msgIdBytes, keyIdValue, kind, frame.ts ?? 0, targetBytes);
      if (!verifyData(senderEdPub, header, ciphertext, sig)) return;
      const selfId = this.selfMemberIdHex();
      const selfBytes = hexToBytes(selfId);
      const chKey = base64Decode(rec.channelKey);
      const directTargeted = bytesToHex(targetBytes) === selfId;
      const isDmKind = kind === KindDirectText || ((kind === KindRead || kind === KindRecall) && directTargeted);
      let payloadKey: Uint8Array;
      if (isDmKind) {
        if (!sender.xPub) return;
        try {
          payloadKey = dmKey(this.keys.identity.x25519Priv, base64Decode(sender.xPub), chKey, rec.id, keyIdValue, senderIdBytes, selfBytes);
        } catch {
          return;
        }
      } else {
        payloadKey = msgKey(chKey, keyIdValue);
      }
      let payload: Uint8Array;
      try {
        payload = open(payloadKey, ciphertext, dataAAD(header));
      } catch {
        return;
      } finally {
        zeroize(payloadKey);
        zeroize(chKey);
      }
      const ts = frame.ts ?? this.now();
      if (kind === KindText || kind === KindDirectText) {
        let inner = payload;
        try {
          if (isChatEnvelope(payload)) inner = decryptChatText(rec.chatPublicPem, payload);
        } catch {
          return;
        }
        const { text, reply, ttlSec } = decodeTextBody(inner);
        const peerId = kind === KindDirectText ? senderId : null;
        const receivedAt = this.now();
        const stored: import('../core/storage/space').StoredMessage = {
          id: uuidString(msgIdBytes),
          channelId: rec.id,
          peerId,
          senderId,
          senderName: shortFingerprint(senderIdBytes),
          kind,
          ts,
          localTs: receivedAt,
          state: 'received',
          mine: false,
          text,
          file: null,
          replyTo: reply ? uuidString(reply) : null,
          targetId: kind === KindDirectText ? selfId : null,
          recalled: false,
        };
        if (ttlSec > 0) {
          // 接收方锚点=本地接收时间；burnAt=anchor+ttl*1000。
          stored.ttlSec = ttlSec;
          stored.burnState = 'counting';
          stored.burnAnchorTs = receivedAt;
          stored.burnAt = receivedAt + ttlSec * 1000;
        }
        await this.space.markDedupe(senderId, msgIdHex, this.now());
        await this.space.putMessage(stored);
        if (ttlSec > 0) this.scheduleBurnTimer(this.space, stored);
        await this.bumpUnread(rec.id, peerId);
        this.lastMsg.set(rec.id, this.toMessageDTO(stored));
        this.emitDebug(rec.id, stored.id, senderId, peerId, 'in', payload, ts);
        this.bus.emit('message:new', this.toMessageDTO(stored));
        this.bus.emit('channel:update', this.channelDTO(rec));
        // 通知由移动端通知层（stores/notify.ts）根据前后台/可见性/静音统一触发；
        // 禁止在此自动 notify 或携带发送者/正文（隐私红线，契约 §3.1）。
        return;
      }
      if (kind === KindRecall) {
        if (payload.length < 16) return;
        const targetId = uuidString(payload.subarray(0, 16));
        const peerId = isDmKind ? senderId : null;
        await this.space.markDedupe(senderId, msgIdHex, this.now());
        const target = await this.space.getMessage(rec.id, peerId, targetId);
        if (target) {
          target.recalled = true;
          target.state = 'recalled';
          target.text = null;
          await this.space.putMessage(target);
          this.refreshLastMessage(rec.id, target);
          this.bus.emit('message:state', { channelId: rec.id, messageId: targetId, state: 'recalled', error: null });
        }
        return;
      }
      if (kind === KindRead) {
        const receipt = parseReceipt(payload);
        await this.space.markDedupe(senderId, msgIdHex, this.now());
        if (!receipt) return;
        const peerId = isDmKind ? senderId : null;
        const targetId = uuidString(receipt.targetMsgId);
        this.bus.emit('read:update', { channelId: rec.id, memberId: senderId, messageId: targetId, ts: receipt.ts || ts });
        const target = await this.space.getMessage(rec.id, peerId, targetId);
        if (target && target.mine && (target.state === 'sent' || target.state === 'sending')) {
          target.state = 'delivered';
          await this.space.putMessage(target);
          this.bus.emit('message:state', { channelId: rec.id, messageId: targetId, state: 'delivered', error: null });
        }
        return;
      }
      if (kind === KindFileOffer || kind === KindFileChunk || kind === KindFileEnd || kind === KindFileCtrl) {
        await this.space.markDedupe(senderId, msgIdHex, this.now());
        if (this.engine) {
          await this.engine.handleDecrypted({ channelId: rec.id, senderId, kind, payload, msgId: msgIdHex });
        }
        return;
      }
      await this.space.markDedupe(senderId, msgIdHex, this.now());
    } catch {
      // 入站处理错误不影响连接
    }
  }

  private async handleDataAck(channelId: string, msgIdValue: string, status: number, detail: string): Promise<void> {
    const pending = this.pendingOutgoing.get(msgIdValue);
    if (!pending) return; // 文件帧/回执帧等非消息 Ack 无需更新消息状态
    this.pendingOutgoing.delete(msgIdValue);
    if (this.state !== 'unlocked' || !this.space) return;
    const space = this.space;
    const stored = await space.getMessage(pending.channelId, pending.peerId, pending.messageId);
    const isText = !!stored && (stored.kind === KindText || stored.kind === KindDirectText);
    if (status !== 0 && isText && stored && this.now() - stored.ts < OUTBOX_TIMEOUT_MS) {
      // Ack 超时/未入队：72 小时内回退为待发送，30 秒后再由 outbox 重试。
      if (stored.state !== 'pending') {
        stored.state = 'pending';
        await space.putMessage(stored);
        this.refreshLastMessage(pending.channelId, stored);
        this.bus.emit('message:state', {
          channelId: pending.channelId,
          messageId: pending.messageId,
          state: 'pending',
          error: new BridgeError('INTERNAL', detail || '等待对方上线接收').toJSON(),
        });
      }
      const item = await space.getOutboxItem(pending.channelId, pending.peerId, pending.messageId).catch(() => undefined);
      if (item) {
        item.nextTryAt = this.now() + OUTBOX_RETRY_MS;
        item.attempts = (item.attempts ?? 0) + 1;
        await space.putOutboxItem(item).catch(() => undefined);
      }
      this.kickOutbox();
      void channelId;
      return;
    }
    let state: MessageState = 'sent';
    let error: AppError | null = null;
    if (status !== 0) {
      state = 'failed';
      if (status === 2) error = new BridgeError('RATE_LIMITED', detail || '发送被限流').toJSON();
      else if (status === 3) error = new BridgeError('INTERNAL', detail || '对方不在线，消息无法送达').toJSON();
      else error = new BridgeError('INTERNAL', detail || '发送被拒绝').toJSON();
    }
    if (stored) {
      stored.state = state;
      let recipients: string[] | null = null;
      if (status === 0 && pending.peerId === null && stored.kind === KindText) {
        recipients = parseReceiptMembers(detail);
        stored.deliveredTo = recipients;
      }
      await space.putMessage(stored);
      this.refreshLastMessage(pending.channelId, stored);
      this.bus.emit('message:state', { channelId: pending.channelId, messageId: pending.messageId, state, error });
      if (recipients) {
        this.bus.emit('message:receipt', {
          channelId: pending.channelId,
          messageId: pending.messageId,
          deliveredTo: recipients,
          status,
        });
      }
    }
    await space.deleteOutboxItem(pending.channelId, pending.peerId, pending.messageId).catch(() => undefined);
    void channelId;
  }

  private async updateMessageStateById(channelId: string, messageId: string, state: 'sent' | 'delivered' | 'failed'): Promise<void> {
    if (this.state !== 'unlocked' || !this.space) return;
    const found = await this.findStoredMessage(channelId, messageId);
    if (!found) return;
    if (found.stored.state === state) return;
    found.stored.state = state;
    await this.space.putMessage(found.stored);
    this.refreshLastMessage(channelId, found.stored);
    const error = state === 'failed' ? new BridgeError('INTERNAL', '文件传输失败').toJSON() : null;
    this.bus.emit('message:state', { channelId, messageId, state, error });
  }

  private refreshLastMessage(channelId: string, message: import('../core/storage/space').StoredMessage): void {
    const cur = this.lastMsg.get(channelId);
    const curTs = cur ? messageLocalTs(cur) : 0;
    if (!cur || messageLocalTs({ ts: message.ts, localTs: message.localTs }) >= curTs) {
      this.lastMsg.set(channelId, this.toMessageDTO(message));
    }
  }

  /* ---------------- 阅后即焚定时销毁 ---------------- */

  private burnTimerKey(channelId: string, messageId: string): string {
    return `${channelId.toUpperCase()}|${messageId}`;
  }

  private clearBurnTimers(): void {
    for (const timer of this.burnTimers.values()) clearTimeout(timer);
    this.burnTimers.clear();
  }

  private scheduleBurnTimer(space: SpaceStorage, stored: import('../core/storage/space').StoredMessage): void {
    if (stored.burnState !== 'counting' || typeof stored.burnAt !== 'number' || stored.burnAt <= 0) return;
    const key = this.burnTimerKey(stored.channelId, stored.id);
    const prev = this.burnTimers.get(key);
    if (prev) clearTimeout(prev);
    const delay = Math.max(0, stored.burnAt - this.now());
    const timer = setTimeout(() => {
      this.burnTimers.delete(key);
      void this.runScheduledBurn(space, stored);
    }, delay);
    const handle = timer as unknown as { unref?: () => void };
    if (typeof handle.unref === 'function') handle.unref();
    this.burnTimers.set(key, timer);
  }

  private async runScheduledBurn(space: SpaceStorage, stored: import('../core/storage/space').StoredMessage): Promise<void> {
    if (this.state !== 'unlocked' || this.space !== space) return;
    try {
      await this.burnStoredMessage(space, stored);
    } catch {
      // 销毁失败不中断其他定时器；下次扫描重试
    }
  }

  /** 到期销毁：清除正文/回复/文件字段、撤销 outbox、刷新预览并广播 message:burned；保留 tombstone（幂等）。 */
  private async burnStoredMessage(space: SpaceStorage, stored: import('../core/storage/space').StoredMessage): Promise<void> {
    const key = this.burnTimerKey(stored.channelId, stored.id);
    if (this.burnInFlight.has(key)) return;
    this.burnInFlight.add(key);
    try {
      const latest =
        (await space.getMessage(stored.channelId, stored.peerId ?? null, stored.id).catch(() => undefined)) ?? stored;
      if (latest.burnState !== 'counting') return;
      latest.text = null;
      latest.replyTo = null;
      latest.file = null;
      latest.burnState = 'burned';
      latest.burnAt = undefined;
      await space.putMessage(latest);
      await space.deleteOutboxItem(latest.channelId, latest.peerId ?? null, latest.id).catch(() => undefined);
      await space.deleteOutboxByMsgId(latest.id).catch(() => undefined);
      this.pendingOutgoing.delete(latest.id);
      const timer = this.burnTimers.get(key);
      if (timer) {
        clearTimeout(timer);
        this.burnTimers.delete(key);
      }
      this.refreshLastMessage(latest.channelId, latest);
      this.bus.emit('message:burned', {
        channelId: latest.channelId,
        messageId: latest.id,
        peerId: latest.peerId ?? null,
      });
      const rec = this.findChannelRecord(latest.channelId);
      if (rec) this.bus.emit('channel:update', this.channelDTO(rec));
    } finally {
      this.burnInFlight.delete(key);
    }
  }

  /** 解锁/重启后：已到期的立即销毁，未到期的重建定时器。 */
  private async resumeBurnTimers(space: SpaceStorage): Promise<void> {
    this.clearBurnTimers();
    const rows = await space.listCountingBurnMessages().catch(() => []);
    const now = this.now();
    for (const m of rows) {
      if (typeof m.burnAt !== 'number' || m.burnAt <= 0) continue;
      if (m.burnAt <= now) await this.burnStoredMessage(space, m).catch(() => undefined);
      else this.scheduleBurnTimer(space, m);
    }
  }

  /** 回前台/运行时扫描：到期立即销毁，其余补齐定时器（幂等，不重复事件）。 */
  private async sweepExpiredBurns(): Promise<void> {
    if (this.state !== 'unlocked' || !this.space) return;
    const space = this.space;
    const rows = await space.listCountingBurnMessages().catch(() => []);
    const now = this.now();
    for (const m of rows) {
      if (typeof m.burnAt !== 'number' || m.burnAt <= 0) continue;
      if (m.burnAt <= now) await this.burnStoredMessage(space, m).catch(() => undefined);
      else if (!this.burnTimers.has(this.burnTimerKey(m.channelId, m.id))) this.scheduleBurnTimer(space, m);
    }
  }

  private async bumpUnread(channelId: string, peerId: string | null): Promise<void> {
    const space = this.requireSpaceQuiet();
    if (!space) return;
    if (peerId) {
      const cur = { ...(this.unreadDm.get(channelId) ?? {}) };
      cur[peerId] = (cur[peerId] ?? 0) + 1;
      this.unreadDm.set(channelId, cur);
      await space.kvSet(`dmUnread:${channelId}`, cur).catch(() => undefined);
    } else {
      const next = (this.unreadGroup.get(channelId) ?? 0) + 1;
      this.unreadGroup.set(channelId, next);
      await space.kvSet(`unread:${channelId}`, next).catch(() => undefined);
    }
  }

  private async findStoredMessage(channelId: string, messageId: string): Promise<{ stored: import('../core/storage/space').StoredMessage; peerId: string | null } | null> {
    if (!this.space) return null;
    const prefix = `${channelId.toUpperCase()}:`;
    const rows = await this.space.listSealedJson<import('../core/storage/space').StoredMessage>('messages', prefix);
    for (const row of rows) {
      if (row.value.id === messageId) return { stored: row.value, peerId: row.value.peerId ?? null };
    }
    return null;
  }

  /* ------------------------------------------------------------------ */
  /* 消息                                                                */
  /* ------------------------------------------------------------------ */

  private toMessageDTO(stored: import('../core/storage/space').StoredMessage): Message {
    const mine = stored.senderId.toLowerCase() === this.selfMemberIdHex();
    const senderRaw = this.rawMembers.get(stored.channelId.toUpperCase())?.get(stored.senderId.toLowerCase());
    const senderName = mine
      ? this.selfDisplayName(stored.channelId)
      : senderRaw?.displayName || stored.senderName || shortId(stored.senderId);
    const file = (stored.file as Message['file']) ?? null;
    return {
      id: stored.id,
      channelId: stored.channelId,
      senderId: stored.senderId,
      senderName,
      kind: stored.kind,
      ts: stored.ts,
      localTs: messageLocalTs({ ts: stored.ts, localTs: stored.localTs }),
      state: stored.state as MessageState,
      mine,
      text: stored.recalled || stored.burnState === 'burned' ? null : stored.text,
      file,
      replyTo: stored.replyTo ?? null,
      recalled: !!stored.recalled || stored.state === 'recalled',
      targetId: stored.targetId ?? null,
      deliveredTo: stored.deliveredTo,
      ttlSec: stored.ttlSec ?? 0,
      burnState: stored.burnState ?? 'none',
      burnAt: stored.burnState === 'counting' ? (stored.burnAt ?? null) : null,
    };
  }

  private emitDebug(channelId: string, messageId: string, senderId: string, peerId: string | null, direction: 'in' | 'out', payload: Uint8Array, ts: number): void {
    if (!this.settings.debugCiphertext) return;
    this.bus.emit('message:debug', {
      channelId,
      messageId,
      senderId,
      peerId,
      direction,
      ciphertext: base64Encode(payload),
      ts,
    });
  }

  private validateText(text: string): string {
    const value = text ?? '';
    if (value.trim() === '') throw new BridgeError('EMPTY_BODY', '消息内容为空');
    if (utf8(value).length > MAX_MESSAGE_BYTES) throw new BridgeError('FRAME_TOO_LARGE', '单条消息不能超过 64 KiB');
    return value;
  }

  private requireEphemeralTtl(ttlSec: number): number {
    if (!Number.isInteger(ttlSec) || ttlSec < 1 || ttlSec > 30) {
      throw new BridgeError('INTERNAL', '阅后即焚时长必须为 1–30 秒');
    }
    return ttlSec;
  }

  private resolveEphemeralTtl(ttlSec: number, requireTtl: boolean): number {
    if (!requireTtl && (ttlSec === 0 || ttlSec === undefined || ttlSec === null)) return 0;
    return this.requireEphemeralTtl(ttlSec);
  }

  private normalizeReply(replyTo: string | null | undefined): Uint8Array | null {
    if (!replyTo) return null;
    const clean = replyTo.replace(/-/g, '');
    if (clean.length !== 32 || !/^[0-9a-fA-F]+$/.test(clean)) throw new BridgeError('INTERNAL', '引用消息 ID 无效');
    return hexToBytes(clean);
  }

  private startOutboxWorker(): void {
    this.stopOutboxWorker();
    let transferTick = 0;
    this.outboxTimer = setInterval(() => {
      if (this.state === 'unlocked') void this.processOutbox();
      // 离线附件 queued 定时补发 OFFER（即使 presence 事件丢失也能在对方上线后送达）。
      transferTick += 1;
      if (transferTick % 3 === 0) this.kickPendingTransfers();
    }, OUTBOX_TICK_MS);
    const handle = this.outboxTimer as unknown as { unref?: () => void };
    if (typeof handle.unref === 'function') handle.unref();
    this.kickOutbox();
  }

  private stopOutboxWorker(): void {
    if (this.outboxTimer) {
      clearInterval(this.outboxTimer);
      this.outboxTimer = null;
    }
    if (this.outboxKickTimer) {
      clearTimeout(this.outboxKickTimer);
      this.outboxKickTimer = null;
    }
  }

  private kickOutbox(): void {
    if (this.state !== 'unlocked' || !this.space) return;
    if (this.outboxKickTimer) return;
    this.outboxKickTimer = setTimeout(() => {
      this.outboxKickTimer = null;
      void this.processOutbox();
    }, 60);
    const handle = this.outboxKickTimer as unknown as { unref?: () => void };
    if (typeof handle.unref === 'function') handle.unref();
  }

  private async isOutboxRecipientOnline(rec: ChannelRecord, peerId: string | null): Promise<boolean> {
    const map = await this.ensureMembersLoaded(rec.id);
    const selfId = this.selfMemberIdHex();
    if (peerId) {
      const m = map.get(peerId.toLowerCase());
      return !!m && m.status === 1;
    }
    return Array.from(map.values()).some((m) => m.id !== selfId && m.status === 1);
  }

  private async failOutboxItem(
    item: import('../core/storage/space').StoredOutboxItem,
    stored: import('../core/storage/space').StoredMessage,
    reason: string,
  ): Promise<void> {
    const space = this.space;
    if (!space) return;
    stored.state = 'failed';
    await space.putMessage(stored).catch(() => undefined);
    this.refreshLastMessage(item.channelId, stored);
    await space.deleteOutboxItem(item.channelId, item.peerId, item.msgId).catch(() => undefined);
    this.pendingOutgoing.delete(item.msgId);
    this.bus.emit('message:state', {
      channelId: item.channelId,
      messageId: item.msgId,
      state: 'failed',
      error: new BridgeError('INTERNAL', reason).toJSON(),
    });
  }

  /** 持久化 outbox 扫描：待接收消息在对方上线后重发，超过 72 小时未接收则标记失败。 */
  private async processOutbox(): Promise<void> {
    if (this.outboxBusy || this.state !== 'unlocked' || !this.space || !this.keys) return;
    this.outboxBusy = true;
    try {
      const space = this.space;
      const items = await space.listOutboxItems();
      const now = this.now();
      for (const item of items) {
        if (this.state !== 'unlocked' || !this.space || !this.keys || this.space !== space) return;
        if (item.kind !== KindText && item.kind !== KindDirectText) continue;
        const rec = this.findChannelRecord(item.channelId);
        if (!rec) {
          await space.deleteOutboxItem(item.channelId, item.peerId, item.msgId).catch(() => undefined);
          continue;
        }
        const stored = await space.getMessage(item.channelId, item.peerId, item.msgId);
        if (!stored || stored.burnState === 'burned') {
          await space.deleteOutboxItem(item.channelId, item.peerId, item.msgId).catch(() => undefined);
          continue;
        }
        if (now - item.ts >= OUTBOX_TIMEOUT_MS) {
          await this.failOutboxItem(item, stored, '超过 72 小时未接收，消息已标记为失败');
          continue;
        }
        if (item.nextTryAt && now < item.nextTryAt) continue;
        if (stored.state === 'sending' && this.pendingOutgoing.has(item.msgId)) continue;
        const online = await this.isOutboxRecipientOnline(rec, item.peerId).catch(() => false);
        if (!online) {
          if (stored.state !== 'pending') {
            stored.state = 'pending';
            await space.putMessage(stored);
            this.refreshLastMessage(rec.id, stored);
            this.bus.emit('message:state', { channelId: rec.id, messageId: item.msgId, state: 'pending', error: null });
          }
          // 离线时不主动发请求，等待成员上线由 presence/roster 回调触发。
          continue;
        }
        const session = await this.ensureSessionActive(rec).catch(() => null);
        if (!session || !session.isActive()) {
          await this.scheduleOutboxRetry(space, item, stored);
          continue;
        }
        const msgIdBytes = hexToBytes(item.msgId.replace(/-/g, '').toLowerCase());
        if (msgIdBytes.length !== 16) continue;
        const wireBody = base64Decode(item.ciphertext);
        this.pendingOutgoing.set(item.msgId, { channelId: rec.id, peerId: item.peerId, messageId: item.msgId });
        let sent = false;
        if (item.peerId) {
          const map = await this.ensureMembersLoaded(rec.id);
          const target = map.get(item.peerId.toLowerCase());
          if (!target || !target.xPub) {
            this.pendingOutgoing.delete(item.msgId);
            await this.scheduleOutboxRetry(space, item, stored);
            continue;
          }
          const chKey = base64Decode(rec.channelKey);
          let dm: Uint8Array | null = null;
          try {
            const targetBytes = hexToBytes(item.peerId.toLowerCase());
            dm = dmKey(
              this.keys.identity.x25519Priv,
              base64Decode(target.xPub),
              chKey,
              rec.id,
              rec.keyId,
              hexToBytes(this.selfMemberIdHex()),
              targetBytes,
            );
            session.sendData({ kind: KindDirectText, payload: wireBody, key: dm, targetId: targetBytes, msgId: msgIdBytes, ts: item.ts });
            sent = true;
          } catch {
            sent = false;
          } finally {
            if (dm) zeroize(dm);
            zeroize(chKey);
          }
        } else {
          try {
            session.sendData({ kind: KindText, payload: wireBody, msgId: msgIdBytes, ts: item.ts });
            sent = true;
          } catch {
            sent = false;
          }
        }
        if (!sent) {
          this.pendingOutgoing.delete(item.msgId);
          await this.scheduleOutboxRetry(space, item, stored);
          continue;
        }
        item.nextTryAt = 0;
        await space.putOutboxItem(item).catch(() => undefined);
        stored.state = 'sending';
        await space.putMessage(stored);
        this.refreshLastMessage(rec.id, stored);
        this.bus.emit('message:state', { channelId: rec.id, messageId: item.msgId, state: 'sending', error: null });
      }
    } catch {
      // 忽略单次扫描异常，下一轮继续
    } finally {
      this.outboxBusy = false;
    }
  }

  /** 发送失败/会话不可用：保持待发送并延后至少 30 秒再重发（避免频繁请求）。 */
  private async scheduleOutboxRetry(
    space: SpaceStorage,
    item: import('../core/storage/space').StoredOutboxItem,
    stored: import('../core/storage/space').StoredMessage,
  ): Promise<void> {
    item.nextTryAt = this.now() + OUTBOX_RETRY_MS;
    item.attempts = (item.attempts ?? 0) + 1;
    await space.putOutboxItem(item).catch(() => undefined);
    if (stored.state !== 'pending') {
      stored.state = 'pending';
      await space.putMessage(stored).catch(() => undefined);
      this.refreshLastMessage(item.channelId, stored);
      this.bus.emit('message:state', { channelId: item.channelId, messageId: item.msgId, state: 'pending', error: null });
    }
  }

  private async messagesFailed(): Promise<FailedMessage[]> {
    if (this.state !== 'unlocked' || !this.space) return [];
    const space = this.space;
    const out: FailedMessage[] = [];
    const now = this.now();
    for (const rec of this.channelRecords) {
      const rows = await space.listSealedJson<import('../core/storage/space').StoredMessage>('messages', `${rec.id.toUpperCase()}:`);
      const map = this.rawMembers.get(rec.id);
      for (const { value: m } of rows) {
        if (m.state !== 'failed') continue;
        let peerName: string | null = null;
        if (m.peerId) {
          const mem = map?.get(m.peerId.toLowerCase());
          peerName = mem ? this.memberDTO(rec.id, mem, false, 0).displayName : m.peerId;
        }
        out.push({
          id: m.id,
          channelId: rec.id,
          channelName: rec.name,
          conversation: m.peerId ? 'direct' : 'group',
          peerId: m.peerId ?? null,
          peerName,
          kind: m.kind,
          text: m.text,
          ts: m.ts,
          reason: now - m.ts >= OUTBOX_TIMEOUT_MS ? '超过 72 小时未接收，已标记为失败' : '发送失败',
        });
      }
    }
    out.sort((a, b) => b.ts - a.ts);
    return out;
  }

  private async messageDeleteFailed(channelId: string, messageId: string): Promise<void> {
    return this.guard(async () => {
      const { space } = this.requireUnlocked();
      const rec = this.needChannel(channelId);
      const found = await this.findStoredMessage(rec.id, messageId);
      if (!found || found.stored.state !== 'failed') return;
      await space.deleteMessage(rec.id, found.stored.peerId ?? null, messageId);
      await space.deleteOutboxByMsgId(messageId).catch(() => undefined);
      this.touch();
    });
  }

  private async messagesClearFailed(): Promise<void> {
    return this.guard(async () => {
      const { space } = this.requireUnlocked();
      for (const rec of this.channelRecords) {
        const rows = await space.listSealedJson<import('../core/storage/space').StoredMessage>('messages', `${rec.id.toUpperCase()}:`);
        for (const { value: m } of rows) {
          if (m.state !== 'failed') continue;
          await space.deleteMessage(rec.id, m.peerId ?? null, m.id);
          await space.deleteOutboxByMsgId(m.id).catch(() => undefined);
        }
      }
      this.touch();
    });
  }

  private async requireOtherOnline(rec: ChannelRecord, excludePeer?: string): Promise<Member[]> {
    const map = await this.ensureMembersLoaded(rec.id);
    const selfId = this.selfMemberIdHex();
    const others = Array.from(map.values()).filter((m) => m.id !== selfId && m.id !== (excludePeer ?? ''));
    const online = others.filter((m) => m.status === 1);
    if (online.length === 0) {
      throw new BridgeError('NOT_REGISTERED', '当前没有其他成员在线，服务端不存储消息，消息无法送达');
    }
    return online.map((m) => this.memberDTO(rec.id, m, false, 0));
  }

  private async canSendGroupNow(rec: ChannelRecord): Promise<boolean> {
    const map = await this.ensureMembersLoaded(rec.id);
    const selfId = this.selfMemberIdHex();
    return Array.from(map.values()).some((m) => m.id !== selfId && m.status === 1);
  }

  private async messageSend(
    channelId: string,
    text: string,
    replyTo: string | null,
    ttlSec = 0,
    requireTtl = false,
  ): Promise<Message> {
    return this.guard(async () => {
      const { space } = this.requireUnlocked();
      const rec = this.needChannel(channelId);
      const ttl = this.resolveEphemeralTtl(ttlSec, requireTtl);
      const bodyText = this.validateText(text);
      const reply = this.normalizeReply(replyTo);
      const inner = encodeTextBody(bodyText, reply, ttl);
      const wireBody = encryptChatText(rec.chatPrivatePem, inner);
      const msgIdBytes = uuidV7Bytes((n) => randomBytes(n), this.now());
      const ts = this.now();
      const msgIdStr = uuidString(msgIdBytes);
      // 无成员在线时先以待发送（pending）状态入 outbox，检测到成员上线后由 outbox worker 自动重发。
      let state: MessageState = 'pending';
      let nextTryAt = 0;
      if (await this.canSendGroupNow(rec)) {
        const session = await this.ensureSessionActive(rec).catch(() => null);
        if (session && session.isActive()) {
          this.pendingOutgoing.set(msgIdStr, { channelId: rec.id, peerId: null, messageId: msgIdStr });
          try {
            session.sendData({ kind: KindText, payload: wireBody, msgId: msgIdBytes, ts });
            state = 'sending';
          } catch {
            this.pendingOutgoing.delete(msgIdStr);
            state = 'pending';
            nextTryAt = ts + OUTBOX_RETRY_MS;
          }
        } else {
          nextTryAt = ts + OUTBOX_RETRY_MS;
        }
      }
      const stored: import('../core/storage/space').StoredMessage = {
        id: msgIdStr,
        channelId: rec.id,
        peerId: null,
        senderId: this.selfMemberIdHex(),
        senderName: this.selfDisplayName(rec.id),
        kind: KindText,
        ts,
        localTs: ts,
        state,
        mine: true,
        text: bodyText,
        file: null,
        replyTo: replyTo ?? null,
        targetId: null,
        recalled: false,
      };
      if (ttl > 0) {
        // 发送方锚点=本地发送时间。
        stored.ttlSec = ttl;
        stored.burnState = 'counting';
        stored.burnAnchorTs = ts;
        stored.burnAt = ts + ttl * 1000;
      }
      await space.putMessage(stored);
      if (ttl > 0) this.scheduleBurnTimer(space, stored);
      await space.putOutboxItem({
        msgId: msgIdStr,
        channelId: rec.id,
        peerId: null,
        keyId: rec.keyId,
        kind: KindText,
        ts,
        ciphertext: base64Encode(wireBody),
        attempts: 0,
        nextTryAt,
      });
      this.lastMsg.set(rec.id, this.toMessageDTO(stored));
      this.emitDebug(rec.id, msgIdStr, this.selfMemberIdHex(), null, 'out', wireBody, ts);
      const dto = this.toMessageDTO(stored);
      this.bus.emit('message:new', dto);
      this.bus.emit('channel:update', this.channelDTO(rec));
      this.kickOutbox();
      this.touch();
      return dto;
    });
  }

  private async messageSendDirect(
    channelId: string,
    targetId: string,
    text: string,
    replyTo: string | null,
    ttlSec = 0,
    requireTtl = false,
  ): Promise<Message> {
    return this.guard(async () => {
      const { space } = this.requireUnlocked();
      const rec = this.needChannel(channelId);
      const ttl = this.resolveEphemeralTtl(ttlSec, requireTtl);
      const target = (targetId ?? '').toLowerCase();
      if (!isValidMemberId(target)) throw new BridgeError('INTERNAL', '成员 ID 无效');
      const selfId = this.selfMemberIdHex();
      if (target === selfId) throw new BridgeError('INTERNAL', '不能给自己发送单聊');
      const bodyText = this.validateText(text);
      const reply = this.normalizeReply(replyTo);
      const map = await this.ensureMembersLoaded(rec.id);
      const member = this.memberRaw(map, target);
      if (!member || !member.xPub || !member.edPub) {
        throw new BridgeError('TARGET_OFFLINE', '对方公钥尚未同步，暂时无法发送单聊消息');
      }
      if (reply) {
        const ref = await space.getMessage(rec.id, target, replyTo!);
        if (!ref) throw new BridgeError('INTERNAL', '引用消息 ID 无效');
      }
      if (reply) {
        const ref = await space.getMessage(rec.id, target, replyTo!);
        if (!ref) throw new BridgeError('INTERNAL', '引用消息 ID 无效');
      }
      const targetBytes = hexToBytes(target);
      const inner = encodeTextBody(bodyText, reply, ttl);
      const wireBody = encryptChatText(rec.chatPrivatePem, inner);
      const msgIdBytes = uuidV7Bytes((n) => randomBytes(n), this.now());
      const ts = this.now();
      const msgIdStr = uuidString(msgIdBytes);
      // 对方不在线时先以待发送（pending）状态入 outbox，对方上线后由 outbox worker 自动重发。
      let state: MessageState = 'pending';
      let nextTryAt = 0;
      if (member.status === 1) {
        const session = await this.ensureSessionActive(rec).catch(() => null);
        if (session && session.isActive()) {
          const chKey = base64Decode(rec.channelKey);
          let dm: Uint8Array | null = null;
          try {
            dm = dmKey(
              this.keys!.identity.x25519Priv,
              base64Decode(member.xPub),
              chKey,
              rec.id,
              rec.keyId,
              hexToBytes(selfId),
              targetBytes,
            );
            this.pendingOutgoing.set(msgIdStr, { channelId: rec.id, peerId: target, messageId: msgIdStr });
            try {
              session.sendData({ kind: KindDirectText, payload: wireBody, key: dm, targetId: targetBytes, msgId: msgIdBytes, ts });
              state = 'sending';
            } catch {
              this.pendingOutgoing.delete(msgIdStr);
              state = 'pending';
              nextTryAt = ts + OUTBOX_RETRY_MS;
            }
          } catch {
            state = 'pending';
            nextTryAt = ts + OUTBOX_RETRY_MS;
          } finally {
            if (dm) zeroize(dm);
            zeroize(chKey);
          }
        } else {
          nextTryAt = ts + OUTBOX_RETRY_MS;
        }
      }
      const stored: import('../core/storage/space').StoredMessage = {
        id: msgIdStr,
        channelId: rec.id,
        peerId: target,
        senderId: selfId,
        senderName: this.selfDisplayName(rec.id),
        kind: KindDirectText,
        ts,
        localTs: ts,
        state,
        mine: true,
        text: bodyText,
        file: null,
        replyTo: replyTo ?? null,
        targetId: target,
        recalled: false,
      };
      if (ttl > 0) {
        stored.ttlSec = ttl;
        stored.burnState = 'counting';
        stored.burnAnchorTs = ts;
        stored.burnAt = ts + ttl * 1000;
      }
      await space.putMessage(stored);
      if (ttl > 0) this.scheduleBurnTimer(space, stored);
      await space.putOutboxItem({
        msgId: msgIdStr,
        channelId: rec.id,
        peerId: target,
        keyId: rec.keyId,
        kind: KindDirectText,
        ts,
        ciphertext: base64Encode(wireBody),
        targetId: target,
        attempts: 0,
        nextTryAt,
      });
      this.lastMsg.set(rec.id, this.toMessageDTO(stored));
      this.emitDebug(rec.id, msgIdStr, selfId, target, 'out', wireBody, ts);
      const dto = this.toMessageDTO(stored);
      this.bus.emit('message:new', dto);
      this.bus.emit('channel:update', this.channelDTO(rec));
      this.kickOutbox();
      this.touch();
      return dto;
    });
  }

  private async messageHistory(channelId: string, peerId: string | null, before: string | null, limitInput: number): Promise<MessagePage> {
    return this.guard(async () => {
      if (this.state !== 'unlocked' || !this.space) return { items: [], nextCursor: null, hasMore: false };
      const rec = this.needChannel(channelId);
      let peer: string | null = null;
      if (peerId !== null) {
        if (!isValidMemberId(peerId)) throw new BridgeError('INTERNAL', '成员 ID 无效');
        peer = peerId.toLowerCase();
      }
      const limit = Math.min(200, Math.max(1, Math.trunc(limitInput || 50)));
      const raw = await this.space.listMessages(rec.id, peer);
      // listMessages 返回 ts 倒序；翻转为时间正序用于分页。
      const all = raw.slice().reverse().map((m) => this.toMessageDTO(m));
      const end = before ? Math.max(0, all.findIndex((m) => m.id === before)) : all.length;
      const start = Math.max(0, end - limit);
      const items = all.slice(start, end);
      const hasMore = start > 0;
      return {
        items,
        nextCursor: hasMore ? items[0]!.id : null,
        hasMore,
      };
    });
  }

  private async messageRecall(channelId: string, messageId: string): Promise<void> {
    return this.guard(async () => {
      const { space } = this.requireUnlocked();
      const rec = this.needChannel(channelId);
      const found = await this.findStoredMessage(rec.id, messageId);
      if (!found) throw new BridgeError('INTERNAL', '消息不存在');
      if (!found.stored.mine) throw new BridgeError('INTERNAL', '只能撤回自己的消息');
      const targetIdBytes = hexToBytes(messageId.replace(/-/g, ''));
      if (targetIdBytes.length !== 16) throw new BridgeError('INTERNAL', '消息 ID 无效');
      const session = await this.ensureSessionActive(rec);
      if (found.peerId) {
        const map = await this.ensureMembersLoaded(rec.id);
        const peer = this.memberRaw(map, found.peerId);
        if (!peer || !peer.xPub) throw new BridgeError('TARGET_OFFLINE', '对方不在线或公钥尚未同步');
        const chKey = base64Decode(rec.channelKey);
        const dm = dmKey(
          this.keys!.identity.x25519Priv,
          base64Decode(peer.xPub),
          chKey,
          rec.id,
          rec.keyId,
          hexToBytes(this.selfMemberIdHex()),
          hexToBytes(found.peerId),
        );
        try {
          session.sendData({ kind: KindRecall, payload: targetIdBytes, key: dm, targetId: hexToBytes(found.peerId) });
        } finally {
          zeroize(dm);
          zeroize(chKey);
        }
      } else {
        await this.requireOtherOnline(rec);
        session.sendData({ kind: KindRecall, payload: targetIdBytes });
      }
      found.stored.recalled = true;
      found.stored.state = 'recalled';
      found.stored.text = null;
      await space.putMessage(found.stored);
      this.refreshLastMessage(rec.id, found.stored);
      this.bus.emit('message:state', { channelId: rec.id, messageId, state: 'recalled', error: null });
      this.touch();
    });
  }

  private async messageMarkRead(channelId: string, messageId: string): Promise<void> {
    return this.guard(async () => {
      const { space } = this.requireUnlocked();
      const rec = this.needChannel(channelId);
      const found = await this.findStoredMessage(rec.id, messageId);
      if (!found) return;
      if (found.peerId) {
        const dm = { ...(this.unreadDm.get(rec.id) ?? {}) };
        delete dm[found.peerId];
        this.unreadDm.set(rec.id, dm);
        await space.kvSet(`dmUnread:${rec.id}`, dm);
      } else {
        this.unreadGroup.set(rec.id, 0);
        await space.kvSet(`unread:${rec.id}`, 0);
      }
      const targetBytes = hexToBytes(messageId.replace(/-/g, ''));
      if (targetBytes.length === 16) {
        try {
          const session = await this.ensureSessionActive(rec);
          const ts = this.now();
          const payload = marshalReceipt(targetBytes, ts);
          if (found.peerId) {
            const map = await this.ensureMembersLoaded(rec.id);
            const peer = this.memberRaw(map, found.peerId);
            if (peer?.xPub) {
              const chKey = base64Decode(rec.channelKey);
              const dmKeyBytes = dmKey(
                this.keys!.identity.x25519Priv,
                base64Decode(peer.xPub),
                chKey,
                rec.id,
                rec.keyId,
                hexToBytes(this.selfMemberIdHex()),
                hexToBytes(found.peerId),
              );
              try {
                session.sendData({
                  kind: KindRead,
                  payload,
                  key: dmKeyBytes,
                  targetId: hexToBytes(found.peerId),
                  ts,
                });
              } finally {
                zeroize(dmKeyBytes);
                zeroize(chKey);
              }
            }
          } else {
            session.sendData({ kind: KindRead, payload, ts });
          }
        } catch {
          // 已读回执为尽力而为
        }
      }
      this.bus.emit('channel:update', this.channelDTO(rec));
      this.touch();
    });
  }

  private async messageSearch(query: string, limit: number): Promise<MessageHit[]> {
    return this.guard(async () => {
      if (this.state !== 'unlocked' || !this.space) return [];
      const hits = await searchMessages(this.space, query, limit);
      return this.mapSearchHits(hits);
    });
  }

  private async messageSearchInConversation(channelId: string, peerId: string | null, query: string, limit: number): Promise<MessageHit[]> {
    return this.guard(async () => {
      if (this.state !== 'unlocked' || !this.space) return [];
      const rec = this.needChannel(channelId);
      const hits = await searchMessages(this.space, query, limit, {
        channelId: rec.id,
        peerId: peerId ? peerId.toLowerCase() : null,
      });
      return this.mapSearchHits(hits);
    });
  }

  private mapSearchHits(hits: Awaited<ReturnType<typeof searchMessages>>): MessageHit[] {
    const selfId = this.selfMemberIdHex();
    return hits.map((h) => {
      const rec = this.findChannelRecord(h.message.channelId);
      const peerId = h.peerId ? h.peerId.toLowerCase() : null;
      let peerName: string | null = null;
      if (peerId) {
        const map = this.rawMembers.get(h.message.channelId);
        const m = map?.get(peerId);
        const isSelf = peerId === selfId;
        peerName = isSelf ? this.selfDisplayName(h.message.channelId) : shortFingerprint(hexToBytes(peerId));
        void m;
      }
      return {
        message: this.toMessageDTO(h.message),
        snippet: h.snippet,
        conversation: h.conversation,
        peerId,
        peerName,
        channelName: rec?.name ?? '',
      };
    });
  }

  /* ------------------------------------------------------------------ */
  /* 文件传输                                                             */
  /* ------------------------------------------------------------------ */

  private async transferContext(channelId: string): Promise<TransferChannelContext | null> {
    if (this.state !== 'unlocked' || !this.keys) return null;
    const rec = this.findChannelRecord(channelId);
    if (!rec) return null;
    const session = this.sessions.get(rec.id);
    if (!session) return null;
    return {
      channelId: rec.id,
      keyId: rec.keyId,
      channelKey: base64Decode(rec.channelKey),
      chatPrivatePem: rec.chatPrivatePem,
      chatPublicPem: rec.chatPublicPem,
      session,
    };
  }

  private transferDTO(record: TransferRecord): Transfer {
    const preview = previewKindOf(record.file.name);
    void preview;
    return {
      id: record.id,
      channelId: record.channelId,
      messageId: record.messageId,
      file: record.file,
      direction: record.direction,
      state: record.state,
      bytesDone: record.bytesDone,
      bytesTotal: record.file.size,
      chunksDone: record.chunksDone,
      chunksTotal: record.chunksTotal,
      error: record.error ? new BridgeError('INTERNAL', record.error).toJSON() : null,
      peerId: record.peerId,
      createdAt: record.createdAt,
      senderId: record.senderId,
      ...(record.thumbnail ? { thumbnail: `data:image/jpeg;base64,${record.thumbnail}` } : {}),
    };
  }

  private encryptionFor(direction: 'in' | 'out'): import('./types').EncryptionState {
    return {
      transport: 'e2ee',
      atRest: 'encrypted',
      preview: direction === 'in' ? 'plaintext-temp' : 'plaintext-source',
    };
  }

  private async handleTransferUpdate(record: TransferRecord): Promise<void> {
    if (this.state !== 'unlocked' || !this.space) return;
    const prev = this.transferStates.get(record.id);
    this.transferStates.set(record.id, record.state);
    const dto = this.transferDTO(record);
    this.bus.emit('transfer:progress', dto);
    if (prev !== record.state) this.bus.emit('transfer:state', dto);
    // 入站 OFFER 生成聊天消息（文件卡片）
    if (record.direction === 'in' && prev === undefined) {
      const existing = await this.findStoredMessage(record.channelId, record.messageId).catch(() => null);
      if (!existing) {
        const senderIdBytes = hexToBytes(record.senderId);
        const stored: import('../core/storage/space').StoredMessage = {
          id: record.messageId,
          channelId: record.channelId,
          peerId: record.peerId,
          senderId: record.senderId,
          senderName: shortFingerprint(senderIdBytes),
          kind: KindFileOffer,
          ts: record.createdAt,
          state: 'received',
          mine: false,
          text: null,
          file: record.file,
          replyTo: null,
          targetId: record.peerId,
          recalled: false,
        };
        await this.space.putMessage(stored);
        this.refreshLastMessage(record.channelId, stored);
        this.bus.emit('message:new', this.toMessageDTO(stored));
        const rec = this.findChannelRecord(record.channelId);
        if (rec) this.bus.emit('channel:update', this.channelDTO(rec));
      }
    }
    // 出站消息状态同步
    if (record.direction === 'out' && (record.state === 'failed' || record.state === 'done')) {
      await this.updateMessageStateById(record.channelId, record.messageId, record.state === 'failed' ? 'failed' : 'delivered');
    }
  }

  private resolveStagedFiles(paths: string[]): UploadFileInput[] {
    const out: UploadFileInput[] = [];
    for (const p of paths) {
      const staged = this.stagedFiles.get(p);
      if (!staged || !staged.bytes) throw new BridgeError('INTERNAL', '待发送文件已失效，请重新选择');
      out.push({ name: staged.name, mime: staged.mime ?? null, bytes: staged.bytes });
    }
    if (out.length === 0) throw new BridgeError('INTERNAL', '未选择文件');
    return out;
  }

  private async transferSend(channelId: string, paths: string[], peerId: string | null): Promise<Transfer[]> {
    return this.transferSendUploads(channelId, this.resolveStagedFiles(paths), peerId);
  }

  private async transferSendUploads(channelId: string, files: UploadFileInput[], peerId: string | null): Promise<Transfer[]> {
    return this.guard(async () => {
      const { space } = this.requireUnlocked();
      const rec = this.needChannel(channelId);
      const target = peerId ? peerId.toLowerCase() : null;
      if (target) {
        if (!isValidMemberId(target)) throw new BridgeError('INTERNAL', '成员 ID 无效');
        if (target === this.selfMemberIdHex()) throw new BridgeError('INTERNAL', '不能给自己发送单聊附件');
        const map = await this.ensureMembersLoaded(rec.id);
        const member = this.memberRaw(map, target);
        if (!member || !member.xPub) {
          throw new BridgeError('TARGET_OFFLINE', '对方公钥尚未同步，暂无法发送单聊附件');
        }
      }
      if (!files || files.length === 0) throw new BridgeError('INTERNAL', '未选择文件');
      for (const f of files) {
        if (!f.bytes || f.bytes.length > MAX_FILE_BYTES) throw new BridgeError('INTERNAL', '文件超过 2 GiB 上限');
      }
      await this.ensureMembersLoaded(rec.id);
      const sess = this.sessions.get(rec.id) ?? this.ensureSession(rec);
      if (!sess.isActive()) {
        void sess.start().catch(() => undefined);
      }
      if (!this.engine) throw new BridgeError('INTERNAL', '传输模块尚未就绪');
      const records = await this.engine.sendFiles(rec.id, target, files);
      const queued = records.length > 0 && records.every((r) => r.state === 'queued');
      const result: Transfer[] = [];
      for (const r of records) {
        const ts = r.createdAt;
        const stored: import('../core/storage/space').StoredMessage = {
          id: r.messageId,
          channelId: rec.id,
          peerId: target,
          senderId: this.selfMemberIdHex(),
          senderName: this.selfDisplayName(rec.id),
          kind: KindFileOffer,
          ts,
          state: queued ? 'pending' : 'sent',
          mine: true,
          text: null,
          file: r.file,
          replyTo: null,
          targetId: target,
          recalled: false,
        };
        await space.putMessage(stored);
        this.lastMsg.set(rec.id, this.toMessageDTO(stored));
        this.bus.emit('message:new', this.toMessageDTO(stored));
        result.push(this.transferDTO(r));
      }
      this.bus.emit('channel:update', this.channelDTO(rec));
      this.touch();
      return result;
    });
  }

  private async transferList(channelId: string): Promise<Transfer[]> {
    return this.guard(async () => {
      this.requireUnlocked();
      const rec = this.needChannel(channelId);
      if (!this.engine) return [];
      const list = await this.engine.list(rec.id);
      return list.map((r) => this.transferDTO(r));
    });
  }

  private async transferAction(action: 'accept' | 'reject' | 'cancel', transferId: string): Promise<void> {
    return this.guard(async () => {
      this.requireUnlocked();
      if (!this.engine) throw new BridgeError('INTERNAL', '传输模块尚未就绪');
      if (action === 'accept') await this.engine.accept(transferId);
      else if (action === 'reject') await this.engine.reject(transferId);
      else await this.engine.cancel(transferId);
      this.touch();
    });
  }

  private async transferSaveAs(transferId: string, destPath: string): Promise<string> {
    return this.guard(async () => {
      this.requireUnlocked();
      if (!this.engine) throw new BridgeError('INTERNAL', '传输模块尚未就绪');
      const record = await this.engine.getRecord(transferId);
      if (!record || record.state !== 'done') throw new BridgeError('INTERNAL', '传输尚未完成');
      const bytes = await this.engine.readCompletedBytes(record);
      const fileName = sanitizeFileName(destPath || record.file.name);
      const saved = await this.platform.saveBinaryFile(fileName, bytes, record.file.mime ?? 'application/octet-stream');
      this.touch();
      return saved;
    });
  }

  private async transferForward(transferId: string, targetChannelId: string, targetPeerId: string | null): Promise<Transfer> {
    return this.guard(async () => {
      this.requireUnlocked();
      if (!this.engine) throw new BridgeError('INTERNAL', '传输模块尚未就绪');
      const source = await this.engine.getRecord(transferId);
      if (!source) throw new BridgeError('INTERNAL', '传输不存在');
      if (source.state !== 'done') throw new BridgeError('INTERNAL', '仅已完成传输可转发');
      const target = this.needChannel(targetChannelId);
      const peer = targetPeerId ? targetPeerId.toLowerCase() : null;
      if (peer) {
        if (!isValidMemberId(peer)) throw new BridgeError('INTERNAL', '成员 ID 无效');
        if (peer === this.selfMemberIdHex()) throw new BridgeError('INTERNAL', '不能转发给自己');
        const map = await this.ensureMembersLoaded(target.id);
        const member = this.memberRaw(map, peer);
        if (!member || !member.xPub || member.status !== 1) {
          throw new BridgeError('TARGET_OFFLINE', '对方不在线或公钥尚未同步，转发失败');
        }
      }
      await this.ensureSessionActive(target);
      const bytes = await this.engine.readCompletedBytes(source); // 仅内存
      const record = await this.engine.sendContent(target.id, peer, {
        name: source.file.name,
        mime: source.file.mime,
        bytes,
      });
      const { space } = this.requireUnlocked();
      const stored: import('../core/storage/space').StoredMessage = {
        id: record.messageId,
        channelId: target.id,
        peerId: peer,
        senderId: this.selfMemberIdHex(),
        senderName: this.selfDisplayName(target.id),
        kind: KindFileOffer,
        ts: record.createdAt,
        state: 'sent',
        mine: true,
        text: null,
        file: record.file,
        replyTo: null,
        targetId: peer,
        recalled: false,
      };
      await space.putMessage(stored);
      this.lastMsg.set(target.id, this.toMessageDTO(stored));
      this.bus.emit('message:new', this.toMessageDTO(stored));
      this.bus.emit('channel:update', this.channelDTO(target));
      this.touch();
      return this.transferDTO(record);
    });
  }

  private attachmentFromRecord(record: TransferRecord): Attachment {
    const cls = classifyPreview(record.file.name, record.file.size);
    return {
      id: record.id,
      channelId: record.channelId,
      peerId: record.peerId,
      messageId: record.messageId,
      senderId: record.senderId,
      direction: record.direction,
      state: record.state,
      file: record.file,
      createdAt: record.createdAt,
      previewKind: cls.kind,
      previewable: cls.previewable,
      openable: false,
      encryption: this.encryptionFor(record.direction),
    };
  }

  private async transferAttachments(channelId: string, peerId: string | null): Promise<Attachment[]> {
    return this.guard(async () => {
      this.requireUnlocked();
      const rec = this.needChannel(channelId);
      if (!this.engine) return [];
      const peer = peerId ? peerId.toLowerCase() : null;
      const list = await this.engine.list(rec.id);
      return list
        .filter((r) => (peer === null ? r.peerId === null : r.peerId === peer))
        .sort((a, b) => b.createdAt - a.createdAt)
        .map((r) => this.attachmentFromRecord(r));
    });
  }

  private async transferAllAttachments(): Promise<GlobalAttachment[]> {
    return this.guard(async () => {
      this.requireUnlocked();
      if (!this.engine) return [];
      const list = await this.engine.list();
      const out: GlobalAttachment[] = [];
      for (const r of list) {
        const rec = this.findChannelRecord(r.channelId);
        const cls = classifyPreview(r.file.name, r.file.size);
        let peerName: string | null = null;
        if (r.peerId) {
          const map = this.rawMembers.get(r.channelId);
          const m = map?.get(r.peerId);
          const isSelf = r.peerId === this.selfMemberIdHex();
          peerName = isSelf ? this.selfDisplayName(r.channelId) : shortFingerprint(hexToBytes(r.peerId));
          void m;
        }
        let senderName: string;
        if (r.direction === 'out') senderName = this.selfDisplayName(r.channelId);
        else senderName = shortFingerprint(hexToBytes(r.senderId));
        const channelName = rec?.name ?? '';
        if (r.direction === 'out' && r.peerId) {
          // 单聊出站消息归属发送者自己。
        }
        out.push({
          id: r.id,
          channelId: r.channelId,
          channelName,
          conversation: r.peerId ? 'direct' : 'group',
          peerId: r.peerId,
          peerName,
          messageId: r.messageId,
          senderId: r.senderId,
          senderName,
          direction: r.direction,
          state: r.state,
          file: r.file,
          createdAt: r.createdAt,
          previewKind: cls.kind,
          previewable: cls.previewable,
          openable: false,
          encryption: this.encryptionFor(r.direction),
        });
      }
      out.sort((a, b) => b.createdAt - a.createdAt);
      return out;
    });
  }

  private async transferPreviewContent(transferId: string): Promise<import('./types').PreviewContent> {
    return this.guard(async () => {
      this.requireUnlocked();
      if (!this.engine) throw new BridgeError('INTERNAL', '传输模块尚未就绪');
      const record = await this.engine.getRecord(transferId);
      if (!record) throw new BridgeError('INTERNAL', '传输不存在');
      if (record.state !== 'done') throw new BridgeError('INTERNAL', '传输尚未完成，无法预览');
      const cls = classifyPreview(record.file.name, record.file.size);
      if (!cls.previewable) throw new BridgeError('INTERNAL', cls.reason ?? '该格式暂不支持在线预览');
      const bytes = await this.engine.readCompletedBytes(record);
      const built = buildPreviewFromBytes(record.file.name, record.file.mime, bytes);
      return {
        transferId: record.id,
        kind: built.kind,
        fileName: record.file.name,
        mime: record.file.mime,
        size: record.file.size,
        text: built.text,
        dataUrl: built.dataUrl,
        truncated: built.truncated,
        encryption: this.encryptionFor(record.direction),
        cacheExpiresAt: null,
      };
    });
  }

  private async cleanupPreviewCache(olderThanMs: number | null): Promise<PreviewCacheCleanup> {
    await this.ready;
    return {
      removedFiles: 0,
      freedBytes: 0,
      remainingFiles: 0,
      remainingBytes: 0,
      ttlMs: olderThanMs ?? 30 * 60_000,
      cleanedAt: this.now(),
    };
  }

  /* ------------------------------------------------------------------ */
  /* 个人文件                                                             */
  /* ------------------------------------------------------------------ */

  private async requirePersonal(): Promise<PersonalFileStore> {
    this.requireUnlocked();
    if (!this.personal) throw new BridgeError('INTERNAL', '个人文件模块尚未就绪');
    return this.personal;
  }

  private async personalCall<T>(fn: (p: PersonalFileStore) => Promise<T>): Promise<T> {
    return this.guard(async () => {
      const p = await this.requirePersonal();
      try {
        const out = await fn(p);
        this.touch();
        return out;
      } catch (err) {
        throw this.mapError(err);
      }
    });
  }

  private async personalUpload(dirId: string | null, paths: string[]): Promise<import('./types').PersonalFile[]> {
    return this.personalUploadBytes(dirId, this.resolveStagedFiles(paths));
  }

  private async personalUploadBytes(dirId: string | null, files: UploadFileInput[]): Promise<import('./types').PersonalFile[]> {
    return this.personalCall(async (p) => {
      if (!files || files.length === 0) throw new BridgeError('INTERNAL', '未选择文件');
      const out: import('./types').PersonalFile[] = [];
      for (const f of files) {
        out.push(await p.importBytes(dirId, { name: f.name, mime: f.mime ?? null, bytes: f.bytes, sourceKind: 'upload' }));
      }
      return out;
    });
  }

  private async personalImportAttachment(transferId: string, dirId: string | null): Promise<import('./types').PersonalFile> {
    return this.guard(async () => {
      this.requireUnlocked();
      if (!this.engine) throw new BridgeError('INTERNAL', '传输模块尚未就绪');
      const record = await this.engine.getRecord(transferId);
      if (!record) throw new BridgeError('INTERNAL', '附件不存在');
      if (record.state !== 'done') throw new BridgeError('INTERNAL', '附件尚未接收完成，无法存入个人文件');
      const p = await this.requirePersonal();
      const bytes = await this.engine.readCompletedBytes(record); // 仅内存
      const file = await p.importBytes(dirId, {
        name: record.file.name,
        mime: record.file.mime,
        bytes,
        sourceKind: 'attachment',
        sourceChannelId: record.channelId,
        sourcePeerId: record.peerId,
        sourceMessageId: record.messageId,
      });
      this.touch();
      return file;
    });
  }

  /* ------------------------------------------------------------------ */
  /* 系统能力                                                             */
  /* ------------------------------------------------------------------ */

  private clipboardStateSnapshot(): import('./types').ClipboardState {
    return {
      pending: this.clipboard.pending,
      sensitive: this.clipboard.sensitive,
      clearAt: this.clipboard.clearAt,
    };
  }

  private clipboardCancelSync(): void {
    if (this.clipboardTimer) {
      clearTimeout(this.clipboardTimer);
      this.clipboardTimer = null;
    }
    this.clipboard = { pending: false, sensitive: false, clearAt: null, digest: null };
  }

  private async clipboardCopy(text: string, sensitive: boolean): Promise<import('./types').ClipboardState> {
    await this.ready;
    if (this.clipboardTimer) clearTimeout(this.clipboardTimer);
    const ok = await this.platform.clipboardWrite(text);
    if (!ok) throw new BridgeError('INTERNAL', '当前环境不支持写入剪贴板');
    const digest = blake3Hex(utf8(text));
    const delay = sensitive ? 60_000 : 30_000;
    this.clipboard = { pending: true, sensitive, clearAt: this.now() + delay, digest };
    this.clipboardTimer = setTimeout(() => {
      void this.clipboardAutoClear();
    }, delay);
    return this.clipboardStateSnapshot();
  }

  private async clipboardAutoClear(): Promise<void> {
    this.clipboardTimer = null;
    const expected = this.clipboard.digest;
    let cleared = false;
    let reason: 'timeout' | 'canceled' | 'content-changed' = 'timeout';
    try {
      const current = await this.platform.clipboardRead();
      if (current !== null && blake3Hex(utf8(current)) === expected) {
        const ok = await this.platform.clipboardWrite('');
        cleared = ok;
        if (!ok) reason = 'content-changed';
      } else if (current !== null) {
        reason = 'content-changed';
      } else {
        // 无法读取剪贴板时不做破坏性清空。
        reason = 'content-changed';
      }
    } catch {
      reason = 'content-changed';
    }
    this.clipboard = { pending: false, sensitive: false, clearAt: null, digest: null };
    this.bus.emit('clipboard:cleared', { cleared, reason });
  }

  private async clipboardCancel(): Promise<import('./types').ClipboardState> {
    if (this.clipboardTimer) {
      clearTimeout(this.clipboardTimer);
      this.clipboardTimer = null;
    }
    this.clipboard = { pending: false, sensitive: false, clearAt: null, digest: null };
    this.bus.emit('clipboard:cleared', { cleared: false, reason: 'canceled' });
    return this.clipboardStateSnapshot();
  }

  private async clipboardState(): Promise<import('./types').ClipboardState> {
    return this.clipboardStateSnapshot();
  }

  private async screenshotState(): Promise<import('./types').ScreenshotProtectionState> {
    const supported = this.platform.screenshotSupported();
    return { enabled: supported && !!this.settings.screenshotProtection, supported };
  }

  private async setScreenshotProtection(enabled: boolean): Promise<import('./types').ScreenshotProtectionState> {
    const supported = this.platform.screenshotSupported();
    if (!supported) return { enabled: false, supported: false };
    const ok = this.platform.setScreenshotProtection(enabled);
    if (ok) {
      this.settings = await this.meta.setSettings(this.spaceId, { screenshotProtection: enabled });
    }
    return { enabled: ok && enabled, supported };
  }

  private async notify(request: import('./types').NotifyRequest): Promise<import('./types').NotifyResult> {
    if (!this.settings.notificationsEnabled) {
      return { shown: false, transport: 'none', reason: '通知已关闭' };
    }
    let native = false;
    try {
      native = await this.platform.notifyNative(request.title, request.body, {
        channelId: request.channelId,
        peerId: request.peerId ?? null,
        messageId: request.messageId,
      });
    } catch {
      native = false;
    }
    if (native) return { shown: true, transport: 'native', reason: null };
    this.bus.emit('notify:show', request);
    return { shown: true, transport: 'in-app', reason: '原生通知不可用' };
  }

  private async setNotificationsEnabled(enabled: boolean): Promise<NotificationSettings> {
    this.settings = await this.meta.setSettings(this.spaceId, { notificationsEnabled: !!enabled });
    return {
      enabled: this.settings.notificationsEnabled,
      sound: normalizeNotificationSound((this.settings as { notificationSound?: string }).notificationSound),
    };
  }

  private async setNotificationSound(sound: NotificationSoundId): Promise<NotificationSettings> {
    const next = normalizeNotificationSound(sound);
    this.settings = await this.meta.setSettings(this.spaceId, { notificationSound: next } as Partial<import('../core/storage/meta').SpaceSettingsRecord>);
    return {
      enabled: this.settings.notificationsEnabled,
      sound: normalizeNotificationSound((this.settings as { notificationSound?: string }).notificationSound),
    };
  }

  private async setLanguage(language: Language): Promise<LanguageState> {
    if (language !== 'zh-CN' && language !== 'en') throw new BridgeError('INTERNAL', '不支持的语言');
    this.settings = await this.meta.setSettings(this.spaceId, { language });
    return { language: this.settings.language };
  }

  private async pickFiles(): Promise<PickedFile[]> {
    await this.ready;
    const files = await this.platform.pickFiles();
    return this.stagePickedFiles(files, true);
  }

  private async pickImages(): Promise<PickedFile[]> {
    await this.ready;
    const raw = this.platform.pickImages
      ? await this.platform.pickImages()
      : (await this.platform.pickFiles()).filter((f) => this.isImagePicked(f));
    return this.stagePickedFiles(raw.filter((f) => this.isImagePicked(f)), false);
  }

  private isImagePicked(f: PickedFile): boolean {
    return (f.mime ?? '').toLowerCase().startsWith('image/') || /\.(png|jpe?g|gif|webp|bmp|heic|heif)$/i.test(f.name);
  }

  private stagePickedFiles(files: PickedFile[], remember: boolean): PickedFile[] {
    const out: PickedFile[] = [];
    for (const f of files) {
      const path = `picked:${bytesToHex(randomBytes(6))}`;
      const staged: PickedFile = { ...f, path, bytes: f.bytes };
      this.stagedFiles.set(path, staged);
      out.push(staged);
      if (remember && !this.isImagePicked(staged)) this.rememberRecentFile(staged);
    }
    return out;
  }

  private rememberRecentFile(file: PickedFile): void {
    const key = `${file.name}:${file.size}`;
    this.recentFilesList = [file, ...this.recentFilesList.filter((f) => `${f.name}:${f.size}` !== key)].slice(0, 20);
  }

  private async recentFiles(): Promise<PickedFile[]> {
    await this.ready;
    return this.recentFilesList.filter((f) => !this.isImagePicked(f));
  }

  private async profile(): Promise<import('./types').ProfileSettings> {
    await this.ready;
    return {
      nickname: this.settings.nickname,
      channelNicknames: { ...this.settings.channelNicknames },
    };
  }

  private validateNickname(raw: string): string {
    const nick = (raw ?? '').trim();
    if (nick.length > 32 || /[\u0000-\u001f\u007f]/.test(nick)) {
      throw new BridgeError('INTERNAL', '昵称最多 32 字符且不得包含控制字符');
    }
    return nick;
  }

  private async setProfile(nickname: string): Promise<import('./types').ProfileSettings> {
    return this.guard(async () => {
      const clean = this.validateNickname(nickname);
      this.settings = await this.meta.setSettings(this.spaceId, { nickname: clean });
      this.emitAllChannelsUpdated();
      return { nickname: this.settings.nickname, channelNicknames: { ...this.settings.channelNicknames } };
    });
  }

  private async setChannelNickname(channelId: string, nickname: string): Promise<import('./types').ProfileSettings> {
    return this.guard(async () => {
      if (!isValidChannelId(channelId ?? '')) throw new BridgeError('CHANNEL_INVALID', '信道 ID 无效');
      const clean = this.validateNickname(nickname);
      const map = { ...this.settings.channelNicknames };
      if (clean === '') delete map[channelId.toUpperCase()];
      else map[channelId.toUpperCase()] = clean;
      this.settings = await this.meta.setSettings(this.spaceId, { channelNicknames: map });
      this.emitAllChannelsUpdated();
      return { nickname: this.settings.nickname, channelNicknames: { ...this.settings.channelNicknames } };
    });
  }

  private emitAllChannelsUpdated(): void {
    if (this.state !== 'unlocked') return;
    for (const rec of this.channelRecords) this.bus.emit('channel:update', this.channelDTO(rec));
  }

  private autoReceiveMaxBytes(): number {
    const value = Number(this.settings.autoReceiveMaxBytes ?? 2 << 20);
    if (!Number.isFinite(value) || value <= 0) return 2 << 20;
    return Math.max(1 << 20, Math.min(1 << 30, Math.floor(value)));
  }

  private async setAutoReceiveLimit(maxBytes: number): Promise<{ maxBytes: number }> {
    const value = Math.floor(Number(maxBytes));
    if (!Number.isFinite(value) || value < 1 << 20 || value > 1 << 30) {
      throw new BridgeError('INTERNAL', '自动接收大小限制需在 1 MiB 到 1 GiB 之间');
    }
    this.settings = await this.meta.setSettings(this.spaceId, { autoReceiveMaxBytes: value });
    return { maxBytes: this.autoReceiveMaxBytes() };
  }

  private async setDebugCiphertext(enabled: boolean): Promise<{ enabled: boolean }> {
    this.settings = await this.meta.setSettings(this.spaceId, { debugCiphertext: !!enabled });
    return { enabled: this.settings.debugCiphertext };
  }

  /* ------------------------------------------------------------------ */
  /* 版本更新                                                             */
  /* ------------------------------------------------------------------ */

  private updatePlatform(): 'android' | 'ios' | 'h5' {
    if (this.platform.platform === 'android') return 'android';
    if (this.platform.platform === 'ios') return 'ios';
    return 'h5';
  }

  private async checkUpdate(): Promise<import('./types').UpdateInfo> {
    await this.ready;
    const platform = this.updatePlatform();
    let result: UpdateCheckResult;
    try {
      result = await checkForUpdate({
        config: { ...UPDATE_CONFIG },
        fetchImpl: this.fetchImpl,
        platform,
        now: this.now,
      });
    } catch (err) {
      throw this.mapError(err);
    }
    this.pendingUpdate = { result, infoToken: UPDATE_CONFIG.android.token };
    return { ...result.info, releaseUrl: result.releaseUrl };
  }

  private async downloadUpdate(): Promise<void> {
    await this.ready;
    if (this.updateBusy) throw new BridgeError('INTERNAL', UPDATE_MESSAGES.downloadBusy);
    let pending = this.pendingUpdate;
    if (!pending || !pending.result.info.hasUpdate) {
      const info = await this.checkUpdate();
      pending = this.pendingUpdate;
      if (!info.hasUpdate) throw new BridgeError('INTERNAL', UPDATE_MESSAGES.upToDate);
    }
    if (!pending) throw new BridgeError('INTERNAL', UPDATE_MESSAGES.badResponse);
    const { info, downloadUrl, releaseUrl } = pending.result;
    if (!info.hasUpdate) throw new BridgeError('INTERNAL', UPDATE_MESSAGES.upToDate);
    if (this.updatePlatform() === 'h5' || this.updatePlatform() === 'ios') {
      this.platform.openUrl(releaseUrl || downloadUrl || '');
      return;
    }
    if (!info.canInstall || !downloadUrl) {
      throw new BridgeError('INTERNAL', UPDATE_MESSAGES.assetMissing);
    }
    this.updateBusy = true;
    try {
      const url = withAccessToken(downloadUrl, UPDATE_CONFIG.android.token);
      const fileName = info.assetName || `CryHub-Mobile-${info.latestVersion}.apk`;
      const { localPath } = await this.platform.downloadUpdate(url, fileName, (p) => {
        this.bus.emit('update:progress', p);
      });
      this.bus.emit('update:progress', {
        phase: 'installing',
        downloaded: info.assetSize,
        total: info.assetSize,
        percent: 100,
      });
      await this.platform.installUpdate(localPath);
    } catch (err) {
      throw this.mapError(err instanceof Error ? new BridgeError('INTERNAL', err.message || UPDATE_MESSAGES.downloadFail) : err);
    } finally {
      this.updateBusy = false;
    }
  }
}

export function createRealBridge(options: RealBridgeOptions = {}): CryHubBridge {
  return new RealBridge(options);
}
