/**
 * 演示/测试用 MockBridge（无中继、纯内存，不持久化）：
 *  - 仍使用真实密码学生成邀请/信道 ID，便于界面联调；
 *  - 发送消息与文件后自动推进状态（可配置延迟），让无中继演示可走完整链路；
 *  - 不写 IndexedDB/localStorage，刷新即清空（真实持久化见 RealBridge）。
 */
import { normalizeNotificationSound } from '../utils/sound';
import {
  KindFileOffer,
  KindText,
  KindDirectText,
  MAX_FILE_BYTES,
  base64Decode,
  base64Encode,
  blake3Bytes,
  bytesToHex,
  channelId as deriveChannelId,
  fingerprint,
  hexToBytes,
  initCrypto,
  isValidChannelId,
  isValidMemberId,
  keyId as deriveKeyId,
  keyIdHex,
  memberId,
  watermarkCode as deriveWatermarkCode,
  newChannelKey,
  randomBytes,
  sas as computeSas,
  shortFingerprint,
  uuidString,
  uuidV7Bytes,
  utf8,
  type Identity,
  deriveIdentity,
  sign,
  verify,
  type SASMember,
} from '../core/crypto/index';
import {
  openChannelBundle,
  sealChannelBundle,
  type ChannelExportBundle,
} from '../core/crypto/invite';
import { generateChatRSAKeyPair } from '../core/crypto/rsa';
import { classifyPreview, buildPreviewFromBytes, previewKindOf } from '../utils/preview';
import { checkForUpdate, UPDATE_MESSAGES } from '../core/update/update';
import { UPDATE_CONFIG } from '../config/update';
import { createDefaultPlatform, sanitizeFileName, type PlatformAdapter } from '../net/platform';
import { searchMessages } from '../core/search/search';
import type {
  FailedMessage,
  AppInfo,
  Attachment,
  AutoLockMinutes,
  BackupInfo,
  Bootstrap,
  Channel,
  ChannelSAS,
  CryHubBridge,
  EventMap,
  GlobalAttachment,
  InviteExport,
  Language,
  LanguageState,
  Member,
  Message,
  MessageHit,
  MessagePage,
  MessageState,
  NetworkProfile,
  NetworkProfileInput,
  NetworkTestResult,
  PickedFile,
  PreviewCacheCleanup,
  PreviewContent,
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
import { BridgeError } from './errors';
import { InMemoryEventBus } from './events';

export interface MockBridgeOptions {
  platform?: PlatformAdapter;
  now?: () => number;
  /** 消息发送后自动 sent 的延迟（ms）；0 表示同步 sent。 */
  autoAckMs?: number;
  /** 文件发送后自动推进 done 的延迟（ms）；0 表示同步 done。 */
  autoTransferMs?: number;
  fetchImpl?: typeof fetch;
}

interface MockMember {
  id: string;
  edPub: string;
  xPub: string;
  displayName: string;
  status: 'online' | 'away' | 'offline';
  terminalType: 'desktop' | 'mobile';
}

interface MockChannel {
  id: string;
  name: string;
  role: 'owner' | 'member';
  keyBytes: Uint8Array;
  keyId: number;
  chatPrivatePem: string;
  chatPublicPem: string;
  networkId: string;
  createdAt: number;
  muted: boolean;
  archived: boolean;
  watermarkEnabled: boolean;
  members: MockMember[];
}

interface MockMessage {
  id: string;
  channelId: string;
  peerId: string | null;
  senderId: string;
  kind: number;
  ts: number;
  localTs?: number;
  state: MessageState;
  text: string | null;
  file: FileInfo | null;
  replyTo: string | null;
  targetId: string | null;
  recalled: boolean;
  ttlSec?: number;
  burnState?: 'none' | 'counting' | 'burned';
  burnAnchorTs?: number;
  burnAt?: number;
}

interface MockTransfer {
  id: string;
  channelId: string;
  peerId: string | null;
  messageId: string;
  file: FileInfo;
  direction: 'in' | 'out';
  state: TransferState;
  bytesDone: number;
  chunksDone: number;
  createdAt: number;
  senderId: string;
  bytes: Uint8Array;
  error: string | null;
}

interface MockPersonalDir {
  id: string;
  parentId: string | null;
  name: string;
  createdAt: number;
  updatedAt: number;
}

interface MockPersonalFile {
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
  bytes: Uint8Array;
}

interface MockWorkspace {
  networks: NetworkProfile[];
  activeNetworkId: string;
  channels: MockChannel[];
  messages: MockMessage[];
  transfers: MockTransfer[];
  dirs: MockPersonalDir[];
  files: MockPersonalFile[];
  unread: Record<string, number>;
  dmUnread: Record<string, Record<string, number>>;
  sas: Record<string, { state: SASState; verifiedAt: number | null; keyId: string }>;
  deviceId: Uint8Array;
}

interface MockSettings {
  language: Language;
  nickname: string;
  channelNicknames: Record<string, string>;
  autoLockMinutes: AutoLockMinutes;
  notificationsEnabled: boolean;
  notificationSound?: string;
  screenshotProtection: boolean;
  debugCiphertext: boolean;
}

interface MockSpace {
  id: string;
  name: string;
  initialized: boolean;
  active: boolean;
  createdAt: number;
  password: string;
  unlocked: boolean;
  hint: string;
  settings: MockSettings;
  identity: Identity | null;
  workspace: MockWorkspace;
}

interface FileInfo {
  id: string;
  name: string;
  size: number;
  mime: string | null;
  blake3: string;
  totalChunks: number;
}

function defaultWorkspace(): MockWorkspace {
  return {
    networks: [],
    activeNetworkId: '',
    channels: [],
    messages: [],
    transfers: [],
    dirs: [],
    files: [],
    unread: {},
    dmUnread: {},
    sas: {},
    deviceId: randomBytes(16),
  };
}

function defaultMockSettings(platformLang: Language): MockSettings {
  return {
    language: platformLang,
    nickname: '',
    channelNicknames: {},
    autoLockMinutes: 5,
    notificationsEnabled: true,
    screenshotProtection: false,
    debugCiphertext: false,
  };
}

function chunksOf(size: number): number {
  return size === 0 ? 0 : Math.ceil(size / (256 * 1024));
}

export class MockBridge implements CryHubBridge {
  private readonly platform: PlatformAdapter;
  private readonly now: () => number;
  private readonly autoAckMs: number;
  private readonly autoTransferMs: number;
  private readonly fetchImpl: typeof fetch | undefined;
  private readonly bus = new InMemoryEventBus();
  private readonly spaces = new Map<string, MockSpace>();
  private readonly ready: Promise<void>;
  private activeSpaceId = 'default';
  private readonly clipboard = { pending: false, sensitive: false, clearAt: null as number | null };
  private clipboardTimer: ReturnType<typeof setTimeout> | null = null;
  private readonly staged = new Map<string, PickedFile>();
  private readonly burnTimers = new Map<string, ReturnType<typeof setTimeout>>();
  private updateInfo: Awaited<ReturnType<typeof checkForUpdate>> | null = null;

  app!: CryHubBridge['app'];
  vault!: CryHubBridge['vault'];
  channels!: CryHubBridge['channels'];
  messages!: CryHubBridge['messages'];
  transfers!: CryHubBridge['transfers'];
  relay!: CryHubBridge['relay'];
  system!: CryHubBridge['system'];
  personalFiles!: CryHubBridge['personalFiles'];
  events: CryHubBridge['events'] = this.bus;

  constructor(options: MockBridgeOptions = {}) {
    this.platform = options.platform ?? createDefaultPlatform();
    this.now = options.now ?? (() => Date.now());
    this.autoAckMs = options.autoAckMs ?? 10;
    this.autoTransferMs = options.autoTransferMs ?? 60;
    this.fetchImpl = options.fetchImpl;
    this.ready = this.init();
    this.wireApis();
  }

  private async init(): Promise<void> {
    await initCrypto();
    const lang = this.platform.preferredLanguage();
    const ws = defaultWorkspace();
    this.spaces.set('default', {
      id: 'default',
      name: '默认空间',
      initialized: false,
      active: true,
      createdAt: this.now(),
      password: '',
      unlocked: false,
      hint: '',
      settings: defaultMockSettings(lang),
      identity: null,
      workspace: ws,
    });
  }

  private space(): MockSpace {
    const s = this.spaces.get(this.activeSpaceId);
    if (!s) throw new BridgeError('INTERNAL', '数据空间不存在');
    return s;
  }

  private requireUnlocked(): MockSpace {
    const s = this.space();
    if (!s.unlocked || !s.identity) throw new BridgeError('INTERNAL', '保险库已锁定');
    return s;
  }

  private selfId(s: MockSpace): string {
    return bytesToHex(memberId(s.identity!.ed25519Pub));
  }

  private selfName(s: MockSpace, channelId?: string): string {
    if (channelId) {
      const override = s.settings.channelNicknames[channelId.toUpperCase()];
      if (override?.trim()) return override.trim();
    }
    const nick = s.settings.nickname.trim();
    return nick || '我';
  }

  private vaultState(s: MockSpace): VaultState {
    return {
      state: s.unlocked ? 'unlocked' : s.initialized ? 'locked' : 'uninitialized',
      autoLockMinutes: s.settings.autoLockMinutes,
      vaultVersion: 1,
      lastError: null,
      spaceId: s.id,
      spaceName: s.name,
      passwordHint: s.hint,
    };
  }

  private needChannel(s: MockSpace, channelId: string): MockChannel {
    if (!isValidChannelId(channelId ?? '')) throw new BridgeError('CHANNEL_INVALID', '信道 ID 无效');
    const ch = s.workspace.channels.find((c) => c.id === channelId.toUpperCase());
    if (!ch) throw new BridgeError('INTERNAL', '信道不存在');
    return ch;
  }

  private networkName(s: MockSpace, id: string): string {
    return s.workspace.networks.find((n) => n.id === id)?.name ?? '';
  }

  private relayAddr(s: MockSpace, id: string): string {
    const net = s.workspace.networks.find((n) => n.id === id);
    return net ? `${net.host}:${net.port}` : '';
  }

  private channelDTO(s: MockSpace, ch: MockChannel): Channel {
    const msgs = s.workspace.messages.filter((m) => m.channelId === ch.id);
    const last = msgs.length > 0 ? msgs.reduce((a, b) => (a.ts >= b.ts ? a : b)) : null;
    const dto = this.msgDTO(s, last, ch);
    return {
      id: ch.id,
      name: ch.name,
      role: ch.role,
      keyId: keyIdHex(ch.keyId),
      memberCount: ch.members.length,
      onlineCount: ch.members.filter((m) => m.status === 'online').length,
      unread: s.workspace.unread[ch.id] ?? 0,
      dmUnread: Object.values(s.workspace.dmUnread[ch.id] ?? {}).reduce((a, b) => a + b, 0),
      muted: ch.muted,
      archived: ch.archived,
      relayAddr: this.relayAddr(s, ch.networkId),
      networkId: ch.networkId,
      networkName: this.networkName(s, ch.networkId),
      lastMessage: dto
        ? { id: dto.id, senderId: dto.senderId, kind: dto.kind, text: dto.text, ts: dto.ts }
        : null,
      createdAt: ch.createdAt,
      lastActiveAt: last?.ts ?? ch.createdAt,
      watermarkEnabled: ch.watermarkEnabled !== false,
      watermarkCode: deriveWatermarkCode(ch.keyBytes, ch.id, this.selfId(s)),
    };
  }

  private msgDTO(s: MockSpace, m: MockMessage | null, ch?: MockChannel): Message | null {
    if (!m) return null;
    const channel = ch ?? s.workspace.channels.find((c) => c.id === m.channelId);
    const mine = m.senderId === this.selfId(s);
    const senderMember = channel?.members.find((x) => x.id === m.senderId);
    const senderName = mine ? this.selfName(s, m.channelId) : senderMember?.displayName || shortId(m.senderId);
    return {
      id: m.id,
      channelId: m.channelId,
      senderId: m.senderId,
      senderName,
      kind: m.kind,
      ts: m.ts,
      state: m.state,
      mine,
      text: m.recalled || m.burnState === 'burned' ? null : m.text,
      file: m.file,
      replyTo: m.replyTo,
      recalled: m.recalled || m.state === 'recalled',
      targetId: m.targetId,
      ttlSec: m.ttlSec ?? 0,
      burnState: m.burnState ?? 'none',
      burnAt: m.burnState === 'counting' ? (m.burnAt ?? null) : null,
    };
  }

  private memberDTO(s: MockSpace, ch: MockChannel, m: MockMember): Member {
    const isSelf = m.id === this.selfId(s);
    let fpBytes: Uint8Array;
    try {
      fpBytes = base64Decode(m.edPub);
    } catch {
      fpBytes = hexToBytes(m.id);
    }
    return {
      id: m.id,
      fingerprint: fingerprint(fpBytes.length > 0 ? fpBytes : hexToBytes(m.id)),
      displayName: isSelf ? this.selfName(s, ch.id) : m.displayName,
      status: m.status,
      isSelf,
      trust: isSelf ? 'verified' : 'tofu',
      keyChanged: false,
      lastSeen: this.now(),
      unread: s.workspace.dmUnread[ch.id]?.[m.id] ?? 0,
      terminalType: m.terminalType,
    };
  }

  private makeSelfMember(s: MockSpace): MockMember {
    return {
      id: this.selfId(s),
      edPub: base64Encode(s.identity!.ed25519Pub),
      xPub: base64Encode(s.identity!.x25519Pub),
      displayName: this.selfName(s),
      status: 'online',
      terminalType: 'mobile',
    };
  }

  private makeDemoPeer(s: MockSpace): MockMember {
    const peerIdentity = deriveIdentity(blake3Bytes(utf8('cryhub-mock-peer'), randomBytes(32)));
    const id = bytesToHex(memberId(peerIdentity.ed25519Pub));
    const zh = s.settings.language === 'zh-CN';
    return {
      id,
      edPub: base64Encode(peerIdentity.ed25519Pub),
      xPub: base64Encode(peerIdentity.x25519Pub),
      displayName: zh ? '演示成员' : 'Demo Peer',
      status: 'online',
      terminalType: 'desktop',
    };
  }

  private makeChannel(s: MockSpace, name: string, networkId: string, role: 'owner' | 'member', preset?: {
    id: string;
    keyBytes: Uint8Array;
    chatPrivatePem: string;
    chatPublicPem: string;
  }): MockChannel {
    const keyBytes = preset?.keyBytes ?? newChannelKey();
    const id = preset?.id ?? deriveChannelId(keyBytes);
    return {
      id,
      name,
      role,
      keyBytes,
      keyId: deriveKeyId(keyBytes),
      chatPrivatePem: preset?.chatPrivatePem ?? '',
      chatPublicPem: preset?.chatPublicPem ?? '',
      networkId,
      createdAt: this.now(),
      muted: false,
      archived: false,
      watermarkEnabled: true,
      members: [this.makeSelfMember(s), this.makeDemoPeer(s)],
    };
  }

  private relayState(s: MockSpace): RelayState {
    const ch = s.workspace.channels.find((c) => c.id === s.workspace.activeNetworkId || c.networkId === s.workspace.activeNetworkId) ?? s.workspace.channels[0];
    const net = ch ? s.workspace.networks.find((n) => n.id === ch.networkId) : s.workspace.networks.find((n) => n.id === s.workspace.activeNetworkId);
    return {
      state: ch ? 'active' : 'disconnected',
      addr: net ? `${net.host}:${net.port}` : '',
      tlsFingerprint: null,
      since: this.now(),
      attempt: 0,
      nextRetryMs: 0,
      lastError: null,
      networkId: net?.id ?? '',
      networkName: net?.name ?? '',
      channelId: ch?.id ?? '',
    };
  }

  private wireApis(): void {
    this.app = {
      info: async (): Promise<AppInfo> => {
        await this.ready;
        return {
          version: '0.1.0',
          contractVersion: CONTRACT_VERSION,
          platform: this.platform.platform === 'android' ? 'android' : this.platform.platform === 'ios' ? 'ios' : 'h5',
          wailsVersion: 'mock',
        };
      },
      bootstrap: async (): Promise<Bootstrap> => {
        await this.ready;
        const s = this.space();
        return {
          vault: this.vaultState(s),
          channels: s.unlocked ? s.workspace.channels.map((c) => this.channelDTO(s, c)) : [],
          relay: s.unlocked ? this.relayState(s) : { ...this.relayState(s), state: 'disconnected' },
          networks: s.unlocked ? s.workspace.networks : [],
          activeNetworkId: s.unlocked ? s.workspace.activeNetworkId : '',
          language: s.settings.language,
        };
      },
    };
    this.vault = {
      status: async () => {
        await this.ready;
        return this.vaultState(this.space());
      },
      create: (password, hint) => this.vault.createWithOptions(password, hint, { nickname: '', chatDir: '', filesDir: '' }),
      createWithOptions: async (password, hint, options) => {
        await this.ready;
        const s = this.space();
        if (s.initialized) throw new BridgeError('INTERNAL', '保险库已初始化');
        if (!password) throw new BridgeError('INTERNAL', '密码不能为空');
        const cleanHint = (hint ?? '').trim();
        if (!cleanHint) throw new BridgeError('INTERNAL', '必须填写密码提示词');
        if (cleanHint.length > 120) throw new BridgeError('INTERNAL', '密码提示词最多 120 字符');
        const nick = (options.nickname ?? '').trim();
        if (nick.length > 32) throw new BridgeError('INTERNAL', '昵称过长');
        s.password = password;
        s.hint = cleanHint;
        s.initialized = true;
        s.unlocked = true;
        s.identity = deriveIdentity(blake3Bytes(utf8('mock-master'), utf8(password), randomBytes(32)));
        s.workspace = defaultWorkspace();
        s.settings = { ...s.settings, nickname: nick };
        this.bus.emit('vault:state', this.vaultState(s));
        return this.vaultState(s);
      },
      setupDefaults: async () => {
        await this.ready;
        const rb = randomBytes(2);
        const n = (((rb[0] ?? 0) << 8) | (rb[1] ?? 0)) % 10000;
        return { chatDir: 'mock://data', filesDir: 'mock://files', nickname: `匿名用户${String(n).padStart(4, '0')}` };
      },
      storageSettings: async () => {
        await this.ready;
        const s = this.requireUnlocked();
        return {
          spaceId: s.id,
          spaceName: s.name,
          chatDir: 'mock://data',
          filesDir: 'mock://files',
          defaultChatDir: 'mock://data',
          defaultFilesDir: 'mock://files',
          retained: [],
        };
      },
      migrateStorage: async () => {
        await this.ready;
        this.requireUnlocked();
        return {
          chatDir: 'mock://data',
          filesDir: 'mock://files',
          chatMigrated: false,
          filesMigrated: false,
          migratedBlobs: 0,
          migratedBytes: 0,
          retained: [],
          warnings: ['Mock 模式无目录迁移'],
        };
      },
      unlock: async (password) => {
        await this.ready;
        const s = this.space();
        if (!s.initialized) throw new BridgeError('INTERNAL', '保险库尚未初始化');
        if (s.unlocked) return this.vaultState(s);
        if (password !== s.password) {
          this.bus.emit('vault:state', this.vaultState(s));
          throw new BridgeError('INTERNAL', '密码错误');
        }
        s.unlocked = true;
        if (!s.identity) s.identity = deriveIdentity(blake3Bytes(utf8('mock-master'), utf8(password), randomBytes(32)));
        this.bus.emit('vault:state', this.vaultState(s));
        return this.vaultState(s);
      },
      lock: async () => {
        await this.ready;
        const s = this.space();
        for (const timer of this.burnTimers.values()) clearTimeout(timer);
        this.burnTimers.clear();
        s.unlocked = false;
        s.identity = null;
        s.workspace = defaultWorkspace();
        if (this.clipboardTimer) clearTimeout(this.clipboardTimer);
        this.clipboardTimer = null;
        this.clipboard.pending = false;
        this.bus.emit('vault:state', this.vaultState(s));
      },
      changePassword: async (oldPassword, newPassword) => {
        await this.ready;
        const s = this.requireUnlocked();
        if (oldPassword !== s.password) throw new BridgeError('INTERNAL', '原密码错误');
        if (!newPassword) throw new BridgeError('INTERNAL', '新密码不能为空');
        s.password = newPassword;
      },
      setAutoLock: async (minutes) => {
        await this.ready;
        if (![1, 5, 10, 30].includes(minutes)) throw new BridgeError('INTERNAL', '自动锁定时间无效');
        const s = this.space();
        s.settings = { ...s.settings, autoLockMinutes: minutes };
        return this.vaultState(s);
      },
      exportBackup: async (destPath): Promise<BackupInfo> => {
        await this.ready;
        const s = this.requireUnlocked();
        const text = await this.vault.exportBackupText();
        const saved = await this.platform.saveTextFile(sanitizeFileName(destPath || `cryhub-${s.id}.crybak`), text);
        const bytes = utf8(text);
        return { path: saved, sizeBytes: bytes.length, createdAt: this.now(), totalChunks: Math.max(1, Math.ceil(bytes.length / (4 * 1024 * 1024))) };
      },
      importBackup: async (path, password) => {
        await this.ready;
        const staged = this.staged.get(path);
        if (!staged?.bytes) throw new BridgeError('INTERNAL', '请使用 importBackupText 或选择备份文件导入');
        return this.vault.importBackupText(password, new TextDecoder().decode(staged.bytes));
      },
      exportBackupText: async () => {
        await this.ready;
        const s = this.requireUnlocked();
        const payload = {
          mock: true,
          spaceId: s.id,
          spaceName: s.name,
          hint: s.hint,
          settings: s.settings,
          channels: s.workspace.channels.map((c) => ({
            id: c.id,
            name: c.name,
            role: c.role,
            key: base64Encode(c.keyBytes),
            networkId: c.networkId,
            createdAt: c.createdAt,
            chatPrivatePem: c.chatPrivatePem,
            chatPublicPem: c.chatPublicPem,
          })),
          networks: s.workspace.networks,
          messages: s.workspace.messages,
        };
        return `CRYHUB-MOCK-BACKUP-1\n${base64Encode(utf8(JSON.stringify(payload)))}`;
      },
      importBackupText: async (password, text) => {
        await this.ready;
        const s = this.space();
        if (s.unlocked) throw new BridgeError('INTERNAL', '导入备份前请先锁定保险库');
        if (!text.startsWith('CRYHUB-MOCK-BACKUP-1\n')) throw new BridgeError('INTERNAL', '备份文件格式无效（Mock 仅支持演示备份）');
        let payload: any;
        try {
          payload = JSON.parse(new TextDecoder().decode(base64Decode(text.slice('CRYHUB-MOCK-BACKUP-1\n'.length))));
        } catch {
          throw new BridgeError('INTERNAL', '备份文件已损坏');
        }
        s.password = password;
        s.hint = payload.hint ?? '';
        s.initialized = true;
        s.unlocked = false;
        s.settings = { ...defaultMockSettings(this.platform.preferredLanguage()), ...(payload.settings ?? {}) };
        s.workspace.networks = payload.networks ?? [];
        s.workspace.channels = (payload.channels ?? []).map((c: any) => ({
          id: c.id,
          name: c.name,
          role: c.role,
          keyBytes: base64Decode(c.key),
          keyId: deriveKeyId(base64Decode(c.key)),
          chatPrivatePem: c.chatPrivatePem ?? '',
          chatPublicPem: c.chatPublicPem ?? '',
          networkId: c.networkId,
          createdAt: c.createdAt ?? this.now(),
          muted: false,
          archived: false,
          members: [],
        }));
        s.workspace.messages = payload.messages ?? [];
        this.bus.emit('vault:state', this.vaultState(s));
        return this.vaultState(s);
      },
      listSpaces: async () => {
        await this.ready;
        return Array.from(this.spaces.values()).map((s) => ({
          id: s.id,
          name: s.name,
          initialized: s.initialized,
          active: s.id === this.activeSpaceId,
          createdAt: s.createdAt,
        }));
      },
      createSpace: async (name) => {
        await this.ready;
        const cur = this.space();
        if (cur.unlocked) throw new BridgeError('INTERNAL', '请先锁定保险库再管理数据空间');
        const clean = (name ?? '').trim();
        if (!clean) throw new BridgeError('INTERNAL', '空间名称不能为空');
        if (clean.length > 32) throw new BridgeError('INTERNAL', '空间名称过长');
        const id = `s${bytesToHex(randomBytes(6))}`;
        cur.active = false;
        const next: MockSpace = {
          id,
          name: clean,
          initialized: false,
          active: true,
          createdAt: this.now(),
          password: '',
          unlocked: false,
          hint: '',
          settings: defaultMockSettings(this.platform.preferredLanguage()),
          identity: null,
          workspace: defaultWorkspace(),
        };
        this.spaces.set(id, next);
        this.activeSpaceId = id;
        this.bus.emit('vault:state', this.vaultState(next));
        return this.vaultState(next);
      },
      switchSpace: async (id) => {
        await this.ready;
        const cur = this.space();
        if (cur.unlocked) throw new BridgeError('INTERNAL', '请先锁定保险库再切换数据空间');
        const target = this.spaces.get(id);
        if (!target) throw new BridgeError('INTERNAL', '数据空间不存在');
        cur.active = false;
        target.active = true;
        this.activeSpaceId = id;
        this.bus.emit('vault:state', this.vaultState(target));
        return this.vaultState(target);
      },
    };

    this.channels = {
      list: async () => {
        await this.ready;
        const s = this.requireUnlocked();
        return s.workspace.channels.map((c) => this.channelDTO(s, c));
      },
      generateRSAKeys: async () => {
        await this.ready;
        const keys = await generateChatRSAKeyPair();
        return { privateKeyPem: keys.privatePem, publicKeyPem: keys.publicPem };
      },
      create: async (name, networkId, options) => {
        await this.ready;
        const s = this.requireUnlocked();
        const clean = (name ?? '').trim();
        if (!clean) throw new BridgeError('INTERNAL', '信道名称不能为空');
        const net = s.workspace.networks.find((n) => n.id === networkId);
        if (!net) throw new BridgeError('INTERNAL', '网络不存在，请先创建网络');
        const keys = options?.privateKeyPem && options?.publicKeyPem
          ? { privatePem: options.privateKeyPem, publicPem: options.publicKeyPem }
          : await generateChatRSAKeyPair();
        let key = newChannelKey();
        while (s.workspace.channels.some((c) => c.id === deriveChannelId(key))) key = newChannelKey();
        const ch = this.makeChannel(s, clean, networkId, 'owner', {
          id: deriveChannelId(key),
          keyBytes: key,
          chatPrivatePem: keys.privatePem,
          chatPublicPem: keys.publicPem,
        });
        if (options?.watermarkEnabled === false) ch.watermarkEnabled = false;
        s.workspace.channels.push(ch);
        net.channelId = ch.id;
        net.updatedAt = this.now();
        if (!s.workspace.activeNetworkId) s.workspace.activeNetworkId = net.id;
        this.bus.emit('channel:update', this.channelDTO(s, ch));
        this.bus.emit('relay:state', this.relayState(s));
        return this.channelDTO(s, ch);
      },
      importInvite: async (invite) => {
        await this.ready;
        const s = this.requireUnlocked();
        let bundle;
        try {
          bundle = openChannelBundle(invite, Math.floor(this.now() / 1000));
        } catch (err) {
          throw new BridgeError('CHANNEL_INVALID', (err as Error).message || '邀请无效或已过期');
        }
        const existing = s.workspace.channels.find((c) => c.id === bundle.channel.id);
        if (existing) {
          const same = existing.keyBytes.length === bundle.channel.channelKey.length && existing.keyBytes.every((b, i) => b === bundle.channel.channelKey[i]);
          if (same) throw new BridgeError('ALREADY_JOINED', '已加入该信道');
          throw new BridgeError('CHANNEL_INVALID', '信道密钥不一致，无法导入');
        }
        const netIn = bundle.network;
        const rawInPort = Number(netIn.port);
        const inGrpcPort = Number.isInteger(rawInPort) && rawInPort >= 1 && rawInPort <= 65535 ? rawInPort : 9443;
        const rawInWs = Number(netIn.wsPort);
        const inWsPort = Number.isInteger(rawInWs) && rawInWs >= 1 && rawInWs <= 65535
          ? rawInWs
          : inGrpcPort === 9443
            ? 9444
            : Math.min(65535, inGrpcPort + 1);
        let net = s.workspace.networks.find((n) => n.id === netIn.id);
        if (!net) {
          net = {
            id: netIn.id || `net-${bytesToHex(randomBytes(6))}`,
            name: netIn.name || `${netIn.host}:${inWsPort}`,
            host: netIn.host,
            port: inGrpcPort,
            wsPort: inWsPort,
            channelId: bundle.channel.id,
            insecure: !!netIn.insecure,
            serverName: netIn.serverName ?? '',
            tlsCaFile: netIn.tlsCaFile ?? '',
            createdAt: this.now(),
            updatedAt: this.now(),
          };
          s.workspace.networks.push(net);
        }
        if (!s.workspace.activeNetworkId) s.workspace.activeNetworkId = net.id;
        const ch = this.makeChannel(s, bundle.channel.name || `信道 ${bundle.channel.id.slice(-4)}`, net.id, 'member', {
          id: bundle.channel.id,
          keyBytes: bundle.channel.channelKey,
          chatPrivatePem: bundle.chatKeys.privateKey,
          chatPublicPem: bundle.chatKeys.publicKey,
        });
        ch.watermarkEnabled = bundle.watermarkEnabled;
        s.workspace.channels.push(ch);
        this.bus.emit('channel:update', this.channelDTO(s, ch));
        return this.channelDTO(s, ch);
      },
      exportInvite: async (channelId): Promise<InviteExport> => {
        await this.ready;
        const s = this.requireUnlocked();
        const ch = this.needChannel(s, channelId);
        const net = s.workspace.networks.find((n) => n.id === ch.networkId);
        if (!net) throw new BridgeError('INTERNAL', '中继地址未配置，无法导出邀请');
        if (!ch.chatPrivatePem) {
          const keys = await generateChatRSAKeyPair();
          ch.chatPrivatePem = keys.privatePem;
          ch.chatPublicPem = keys.publicPem;
        }
        const exp = Math.floor(this.now() / 1000) + 24 * 3600;
        const netCopy: NetworkProfile = { ...net, channelId: '' };
        const bundle: ChannelExportBundle = {
          version: 1,
          expiresAt: exp,
          relayAddr: `${net.host}:${net.port}`,
          network: netCopy,
          channel: {
            id: ch.id,
            name: ch.name,
            keyId: keyIdHex(ch.keyId),
            channelKey: base64Encode(ch.keyBytes),
            ownerFingerprint: fingerprint(s.identity!.ed25519Pub),
            watermark: { enabled: ch.watermarkEnabled !== false },
          },
          chatKeys: { privateKey: ch.chatPrivatePem, publicKey: ch.chatPublicPem },
        };
        const sealed = sealChannelBundle(bundle);
        return {
          channelId: ch.id,
          relayAddr: `${net.host}:${net.port}`,
          link: `cryhub://invite/${sealed}`,
          file: sealed,
          expiresAt: exp * 1000,
          ownerFingerprint: bundle.channel.ownerFingerprint,
          network: netCopy,
        };
      },
      exportInviteFile: async (channelId, destPath) => {
        await this.ready;
        if (!(destPath ?? '').trim()) throw new BridgeError('INTERNAL', '保存路径为空');
        const exp = await this.channels.exportInvite(channelId);
        await this.platform.saveTextFile(sanitizeFileName(destPath), exp.file, 'application/octet-stream');
        return exp;
      },
      leave: async (channelId) => {
        await this.ready;
        const s = this.requireUnlocked();
        const ch = this.needChannel(s, channelId);
        s.workspace.channels = s.workspace.channels.filter((c) => c.id !== ch.id);
        s.workspace.messages = s.workspace.messages.filter((m) => m.channelId !== ch.id);
        delete s.workspace.unread[ch.id];
        delete s.workspace.dmUnread[ch.id];
        delete s.workspace.sas[ch.id];
        this.bus.emit('channel:removed', { channelId: ch.id, reason: 'left' });
      },
      members: async (channelId) => {
        await this.ready;
        const s = this.requireUnlocked();
        const ch = this.needChannel(s, channelId);
        ch.members[0] = this.makeSelfMember(s);
        return ch.members.map((m) => this.memberDTO(s, ch, m));
      },
      rotateKey: async (channelId) => {
        await this.ready;
        const s = this.requireUnlocked();
        const ch = this.needChannel(s, channelId);
        ch.keyBytes = newChannelKey();
        const old = ch.keyId;
        ch.keyId = deriveKeyId(ch.keyBytes);
        delete s.workspace.sas[ch.id];
        this.bus.emit('key:rotated', { channelId: ch.id, keyId: keyIdHex(ch.keyId), epoch: old, reason: 0 });
        const dto = this.channelDTO(s, ch);
        this.bus.emit('channel:update', dto);
        return dto;
      },
      rename: async (channelId, name) => {
        await this.ready;
        const s = this.requireUnlocked();
        const ch = this.needChannel(s, channelId);
        const clean = (name ?? '').trim();
        if (!clean) throw new BridgeError('INTERNAL', '信道名称不能为空');
        ch.name = clean;
        const dto = this.channelDTO(s, ch);
        this.bus.emit('channel:update', dto);
        return dto;
      },
      setWatermark: async (channelId, enabled) => {
        await this.ready;
        const s = this.requireUnlocked();
        const ch = this.needChannel(s, channelId);
        if (typeof enabled !== 'boolean') throw new BridgeError('INTERNAL', '水印开关无效');
        ch.watermarkEnabled = enabled;
        const dto = this.channelDTO(s, ch);
        this.bus.emit('channel:update', dto);
        return dto;
      },
      removeMember: async (channelId, memberIdValue) => {
        await this.ready;
        const s = this.requireUnlocked();
        const ch = this.needChannel(s, channelId);
        if (ch.role !== 'owner') throw new BridgeError('INTERNAL', '仅信道所有者可移除成员');
        const target = (memberIdValue ?? '').toLowerCase();
        if (target === this.selfId(s)) throw new BridgeError('INTERNAL', '不能移除自己');
        const idx = ch.members.findIndex((m) => m.id === target);
        if (idx < 0) throw new BridgeError('INTERNAL', '成员不存在');
        ch.members.splice(idx, 1);
        ch.keyBytes = newChannelKey();
        ch.keyId = deriveKeyId(ch.keyBytes);
        delete s.workspace.sas[ch.id];
        this.bus.emit('member:removed', { channelId: ch.id, memberId: target, reason: 'removed' });
        const dto = this.channelDTO(s, ch);
        this.bus.emit('channel:update', dto);
        return dto;
      },
      sas: async (channelId): Promise<ChannelSAS> => {
        await this.ready;
        const s = this.requireUnlocked();
        const ch = this.needChannel(s, channelId);
        const keyIdStr = keyIdHex(ch.keyId);
        const stored = s.workspace.sas[ch.id];
        const members: SASMember[] = [];
        let pending = 0;
        for (const m of ch.members) {
          const ed = base64Decode(m.edPub);
          if (ed.length !== 32 || bytesToHex(memberId(ed)) !== m.id) {
            pending += 1;
            continue;
          }
          members.push({ memberId: hexToBytes(m.id), ed25519Pub: ed });
        }
        if (members.length < 2 || pending > 0 || !members.some((m) => bytesToHex(m.memberId) === this.selfId(s))) {
          return {
            channelId: ch.id,
            code: '',
            state: 'waiting',
            keyId: keyIdStr,
            memberCount: ch.members.length,
            verifiedAt: null,
            ready: false,
            pendingMembers: Math.max(pending, 2 - members.length),
          };
        }
        const state: SASState = stored && stored.keyId === keyIdStr ? stored.state : 'unverified';
        return {
          channelId: ch.id,
          code: computeSas(ch.id, ch.keyId, members),
          state,
          keyId: keyIdStr,
          memberCount: members.length,
          verifiedAt: stored && stored.keyId === keyIdStr ? stored.verifiedAt : null,
          ready: true,
          pendingMembers: 0,
        };
      },
      verifySas: async (channelId, code) => {
        await this.ready;
        const s = this.requireUnlocked();
        const ch = this.needChannel(s, channelId);
        const current = await this.channels.sas(channelId);
        if (!current.ready) throw new BridgeError('SAS_NOT_READY', '成员公钥尚未同步，无法核对 SAS');
        const digits = (code ?? '').replace(/[^0-9]/g, '');
        if (digits.length !== 24) throw new BridgeError('INTERNAL', '核对码应为 6 组 4 位数字');
        const normalized = digits.match(/.{1,4}/g)!.join('-');
        const state: SASState = normalized === current.code ? 'verified' : 'conflict';
        s.workspace.sas[ch.id] = {
          state,
          verifiedAt: state === 'verified' ? this.now() : current.verifiedAt,
          keyId: current.keyId,
        };
        const result: ChannelSAS = { ...current, state, verifiedAt: state === 'verified' ? this.now() : current.verifiedAt };
        this.bus.emit('sas:state', result);
        if (state === 'conflict') {
          this.bus.emit('error:toast', new BridgeError('MEMBER_CONFLICT', 'SAS 核对不一致，请通过其他可信渠道确认成员身份').toJSON());
        }
        return result;
      },
    };

    this.messages = {
      history: async (channelId, before, limit) => {
        await this.ready;
        const s = this.requireUnlocked();
        const ch = this.needChannel(s, channelId);
        return this.history(s, ch, null, before, limit);
      },
      dmHistory: async (channelId, peerId, before, limit) => {
        await this.ready;
        const s = this.requireUnlocked();
        const ch = this.needChannel(s, channelId);
        if (!isValidMemberId(peerId ?? '')) throw new BridgeError('INTERNAL', '成员 ID 无效');
        return this.history(s, ch, peerId.toLowerCase(), before, limit);
      },
      send: async (channelId, text, replyTo) => {
        await this.ready;
        const s = this.requireUnlocked();
        const ch = this.needChannel(s, channelId);
        const value = (text ?? '').trim();
        if (!value) throw new BridgeError('EMPTY_BODY', '消息内容为空');
        if (utf8(value).length > 64 * 1024) throw new BridgeError('FRAME_TOO_LARGE', '单条消息不能超过 64 KiB');
        const hasOnline = ch.members.some((m) => m.id !== this.selfId(s) && m.status === 'online');
        const m = this.addMessage(s, ch, null, KindText, value, replyTo, null, null, hasOnline ? 'sending' : 'pending');
        if (hasOnline) this.scheduleAck(s, ch, m);
        this.bus.emit('message:new', this.msgDTO(s, m, ch)!);
        this.bus.emit('channel:update', this.channelDTO(s, ch));
        return this.msgDTO(s, m, ch)!;
      },
      sendDirect: async (channelId, targetId, text, replyTo) => {
        await this.ready;
        const s = this.requireUnlocked();
        const ch = this.needChannel(s, channelId);
        const target = (targetId ?? '').toLowerCase();
        if (!isValidMemberId(target)) throw new BridgeError('INTERNAL', '成员 ID 无效');
        if (target === this.selfId(s)) throw new BridgeError('TARGET_FORBIDDEN', '不能给自己发送单聊');
        const member = ch.members.find((m) => m.id === target);
        if (!member) throw new BridgeError('TARGET_OFFLINE', '对方公钥尚未同步，暂时无法发送单聊消息');
        const online = member.status === 'online';
        const value = (text ?? '').trim();
        if (!value) throw new BridgeError('EMPTY_BODY', '消息内容为空');
        if (utf8(value).length > 64 * 1024) throw new BridgeError('FRAME_TOO_LARGE', '单条消息不能超过 64 KiB');
        if (replyTo) {
          const ref = s.workspace.messages.find((m) => m.channelId === ch.id && m.id === replyTo && m.peerId === target);
          if (!ref) throw new BridgeError('INTERNAL', '引用消息 ID 无效');
        }
        const m = this.addMessage(s, ch, target, KindDirectText, value, replyTo, null, target, online ? 'sending' : 'pending');
        if (online) this.scheduleAck(s, ch, m);
        this.bus.emit('message:new', this.msgDTO(s, m, ch)!);
        this.bus.emit('channel:update', this.channelDTO(s, ch));
        return this.msgDTO(s, m, ch)!;
      },
      sendEphemeral: async (channelId, text, replyTo, ttlSec) => {
        await this.ready;
        const s = this.requireUnlocked();
        const ch = this.needChannel(s, channelId);
        const ttl = this.validateEphemeralTtl(ttlSec);
        const value = (text ?? '').trim();
        if (!value) throw new BridgeError('EMPTY_BODY', '消息内容为空');
        if (utf8(value).length > 64 * 1024) throw new BridgeError('FRAME_TOO_LARGE', '单条消息不能超过 64 KiB');
        const hasOnline = ch.members.some((m) => m.id !== this.selfId(s) && m.status === 'online');
        const m = this.addMessage(s, ch, null, KindText, value, replyTo, null, null, hasOnline ? 'sending' : 'pending', ttl);
        this.scheduleBurn(s, m);
        if (hasOnline) this.scheduleAck(s, ch, m);
        this.bus.emit('message:new', this.msgDTO(s, m, ch)!);
        this.bus.emit('channel:update', this.channelDTO(s, ch));
        return this.msgDTO(s, m, ch)!;
      },
      sendDirectEphemeral: async (channelId, targetId, text, replyTo, ttlSec) => {
        await this.ready;
        const s = this.requireUnlocked();
        const ch = this.needChannel(s, channelId);
        const target = (targetId ?? '').toLowerCase();
        if (!isValidMemberId(target)) throw new BridgeError('INTERNAL', '成员 ID 无效');
        if (target === this.selfId(s)) throw new BridgeError('TARGET_FORBIDDEN', '不能给自己发送单聊');
        const member = ch.members.find((m) => m.id === target);
        if (!member) throw new BridgeError('TARGET_OFFLINE', '对方公钥尚未同步，暂时无法发送单聊消息');
        const ttl = this.validateEphemeralTtl(ttlSec);
        const online = member.status === 'online';
        const value = (text ?? '').trim();
        if (!value) throw new BridgeError('EMPTY_BODY', '消息内容为空');
        if (utf8(value).length > 64 * 1024) throw new BridgeError('FRAME_TOO_LARGE', '单条消息不能超过 64 KiB');
        if (replyTo) {
          const ref = s.workspace.messages.find((m) => m.channelId === ch.id && m.id === replyTo && m.peerId === target);
          if (!ref) throw new BridgeError('INTERNAL', '引用消息 ID 无效');
        }
        const m = this.addMessage(s, ch, target, KindDirectText, value, replyTo, null, target, online ? 'sending' : 'pending', ttl);
        this.scheduleBurn(s, m);
        if (online) this.scheduleAck(s, ch, m);
        this.bus.emit('message:new', this.msgDTO(s, m, ch)!);
        this.bus.emit('channel:update', this.channelDTO(s, ch));
        return this.msgDTO(s, m, ch)!;
      },
      failed: async (): Promise<FailedMessage[]> => {
        await this.ready;
        const s = this.requireUnlocked();
        const out: FailedMessage[] = [];
        for (const m of s.workspace.messages) {
          if (m.state !== 'failed') continue;
          const ch = s.workspace.channels.find((c) => c.id === m.channelId);
          out.push({
            id: m.id,
            channelId: m.channelId,
            channelName: ch?.name ?? '',
            conversation: m.peerId ? 'direct' : 'group',
            peerId: m.peerId ?? null,
            peerName: null,
            kind: m.kind,
            text: m.text,
            ts: m.ts,
            reason: '发送失败',
          });
        }
        out.sort((a, b) => b.ts - a.ts);
        return out;
      },
      deleteFailed: async (channelId, messageId) => {
        await this.ready;
        const s = this.requireUnlocked();
        const idx = s.workspace.messages.findIndex(
          (m) => m.channelId === channelId.toUpperCase() && m.id === messageId && m.state === 'failed',
        );
        if (idx >= 0) s.workspace.messages.splice(idx, 1);
      },
      clearFailed: async () => {
        await this.ready;
        const s = this.requireUnlocked();
        s.workspace.messages = s.workspace.messages.filter((m) => m.state !== 'failed');
      },
      recall: async (channelId, messageId) => {
        await this.ready;
        const s = this.requireUnlocked();
        const ch = this.needChannel(s, channelId);
        const m = s.workspace.messages.find((x) => x.channelId === ch.id && x.id === messageId);
        if (!m) throw new BridgeError('INTERNAL', '消息不存在');
        if (m.senderId !== this.selfId(s)) throw new BridgeError('INTERNAL', '只能撤回自己的消息');
        m.recalled = true;
        m.state = 'recalled';
        m.text = null;
        this.bus.emit('message:state', { channelId: ch.id, messageId, state: 'recalled', error: null });
        this.bus.emit('channel:update', this.channelDTO(s, ch));
      },
      markRead: async (channelId, messageId) => {
        await this.ready;
        const s = this.requireUnlocked();
        const ch = this.needChannel(s, channelId);
        const m = s.workspace.messages.find((x) => x.channelId === ch.id && x.id === messageId);
        if (!m) return;
        if (m.peerId) {
          const dm = { ...(s.workspace.dmUnread[ch.id] ?? {}) };
          delete dm[m.peerId];
          s.workspace.dmUnread[ch.id] = dm;
        } else {
          s.workspace.unread[ch.id] = 0;
        }
        this.bus.emit('read:update', { channelId: ch.id, memberId: this.selfId(s), messageId, ts: this.now() });
        this.bus.emit('channel:update', this.channelDTO(s, ch));
      },
      search: async (query, limit) => {
        await this.ready;
        const s = this.requireUnlocked();
        return this.mockSearch(s, query, limit, null, null);
      },
      searchInConversation: async (channelId, peerId, query, limit) => {
        await this.ready;
        const s = this.requireUnlocked();
        const ch = this.needChannel(s, channelId);
        return this.mockSearch(s, query, limit, ch, peerId ? peerId.toLowerCase() : null);
      },
    };

    this.transfers = {
      send: async (channelId, paths) => {
        await this.ready;
        const files: UploadFileInput[] = [];
        for (const p of paths) {
          const staged = this.staged.get(p);
          if (!staged?.bytes) throw new BridgeError('INTERNAL', '待发送文件已失效，请重新选择');
          files.push({ name: staged.name, mime: staged.mime ?? null, bytes: staged.bytes });
        }
        return this.transferSendUploads(files, channelId, null);
      },
      sendDirect: async (channelId, peerId, paths) => {
        await this.ready;
        const files: UploadFileInput[] = [];
        for (const p of paths) {
          const staged = this.staged.get(p);
          if (!staged?.bytes) throw new BridgeError('INTERNAL', '待发送文件已失效，请重新选择');
          files.push({ name: staged.name, mime: staged.mime ?? null, bytes: staged.bytes });
        }
        return this.transferSendUploads(files, channelId, peerId);
      },
      sendUploads: (channelId, files, peerId) => this.transferSendUploads(files, channelId, peerId ?? null),
      list: async (channelId) => {
        await this.ready;
        const s = this.requireUnlocked();
        const ch = this.needChannel(s, channelId);
        return s.workspace.transfers.filter((t) => t.channelId === ch.id).map((t) => this.transferDTO(t));
      },
      accept: async (transferId) => {
        await this.ready;
        const s = this.requireUnlocked();
        const t = s.workspace.transfers.find((x) => x.id === transferId);
        if (!t) throw new BridgeError('INTERNAL', '传输不存在');
        if (t.direction !== 'in') return;
        this.setTransferState(t, 'transferring');
        this.scheduleTransferComplete(t);
      },
      reject: async (transferId) => {
        await this.ready;
        const s = this.requireUnlocked();
        const t = s.workspace.transfers.find((x) => x.id === transferId);
        if (!t) throw new BridgeError('INTERNAL', '传输不存在');
        if (t.direction === 'in') this.setTransferState(t, 'canceled');
      },
      cancel: async (transferId) => {
        await this.ready;
        const s = this.requireUnlocked();
        const t = s.workspace.transfers.find((x) => x.id === transferId);
        if (!t) throw new BridgeError('INTERNAL', '传输不存在');
        if (t.state !== 'done') this.setTransferState(t, 'canceled');
      },
      saveAs: async (transferId, destPath) => {
        await this.ready;
        const s = this.requireUnlocked();
        const t = this.needTransfer(s, transferId);
        if (t.state !== 'done') throw new BridgeError('INTERNAL', '传输尚未完成');
        return this.platform.saveBinaryFile(sanitizeFileName(destPath || t.file.name), t.bytes, t.file.mime ?? 'application/octet-stream');
      },
      forward: async (transferId, targetChannelId, targetPeerId) => {
        await this.ready;
        const s = this.requireUnlocked();
        const src = this.needTransfer(s, transferId);
        if (src.state !== 'done') throw new BridgeError('INTERNAL', '仅已完成传输可转发');
        const targetCh = this.needChannel(s, targetChannelId);
        const peer = targetPeerId ? targetPeerId.toLowerCase() : null;
        if (peer) {
          if (peer === this.selfId(s)) throw new BridgeError('INTERNAL', '不能转发给自己');
          const m = targetCh.members.find((x) => x.id === peer);
          if (!m || m.status !== 'online') throw new BridgeError('TARGET_OFFLINE', '对方不在线或公钥尚未同步，转发失败');
        }
        const forwarded = await this.transferSendUploads([{ name: src.file.name, mime: src.file.mime, bytes: src.bytes }], targetCh.id, peer);
        return forwarded[0]!;
      },
      attachments: async (channelId, peerId) => {
        await this.ready;
        const s = this.requireUnlocked();
        const ch = this.needChannel(s, channelId);
        const peer = peerId ? peerId.toLowerCase() : null;
        return s.workspace.transfers
          .filter((t) => t.channelId === ch.id && (peer === null ? t.peerId === null : t.peerId === peer))
          .sort((a, b) => b.createdAt - a.createdAt)
          .map((t) => this.attachmentDTO(t));
      },
      allAttachments: async () => {
        await this.ready;
        const s = this.requireUnlocked();
        const out: GlobalAttachment[] = [];
        for (const t of s.workspace.transfers) {
          const ch = s.workspace.channels.find((c) => c.id === t.channelId);
          const cls = classifyPreview(t.file.name, t.file.size);
          out.push({
            id: t.id,
            channelId: t.channelId,
            channelName: ch?.name ?? '',
            conversation: t.peerId ? 'direct' : 'group',
            peerId: t.peerId,
            peerName: t.peerId ? (ch?.members.find((m) => m.id === t.peerId)?.displayName ?? t.peerId.slice(0, 4)) : null,
            messageId: t.messageId,
            senderId: t.senderId,
            senderName: t.senderId === this.selfId(s) ? this.selfName(s, t.channelId) : shortId(t.senderId),
            direction: t.direction,
            state: t.state,
            file: t.file,
            createdAt: t.createdAt,
            previewKind: cls.kind,
            previewable: cls.previewable,
            openable: false,
            encryption: { transport: 'e2ee', atRest: 'encrypted', preview: t.direction === 'in' ? 'plaintext-temp' : 'plaintext-source' },
          });
        }
        return out.sort((a, b) => b.createdAt - a.createdAt);
      },
      previewContent: async (transferId): Promise<PreviewContent> => {
        await this.ready;
        const s = this.requireUnlocked();
        const t = this.needTransfer(s, transferId);
        if (t.state !== 'done') throw new BridgeError('INTERNAL', '传输尚未完成，无法预览');
        const cls = classifyPreview(t.file.name, t.file.size);
        if (!cls.previewable) throw new BridgeError('INTERNAL', cls.reason ?? '该格式暂不支持在线预览');
        const built = buildPreviewFromBytes(t.file.name, t.file.mime, t.bytes);
        return {
          transferId: t.id,
          kind: built.kind,
          fileName: t.file.name,
          mime: t.file.mime,
          size: t.file.size,
          text: built.text,
          dataUrl: built.dataUrl,
          truncated: built.truncated,
          encryption: { transport: 'e2ee', atRest: 'encrypted', preview: t.direction === 'in' ? 'plaintext-temp' : 'plaintext-source' },
          cacheExpiresAt: null,
        };
      },
      openLocal: async () => {
        throw new BridgeError('INTERNAL', '移动端不支持调用本地应用打开文件，请使用在线预览');
      },
      cleanupPreviewCache: async (olderThanMs): Promise<PreviewCacheCleanup> => ({
        removedFiles: 0,
        freedBytes: 0,
        remainingFiles: 0,
        remainingBytes: 0,
        ttlMs: olderThanMs ?? 30 * 60_000,
        cleanedAt: this.now(),
      }),
    };

    this.relay = {
      status: async () => {
        await this.ready;
        const s = this.space();
        return this.relayState(s);
      },
      reconnect: async () => {
        await this.ready;
        const s = this.space();
        this.bus.emit('relay:state', this.relayState(s));
      },
      networks: async () => {
        await this.ready;
        const s = this.requireUnlocked();
        return s.workspace.networks.map((n) => ({ ...n }));
      },
      upsertNetwork: async (input) => {
        await this.ready;
        const s = this.requireUnlocked();
        const id = (input.id ?? '').trim() || `net-${bytesToHex(randomBytes(6))}`;
        const name = (input.name ?? '').trim();
        if (!name) throw new BridgeError('INTERNAL', '网络名称不能为空');
        const host = (input.host ?? '').trim();
        if (!host) throw new BridgeError('INTERNAL', '服务器地址不能为空');
        const port = Number(input.port);
        if (!Number.isInteger(port) || port < 1 || port > 65535) throw new BridgeError('INTERNAL', '端口无效');
        const rawWsPort = input.wsPort === undefined || input.wsPort === null || Number(input.wsPort) === 0
          ? (port === 9443 ? 9444 : Math.min(65535, port + 1))
          : Number(input.wsPort);
        if (!Number.isInteger(rawWsPort) || rawWsPort < 1 || rawWsPort > 65535) throw new BridgeError('INTERNAL', 'WebSocket 端口无效');
        const wsPort = rawWsPort;
        const channelId = (input.channelId ?? '').trim().toUpperCase();
        if (channelId && !isValidChannelId(channelId)) throw new BridgeError('CHANNEL_INVALID', '信道 ID 无效');
        const ts = this.now();
        const idx = s.workspace.networks.findIndex((n) => n.id === id);
        const profile: NetworkProfile =
          idx >= 0
            ? { ...s.workspace.networks[idx]!, id, name, host, port, wsPort, channelId, insecure: !!input.insecure, serverName: (input.serverName ?? '').trim(), tlsCaFile: (input.tlsCaFile ?? '').trim(), updatedAt: ts }
            : { id, name, host, port, wsPort, channelId, insecure: !!input.insecure, serverName: (input.serverName ?? '').trim(), tlsCaFile: (input.tlsCaFile ?? '').trim(), createdAt: ts, updatedAt: ts };
        if (idx >= 0) s.workspace.networks[idx] = profile;
        else s.workspace.networks.push(profile);
        return { ...profile };
      },
      removeNetwork: async (id) => {
        await this.ready;
        const s = this.requireUnlocked();
        if (s.workspace.channels.some((c) => c.networkId === id)) throw new BridgeError('INTERNAL', '存在绑定该网络的信道，无法删除');
        s.workspace.networks = s.workspace.networks.filter((n) => n.id !== id);
        if (s.workspace.activeNetworkId === id) s.workspace.activeNetworkId = '';
      },
      switchNetwork: async (id): Promise<RelaySwitchResult> => {
        await this.ready;
        const s = this.requireUnlocked();
        const network = s.workspace.networks.find((n) => n.id === id);
        if (!network) throw new BridgeError('INTERNAL', '网络不存在');
        const ch = s.workspace.channels.find((c) => c.networkId === network.id) ?? s.workspace.channels.find((c) => c.id === network.channelId);
        if (!ch) throw new BridgeError('CHANNEL_INVALID', '该网络尚未绑定信道，请先创建或导入信道');
        s.workspace.activeNetworkId = network.id;
        this.bus.emit('relay:state', this.relayState(s));
        return {
          network: { ...network },
          relay: this.relayState(s),
          channel: this.channelDTO(s, ch),
          members: ch.members.map((m) => this.memberDTO(s, ch, m)),
        };
      },
      testNetwork: async (input): Promise<NetworkTestResult> => {
        await this.ready;
        const host = (input.host ?? '').trim();
        const port = Number(input.port);
        if (!host || !Number.isInteger(port) || port < 1 || port > 65535) {
          return { ok: false, latencyMs: 0, message: '地址或端口无效', tlsFingerprint: '' };
        }
        return { ok: true, latencyMs: 12, message: 'Mock 模式：模拟连通成功', tlsFingerprint: '' };
      },
    };

    this.system = {
      clipboardCopy: async (text, sensitive) => {
        await this.ready;
        await this.platform.clipboardWrite(text);
        if (this.clipboardTimer) clearTimeout(this.clipboardTimer);
        const delay = sensitive ? 60_000 : 30_000;
        this.clipboard.pending = true;
        this.clipboard.sensitive = sensitive;
        this.clipboard.clearAt = this.now() + delay;
        this.clipboardTimer = setTimeout(() => {
          this.clipboard.pending = false;
          this.clipboard.clearAt = null;
          this.bus.emit('clipboard:cleared', { cleared: true, reason: 'timeout' });
        }, delay);
        return { pending: true, sensitive, clearAt: this.clipboard.clearAt };
      },
      clipboardCancel: async () => {
        if (this.clipboardTimer) clearTimeout(this.clipboardTimer);
        this.clipboardTimer = null;
        this.clipboard.pending = false;
        this.clipboard.clearAt = null;
        this.bus.emit('clipboard:cleared', { cleared: false, reason: 'canceled' });
        return { pending: false, sensitive: false, clearAt: null };
      },
      clipboardState: async () => ({ pending: this.clipboard.pending, sensitive: this.clipboard.sensitive, clearAt: this.clipboard.clearAt }),
      screenshotProtection: async () => ({ enabled: false, supported: false }),
      setScreenshotProtection: async () => ({ enabled: false, supported: false }),
      notify: async (request) => {
        await this.ready;
        if (!this.space().settings.notificationsEnabled) return { shown: false, transport: 'none', reason: '通知已关闭' };
        this.bus.emit('notify:show', request);
        return { shown: true, transport: 'in-app', reason: 'Mock 模式使用应用内通知' };
      },
      notifications: async () => ({
        enabled: this.space().settings.notificationsEnabled,
        sound: normalizeNotificationSound(this.space().settings.notificationSound),
      }),
      setNotificationsEnabled: async (enabled) => {
        await this.ready;
        const s = this.space();
        s.settings = { ...s.settings, notificationsEnabled: !!enabled };
        return { enabled: s.settings.notificationsEnabled, sound: normalizeNotificationSound(s.settings.notificationSound) };
      },
      setNotificationSound: async (sound) => {
        await this.ready;
        const s = this.space();
        const next = normalizeNotificationSound(sound);
        s.settings = { ...s.settings, notificationSound: next };
        return { enabled: s.settings.notificationsEnabled, sound: next };
      },
      language: async (): Promise<LanguageState> => {
        await this.ready;
        return { language: this.space().settings.language };
      },
      setLanguage: async (language) => {
        await this.ready;
        if (language !== 'zh-CN' && language !== 'en') throw new BridgeError('INTERNAL', '不支持的语言');
        const s = this.space();
        s.settings = { ...s.settings, language };
        return { language };
      },
      pickFiles: async () => {
        await this.ready;
        const files = await this.platform.pickFiles();
        return files.map((f) => {
          const path = `picked:${bytesToHex(randomBytes(6))}`;
          const staged = { ...f, path };
          this.staged.set(path, staged);
          return staged;
        });
      },
      pickImages: async () => {
        await this.ready;
        const raw = this.platform.pickImages ? await this.platform.pickImages() : await this.platform.pickFiles();
        const files = raw.filter((f) => (f.mime ?? '').toLowerCase().startsWith('image/') || /\.(png|jpe?g|gif|webp|bmp|heic|heif)$/i.test(f.name));
        return files.map((f) => {
          const path = `picked:${bytesToHex(randomBytes(6))}`;
          const staged = { ...f, path };
          this.staged.set(path, staged);
          return staged;
        });
      },
      recentFiles: async () => {
        await this.ready;
        return [];
      },
      pickSaveFile: (defaultName) => this.platform.pickSaveFile(defaultName),
      pickDirectory: (initialDir) => this.platform.pickDirectory(initialDir),
      profile: async () => {
        await this.ready;
        const s = this.space();
        return { nickname: s.settings.nickname, channelNicknames: { ...s.settings.channelNicknames } };
      },
      setProfile: async (nickname) => {
        await this.ready;
        const s = this.space();
        const nick = (nickname ?? '').trim();
        if (nick.length > 32) throw new BridgeError('INTERNAL', '昵称最多 32 字符');
        s.settings = { ...s.settings, nickname: nick };
        if (s.unlocked) for (const ch of s.workspace.channels) this.bus.emit('channel:update', this.channelDTO(s, ch));
        return { nickname: nick, channelNicknames: { ...s.settings.channelNicknames } };
      },
      setChannelNickname: async (channelId, nickname) => {
        await this.ready;
        const s = this.space();
        if (!isValidChannelId(channelId ?? '')) throw new BridgeError('CHANNEL_INVALID', '信道 ID 无效');
        const nick = (nickname ?? '').trim();
        if (nick.length > 32) throw new BridgeError('INTERNAL', '昵称最多 32 字符');
        const map = { ...s.settings.channelNicknames };
        if (nick) map[channelId.toUpperCase()] = nick;
        else delete map[channelId.toUpperCase()];
        s.settings = { ...s.settings, channelNicknames: map };
        if (s.unlocked) for (const ch of s.workspace.channels) this.bus.emit('channel:update', this.channelDTO(s, ch));
        return { nickname: s.settings.nickname, channelNicknames: { ...s.settings.channelNicknames } };
      },
      checkUpdate: async () => {
        await this.ready;
        try {
          this.updateInfo = await checkForUpdate({
            config: { ...UPDATE_CONFIG },
            fetchImpl: this.fetchImpl,
            platform: this.platform.platform === 'android' ? 'android' : this.platform.platform === 'ios' ? 'ios' : 'h5',
            now: this.now,
          });
          return { ...this.updateInfo.info, releaseUrl: this.updateInfo.releaseUrl };
        } catch {
          // Mock 未配置仓库时返回最新（不抛错，便于界面演示）。
          return {
            currentVersion: UPDATE_CONFIG.currentVersion,
            latestVersion: UPDATE_CONFIG.currentVersion,
            hasUpdate: false,
            title: '',
            notes: 'Mock 模式：未配置更新仓库，视为已是最新版本',
            publishedAt: '',
            assetName: '',
            assetSize: 0,
            canInstall: false,
            checkedAt: this.now(),
            releaseUrl: null,
          };
        }
      },
      downloadUpdate: async () => {
        await this.ready;
        if (!this.updateInfo || !this.updateInfo.info.hasUpdate) throw new BridgeError('INTERNAL', UPDATE_MESSAGES.upToDate);
        if (this.updateInfo.releaseUrl) this.platform.openUrl(this.updateInfo.releaseUrl);
      },
      debugCiphertext: async () => {
        await this.ready;
        return { enabled: this.space().settings.debugCiphertext };
      },
      setDebugCiphertext: async (enabled) => {
        await this.ready;
        const s = this.space();
        s.settings = { ...s.settings, debugCiphertext: !!enabled };
        return { enabled: s.settings.debugCiphertext };
      },
      autoReceiveLimit: async () => {
        await this.ready;
        const s = this.space();
        const raw = Number((s.settings as { autoReceiveMaxBytes?: number }).autoReceiveMaxBytes ?? 2 << 20);
        return { maxBytes: Number.isFinite(raw) && raw > 0 ? raw : 2 << 20 };
      },
      setAutoReceiveLimit: async (maxBytes) => {
        await this.ready;
        const s = this.space();
        const value = Math.floor(Number(maxBytes));
        if (!Number.isFinite(value) || value < 1 << 20 || value > 1 << 30) {
          throw new BridgeError('INTERNAL', '自动接收大小限制需在 1 MiB 到 1 GiB 之间');
        }
        s.settings = { ...s.settings, autoReceiveMaxBytes: value } as typeof s.settings;
        return { maxBytes: value };
      },
    };

    this.personalFiles = {
      dirs: async () => {
        await this.ready;
        const s = this.requireUnlocked();
        return s.workspace.dirs
          .map((d) => ({
            ...d,
            fileCount: s.workspace.files.filter((f) => f.dirId === d.id).length,
            dirCount: s.workspace.dirs.filter((x) => x.parentId === d.id).length,
          }))
          .sort((a, b) => a.createdAt - b.createdAt);
      },
      createDir: async (name, parentId) => {
        await this.ready;
        const s = this.requireUnlocked();
        const clean = (name ?? '').trim();
        if (!clean) throw new BridgeError('INTERNAL', '目录名称不能为空');
        if (parentId && !s.workspace.dirs.some((d) => d.id === parentId)) throw new BridgeError('INTERNAL', '父目录不存在');
        if (s.workspace.dirs.some((d) => d.parentId === (parentId ?? null) && d.name === clean)) {
          throw new BridgeError('INTERNAL', '同级目录已存在同名文件夹');
        }
        const ts = this.now();
        const dir: MockPersonalDir = { id: uuidString(uuidV7Bytes((n) => randomBytes(n), ts)), parentId: parentId ?? null, name: clean, createdAt: ts, updatedAt: ts };
        s.workspace.dirs.push(dir);
        return { ...dir, fileCount: 0, dirCount: 0 };
      },
      renameDir: async (dirId, name) => {
        await this.ready;
        const s = this.requireUnlocked();
        const dir = s.workspace.dirs.find((d) => d.id === dirId);
        if (!dir) throw new BridgeError('INTERNAL', '目录不存在');
        const clean = (name ?? '').trim();
        if (!clean) throw new BridgeError('INTERNAL', '目录名称不能为空');
        dir.name = clean;
        dir.updatedAt = this.now();
        return {
          ...dir,
          fileCount: s.workspace.files.filter((f) => f.dirId === dir.id).length,
          dirCount: s.workspace.dirs.filter((x) => x.parentId === dir.id).length,
        };
      },
      moveDir: async (dirId, parentId) => {
        await this.ready;
        const s = this.requireUnlocked();
        const dir = s.workspace.dirs.find((d) => d.id === dirId);
        if (!dir) throw new BridgeError('INTERNAL', '目录不存在');
        if (parentId === dirId) throw new BridgeError('INTERNAL', '不能移动到自身');
        if (parentId && !s.workspace.dirs.some((d) => d.id === parentId)) throw new BridgeError('INTERNAL', '目标目录不存在');
        let cur: MockPersonalDir | undefined = s.workspace.dirs.find((d) => d.id === parentId);
        while (cur) {
          if (cur.id === dirId) throw new BridgeError('INTERNAL', '不能移动到子目录');
          cur = cur.parentId ? s.workspace.dirs.find((d) => d.id === cur!.parentId) : undefined;
        }
        dir.parentId = parentId ?? null;
        dir.updatedAt = this.now();
        return {
          ...dir,
          fileCount: s.workspace.files.filter((f) => f.dirId === dir.id).length,
          dirCount: s.workspace.dirs.filter((x) => x.parentId === dir.id).length,
        };
      },
      deleteDir: async (dirId, recursive) => {
        await this.ready;
        const s = this.requireUnlocked();
        const dir = s.workspace.dirs.find((d) => d.id === dirId);
        if (!dir) throw new BridgeError('INTERNAL', '目录不存在');
        const hasChildren = s.workspace.dirs.some((d) => d.parentId === dirId) || s.workspace.files.some((f) => f.dirId === dirId);
        if (!recursive && hasChildren) throw new BridgeError('INTERNAL', '目录非空，需确认递归删除');
        const ids = new Set<string>([dirId]);
        let grew = true;
        while (grew) {
          grew = false;
          for (const d of s.workspace.dirs) {
            if (d.parentId && ids.has(d.parentId) && !ids.has(d.id)) {
              ids.add(d.id);
              grew = true;
            }
          }
        }
        s.workspace.dirs = s.workspace.dirs.filter((d) => !ids.has(d.id));
        s.workspace.files = s.workspace.files.filter((f) => !(f.dirId && ids.has(f.dirId)));
      },
      listFiles: async (dirId) => {
        await this.ready;
        const s = this.requireUnlocked();
        return s.workspace.files
          .filter((f) => (f.dirId ?? null) === (dirId ?? null))
          .sort((a, b) => b.createdAt - a.createdAt)
          .map((f) => this.personalFileDTO(f));
      },
      uploadFiles: async (dirId, paths) => {
        await this.ready;
        const files: UploadFileInput[] = [];
        for (const p of paths) {
          const staged = this.staged.get(p);
          if (!staged?.bytes) throw new BridgeError('INTERNAL', '待上传文件已失效，请重新选择');
          files.push({ name: staged.name, mime: staged.mime ?? null, bytes: staged.bytes });
        }
        return this.personalUploadBytes(files, dirId);
      },
      uploadBytes: (dirId, files) => this.personalUploadBytes(files, dirId),
      renameFile: async (fileId, name) => {
        await this.ready;
        const s = this.requireUnlocked();
        const f = s.workspace.files.find((x) => x.id === fileId);
        if (!f) throw new BridgeError('INTERNAL', '文件不存在');
        const clean = (name ?? '').trim();
        if (!clean) throw new BridgeError('INTERNAL', '文件名不能为空');
        f.name = clean;
        f.updatedAt = this.now();
        return this.personalFileDTO(f);
      },
      moveFile: async (fileId, dirId) => {
        await this.ready;
        const s = this.requireUnlocked();
        const f = s.workspace.files.find((x) => x.id === fileId);
        if (!f) throw new BridgeError('INTERNAL', '文件不存在');
        if (dirId && !s.workspace.dirs.some((d) => d.id === dirId)) throw new BridgeError('INTERNAL', '目标目录不存在');
        if (s.workspace.files.some((x) => x.id !== fileId && (x.dirId ?? null) === (dirId ?? null) && x.name === f.name)) {
          throw new BridgeError('INTERNAL', '目标目录已存在同名文件');
        }
        f.dirId = dirId ?? null;
        f.updatedAt = this.now();
        return this.personalFileDTO(f);
      },
      deleteFile: async (fileId) => {
        await this.ready;
        const s = this.requireUnlocked();
        const idx = s.workspace.files.findIndex((x) => x.id === fileId);
        if (idx < 0) throw new BridgeError('INTERNAL', '文件不存在');
        s.workspace.files.splice(idx, 1);
      },
      previewFile: async (fileId) => {
        await this.ready;
        const s = this.requireUnlocked();
        const f = s.workspace.files.find((x) => x.id === fileId);
        if (!f) throw new BridgeError('INTERNAL', '文件不存在');
        const cls = classifyPreview(f.name, f.size);
        if (!cls.previewable) throw new BridgeError('INTERNAL', cls.reason ?? '该格式暂不支持在线预览');
        const built = buildPreviewFromBytes(f.name, f.mime, f.bytes);
        return {
          fileId: f.id,
          kind: built.kind,
          fileName: f.name,
          mime: f.mime,
          size: f.size,
          text: built.text,
          dataUrl: built.dataUrl,
          truncated: built.truncated,
          encryption: { atRest: 'encrypted', preview: 'memory-only' },
        };
      },
      importAttachment: async (transferId, dirId) => {
        await this.ready;
        const s = this.requireUnlocked();
        const t = this.needTransfer(s, transferId);
        if (t.state !== 'done') throw new BridgeError('INTERNAL', '附件尚未接收完成，无法存入个人文件');
        const [file] = await this.personalUploadBytes(
          [{ name: t.file.name, mime: t.file.mime, bytes: t.bytes }],
          dirId,
          'attachment',
          t.channelId,
          t.peerId,
          t.messageId,
        );
        return file!;
      },
    };
  }

  /* ---------------- 内部辅助 ---------------- */

  private history(s: MockSpace, ch: MockChannel, peerId: string | null, before: string | null, limitInput: number): MessagePage {
    const limit = Math.min(200, Math.max(1, Math.trunc(limitInput || 50)));
    const all = s.workspace.messages
      .filter((m) => m.channelId === ch.id && (m.peerId ?? null) === peerId)
      .sort((a, b) => {
        const at = a.localTs && a.localTs > 0 ? a.localTs : a.ts;
        const bt = b.localTs && b.localTs > 0 ? b.localTs : b.ts;
        return at !== bt ? at - bt : a.id < b.id ? -1 : 1;
      });
    const end = before ? Math.max(0, all.findIndex((m) => m.id === before)) : all.length;
    const start = Math.max(0, end - limit);
    const items = all.slice(start, end).map((m) => this.msgDTO(s, m, ch)!);
    const hasMore = start > 0;
    return { items, nextCursor: hasMore ? items[0]!.id : null, hasMore };
  }

  private addMessage(
    s: MockSpace,
    ch: MockChannel,
    peerId: string | null,
    kind: number,
    text: string | null,
    replyTo: string | null,
    file: FileInfo | null,
    targetId: string | null,
    initialState: MessageState = 'sending',
    ttlSec = 0,
  ): MockMessage {
    const ts = this.now();
    const id = uuidString(uuidV7Bytes((n) => randomBytes(n), ts));
    const m: MockMessage = {
      id,
      channelId: ch.id,
      peerId,
      senderId: this.selfId(s),
      kind,
      ts,
      localTs: ts,
      state: initialState,
      text,
      file,
      replyTo: replyTo ?? null,
      targetId,
      recalled: false,
    };
    if (ttlSec > 0) {
      m.ttlSec = ttlSec;
      m.burnState = 'counting';
      m.burnAnchorTs = ts;
      m.burnAt = ts + ttlSec * 1000;
    }
    s.workspace.messages.push(m);
    return m;
  }

  private validateEphemeralTtl(ttlSec: number): number {
    if (!Number.isInteger(ttlSec) || ttlSec < 1 || ttlSec > 30) {
      throw new BridgeError('INTERNAL', '阅后即焚时长必须为 1–30 秒');
    }
    return ttlSec;
  }

  /** 为阅后即焚消息安排到期销毁（setTimeout 兼容 vitest fake timers）。 */
  private scheduleBurn(s: MockSpace, m: MockMessage): void {
    if (m.burnState !== 'counting' || !m.burnAt) return;
    const key = `${s.id}:${m.id}`;
    const prev = this.burnTimers.get(key);
    if (prev) clearTimeout(prev);
    const delay = Math.max(0, m.burnAt - this.now());
    const timer = setTimeout(() => {
      this.burnTimers.delete(key);
      this.burnMessage(s, m);
    }, delay);
    const handle = timer as unknown as { unref?: () => void };
    if (typeof handle.unref === 'function') handle.unref();
    this.burnTimers.set(key, timer);
  }

  /** 到期销毁：清除正文/回复/文件字段、保留销毁标记，并通知前端与信道预览。 */
  private burnMessage(s: MockSpace, m: MockMessage): void {
    if (m.burnState !== 'counting') return;
    m.burnState = 'burned';
    m.text = null;
    m.replyTo = null;
    m.file = null;
    m.burnAt = undefined;
    const ch = s.workspace.channels.find((c) => c.id === m.channelId);
    if (s.unlocked) {
      this.bus.emit('message:burned', { channelId: m.channelId, messageId: m.id, peerId: m.peerId });
      if (ch) this.bus.emit('channel:update', this.channelDTO(s, ch));
    }
  }

  /** 只读快照（调试/测试断言）。 */
  snapshot(): { channels: Channel[]; messages: Message[] } {
    const s = this.space();
    const messages: Message[] = [];
    for (const m of s.workspace.messages) {
      const dto = this.msgDTO(s, m);
      if (dto) messages.push(dto);
    }
    return {
      channels: s.workspace.channels.map((c) => this.channelDTO(s, c)),
      messages,
    };
  }

  private scheduleAck(s: MockSpace, ch: MockChannel, m: MockMessage): void {
    const finalize = (): void => {
      if (m.state !== 'sending') return;
      m.state = 'sent';
      this.bus.emit('message:state', { channelId: ch.id, messageId: m.id, state: 'sent', error: null });
      if (s.unlocked) this.bus.emit('channel:update', this.channelDTO(s, ch));
    };
    if (this.autoAckMs <= 0) finalize();
    else setTimeout(finalize, this.autoAckMs);
  }

  private mockSearch(s: MockSpace, query: string, limitInput: number, ch: MockChannel | null, peerId: string | null): MessageHit[] {
    const terms = (query ?? '').trim().toLowerCase().split(/\s+/).filter(Boolean);
    if (terms.length === 0) return [];
    const limit = Math.min(100, Math.max(1, Math.trunc(limitInput || 50)));
    const hits: MessageHit[] = [];
    for (const m of s.workspace.messages) {
      if (m.recalled || !m.text) continue;
      if (m.burnState === 'burned') continue;
      if (m.kind !== KindText && m.kind !== KindDirectText) continue;
      if (ch && m.channelId !== ch.id) continue;
      if (ch && (m.peerId ?? null) !== peerId) continue;
      const lower = m.text.toLowerCase();
      if (!terms.every((t) => lower.includes(t))) continue;
      const channel = s.workspace.channels.find((c) => c.id === m.channelId);
      const idx = lower.indexOf(terms[0]!);
      const start = Math.max(0, idx - 20);
      const end = Math.min(m.text.length, start + 80);
      let snippet = m.text.slice(start, end);
      if (start > 0) snippet = `…${snippet}`;
      if (end < m.text.length) snippet = `${snippet}…`;
      const dto = this.msgDTO(s, m, channel);
      if (!dto) continue;
      const peer = m.peerId;
      hits.push({
        message: dto,
        snippet,
        conversation: peer ? 'direct' : 'group',
        peerId: peer,
        peerName: peer ? (channel?.members.find((x) => x.id === peer)?.displayName ?? peer.slice(0, 4)) : null,
        channelName: channel?.name ?? '',
      });
    }
    hits.sort((a, b) => b.message.ts - a.message.ts);
    return hits.slice(0, limit);
  }

  private needTransfer(s: MockSpace, id: string): MockTransfer {
    const t = s.workspace.transfers.find((x) => x.id === id);
    if (!t) throw new BridgeError('INTERNAL', '传输不存在');
    return t;
  }

  private transferDTO(t: MockTransfer): Transfer {
    return {
      id: t.id,
      channelId: t.channelId,
      messageId: t.messageId,
      file: t.file,
      direction: t.direction,
      state: t.state,
      bytesDone: t.bytesDone,
      bytesTotal: t.file.size,
      chunksDone: t.chunksDone,
      chunksTotal: t.file.totalChunks,
      error: t.error ? new BridgeError('INTERNAL', t.error).toJSON() : null,
      peerId: t.peerId,
      createdAt: t.createdAt,
      senderId: t.senderId,
    };
  }

  private attachmentDTO(t: MockTransfer): Attachment {
    const cls = classifyPreview(t.file.name, t.file.size);
    return {
      id: t.id,
      channelId: t.channelId,
      peerId: t.peerId,
      messageId: t.messageId,
      senderId: t.senderId,
      direction: t.direction,
      state: t.state,
      file: t.file,
      createdAt: t.createdAt,
      previewKind: cls.kind,
      previewable: cls.previewable,
      openable: false,
      encryption: { transport: 'e2ee', atRest: 'encrypted', preview: t.direction === 'in' ? 'plaintext-temp' : 'plaintext-source' },
    };
  }

  private setTransferState(t: MockTransfer, state: TransferState): void {
    const prev = t.state;
    t.state = state;
    const dto = this.transferDTO(t);
    this.bus.emit('transfer:progress', dto);
    if (prev !== state) this.bus.emit('transfer:state', dto);
  }

  private scheduleTransferComplete(t: MockTransfer): void {
    const finish = (): void => {
      if (t.state === 'canceled' || t.state === 'failed') return;
      t.state = 'transferring';
      t.bytesDone = Math.floor(t.file.size / 2);
      t.chunksDone = Math.floor(t.file.totalChunks / 2);
      this.bus.emit('transfer:progress', this.transferDTO(t));
      const done = (): void => {
        if (t.state === 'canceled' || t.state === 'failed') return;
        t.state = 'done';
        t.bytesDone = t.file.size;
        t.chunksDone = t.file.totalChunks;
        const dto = this.transferDTO(t);
        this.bus.emit('transfer:progress', dto);
        this.bus.emit('transfer:state', dto);
        const s = this.space();
        const msg = s.workspace.messages.find((m) => m.id === t.messageId);
        if (msg) {
          msg.state = 'delivered';
          this.bus.emit('message:state', { channelId: t.channelId, messageId: t.messageId, state: 'delivered', error: null });
        }
      };
      if (this.autoTransferMs <= 0) done();
      else setTimeout(done, this.autoTransferMs);
    };
    if (this.autoTransferMs <= 0) finish();
    else setTimeout(finish, Math.max(0, Math.floor(this.autoTransferMs / 2)));
  }

  private async transferSendUploads(files: UploadFileInput[], channelId: string, peerId: string | null): Promise<Transfer[]> {
    await this.ready;
    const s = this.requireUnlocked();
    const ch = this.needChannel(s, channelId);
    if (!files || files.length === 0) throw new BridgeError('INTERNAL', '未选择文件');
    const target = peerId ? peerId.toLowerCase() : null;
    if (target) {
      if (!isValidMemberId(target)) throw new BridgeError('INTERNAL', '成员 ID 无效');
      if (target === this.selfId(s)) throw new BridgeError('INTERNAL', '不能给自己发送单聊附件');
      const m = ch.members.find((x) => x.id === target);
      if (!m || m.status !== 'online') throw new BridgeError('TARGET_OFFLINE', '对方不在线或公钥尚未同步，单聊附件无法发送');
    }
    const out: Transfer[] = [];
    for (const f of files) {
      if (!f.bytes) throw new BridgeError('INTERNAL', '文件内容为空');
      if (f.bytes.length > MAX_FILE_BYTES) throw new BridgeError('INTERNAL', '文件超过 2 GiB 上限');
      const id = bytesToHex(randomBytes(16));
      const ts = this.now();
      const file: FileInfo = {
        id,
        name: (f.name ?? '').trim() || 'file',
        size: f.bytes.length,
        mime: f.mime ?? null,
        blake3: bytesToHex(blake3Bytes(f.bytes)),
        totalChunks: chunksOf(f.bytes.length),
      };
      const messageId = uuidString(uuidV7Bytes((n) => randomBytes(n), ts));
      const msg: MockMessage = {
        id: messageId,
        channelId: ch.id,
        peerId: target,
        senderId: this.selfId(s),
        kind: KindFileOffer,
        ts,
        state: 'sent',
        text: null,
        file,
        replyTo: null,
        targetId: target,
        recalled: false,
      };
      s.workspace.messages.push(msg);
      const t: MockTransfer = {
        id,
        channelId: ch.id,
        peerId: target,
        messageId,
        file,
        direction: 'out',
        state: 'offering',
        bytesDone: 0,
        chunksDone: 0,
        createdAt: ts,
        senderId: this.selfId(s),
        bytes: f.bytes.slice(),
        error: null,
      };
      s.workspace.transfers.push(t);
      this.bus.emit('message:new', this.msgDTO(s, msg, ch)!);
      this.bus.emit('transfer:state', this.transferDTO(t));
      this.scheduleTransferComplete(t);
      out.push(this.transferDTO(t));
    }
    this.bus.emit('channel:update', this.channelDTO(s, ch));
    return out;
  }

  private personalFileDTO(f: MockPersonalFile): import('./types').PersonalFile {
    const cls = classifyPreview(f.name, f.size);
    return {
      id: f.id,
      dirId: f.dirId,
      name: f.name,
      size: f.size,
      mime: f.mime,
      blake3: f.blake3,
      totalChunks: f.totalChunks,
      createdAt: f.createdAt,
      updatedAt: f.updatedAt,
      sourceKind: f.sourceKind,
      sourceChannelId: f.sourceChannelId,
      sourcePeerId: f.sourcePeerId,
      sourceMessageId: f.sourceMessageId,
      previewKind: cls.kind,
      previewable: cls.previewable,
      encryption: { atRest: 'encrypted', preview: 'memory-only' },
    };
  }

  private async personalUploadBytes(
    files: UploadFileInput[],
    dirId: string | null,
    sourceKind: 'upload' | 'attachment' = 'upload',
    sourceChannelId: string | null = null,
    sourcePeerId: string | null = null,
    sourceMessageId: string | null = null,
  ): Promise<import('./types').PersonalFile[]> {
    await this.ready;
    const s = this.requireUnlocked();
    if (!files || files.length === 0) throw new BridgeError('INTERNAL', '未选择文件');
    if (dirId && !s.workspace.dirs.some((d) => d.id === dirId)) throw new BridgeError('INTERNAL', '目录不存在');
    const out: import('./types').PersonalFile[] = [];
    for (const f of files) {
      const name = (f.name ?? '').trim();
      if (!name) throw new BridgeError('INTERNAL', '文件名不能为空');
      if (s.workspace.files.some((x) => (x.dirId ?? null) === (dirId ?? null) && x.name === name)) {
        throw new BridgeError('INTERNAL', '该目录已存在同名文件');
      }
      const ts = this.now();
      const rec: MockPersonalFile = {
        id: uuidString(uuidV7Bytes((n) => randomBytes(n), ts)),
        dirId: dirId ?? null,
        name,
        size: f.bytes.length,
        mime: f.mime ?? previewKindOf(name) === 'unsupported' ? (f.mime ?? null) : (f.mime ?? null),
        blake3: bytesToHex(blake3Bytes(f.bytes)),
        totalChunks: chunksOf(f.bytes.length),
        createdAt: ts,
        updatedAt: ts,
        sourceKind,
        sourceChannelId,
        sourcePeerId,
        sourceMessageId,
        bytes: f.bytes.slice(),
      };
      s.workspace.files.push(rec);
      out.push(this.personalFileDTO(rec));
    }
    return out;
  }
}

function shortId(id: string): string {
  return (id ?? '').slice(0, 4).toUpperCase();
}

export function createMockBridge(options: MockBridgeOptions = {}): CryHubBridge {
  return new MockBridge(options);
}
