/**
 * 内存版 CryHubBridge（mock 数据源）。
 *
 * 契约：与 types.ts 的 CryHubBridge 完全同形；本轮（P0-2）前端只跑 mock，不接 Wails 生成物。
 * 约束：
 *  - 状态只在内存，绝不写 localStorage / sessionStorage / IndexedDB（消息明文不落盘）。
 *  - ID 确定性生成（计数器派生），便于测试与视觉回归。
 *  - 延迟与失败可注入：injectFailure({ method, error })，用于验证 UI 的失败分支。
 *  - 所有 reject 都是 BridgeError（实现 AppError 形状）。
 */

import { BridgeError } from './errors';
import type {
  AppInfo,
  AppError,
  AppApi,
  Attachment,
  BackupInfo,
  Bootstrap,
  Channel,
  ChannelApi,
  ChannelSAS,
  CiphertextDebugState,
  ClipboardState,
  ConversationKind,
  CryHubBridge,
  EventBus,
  EventMap,
  FileInfo,
  GlobalAttachment,
  Member,
  Message,
  MessageHit,
  MessagePage,
  MessageState,
  NotificationSettings,
  NotifyRequest,
  NotifyResult,
  PersonalDir,
  PersonalEncryptionState,
  PersonalFile,
  PersonalFilesApi,
  PersonalPreview,
  RelayState,
  ScreenshotProtectionState,
  SystemApi,
  Transfer,
  TransferApi,
  UpdateInfo,
  VaultState,
  VaultApi,
  SpaceInfo,
  MessageApi,
  RelayApi,
  FailedMessage,
  NetworkProfile,
  NetworkProfileInput,
  NetworkTestResult,
  PickedFile,
  PreviewCacheCleanup,
  PreviewContent,
  ProfileSettings,
  RetainedStorageDir,
  RelaySwitchResult,
  StorageMigrationRequest,
  StorageMigrationResult,
  StorageSettings,
  Language,
  LanguageState,
  VaultCreateOptions,
  VaultSetupDefaults,
} from './types';
import { CONTRACT_VERSION } from './types';
import { PREVIEW_MAX_BYTES, encryptionOfDirection, previewKindOf } from '@/utils/files';

export interface MockOptions {
  /** 每次调用的模拟耗时，默认 90ms；0 表示同步返回 */
  latencyMs?: number;
}

export interface MockFailure {
  method: keyof CryHubBridge | string;
  error: AppError;
}

export interface MockBridge extends CryHubBridge {
  /** 注入一次失败（命中后自动移除）；用于演示错误分支 */
  injectFailure(failure: MockFailure): void;
  /** 清空注入与全部内存态，回到首次启动 */
  reset(): void;
  /** 只读快照，便于调试与测试断言 */
  snapshot(): {
    vault: VaultState;
    relay: RelayState;
    channels: Channel[];
    messages: Record<string, Message[]>;
    attention: { active: boolean; unread: number };
  };
}

type AnyHandler = (payload: unknown) => void;

const MEMBERS: Member[] = [
  {
    id: '3F9A1C4B8D2E6A70',
    fingerprint: '3F9A-7B21-C4E8-1A0D',
    displayName: '我',
    status: 'online',
    isSelf: true,
    trust: 'verified',
    keyChanged: false,
    lastSeen: null,
    terminalType: 'desktop',
  },
  {
    id: '7B21C4E81A0D3F9A',
    fingerprint: '7B21-C4E8-1A0D-3F9A',
    displayName: '李工',
    status: 'online',
    isSelf: false,
    trust: 'tofu',
    keyChanged: false,
    lastSeen: null,
    terminalType: 'desktop',
  },
  {
    id: 'C4E81A0D3F9A7B21',
    fingerprint: 'C4E8-1A0D-3F9A-7B21',
    displayName: '王敏',
    status: 'away',
    isSelf: false,
    trust: 'tofu',
    keyChanged: false,
    lastSeen: null,
    terminalType: 'mobile',
  },
  {
    id: '1A0D3F9A7B21C4E8',
    fingerprint: '1A0D-3F9A-7B21-C4E8',
    displayName: '赵岩',
    status: 'offline',
    isSelf: false,
    trust: 'tofu',
    keyChanged: false,
    lastSeen: null,
    terminalType: 'desktop',
  },
  {
    id: '88FF2B6D9E0C4A17',
    fingerprint: '88FF-2B6D-9E0C-4A17',
    displayName: '陈曦',
    status: 'offline',
    isSelf: false,
    trust: 'conflict',
    keyChanged: true,
    lastSeen: null,
    terminalType: 'mobile',
  },
];

const MINUTE = 60_000;
const HOUR = 60 * MINUTE;
const DAY = 24 * HOUR;

interface MockState {
  vault: VaultState;
  password: string | null;
  relay: RelayState;
  networks: NetworkProfile[];
  activeNetworkId: string;
  language: Language;
  profile: ProfileSettings;
  channels: Channel[];
  members: Record<string, Member[]>;
  messages: Record<string, Message[]>;
  transfers: Transfer[];
  screenshot: ScreenshotProtectionState;
  notifications: NotificationSettings;
  /** 任务栏/原生注意态最近一次设置值（mock 调试用）。 */
  attention: { active: boolean; unread: number };
  debugCiphertext: boolean;
  personalDirs: PersonalDir[];
  personalFiles: PersonalFile[];
}

function clone<T>(value: T): T {
  return structuredClone(value);
}

function detectPlatform(): AppInfo['platform'] {
  const ua = typeof navigator === 'undefined' ? '' : navigator.userAgent;
  if (ua.includes('Win')) return 'windows';
  if (ua.includes('Mac')) return 'darwin';
  return 'linux';
}

export function createMockBridge(options: MockOptions = {}): MockBridge {
  const latencyMs = options.latencyMs ?? 90;
  const baseNow = Date.now();

  let seq = 0;
  const nextId = (prefix: string): string => {
    seq += 1;
    return `${prefix}-${seq.toString().padStart(4, '0')}`;
  };

  const handlers = new Map<keyof EventMap, Set<AnyHandler>>();

  function emit<K extends keyof EventMap>(name: K, payload: EventMap[K]): void {
    const set = handlers.get(name);
    if (!set) return;
    for (const handler of Array.from(set)) {
      (handler as unknown as (p: EventMap[K]) => void)(payload);
    }
  }

  const events: EventBus = {
    on(name, handler) {
      const set = handlers.get(name) ?? new Set<AnyHandler>();
      set.add(handler as unknown as AnyHandler);
      handlers.set(name, set);
      return () => {
        events.off(name, handler);
      };
    },
    once(name, handler) {
      const wrapper = (payload: EventMap[typeof name]): void => {
        events.off(name, handler);
        (handler as (p: EventMap[typeof name]) => void)(payload);
      };
      return events.on(name, wrapper);
    },
    off(name, handler) {
      handlers.get(name)?.delete(handler as unknown as AnyHandler);
    },
  };

  const failures: MockFailure[] = [];

  function takeFailure(method: string): AppError | null {
    const index = failures.findIndex((f) => f.method === method);
    if (index < 0) return null;
    const [failure] = failures.splice(index, 1);
    return failure ? failure.error : null;
  }

  function delay(method: string): Promise<void> {
    const failure = takeFailure(method);
    const wait = latencyMs > 0 ? new Promise<void>((resolve) => setTimeout(resolve, latencyMs)) : Promise.resolve();
    return wait.then(() => {
      if (failure) throw new BridgeError(failure.code, failure.message, failure);
    });
  }

  function seed(): MockState {
    const channelSeed: Array<{
      id: string;
      name: string;
      role: Channel['role'];
      keyId: string;
      memberIds: string[];
      unread: number;
      muted: boolean;
    }> = [
      {
        id: 'K7M3P2Q9R4T6V8WX',
        name: '研发信道',
        role: 'owner',
        keyId: '3a7f',
        memberIds: ['3F9A1C4B8D2E6A70', '7B21C4E81A0D3F9A', 'C4E81A0D3F9A7B21', '1A0D3F9A7B21C4E8'],
        unread: 0,
        muted: false,
      },
      {
        id: 'A2B4C6D8E9F3G5H7',
        name: '产品信道',
        role: 'member',
        keyId: '7c12',
        memberIds: ['3F9A1C4B8D2E6A70', 'C4E81A0D3F9A7B21', '88FF2B6D9E0C4A17'],
        unread: 2,
        muted: false,
      },
      {
        id: 'M5N7P9Q2R4T6V8W1',
        name: '设计信道',
        role: 'member',
        keyId: 'b104',
        memberIds: ['3F9A1C4B8D2E6A70', '7B21C4E81A0D3F9A', '88FF2B6D9E0C4A17'],
        unread: 0,
        muted: true,
      },
    ];

    const channels: Channel[] = channelSeed.map((seedItem, index) => {
      const members = MEMBERS.filter((m) => seedItem.memberIds.includes(m.id));
      return {
        id: seedItem.id,
        name: seedItem.name,
        role: seedItem.role,
        keyId: seedItem.keyId,
        memberCount: members.length,
        onlineCount: members.filter((m) => m.status === 'online').length,
        unread: seedItem.unread,
        dmUnread: 0,
        muted: seedItem.muted,
        archived: false,
        relayAddr: '127.0.0.1:9443',
        lastMessage: null,
        createdAt: baseNow - (index + 3) * DAY,
        lastActiveAt: baseNow - (index + 1) * HOUR,
        watermarkEnabled: true,
        watermarkCode: mockWatermarkCode(seedItem.id),
      };
    });

    const messages: Record<string, Message[]> = {
      K7M3P2Q9R4T6V8WX: [
        {
          id: '01JC8X2K3M4N5P6Q7R8S9T0V1W',
          channelId: 'K7M3P2Q9R4T6V8WX',
          senderId: '7B21C4E81A0D3F9A',
          senderName: '李工',
          kind: 1,
          ts: baseNow - 3 * HOUR,
          state: 'received',
          mine: false,
          text: '契约里 bridge 的错误码就用 docs/03 §6 那 20 个，别自己造名字。',
          file: null,
          replyTo: null,
          recalled: false,
        },
        {
          id: '01JC8X3A4B5C6D7E8F9G0H1J2K',
          channelId: 'K7M3P2Q9R4T6V8WX',
          senderId: '3F9A1C4B8D2E6A70',
          senderName: '我',
          kind: 1,
          ts: baseNow - 2 * HOUR - 20 * MINUTE,
          state: 'delivered',
          mine: true,
          text: '已按 §5 落 types.ts，mock 也实现了同一接口，组件只 import @/bridge。',
          file: null,
          replyTo: null,
          recalled: false,
        },
        {
          id: '01JC8X4B5C6D7E8F9G0H1J2K3M',
          channelId: 'K7M3P2Q9R4T6V8WX',
          senderId: 'C4E81A0D3F9A7B21',
          senderName: '王敏',
          kind: 2,
          ts: baseNow - 90 * MINUTE,
          state: 'received',
          mine: false,
          text: null,
          file: {
            id: 'file-0001',
            name: 'design.fig',
            size: 12_582_912,
            mime: 'application/octet-stream',
            blake3: '9f2c4d6e8a0b1c3d5e7f9a0b1c3d5e7f9a0b1c3d5e7f9a0b1c3d5e7f9a0b1c3d',
            totalChunks: 48,
          },
          replyTo: null,
          recalled: false,
        },
        {
          id: '3f6c2b1a-9d8e-4f7a-b6c5-d4e3f2a1b0c9',
          channelId: 'K7M3P2Q9R4T6V8WX',
          senderId: '7B21C4E81A0D3F9A',
          senderName: '李工',
          kind: 2,
          ts: baseNow - 40 * MINUTE,
          state: 'received',
          mine: false,
          text: null,
          file: {
            id: 'a1b2c3d4e5f60718293a4b5c6d7e8f90',
            name: '架构评审纪要.md',
            size: 4096,
            mime: 'text/markdown',
            blake3: 'b7e1c9a2d4f60718293a4b5c6d7e8f90a1b2c3d4e5f60718293a4b5c6d7e8f90',
            totalChunks: 1,
          },
          replyTo: null,
          recalled: false,
        },
        {
          id: '01JC8X5C6D7E8F9G0H1J2K3M4N',
          channelId: 'K7M3P2Q9R4T6V8WX',
          senderId: '3F9A1C4B8D2E6A70',
          senderName: '我',
          kind: 1,
          ts: baseNow - 21 * MINUTE,
          state: 'sent',
          mine: true,
          text: '收到，明早对一下。',
          file: null,
          replyTo: '01JC8X4B5C6D7E8F9G0H1J2K3M',
          recalled: false,
        },
      ],
      A2B4C6D8E9F3G5H7: [
        {
          id: '01JC8X6D7E8F9G0H1J2K3M4N5P',
          channelId: 'A2B4C6D8E9F3G5H7',
          senderId: 'C4E81A0D3F9A7B21',
          senderName: '王敏',
          kind: 1,
          ts: baseNow - 26 * HOUR,
          state: 'received',
          mine: false,
          text: '下周的验收只保留四条命令，报告里别再写「均通过」。',
          file: null,
          replyTo: null,
          recalled: false,
        },
        {
          id: '01JC8X7E8F9G0H1J2K3M4N5P6Q',
          channelId: 'A2B4C6D8E9F3G5H7',
          senderId: '88FF2B6D9E0C4A17',
          senderName: '陈曦',
          kind: 1,
          ts: baseNow - 5 * HOUR,
          state: 'received',
          mine: false,
          text: '成员公钥变了，先看指纹再放行。',
          file: null,
          replyTo: null,
          recalled: false,
        },
      ],
      M5N7P9Q2R4T6V8W1: [],
    };

    // 2.1 增补：预置一条未读单聊会话（同一信道内与李工 1:1），体现群聊/单聊隔离。
    (messages['K7M3P2Q9R4T6V8WX'] as Message[]).push(
      {
        id: '01JC8XD1E2F3G4H5J6K7M8N9P0Q',
        channelId: 'K7M3P2Q9R4T6V8WX',
        senderId: '7B21C4E81A0D3F9A',
        senderName: '李工',
        kind: 12,
        ts: baseNow - 15 * MINUTE,
        state: 'received',
        mine: false,
        text: '这条单聊只有你和我在同一信道内可见。',
        file: null,
        replyTo: null,
        recalled: false,
        targetId: '3F9A1C4B8D2E6A70',
      },
      {
        id: '01JC8XD2F3G4H5J6K7M8N9P0Q1R',
        channelId: 'K7M3P2Q9R4T6V8WX',
        senderId: '3F9A1C4B8D2E6A70',
        senderName: '我',
        kind: 12,
        ts: baseNow - 12 * MINUTE,
        state: 'delivered',
        mine: true,
        text: '收到，群聊消息仍留在群会话里。',
        file: null,
        replyTo: null,
        recalled: false,
        targetId: '7B21C4E81A0D3F9A',
      },
      {
        id: 'a7d1c3e5-6b8f-4a2c-9d0e-1f2a3b4c5d6e',
        channelId: 'K7M3P2Q9R4T6V8WX',
        senderId: '3F9A1C4B8D2E6A70',
        senderName: '我',
        kind: 12,
        ts: baseNow - 10 * MINUTE,
        state: 'delivered',
        mine: true,
        text: null,
        file: {
          id: 'b2c3d4e5f60718293a4b5c6d7e8f90a1',
          name: '接口清单.csv',
          size: 1280,
          mime: 'text/csv',
          blake3: 'c8e2d0b3e5f60718293a4b5c6d7e8f90a1b2c3d4e5f60718293a4b5c6d7e8f90',
          totalChunks: 1,
        },
        replyTo: null,
        recalled: false,
        targetId: '7B21C4E81A0D3F9A',
      },
    );

    for (const seedItem of channelSeed) {
      const channel = channels.find((c) => c.id === seedItem.id);
      if (!channel) continue;
      const list = messages[channel.id] ?? [];
      const groupList = list.filter((item) => item.kind !== 12 && !item.targetId);
      const last = groupList[groupList.length - 1];
      if (last) {
        channel.lastMessage = {
          id: last.id,
          senderId: last.senderId,
          kind: last.kind,
          text: last.text,
          ts: last.ts,
        };
        channel.lastActiveAt = last.ts;
      }
      channel.onlineCount = MEMBERS.filter(
        (m) => m.status === 'online' && seedItem.memberIds.includes(m.id),
      ).length;
    }

    const membersMap: Record<string, Member[]> = {};
    for (const channel of channelSeed) {
      const list = clone(MEMBERS.filter((m) => channel.memberIds.includes(m.id)));
      for (const member of list) member.unread = 0;
      if (channel.id === 'K7M3P2Q9R4T6V8WX') {
        const peer = list.find((m) => m.id === '7B21C4E81A0D3F9A');
        if (peer) peer.unread = 1;
      }
      membersMap[channel.id] = list;
      const dto = channels.find((c) => c.id === channel.id);
      if (dto) dto.dmUnread = list.reduce((sum, m) => sum + (m.unread ?? 0), 0);
    }

    const networks: NetworkProfile[] = [
      {
        id: 'net-local',
        name: '本地中继',
        host: '127.0.0.1',
        port: 9443,
        wsPort: 9444,
        channelId: '',
        insecure: true,
        serverName: '',
        tlsCaFile: '',
        createdAt: baseNow - 7 * DAY,
        updatedAt: baseNow - 2 * DAY,
      },
      {
        id: 'net-team',
        name: '团队中继',
        host: '10.0.0.8',
        port: 9443,
        wsPort: 9444,
        channelId: '',
        insecure: false,
        serverName: 'relay.team.internal',
        tlsCaFile: 'C:\\CryHub\\ca.pem',
        createdAt: baseNow - 6 * DAY,
        updatedAt: baseNow - 3 * DAY,
      },
      {
        id: 'net-design',
        name: '设计中继',
        host: '127.0.0.1',
        port: 9443,
        wsPort: 9444,
        channelId: '',
        insecure: true,
        serverName: '',
        tlsCaFile: '',
        createdAt: baseNow - 5 * DAY,
        updatedAt: baseNow - 4 * DAY,
      },
    ];
    const seedBindings = ['net-local', 'net-team', 'net-design'];
    channels.forEach((channel, index) => {
      const bound = networks.find((item) => item.id === seedBindings[index]);
      if (bound) {
        channel.networkId = bound.id;
        channel.networkName = bound.name;
        channel.relayAddr = `${bound.host}:${bound.port}`;
      }
    });

    return {
      vault: {
        state: 'uninitialized',
        autoLockMinutes: 10,
        vaultVersion: 1,
        lastError: null,
        spaceId: 'default',
        spaceName: '默认空间',
        passwordHint: '',
      },
      password: null,
      relay: {
        state: 'active',
        addr: '127.0.0.1:9443',
        tlsFingerprint: null,
        since: baseNow - 42 * MINUTE,
        attempt: 0,
        nextRetryMs: 0,
        lastError: null,
        networkId: 'net-local',
        networkName: '本地中继',
        channelId: channels[0]?.id ?? '',
      },
      networks,
      activeNetworkId: 'net-local',
      language: 'zh-CN',
      profile: { nickname: '', channelNicknames: {} },
      channels,
      members: membersMap,
      messages,
      transfers: [
        {
          id: '7c1f0a2b3d4e5f60718293a4b5c6d7e8',
          channelId: 'K7M3P2Q9R4T6V8WX',
          messageId: '3f6c2b1a-9d8e-4f7a-b6c5-d4e3f2a1b0c9',
          file: {
            id: 'a1b2c3d4e5f60718293a4b5c6d7e8f90',
            name: '架构评审纪要.md',
            size: 4096,
            mime: 'text/markdown',
            blake3: 'b7e1c9a2d4f60718293a4b5c6d7e8f90a1b2c3d4e5f60718293a4b5c6d7e8f90',
            totalChunks: 1,
          },
          direction: 'in',
          state: 'done',
          bytesDone: 4096,
          bytesTotal: 4096,
          chunksDone: 1,
          chunksTotal: 1,
          error: null,
          peerId: null,
          createdAt: baseNow - 40 * MINUTE,
          senderId: '7B21C4E81A0D3F9A',
        },
        {
          id: '8d2a1b3c4e5f60718293a4b5c6d7e8f9',
          channelId: 'K7M3P2Q9R4T6V8WX',
          messageId: 'a7d1c3e5-6b8f-4a2c-9d0e-1f2a3b4c5d6e',
          file: {
            id: 'b2c3d4e5f60718293a4b5c6d7e8f90a1',
            name: '接口清单.csv',
            size: 1280,
            mime: 'text/csv',
            blake3: 'c8e2d0b3e5f60718293a4b5c6d7e8f90a1b2c3d4e5f60718293a4b5c6d7e8f90',
            totalChunks: 1,
          },
          direction: 'out',
          state: 'done',
          bytesDone: 1280,
          bytesTotal: 1280,
          chunksDone: 1,
          chunksTotal: 1,
          error: null,
          peerId: '7B21C4E81A0D3F9A',
          createdAt: baseNow - 10 * MINUTE,
          senderId: '3F9A1C4B8D2E6A70',
        },
        {
          id: '9e3b2c4d5f60718293a4b5c6d7e8f901',
          channelId: 'A2B4C6D8E9F3G5H7',
          messageId: '',
          file: {
            id: 'c3d4e5f60718293a4b5c6d7e8f90a1b2',
            name: '验收截图.png',
            size: 131072,
            mime: 'image/png',
            blake3: 'd9f3e1c4f60718293a4b5c6d7e8f90a1b2c3d4e5f60718293a4b5c6d7e8f90a1',
            totalChunks: 1,
          },
          direction: 'in',
          state: 'done',
          bytesDone: 131072,
          bytesTotal: 131072,
          chunksDone: 1,
          chunksTotal: 1,
          error: null,
          peerId: null,
          createdAt: baseNow - 2 * HOUR,
          senderId: 'C4E81A0D3F9A7B21',
        },
      ],
      personalDirs: [],
      personalFiles: [],
      screenshot: {
        enabled: false,
        supported: detectPlatform() === 'windows' || detectPlatform() === 'darwin',
      },
      notifications: { enabled: true },
      attention: { active: false, unread: 0 },
      debugCiphertext: false,
    };
  }

  let state: MockState = seed();
  const burnTimers = new Map<string, number>();

  function clearBurnTimers(): void {
    for (const timer of burnTimers.values()) window.clearTimeout(timer);
    burnTimers.clear();
  }

  /** Mock 水印追溯码：稳定 8 位大写 hex 占位（不要求与真实 HKDF 相同）。 */
  function mockWatermarkCode(channelId: string): string {
    let h = 2166136261;
    for (const ch of `${channelId.toUpperCase()}3F9A1C4B8D2E6A70`) {
      h ^= ch.charCodeAt(0);
      h = Math.imul(h, 16777619) >>> 0;
    }
    return h.toString(16).toUpperCase().padStart(8, '0').slice(0, 8);
  }

  interface MockSpaceRecord {
    id: string;
    name: string;
    createdAt: number;
    password: string | null;
    hint: string;
    chatDir?: string;
    filesDir?: string;
    retained?: RetainedStorageDir[];
    data: {
      channels: Channel[];
      members: Record<string, Member[]>;
      messages: Record<string, Message[]>;
      transfers: Transfer[];
      personalDirs: PersonalDir[];
      personalFiles: PersonalFile[];
      relay: RelayState;
      networks: NetworkProfile[];
      activeNetworkId: string;
      profile: ProfileSettings;
      debugCiphertext: boolean;
    };
  }

  function spaceDataOf(source: MockState): MockSpaceRecord['data'] {
    return clone({
      channels: source.channels,
      members: source.members,
      messages: source.messages,
      transfers: source.transfers,
      personalDirs: source.personalDirs,
      personalFiles: source.personalFiles,
      relay: source.relay,
      networks: source.networks,
      activeNetworkId: source.activeNetworkId,
      profile: source.profile,
      debugCiphertext: source.debugCiphertext,
    });
  }

  /* 2.4：存储目录与保留旧目录（mock 只记录路径与迁移结果，不读写磁盘）。 */
  const MOCK_STORAGE_ROOT = 'C:\\Users\\mock\\AppData\\Roaming\\CryHub';

  function defaultChatDirOf(spaceId: string): string {
    return spaceId === 'default'
      ? `${MOCK_STORAGE_ROOT}\\vault`
      : `${MOCK_STORAGE_ROOT}\\spaces\\${spaceId}`;
  }

  function defaultFilesDirOf(chatDir: string): string {
    return `${chatDir.replace(/[\\/]+$/, '')}\\files`;
  }

  function sameMockDir(a: string, b: string): boolean {
    return a.replace(/[\\/]+$/, '').toLowerCase() === b.replace(/[\\/]+$/, '').toLowerCase();
  }

  function dirsNestedMock(a: string, b: string): boolean {
    const norm = (value: string): string => value.replace(/\//g, '\\').replace(/\\+$/, '').toLowerCase();
    const x = norm(a);
    const y = norm(b);
    return x === y || x.startsWith(`${y}\\`) || y.startsWith(`${x}\\`);
  }

  function validateMockDir(raw: string): string {
    const p = raw.trim();
    if (p === '') return '';
    const isAbs = /^[A-Za-z]:[\\/]/.test(p) || /^\\\\[^\\]/.test(p) || p.startsWith('/');
    if (!isAbs) throw new BridgeError('INTERNAL', '目录必须为绝对路径');
    const clean = p.replace(/[\\/]+$/, '');
    if (clean === '' || /^[A-Za-z]:$/.test(clean) || clean === '.') {
      throw new BridgeError('INTERNAL', '不能选择磁盘根目录');
    }
    return clean;
  }

  let spaceRecords: MockSpaceRecord[] = [];

  interface MockStorageState {
    chatDir: string;
    filesDir: string;
    retained: RetainedStorageDir[];
  }

  function ensureMockStorage(record: MockSpaceRecord | undefined, spaceId: string): MockStorageState {
    if (!record) {
      const chatDir = defaultChatDirOf(spaceId);
      return { chatDir, filesDir: defaultFilesDirOf(chatDir), retained: [] };
    }
    if (record.chatDir === undefined || record.chatDir === '') record.chatDir = defaultChatDirOf(record.id);
    if (record.filesDir === undefined || record.filesDir === '') record.filesDir = defaultFilesDirOf(record.chatDir);
    if (record.retained === undefined) record.retained = [];
    return { chatDir: record.chatDir, filesDir: record.filesDir, retained: record.retained };
  }

  function storageSettingsFor(record: MockSpaceRecord | undefined, spaceId: string, spaceName: string): StorageSettings {
    const current = ensureMockStorage(record, spaceId);
    const defaultChatDir = defaultChatDirOf(spaceId);
    return {
      spaceId,
      spaceName,
      chatDir: current.chatDir,
      filesDir: current.filesDir,
      defaultChatDir,
      defaultFilesDir: defaultFilesDirOf(defaultChatDir),
      retained: clone(current.retained),
    };
  }

  function initSpaceRecords(): void {
    const defaultChatDir = defaultChatDirOf('default');
    spaceRecords = [
      {
        id: 'default',
        name: '默认空间',
        createdAt: baseNow - 7 * DAY,
        password: null,
        hint: '',
        data: spaceDataOf(state),
        chatDir: defaultChatDir,
        filesDir: defaultFilesDirOf(defaultChatDir),
        retained: [],
      },
    ];
  }

  function activeSpaceRecord(): MockSpaceRecord | undefined {
    return spaceRecords.find((record) => record.id === state.vault.spaceId);
  }

  function syncActiveSpaceRecord(): void {
    const record = activeSpaceRecord();
    if (!record) return;
    record.password = state.password;
    record.hint = state.vault.passwordHint;
    record.data = spaceDataOf(state);
  }

  function spaceInfos(): SpaceInfo[] {
    return spaceRecords.map((record) => ({
      id: record.id,
      name: record.name,
      initialized:
        record.id === state.vault.spaceId ? state.password !== null : record.password !== null,
      active: record.id === state.vault.spaceId,
      createdAt: record.createdAt,
    }));
  }

  function applySpaceRecord(record: MockSpaceRecord): VaultState {
    clearBurnTimers();
    state.password = record.password;
    state.channels = clone(record.data.channels);
    state.members = clone(record.data.members);
    state.messages = clone(record.data.messages);
    state.transfers = clone(record.data.transfers);
    state.personalDirs = clone(record.data.personalDirs ?? []);
    state.personalFiles = clone(record.data.personalFiles ?? []);
    state.relay = clone(record.data.relay);
    state.networks = clone(record.data.networks);
    state.activeNetworkId = record.data.activeNetworkId;
    state.profile = clone(record.data.profile ?? { nickname: '', channelNicknames: {} });
    state.debugCiphertext = record.data.debugCiphertext ?? false;
    state.vault = {
      state: record.password === null ? 'uninitialized' : 'locked',
      autoLockMinutes: state.vault.autoLockMinutes,
      vaultVersion: 1,
      lastError: null,
      spaceId: record.id,
      spaceName: record.name,
      passwordHint: record.hint,
    };
    emit('vault:state', clone(state.vault));
    emit('relay:state', clone(state.relay));
    return clone(state.vault);
  }

  initSpaceRecords();

  const SELF_ID = '3F9A1C4B8D2E6A70';
  const CROCKFORD_RE = /^[0-9A-HJKMNP-TV-Z]{16}$/;
  let pickSeq = 0;
  let hexSeq = 0;

  const PERSONAL_ENCRYPTION: PersonalEncryptionState = {
    atRest: 'encrypted',
    preview: 'memory-only',
  };

  function nextHex32(): string {
    hexSeq += 1;
    const stamp = Date.now().toString(16);
    const seqPart = hexSeq.toString(16).padStart(8, '0');
    return `${stamp}${seqPart}`.padStart(32, '0').slice(-32);
  }

  function mockBlake3(seedText: string): string {
    let hash = 2166136261;
    for (let i = 0; i < seedText.length; i += 1) {
      hash = Math.imul(hash ^ seedText.charCodeAt(i), 16777619) >>> 0;
    }
    let out = '';
    while (out.length < 64) {
      hash = Math.imul(hash ^ (hash >>> 13), 1274126177) >>> 0;
      out += hash.toString(16).padStart(8, '0');
    }
    return out.slice(0, 64);
  }

  function requireUnlocked(): void {
    if (state.vault.state !== 'unlocked') throw new BridgeError('INTERNAL', '保险库已锁定');
  }

  function shortId(id: string): string {
    return id.length <= 8 ? id : id.slice(0, 8);
  }

  function memberNameOf(channelId: string, memberId: string): string {
    const list = state.members[channelId] ?? [];
    const normalized = memberId.toUpperCase();
    const member = list.find((item) => item.id.toUpperCase() === normalized);
    const display = member?.displayName?.trim() ?? '';
    return display !== '' ? display : shortId(memberId);
  }

  function uuidOfMessageId(raw: string): string {
    const id = (raw ?? '').trim();
    if (/^[0-9a-fA-F]{32}$/.test(id)) {
      const h = id.toLowerCase();
      return `${h.slice(0, 8)}-${h.slice(8, 12)}-${h.slice(12, 16)}-${h.slice(16, 20)}-${h.slice(20)}`;
    }
    return id;
  }

  function clampSearchLimit(limit: number): number {
    if (!Number.isFinite(limit)) return 20;
    const value = Math.floor(limit);
    if (value < 1) return 20;
    if (value > 100) return 100;
    return value;
  }

  function indexOfRunes(haystack: string[], needle: string[]): number {
    if (needle.length === 0) return -1;
    for (let i = 0; i + needle.length <= haystack.length; i += 1) {
      let matched = true;
      for (let j = 0; j < needle.length; j += 1) {
        if (haystack[i + j] !== needle[j]) {
          matched = false;
          break;
        }
      }
      if (matched) return i;
    }
    return -1;
  }

  function snippetOfText(text: string, runeIdx: number): string {
    const runes = Array.from(text);
    const start = Math.max(0, runeIdx - 20);
    const end = Math.min(runes.length, start + 60);
    let out = runes.slice(start, end).join('');
    if (start > 0) out = `…${out}`;
    if (end < runes.length) out = `${out}…`;
    return out;
  }

  function matchMessageHit(channel: Channel, message: Message, keyword: string): MessageHit | null {
    const peer = peerOfMessage(message);
    if (peer === null) {
      if (message.kind !== 1) return null;
    } else if (message.kind !== 12) {
      return null;
    }
    if (message.recalled || message.state === 'recalled') return null;
    if (message.burnState === 'burned') return null;
    const text = message.text ?? '';
    if (text === '') return null;
    const idx = indexOfRunes(Array.from(text.toLowerCase()), Array.from(keyword));
    if (idx < 0) return null;
    return {
      message: clone(message),
      snippet: snippetOfText(text, idx),
      conversation: (peer === null ? 'group' : 'direct') as ConversationKind,
      peerId: peer,
      peerName: peer === null ? null : memberNameOf(channel.id, peer),
      channelName: channel.name,
    };
  }

  function compareMessageHits(a: MessageHit, b: MessageHit): number {
    if (b.message.ts !== a.message.ts) return b.message.ts - a.message.ts;
    if (a.message.id < b.message.id) return 1;
    if (a.message.id > b.message.id) return -1;
    return 0;
  }


  function normalizeProfile(input: ProfileSettings): ProfileSettings {
    const raw = input.channelNicknames ?? {};
    const channelNicknames: Record<string, string> = {};
    for (const [key, value] of Object.entries(raw)) {
      if (typeof value === 'string') channelNicknames[key.toUpperCase()] = value;
    }
    return { nickname: typeof input.nickname === 'string' ? input.nickname : '', channelNicknames };
  }

  function effectiveNickname(channelId: string): string {
    const override = state.profile.channelNicknames[channelId.toUpperCase()];
    if (typeof override === 'string' && override.trim() !== '') return override.trim();
    return state.profile.nickname.trim();
  }

  function validateNickname(nickname: string): void {
    if ([...nickname].length > 32) throw new BridgeError('INTERNAL', '昵称最多 32 个字符');
    if (/[\u0000-\u001f\u007f]/.test(nickname)) {
      throw new BridgeError('INTERNAL', '昵称不能包含控制字符');
    }
  }

  /** 把自我成员的 displayName 同步为有效昵称（无昵称时回退「我」）。 */
  function syncSelfDisplayName(): void {
    for (const [channelId, list] of Object.entries(state.members)) {
      const self = list.find((member) => member.isSelf);
      if (!self) continue;
      const next = effectiveNickname(channelId) || '我';
      if (self.displayName === next) continue;
      self.displayName = next;
      emit('member:presence', { channelId, member: clone(self) });
    }
  }

  function requireChannel(channelId: string): Channel {
    const channel = state.channels.find((c) => c.id === channelId);
    if (!channel) throw new BridgeError('CHANNEL_INVALID', '信道不存在或已离开');
    return channel;
  }

  function syncDmUnread(channelId: string): void {
    const channel = state.channels.find((c) => c.id === channelId);
    if (!channel) return;
    const list = state.members[channelId] ?? [];
    channel.dmUnread = list.reduce((sum, m) => sum + (m.unread ?? 0), 0);
  }

  /** 单聊消息所属 peer：自己发的看 targetId，对方发的看 senderId；群消息返回 null。 */
  function peerOfMessage(message: Message): string | null {
    if (message.kind !== 12) return null;
    if (message.mine) return message.targetId ?? null;
    return message.senderId;
  }

  function mockCiphertext(text: string): string {
    const raw = `CRYR1:${text}`;
    return btoa(unescape(encodeURIComponent(raw)));
  }

  function emitMockMessageDebug(message: Message, peerId: string | null): void {
    if (!state.debugCiphertext) return;
    emit('message:debug', {
      channelId: message.channelId,
      messageId: message.id,
      senderId: message.senderId,
      peerId,
      direction: 'out',
      ciphertext: mockCiphertext(message.text ?? ''),
      ts: message.ts,
    });
  }

  function b64urlEncode(text: string): string {
    const raw = btoa(unescape(encodeURIComponent(text)));
    return raw.replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '');
  }

  function b64urlDecode(value: string): string {
    const padded = value.replace(/-/g, '+').replace(/_/g, '/');
    const raw = atob(padded + '==='.slice((padded.length + 3) % 4));
    return decodeURIComponent(escape(raw));
  }

  function findMessage(channelId: string, messageId: string): Message {
    const message = (state.messages[channelId] ?? []).find((m) => m.id === messageId);
    if (!message) throw new BridgeError('INTERNAL', '消息不存在');
    return message;
  }

  function patchMessageState(channelId: string, messageId: string, next: MessageState): void {
    const message = (state.messages[channelId] ?? []).find((m) => m.id === messageId);
    if (!message) return;
    message.state = next;
    emit('message:state', { channelId, messageId, state: next, error: null });
  }

  const app: AppApi = {
    async info() {
      await delay('app.info');
      return {
        version: '0.1.0-mock',
        contractVersion: CONTRACT_VERSION,
        platform: detectPlatform(),
        wailsVersion: 'mock',
      };
    },
    async bootstrap(): Promise<Bootstrap> {
      await delay('app.bootstrap');
      return {
        vault: clone(state.vault),
        channels: clone(state.channels),
        relay: clone(state.relay),
        networks: clone(state.networks),
        activeNetworkId: state.activeNetworkId,
        language: state.language,
      };
    },
  };

  const vault: VaultApi = {
    async status() {
      await delay('vault.status');
      return clone(state.vault);
    },
    async create(password: string, hint: string) {
      await delay('vault.create');
      if ([...password].length < 10) {
        throw new BridgeError('INTERNAL', '密码至少 10 个字符');
      }
      const trimmedHint = hint.trim();
      if (trimmedHint === '') {
        throw new BridgeError('INTERNAL', '请填写密码提示词（必填，遗忘密码时用于回忆）');
      }
      if (trimmedHint.length > 120) {
        throw new BridgeError('INTERNAL', '密码提示词过长（最多 120 个字符）');
      }
      state.password = password;
      const rec = activeSpaceRecord();
      if (rec) {
        rec.password = password;
        rec.hint = trimmedHint;
      }
      state.vault = {
        ...state.vault,
        state: 'unlocked',
        lastError: null,
        passwordHint: trimmedHint,
      };
      emit('vault:state', clone(state.vault));
      return clone(state.vault);
    },
    async unlock(password: string) {
      await delay('vault.unlock');
      if (state.password === null || password !== state.password) {
        const error = new BridgeError('INTERNAL', '密码错误', { retryable: false });
        state.vault = { ...state.vault, state: 'locked', lastError: error.toJSON() };
        emit('vault:state', clone(state.vault));
        throw error;
      }
      state.vault = { ...state.vault, state: 'unlocked', lastError: null };
      emit('vault:state', clone(state.vault));
      return clone(state.vault);
    },
    async lock() {
      await delay('vault.lock');
      state.vault = { ...state.vault, state: 'locked' };
      emit('vault:state', clone(state.vault));
    },
    async changePassword(oldPassword: string, newPassword: string) {
      await delay('vault.changePassword');
      if (oldPassword !== state.password) throw new BridgeError('INTERNAL', '密码错误');
      if (newPassword.length < 8) throw new BridgeError('INTERNAL', '密码至少 8 位');
      state.password = newPassword;
      const rec = activeSpaceRecord();
      if (rec) rec.password = newPassword;
    },
    async setAutoLock(minutes) {
      await delay('vault.setAutoLock');
      state.vault = { ...state.vault, autoLockMinutes: minutes };
      emit('vault:state', clone(state.vault));
      return clone(state.vault);
    },
    async exportBackup(destPath: string): Promise<BackupInfo> {
      await delay('vault.exportBackup');
      if (state.vault.state !== 'unlocked') {
        throw new BridgeError('INTERNAL', '请先解锁保险库再导出备份');
      }
      return {
        path: destPath,
        sizeBytes: 1_048_576,
        createdAt: Date.now(),
        totalChunks: 1,
      };
    },
    async importBackup(_path: string, password: string) {
      await delay('vault.importBackup');
      if (state.vault.state === 'unlocked') {
        throw new BridgeError('INTERNAL', '请先锁定保险库再导入备份');
      }
      if (state.password === null || password !== state.password) {
        throw new BridgeError('INTERNAL', '密码错误或备份已损坏');
      }
      state.vault = { ...state.vault, state: 'locked', lastError: null };
      emit('vault:state', clone(state.vault));
      return clone(state.vault);
    },
    async listSpaces() {
      await delay('vault.listSpaces');
      return spaceInfos();
    },
    async createSpace(name: string) {
      await delay('vault.createSpace');
      if (state.vault.state === 'unlocked') {
        throw new BridgeError('INTERNAL', '请先锁定保险库再切换或新建空间');
      }
      syncActiveSpaceRecord();
      const id = `sp-${String(spaceRecords.length).padStart(4, '0')}`;
      const rec: MockSpaceRecord = {
        id,
        name: name.trim() || `空间 ${spaceRecords.length + 1}`,
        createdAt: Date.now(),
        password: null,
        hint: '',
        chatDir: defaultChatDirOf(id),
        filesDir: defaultFilesDirOf(defaultChatDirOf(id)),
        retained: [],
        data: {
          channels: [],
          members: {},
          messages: {},
          transfers: [],
          personalDirs: [],
          personalFiles: [],
          relay: {
            state: 'disconnected',
            addr: state.relay.addr,
            tlsFingerprint: null,
            since: Date.now(),
            attempt: 0,
            nextRetryMs: 0,
            lastError: null,
            networkId: '',
            networkName: '',
            channelId: '',
          },
          networks: [],
          activeNetworkId: '',
          profile: { nickname: '', channelNicknames: {} },
          debugCiphertext: false,
        },
      };
      spaceRecords.push(rec);
      return applySpaceRecord(rec);
    },
    async switchSpace(id: string) {
      await delay('vault.switchSpace');
      if (state.vault.state === 'unlocked') {
        throw new BridgeError('INTERNAL', '请先锁定保险库再切换或新建空间');
      }
      const rec = spaceRecords.find((item) => item.id === id);
      if (!rec) throw new BridgeError('INTERNAL', '空间不存在');
      if (rec.id === state.vault.spaceId) return clone(state.vault);
      syncActiveSpaceRecord();
      return applySpaceRecord(rec);
    },
    async createWithOptions(password: string, hint: string, options: VaultCreateOptions) {
      await delay('vault.createWithOptions');
      if ([...password].length < 10) {
        throw new BridgeError('INTERNAL', '密码至少 10 个字符');
      }
      const trimmedHint = hint.trim();
      if (trimmedHint === '') {
        throw new BridgeError('INTERNAL', '请填写密码提示词（必填，遗忘密码时用于回忆）');
      }
      if ([...trimmedHint].length > 120) {
        throw new BridgeError('INTERNAL', '密码提示词过长（最多 120 个字符）');
      }
      const nickname = (options?.nickname ?? '').trim();
      validateNickname(nickname);
      const reqChat = validateMockDir(options?.chatDir ?? '');
      const reqFiles = validateMockDir(options?.filesDir ?? '');
      if (state.vault.state === 'unlocked') {
        throw new BridgeError('INTERNAL', '保险库已解锁');
      }
      const rec = activeSpaceRecord();
      const baseChat = rec ? ensureMockStorage(rec, rec.id).chatDir : defaultChatDirOf(state.vault.spaceId);
      const baseFiles = rec ? ensureMockStorage(rec, rec.id).filesDir : defaultFilesDirOf(baseChat);
      const targetChat = reqChat !== '' ? reqChat : baseChat;
      const targetFiles = reqFiles !== '' ? reqFiles : reqChat !== '' ? defaultFilesDirOf(targetChat) : baseFiles;
      if (sameMockDir(targetChat, targetFiles)) {
        throw new BridgeError('INTERNAL', '文件目录不能与聊天目录相同');
      }
      state.password = password;
      if (rec) {
        rec.password = password;
        rec.hint = trimmedHint;
        rec.chatDir = targetChat;
        rec.filesDir = targetFiles;
        rec.retained = rec.retained ?? [];
      }
      if (nickname !== '') {
        state.profile = normalizeProfile({ ...state.profile, nickname });
        syncSelfDisplayName();
      }
      state.vault = {
        ...state.vault,
        state: 'unlocked',
        lastError: null,
        passwordHint: trimmedHint,
      };
      const settings = storageSettingsFor(rec, state.vault.spaceId, state.vault.spaceName);
      emit('storage:changed', clone(settings));
      emit('vault:state', clone(state.vault));
      return clone(state.vault);
    },
    async setupDefaults(): Promise<VaultSetupDefaults> {
      await delay('vault.setupDefaults');
      const rec = activeSpaceRecord();
      const current = ensureMockStorage(rec, state.vault.spaceId);
      return {
        chatDir: current.chatDir,
        filesDir: current.filesDir,
        nickname: `匿名用户${String(Math.floor(Math.random() * 10000)).padStart(4, '0')}`,
      };
    },
    async storageSettings(): Promise<StorageSettings> {
      await delay('vault.storageSettings');
      if (state.vault.state !== 'unlocked') {
        throw new BridgeError('INTERNAL', '保险库已锁定');
      }
      return clone(storageSettingsFor(activeSpaceRecord(), state.vault.spaceId, state.vault.spaceName));
    },
    async migrateStorage(req: StorageMigrationRequest): Promise<StorageMigrationResult> {
      await delay('vault.migrateStorage');
      if (state.vault.state !== 'unlocked') {
        throw new BridgeError('INTERNAL', '保险库已锁定');
      }
      const rec = activeSpaceRecord();
      if (!rec) throw new BridgeError('INTERNAL', '空间不存在');
      const cur = ensureMockStorage(rec, rec.id);
      const oldChat = cur.chatDir;
      const oldFiles = cur.filesDir;
      const reqChat = validateMockDir(req?.chatDir ?? '');
      const reqFiles = validateMockDir(req?.filesDir ?? '');
      const newChat = reqChat !== '' ? reqChat : oldChat;
      let newFiles = reqFiles !== '' ? reqFiles : oldFiles;
      const chatChanged = !sameMockDir(newChat, oldChat);
      if (reqFiles === '' && chatChanged && sameMockDir(oldFiles, defaultFilesDirOf(oldChat))) {
        newFiles = defaultFilesDirOf(newChat);
      }
      const filesChanged = !sameMockDir(newFiles, oldFiles);
      if (!chatChanged && !filesChanged) {
        return {
          chatDir: oldChat,
          filesDir: oldFiles,
          chatMigrated: false,
          filesMigrated: false,
          migratedBlobs: 0,
          migratedBytes: 0,
          retained: clone(cur.retained),
          warnings: [],
        };
      }
      if (sameMockDir(newChat, newFiles)) {
        throw new BridgeError('INTERNAL', '文件目录不能与聊天目录相同');
      }
      if (chatChanged && dirsNestedMock(oldChat, newChat)) {
        throw new BridgeError('INTERNAL', '源目录与目标目录不能相互包含');
      }
      if (filesChanged && dirsNestedMock(oldFiles, newFiles)) {
        throw new BridgeError('INTERNAL', '源目录与目标目录不能相互包含');
      }
      const now = Date.now();
      const upsertRetained = (kind: 'chat' | 'files', path: string): void => {
        const list = rec.retained ?? (rec.retained = []);
        const entry: RetainedStorageDir = { kind, path, migratedAt: now, reason: 'migration' };
        const index = list.findIndex((item) => item.kind === kind && sameMockDir(item.path, path));
        if (index >= 0) list[index] = entry;
        else list.push(entry);
      };
      if (chatChanged) upsertRetained('chat', oldChat);
      if (filesChanged) upsertRetained('files', oldFiles);
      rec.chatDir = newChat;
      rec.filesDir = newFiles;
      const settings = storageSettingsFor(rec, state.vault.spaceId, state.vault.spaceName);
      emit('storage:changed', clone(settings));
      return {
        chatDir: newChat,
        filesDir: newFiles,
        chatMigrated: chatChanged,
        filesMigrated: filesChanged,
        migratedBlobs: 0,
        migratedBytes: 0,
        retained: clone(settings.retained),
        warnings: [],
      };
    },
  };

  function sasFor(channel: Channel, members: Member[]): ChannelSAS {
    const base = {
      channelId: channel.id,
      keyId: channel.keyId,
      memberCount: members.length,
      verifiedAt: null,
    };
    // 2.1：未收敛（仅自己/缺成员公钥）时不得展示可核对的 SAS 码。
    if (members.length < 2) {
      return { ...base, code: '', state: 'waiting', ready: false, pendingMembers: 0 };
    }
    const ordered = [...members].sort((a, b) => a.id.localeCompare(b.id));
    let h = 2166136261;
    for (const ch of
      channel.id + channel.keyId + ordered.map((m) => m.id + m.fingerprint).join('')) {
      h ^= ch.charCodeAt(0);
      h = Math.imul(h, 16777619) >>> 0;
    }
    const groups: string[] = [];
    for (let i = 0; i < 6; i++) {
      h = Math.imul(h ^ (h >>> 13), 0x5bd1e995) >>> 0;
      groups.push(String(h % 10000).padStart(4, '0'));
    }
    const others = members.filter((m) => !m.isSelf);
    const state: ChannelSAS['state'] = others.some((m) => m.trust === 'conflict')
      ? 'conflict'
      : others.length > 0 && others.every((m) => m.trust === 'verified')
        ? 'verified'
        : 'unverified';
    return {
      ...base,
      code: groups.join('-'),
      state,
      verifiedAt: state === 'verified' ? Date.now() : null,
      ready: true,
      pendingMembers: 0,
    };
  }

  const channels: ChannelApi = {
    async list() {
      await delay('channels.list');
      return clone(state.channels);
    },
    async create(name: string, networkId: string) {
      await delay('channels.create');
      if (!name.trim()) throw new BridgeError('INTERNAL', '信道名称不能为空');
      const profile = state.networks.find((item) => item.id === networkId);
      if (!profile) throw new BridgeError('INTERNAL', '网络配置不存在，请先新增网络');
      const channelId = nextId('CH').toUpperCase().replace(/[^0-9A-Z]/g, '').padEnd(16, '0').slice(0, 16);
      const now = Date.now();
      const channel: Channel = {
        id: channelId,
        name: name.trim(),
        role: 'owner',
        keyId: '00000001',
        memberCount: 1,
        onlineCount: 1,
        unread: 0,
        dmUnread: 0,
        muted: false,
        archived: false,
        relayAddr: `${profile.host}:${profile.port}`,
        networkId: profile.id,
        networkName: profile.name,
        lastMessage: null,
        createdAt: now,
        lastActiveAt: now,
        watermarkEnabled: true,
        watermarkCode: mockWatermarkCode(channelId),
      };
      state.channels = [channel, ...state.channels];
      state.activeNetworkId = profile.id;
      state.members[channel.id] = clone([MEMBERS[0] as Member]).map((m) => ({ ...m, unread: 0 }));
      state.messages[channel.id] = [];
      emit('channel:update', clone(channel));
      emit('sas:state', clone(sasFor(channel, state.members[channel.id] ?? [])));
      return clone(channel);
    },
    async createWithOptions(name: string, networkId: string, chatPrivatePem: string, chatPublicPem: string, watermarkEnabled: boolean) {
      await delay('channels.createWithOptions');
      if (!chatPrivatePem.trim() || !chatPublicPem.trim()) {
        throw new BridgeError('CHANNEL_INVALID', '聊天 RSA 密钥对不完整');
      }
      const channel = await channels.create(name, networkId);
      if (watermarkEnabled === false) {
        channel.watermarkEnabled = false;
        state.channels = state.channels.map((c) => (c.id === channel.id ? { ...c, watermarkEnabled: false } : c));
        emit('channel:update', clone(state.channels.find((c) => c.id === channel.id)!));
      }
      return clone(state.channels.find((c) => c.id === channel.id)!);
    },
    async generateRSAKeys() {
      await delay('channels.generateRSAKeys');
      const body = (label: string) => {
        const bytes = new Uint8Array(96);
        crypto.getRandomValues(bytes);
        const b64 = btoa(String.fromCharCode(...bytes));
        return `-----BEGIN ${label}-----$\n${b64.match(/.{1,64}/g)?.join('\n') ?? b64}\n-----END ${label}-----`;
      };
      return { privateKeyPem: body('PRIVATE KEY'), publicKeyPem: body('PUBLIC KEY') };
    },
    async importInvite(invite: string) {
      await delay('channels.importInvite');
      const text = invite.trim();
      if (!text) throw new BridgeError('CHANNEL_INVALID', '邀请为空');
      let channelId = nextId('HK').toUpperCase().replace(/[^0-9A-Z]/g, '').padEnd(16, '0').slice(0, 16);
      let ownerId = '7B21C4E81A0D3F9A';
      let source = text;
      let relayAddr = state.relay.addr;
      let inviteWatermarkEnabled = true;
      let inviteNetwork:
        | { id?: string; name?: string; host?: string; port?: number; wsPort?: number; insecure?: boolean; serverName?: string; tlsCaFile?: string }
        | undefined;
      if (text.startsWith('{')) {
        try {
          const file = JSON.parse(text) as {
            link?: string;
            channelId?: string;
            relayAddr?: string;
            network?: typeof inviteNetwork;
          };
          if (typeof file.link === 'string') source = file.link;
          if (typeof file.channelId === 'string' && file.channelId.length === 16) channelId = file.channelId;
          if (typeof file.relayAddr === 'string' && file.relayAddr.trim()) relayAddr = file.relayAddr.trim();
          if (file.network && typeof file.network === 'object') inviteNetwork = file.network;
        } catch {
          throw new BridgeError('CHANNEL_INVALID', '邀请无效或已过期');
        }
      }
      if (source.startsWith('cryhub://invite/mock.')) {
        try {
          const payload = JSON.parse(b64urlDecode(source.slice('cryhub://invite/mock.'.length))) as {
            channelId?: string;
            ownerId?: string;
            relay?: string;
            network?: typeof inviteNetwork;
          };
          if (typeof payload.channelId === 'string' && payload.channelId.length === 16) {
            channelId = payload.channelId;
          }
          if (typeof payload.ownerId === 'string' && payload.ownerId.length === 16) {
            ownerId = payload.ownerId;
          }
          if (typeof payload.relay === 'string' && payload.relay.trim()) relayAddr = payload.relay.trim();
          if (payload.network && typeof payload.network === 'object') inviteNetwork = payload.network;
          const markup = (payload as { watermark?: { enabled?: unknown } }).watermark;
          if (markup && typeof markup === 'object' && typeof markup.enabled === 'boolean') {
            inviteWatermarkEnabled = markup.enabled;
          }
        } catch {
          throw new BridgeError('CHANNEL_INVALID', '邀请无效或已过期');
        }
      } else if (!source.startsWith('cryhub://invite/')) {
        throw new BridgeError('CHANNEL_INVALID', '邀请无效或已过期');
      }
      if (state.channels.some((c) => c.id === channelId)) {
        throw new BridgeError('ALREADY_JOINED', '已经加入该信道');
      }
      const channel: Channel = {
        id: channelId,
        name: `邀请信道 ${channelId.slice(-4)}`,
        role: 'member',
        keyId: '00000001',
        memberCount: 2,
        onlineCount: 1,
        unread: 0,
        dmUnread: 0,
        muted: false,
        archived: false,
        relayAddr,
        lastMessage: null,
        createdAt: Date.now(),
        lastActiveAt: Date.now(),
        watermarkEnabled: inviteWatermarkEnabled,
        watermarkCode: mockWatermarkCode(channelId),
      };
      state.channels = [channel, ...state.channels];
      state.members[channel.id] = [
        { ...(clone(MEMBERS[0]) as Member), unread: 0 },
        {
          id: ownerId,
          fingerprint: '7B21-C4E8-1A0D-3F9A',
          displayName: '信道创建者',
          status: 'online',
          isSelf: false,
          trust: 'tofu',
          keyChanged: false,
          lastSeen: null,
          unread: 0,
        },
      ];
      state.messages[channel.id] = [];
      // 导入信道时判断网络是否存在（ID/端点匹配），不存在则新增独立网络。
      let bound = inviteNetwork?.id
        ? state.networks.find((item) => item.id === inviteNetwork?.id)
        : undefined;
      const [relayHost, relayPortText] = relayAddr.split(':');
      const host = (inviteNetwork?.host ?? relayHost ?? '127.0.0.1').trim() || '127.0.0.1';
      const portNumber = Number(inviteNetwork?.port ?? relayPortText ?? 9443);
      const port = Number.isFinite(portNumber) && portNumber > 0 ? portNumber : 9443;
      const wsPortNumber = Number(inviteNetwork?.wsPort ?? (port === 9443 ? 9444 : port + 1));
      const wsPort = Number.isFinite(wsPortNumber) && wsPortNumber >= 1 && wsPortNumber <= 65535 ? wsPortNumber : 9444;
      if (!bound) {
        bound = state.networks.find(
          (item) =>
            item.host === host &&
            item.port === port &&
            item.wsPort === wsPort &&
            item.insecure === (inviteNetwork?.insecure ?? true) &&
            item.serverName === (inviteNetwork?.serverName ?? '').trim() &&
            item.tlsCaFile === (inviteNetwork?.tlsCaFile ?? '').trim(),
        );
      }
      if (!bound) {
        const now = Date.now();
        bound = {
          id: inviteNetwork?.id || nextId('net'),
          name: (inviteNetwork?.name ?? '').trim() || `邀请网络 ${channelId.slice(-4)}`,
          host,
          port,
          wsPort,
          channelId: '',
          insecure: inviteNetwork?.insecure ?? true,
          serverName: (inviteNetwork?.serverName ?? '').trim(),
          tlsCaFile: (inviteNetwork?.tlsCaFile ?? '').trim(),
          createdAt: now,
          updatedAt: now,
        };
        state.networks = [...state.networks, bound];
      }
      channel.networkId = bound.id;
      channel.networkName = bound.name;
      channel.relayAddr = `${bound.host}:${bound.port}`;
      if (!state.activeNetworkId) state.activeNetworkId = bound.id;
      emit('channel:update', clone(channel));
      emit('sas:state', clone(sasFor(channel, state.members[channel.id] ?? [])));
      return clone(channel);
    },
    async leave(channelId: string) {
      await delay('channels.leave');
      state.channels = state.channels.filter((c) => c.id !== channelId);
      delete state.members[channelId];
      delete state.messages[channelId];
      emit('channel:removed', { channelId, reason: 'left' });
    },
    async members(channelId: string) {
      await delay('channels.members');
      requireChannel(channelId);
      const list = clone(state.members[channelId] ?? []);
      const selfName = effectiveNickname(channelId) || '我';
      return list.map((member) => (member.isSelf ? { ...member, displayName: selfName } : member));
    },
    async rotateKey(channelId: string) {
      await delay('channels.rotateKey');
      const channel = requireChannel(channelId);
      const nextKeyId = (parseInt(channel.keyId, 16) + 1).toString(16).padStart(8, '0');
      channel.keyId = nextKeyId;
      const list = state.members[channelId];
      if (list) {
        state.members[channelId] = list.map((m) =>
          m.isSelf ? m : { ...m, trust: 'tofu' as const, keyChanged: false },
        );
        for (const member of state.members[channelId]) {
          if (!member.isSelf) emit('member:presence', { channelId, member: clone(member) });
        }
      }
      emit('sas:state', clone(sasFor(channel, state.members[channelId] ?? [])));
      emit('key:rotated', { channelId, keyId: nextKeyId, epoch: Date.now() });
      emit('channel:update', clone(channel));
      return clone(channel);
    },
    async removeMember(channelId: string, memberId: string) {
      await delay('channels.removeMember');
      const channel = requireChannel(channelId);
      if (channel.role !== 'owner') {
        throw new BridgeError('INTERNAL', '仅信道创建者可移除成员');
      }
      const list = state.members[channelId] ?? [];
      const victim = list.find((m) => m.id === memberId);
      if (!victim) throw new BridgeError('INTERNAL', '成员不存在');
      if (victim.isSelf) throw new BridgeError('INTERNAL', '不能移除自己，请使用退出信道');
      state.members[channelId] = list
        .filter((m) => m.id !== memberId)
        .map((m) => (m.isSelf ? m : { ...m, trust: 'tofu' as const, keyChanged: false }));
      channel.memberCount = Math.max(0, channel.memberCount - 1);
      channel.onlineCount = state.members[channelId].filter((m) => m.status === 'online').length;
      channel.lastActiveAt = Date.now();
      const nextKeyId = (parseInt(channel.keyId, 16) + 1).toString(16).padStart(8, '0');
      channel.keyId = nextKeyId;
      emit('sas:state', clone(sasFor(channel, state.members[channelId] ?? [])));
      emit('key:rotated', { channelId, keyId: nextKeyId, epoch: Date.now(), reason: 1 });
      emit('member:removed', { channelId, memberId, reason: 'removed' });
      emit('channel:update', clone(channel));
      return clone(channel);
    },
    async sas(channelId: string) {
      await delay('channels.sas');
      const channel = requireChannel(channelId);
      return sasFor(channel, state.members[channelId] ?? []);
    },
    async verifySas(channelId: string, code: string) {
      await delay('channels.verifySas');
      const channel = requireChannel(channelId);
      const list = state.members[channelId] ?? [];
      const expected = sasFor(channel, list);
      if (expected.state === 'waiting') {
        throw new BridgeError('SAS_NOT_READY', '成员列表尚未同步完成，请稍后再核对');
      }
      const digits = code.replace(/[^0-9]/g, '');
      if (digits.length !== 24) throw new BridgeError('INTERNAL', 'SAS 格式无效，应为 6 组 4 位数字');
      const match = digits === expected.code.replace(/[^0-9]/g, '');
      state.members[channelId] = list.map((m): Member =>
        m.isSelf ? m : { ...m, trust: match ? 'verified' : 'conflict', keyChanged: !match },
      );
      for (const member of state.members[channelId]) {
        if (!member.isSelf) emit('member:presence', { channelId, member: clone(member) });
      }
      const result = sasFor(channel, state.members[channelId]);
      emit('sas:state', result);
      if (!match) {
        emit(
          'error:toast',
          new BridgeError('MEMBER_CONFLICT', 'SAS 核对不一致，请通过其他渠道核实成员指纹').toJSON(),
        );
      }
      return result;
    },
    async rename(channelId: string, name: string) {
      await delay('channels.rename');
      const channel = requireChannel(channelId);
      channel.name = name;
      emit('channel:update', clone(channel));
      return clone(channel);
    },
    async exportInvite(channelId: string) {
      await delay('channels.exportInvite');
      const channel = requireChannel(channelId);
      const bound = state.networks.find((item) => item.id === channel.networkId) ??
        state.networks.find((item) => item.channelId === channel.id);
      if (!bound) throw new BridgeError('INTERNAL', '信道未绑定网络');
      const networkInfo = {
        id: bound.id,
        name: bound.name,
        host: bound.host,
        port: bound.port,
        wsPort: bound.wsPort,
        insecure: bound.insecure,
        serverName: bound.serverName,
        tlsCaFile: bound.tlsCaFile,
      };
      const relayAddr = `${bound.host}:${bound.port}`;
      const payload = {
        relay: relayAddr,
        channelId: channel.id,
        keyId: channel.keyId,
        ownerId: '3F9A1C4B8D2E6A70',
        network: networkInfo,
        watermark: { enabled: channel.watermarkEnabled !== false },
      };
      const link = `cryhub://invite/mock.${b64urlEncode(JSON.stringify(payload))}`;
      const ownerFingerprint = '3F9A-7B21-C4E8-1A0D';
      const file = JSON.stringify({
        channelId: channel.id,
        relayAddr,
        link,
        expiresAt: null,
        ownerFingerprint,
        network: networkInfo,
      });
      return {
        channelId: channel.id,
        relayAddr,
        link,
        file,
        expiresAt: null as number | null,
        ownerFingerprint,
        network: clone(bound),
      };
    },
    async exportInviteFile(channelId: string, destPath: string) {
      await delay('channels.exportInviteFile');
      if (!destPath.trim()) throw new BridgeError('INTERNAL', '保存路径为空');
      return channels.exportInvite(channelId);
    },
    async setWatermark(channelId: string, enabled: boolean) {
      await delay('channels.setWatermark');
      const normalized = typeof channelId === 'string' ? channelId.trim().toUpperCase() : '';
      if (!CROCKFORD_RE.test(normalized)) {
        throw new BridgeError('CHANNEL_INVALID', '信道 ID 无效');
      }
      const channel = state.channels.find((item) => item.id === normalized);
      if (!channel) throw new BridgeError('INTERNAL', '信道不存在');
      channel.watermarkEnabled = Boolean(enabled);
      emit('channel:update', clone(channel));
      return clone(channel);
    },
  };

  function paginate(all: Message[], before: string | null, limit: number): MessagePage {
    const end = before === null ? all.length : Math.max(0, all.findIndex((m) => m.id === before));
    const start = Math.max(0, end - limit);
    const items = all.slice(start, end);
    return {
      items: clone(items),
      nextCursor: start > 0 ? (all[start] as Message).id : null,
      hasMore: start > 0,
    };
  }

  function validateEphemeralTtl(ttlSec: number): void {
    if (typeof ttlSec !== 'number' || !Number.isInteger(ttlSec) || ttlSec < 1 || ttlSec > 30) {
      throw new BridgeError('INTERNAL', '阅后即焚时长必须为 1–30 秒');
    }
  }

  function scheduleBurn(channel: Channel, message: Message, peerId: string | null, ttlSec: number): void {
    const key = `${message.channelId}:${message.id}`;
    const existing = burnTimers.get(key);
    if (existing !== undefined) window.clearTimeout(existing);
    const timer = window.setTimeout(() => {
      burnTimers.delete(key);
      if (message.burnState === 'burned') return;
      message.text = null;
      message.burnState = 'burned';
      message.burnAt = null;
      if (channel.lastMessage?.id === message.id) {
        channel.lastMessage = { ...channel.lastMessage, text: null };
        emit('channel:update', clone(channel));
      }
      emit('message:burned', { channelId: message.channelId, messageId: message.id, peerId });
    }, ttlSec * 1000);
    burnTimers.set(key, timer);
  }

  function doSend(channelId: string, text: string, replyTo: string | null, ttlSec: number): Message {
    const channel = requireChannel(channelId);
    const trimmed = text.trim();
    if (trimmed === '') throw new BridgeError('EMPTY_BODY', '不能发送空消息');
    const now = Date.now();
    const message: Message = {
      id: nextId('MSG').toUpperCase().replace(/[^0-9A-Z]/g, ''),
      channelId,
      senderId: '3F9A1C4B8D2E6A70',
      senderName: effectiveNickname(channelId) || '我',
      kind: 1,
      ts: now,
      localTs: now,
      state: 'sending',
      mine: true,
      text: trimmed,
      file: null,
      replyTo,
      recalled: false,
      targetId: null,
      ttlSec,
      burnState: ttlSec > 0 ? 'counting' : 'none',
      burnAt: ttlSec > 0 ? now + ttlSec * 1000 : null,
    };
    state.messages[channelId] = [...(state.messages[channelId] ?? []), message];
    channel.lastMessage = {
      id: message.id,
      senderId: message.senderId,
      kind: message.kind,
      text: message.text,
      ts: message.ts,
    };
    channel.lastActiveAt = message.ts;
    emit('message:new', clone(message));
    emitMockMessageDebug(message, null);
    if (ttlSec > 0) scheduleBurn(channel, message, null, ttlSec);

    window.setTimeout(() => {
      if (message.state === 'sending' && message.burnState !== 'burned') {
        patchMessageState(channelId, message.id, 'sent');
        emit('channel:update', clone(channel));
      }
    }, 420);

    return clone(message);
  }

  function doSendDirect(
    channelId: string,
    targetId: string,
    text: string,
    replyTo: string | null,
    ttlSec: number,
  ): Message {
    const channel = requireChannel(channelId);
    const trimmed = text.trim();
    if (trimmed === '') throw new BridgeError('EMPTY_BODY', '不能发送空消息');
    const selfId = '3F9A1C4B8D2E6A70';
    if (targetId === selfId) throw new BridgeError('TARGET_FORBIDDEN', '不能与自己单聊');
    const target = (state.members[channelId] ?? []).find((m) => m.id === targetId);
    if (!target || target.status !== 'online') {
      throw new BridgeError('TARGET_OFFLINE', '对方不在线或公钥未同步');
    }
    const now = Date.now();
    const message: Message = {
      id: nextId('DM').toUpperCase().replace(/[^0-9A-Z]/g, ''),
      channelId,
      senderId: selfId,
      senderName: effectiveNickname(channelId) || '我',
      kind: 12,
      ts: now,
      localTs: now,
      state: 'sending',
      mine: true,
      text: trimmed,
      file: null,
      replyTo,
      recalled: false,
      targetId,
      ttlSec,
      burnState: ttlSec > 0 ? 'counting' : 'none',
      burnAt: ttlSec > 0 ? now + ttlSec * 1000 : null,
    };
    state.messages[channelId] = [...(state.messages[channelId] ?? []), message];
    channel.lastActiveAt = message.ts;
    emit('message:new', clone(message));
    emitMockMessageDebug(message, targetId);
    if (ttlSec > 0) scheduleBurn(channel, message, targetId, ttlSec);

    window.setTimeout(() => {
      if (message.state === 'sending' && message.burnState !== 'burned') {
        patchMessageState(channelId, message.id, 'sent');
        emit('channel:update', clone(channel));
      }
    }, 420);

    return clone(message);
  }

  const messages: MessageApi = {
    async history(channelId: string, before: string | null, limit: number) {
      await delay('messages.history');
      requireChannel(channelId);
      // 2.1：群聊历史只含群消息，单聊消息永不混入。
      const all = (state.messages[channelId] ?? []).filter((m) => m.kind !== 12 && !m.targetId);
      return paginate(all, before, limit);
    },
    async send(channelId: string, text: string, replyTo: string | null) {
      await delay('messages.send');
      return doSend(channelId, text, replyTo, 0);
    },
    async sendEphemeral(channelId: string, text: string, replyTo: string | null, ttlSec: number) {
      await delay('messages.sendEphemeral');
      validateEphemeralTtl(ttlSec);
      return doSend(channelId, text, replyTo, ttlSec);
    },
    async recall(channelId: string, messageId: string) {
      await delay('messages.recall');
      const message = findMessage(channelId, messageId);
      if (message.burnState === 'burned') throw new BridgeError('INTERNAL', '消息已销毁');
      if (!message.mine) throw new BridgeError('TARGET_FORBIDDEN', '只能撤回自己的消息');
      message.recalled = true;
      message.state = 'recalled';
      message.text = null;
      emit('message:state', { channelId, messageId, state: 'recalled', error: null });
    },
    async markRead(channelId: string, messageId: string) {
      await delay('messages.markRead');
      if (typeof messageId !== 'string' || messageId.trim() === '') {
        // 与真实内核保持一致：空/非法消息 id 不得静默清零未读。
        throw new BridgeError('INTERNAL', '消息 ID 无效');
      }
      const channel = requireChannel(channelId);
      const message = (state.messages[channelId] ?? []).find((m) => m.id === messageId);
      const peer = message ? peerOfMessage(message) : null;
      if (peer !== null) {
        // 2.1：单聊已读只清该 peer 的未读，不动群未读。
        const list = state.members[channelId] ?? [];
        const target = list.find((m) => m.id === peer);
        if (target && (target.unread ?? 0) > 0) {
          target.unread = 0;
          emit('member:presence', { channelId, member: clone(target) });
        }
        syncDmUnread(channelId);
      } else {
        channel.unread = 0;
      }
      emit('channel:update', clone(channel));
      emit('read:update', {
        channelId,
        memberId: '3F9A1C4B8D2E6A70',
        messageId,
        ts: Date.now(),
      });
    },
    async search(query: string, limit: number): Promise<MessageHit[]> {
      await delay('messages.search');
      const keyword = query.trim().toLowerCase();
      if (keyword === '') return [];
      const cap = clampSearchLimit(limit);
      const hits: MessageHit[] = [];
      for (const channel of state.channels) {
        for (const message of state.messages[channel.id] ?? []) {
          const hit = matchMessageHit(channel, message, keyword);
          if (hit !== null) hits.push(hit);
        }
      }
      hits.sort(compareMessageHits);
      return hits.slice(0, cap);
    },
    async searchInConversation(
      channelId: string,
      peerId: string | null,
      query: string,
      limit: number,
    ): Promise<MessageHit[]> {
      await delay('messages.searchInConversation');
      const normalizedChannelId = typeof channelId === 'string' ? channelId.trim().toUpperCase() : '';
      if (!CROCKFORD_RE.test(normalizedChannelId)) {
        throw new BridgeError('CHANNEL_INVALID', '信道 ID 无效');
      }
      const channel = state.channels.find((item) => item.id === normalizedChannelId);
      if (!channel) throw new BridgeError('INTERNAL', '信道不存在');
      let peer: string | null = null;
      if (peerId !== null) {
        const rawPeer = typeof peerId === 'string' ? peerId.trim() : '';
        if (!/^[0-9A-Fa-f]{16}$/.test(rawPeer)) {
          throw new BridgeError('INTERNAL', '成员 ID 无效');
        }
        peer = rawPeer.toUpperCase();
      }
      const keyword = query.trim().toLowerCase();
      if (keyword === '') return [];
      const cap = clampSearchLimit(limit);
      const ordered = [...(state.messages[channel.id] ?? [])].sort((a, b) => {
        if (b.ts !== a.ts) return b.ts - a.ts;
        return a.id < b.id ? 1 : a.id > b.id ? -1 : 0;
      });
      const hits: MessageHit[] = [];
      for (const message of ordered) {
        const messagePeer = peerOfMessage(message);
        if (peer === null) {
          if (messagePeer !== null) continue;
        } else if (messagePeer === null || messagePeer.toUpperCase() !== peer) {
          continue;
        }
        const hit = matchMessageHit(channel, message, keyword);
        if (hit !== null) {
          hits.push(hit);
          if (hits.length >= cap) break;
        }
      }
      return hits;
    },
    async dmHistory(channelId: string, peerId: string, before: string | null, limit: number) {
      await delay('messages.dmHistory');
      requireChannel(channelId);
      const all = (state.messages[channelId] ?? []).filter((m) => peerOfMessage(m) === peerId);
      return paginate(all, before, limit);
    },
    async sendDirect(
      channelId: string,
      targetId: string,
      text: string,
      replyTo: string | null,
    ) {
      await delay('messages.sendDirect');
      return doSendDirect(channelId, targetId, text, replyTo, 0);
    },
    async sendDirectEphemeral(
      channelId: string,
      targetId: string,
      text: string,
      replyTo: string | null,
      ttlSec: number,
    ) {
      await delay('messages.sendDirectEphemeral');
      validateEphemeralTtl(ttlSec);
      return doSendDirect(channelId, targetId, text, replyTo, ttlSec);
    },
    async failed(): Promise<FailedMessage[]> {
      await delay('messages.failed');
      const out: FailedMessage[] = [];
      for (const [channelId, list] of Object.entries(state.messages)) {
        const ch = state.channels.find((c) => c.id === channelId);
        for (const m of list) {
          if (m.state !== 'failed') continue;
          if (m.burnState === 'burned') continue;
          const peerId = peerOfMessage(m);
          out.push({
            id: m.id,
            channelId,
            channelName: ch?.name ?? '',
            conversation: peerId ? 'direct' : 'group',
            peerId: peerId ?? null,
            peerName: null,
            kind: m.kind,
            text: m.text,
            ts: m.ts,
            reason: '超过 72 小时未接收，已标记为失败',
          });
        }
      }
      out.sort((a, b) => b.ts - a.ts);
      return clone(out);
    },
    async deleteFailed(channelId: string, messageId: string): Promise<void> {
      await delay('messages.deleteFailed');
      const list = state.messages[channelId];
      if (!list) return;
      state.messages[channelId] = list.filter((m) => !(m.id === messageId && m.state === 'failed'));
    },
    async clearFailed(): Promise<void> {
      await delay('messages.clearFailed');
      for (const channelId of Object.keys(state.messages)) {
        state.messages[channelId] = (state.messages[channelId] ?? []).filter((m) => m.state !== 'failed');
      }
    },
  };

  function newTransfer(
    channelId: string,
    file: FileInfo,
    direction: 'in' | 'out',
    peerId: string | null = null,
  ): Transfer {
    return {
      id: nextId('TRF'),
      channelId,
      messageId: '',
      file,
      direction,
      state: 'queued',
      bytesDone: 0,
      bytesTotal: file.size,
      chunksDone: 0,
      chunksTotal: file.totalChunks,
      error: null,
      peerId,
      createdAt: Date.now(),
      senderId: direction === 'out' ? SELF_ID : (peerId ?? ''),
    };
  }

  function attachmentOf(transfer: Transfer): Attachment {
    const kind = previewKindOf(transfer.file.name, transfer.file.mime);
    const encryption = encryptionOfDirection(transfer.direction);
    return {
      id: transfer.id,
      channelId: transfer.channelId,
      peerId: transfer.peerId ?? null,
      messageId: transfer.messageId ?? '',
      senderId: transfer.senderId ?? (transfer.direction === 'out' ? SELF_ID : (transfer.peerId ?? '')),
      direction: transfer.direction,
      state: transfer.state,
      file: transfer.file,
      createdAt: transfer.createdAt ?? baseNow,
      previewKind: kind,
      previewable:
        transfer.state === 'done' &&
        transfer.file.size <= PREVIEW_MAX_BYTES &&
        kind !== 'unsupported',
      openable: transfer.state === 'done',
      encryption,
    };
  }

  function globalAttachmentOf(transfer: Transfer): GlobalAttachment {
    const base = attachmentOf(transfer);
    const channel = state.channels.find((item) => item.id === transfer.channelId);
    const peerId = transfer.peerId ?? null;
    const conversation: ConversationKind = peerId === null ? 'group' : 'direct';
    const peerName = peerId === null ? null : memberNameOf(transfer.channelId, peerId);
    const senderId = base.senderId;
    const senderName =
      senderId.toUpperCase() === SELF_ID
        ? effectiveNickname(transfer.channelId) || '我'
        : memberNameOf(transfer.channelId, senderId);
    return {
      id: transfer.id,
      channelId: transfer.channelId,
      channelName: channel?.name ?? '',
      conversation,
      peerId,
      peerName,
      messageId: uuidOfMessageId(transfer.messageId ?? ''),
      senderId,
      senderName,
      direction: base.direction,
      state: base.state,
      file: base.file,
      createdAt: base.createdAt,
      previewKind: base.previewKind,
      previewable: base.previewable,
      openable: base.openable,
      encryption: base.encryption,
    };
  }

  /** Mock 图片预览数据：合法 PNG data URL（data:image/...;base64），不含 svg/远程 URL。 */
  function mockImageDataUrl(_name: string): string {
    // 1x1 蓝色 PNG（合法 base64，可被 ImageThumb/ImageViewer 的 data:image 校验接受）。
    return 'data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwAEhQGAhKmMIQAAAABJRU5ErkJggg==';
  }

  function createTransfers(channelId: string, paths: string[], peerId: string | null): Transfer[] {
    const created = paths.map((path) => {
      const name = path.split(/[\\/]/).pop() ?? '未命名文件';
      const file: FileInfo = {
        id: nextId('FILE'),
        name,
        size: 2_048_000,
        mime: 'application/octet-stream',
        blake3: '0'.repeat(64),
        totalChunks: 8,
      };
      return newTransfer(channelId, file, 'out', peerId);
    });
    state.transfers = [...state.transfers, ...created];
    for (const transfer of created) {
      emit('transfer:progress', clone(transfer));
    }
    return clone(created);
  }

  const transfers: TransferApi = {
    async send(channelId: string, paths: string[]) {
      await delay('transfers.send');
      requireChannel(channelId);
      if (paths.length === 0) throw new BridgeError('INTERNAL', '没有可发送的文件');
      return createTransfers(channelId, paths, null);
    },
    async sendDirect(channelId: string, peerId: string, paths: string[]) {
      await delay('transfers.sendDirect');
      requireChannel(channelId);
      if (!/^[0-9A-Fa-f]{16}$/.test(peerId)) throw new BridgeError('INTERNAL', '成员 ID 无效');
      if (peerId.toUpperCase() === SELF_ID) throw new BridgeError('INTERNAL', '不能给自己发送单聊');
      const target = (state.members[channelId] ?? []).find(
        (member) => member.id.toUpperCase() === peerId.toUpperCase(),
      );
      if (!target || target.status !== 'online') {
        throw new BridgeError('TARGET_OFFLINE', '对方不在线或公钥尚未同步，单聊消息无法送达');
      }
      if (paths.length === 0) throw new BridgeError('INTERNAL', '没有可发送的文件');
      return createTransfers(channelId, paths, target.id);
    },
    async list(channelId: string) {
      await delay('transfers.list');
      return clone(state.transfers.filter((t) => t.channelId === channelId));
    },
    async accept(transferId: string) {
      await delay('transfers.accept');
      const transfer = state.transfers.find((t) => t.id === transferId);
      if (!transfer) throw new BridgeError('INTERNAL', '传输不存在');
      transfer.state = 'transferring';
      emit('transfer:progress', clone(transfer));
    },
    async reject(transferId: string) {
      await delay('transfers.reject');
      const transfer = state.transfers.find((t) => t.id === transferId);
      if (!transfer) throw new BridgeError('INTERNAL', '传输不存在');
      transfer.state = 'canceled';
      emit('transfer:progress', clone(transfer));
    },
    async cancel(transferId: string) {
      await delay('transfers.cancel');
      const transfer = state.transfers.find((t) => t.id === transferId);
      if (!transfer) throw new BridgeError('INTERNAL', '传输不存在');
      transfer.state = 'canceled';
      emit('transfer:progress', clone(transfer));
    },
    async saveAs(transferId: string, destPath: string) {
      await delay('transfers.saveAs');
      const transfer = state.transfers.find((t) => t.id === transferId);
      if (!transfer) throw new BridgeError('INTERNAL', '传输不存在');
      return destPath;
    },
    async forward(transferId: string, targetChannelId: string) {
      await delay('transfers.forward');
      requireChannel(targetChannelId);
      const source = state.transfers.find((t) => t.id === transferId);
      if (!source) throw new BridgeError('INTERNAL', '传输不存在');
      const forwarded = newTransfer(targetChannelId, clone(source.file), 'out');
      forwarded.state = 'queued';
      state.transfers = [...state.transfers, forwarded];
      emit('transfer:progress', clone(forwarded));
      emit('transfer:state', clone(forwarded));
      return clone(forwarded);
    },
    async attachments(channelId: string, peerId: string | null) {
      await delay('transfers.attachments');
      requireChannel(channelId);
      const list = state.transfers
        .filter((t) => t.channelId === channelId)
        .filter((t) => (peerId === null ? (t.peerId ?? null) === null : t.peerId === peerId))
        .sort((a, b) => (b.createdAt ?? 0) - (a.createdAt ?? 0))
        .map(attachmentOf);
      return clone(list);
    },
    async allAttachments(): Promise<GlobalAttachment[]> {
      await delay('transfers.allAttachments');
      requireUnlocked();
      const list = state.transfers
        .map(globalAttachmentOf)
        .sort((a, b) =>
          b.createdAt !== a.createdAt ? b.createdAt - a.createdAt : a.id < b.id ? 1 : a.id > b.id ? -1 : 0,
        );
      return clone(list);
    },
    async previewContent(transferId: string): Promise<PreviewContent> {
      await delay('transfers.previewContent');
      const transfer = state.transfers.find((t) => t.id === transferId);
      if (!transfer) throw new BridgeError('INTERNAL', '传输不存在');
      if (transfer.file.size > PREVIEW_MAX_BYTES) {
        throw new BridgeError('INTERNAL', '文件超过 20 MiB，仅支持另存为或本地软件打开');
      }
      const kind = previewKindOf(transfer.file.name, transfer.file.mime);
      if (kind === 'unsupported') {
        throw new BridgeError('INTERNAL', '该文件类型不支持内联预览，请用本地软件打开');
      }
      const encryption = attachmentOf(transfer).encryption;
      const base = {
        transferId,
        fileName: transfer.file.name,
        mime: transfer.file.mime,
        size: transfer.file.size,
        truncated: false,
        encryption,
        cacheExpiresAt: null,
      };
      if (kind === 'image') {
        return { ...base, kind, text: null, dataUrl: mockImageDataUrl(transfer.file.name) };
      }
      let text: string;
      if (kind === 'csv') {
        text =
          'name,size,kind\n' +
          `${transfer.file.name},${transfer.file.size},${kind}\n` +
          'photo.png,2048000,image\nnotes.md,1024,markdown\n';
      } else if (kind === 'markdown') {
        text =
          `# ${transfer.file.name}\n\n` +
          '- 端到端加密传输\n' +
          '- **本机 mock 预览**\n\n' +
          '```text\nCryHub mock preview\n```\n';
      } else {
        text = `这是 ${transfer.file.name} 的 mock 预览内容。\n\n文件通过端到端加密传输；预览明文仅保存在内存中。`;
      }
      return { ...base, kind, text, dataUrl: null };
    },
    async openLocal(transferId: string) {
      await delay('transfers.openLocal');
      const transfer = state.transfers.find((t) => t.id === transferId);
      if (!transfer) throw new BridgeError('INTERNAL', '传输不存在');
      const encryption = attachmentOf(transfer).encryption;
      return {
        transferId,
        opened: true,
        tempPath: `C:\\mock\\CryHub\\preview\\${transfer.id}-${transfer.file.name}`,
        expiresAt: transfer.direction === 'in' ? Date.now() + 30 * 60_000 : null,
        encryption,
      };
    },
    async cleanupPreviewCache(olderThanMs?: number | null): Promise<PreviewCacheCleanup> {
      await delay('transfers.cleanupPreviewCache');
      return {
        removedFiles: 1,
        freedBytes: 0,
        remainingFiles: 0,
        remainingBytes: 0,
        ttlMs: olderThanMs ?? 30 * 60_000,
        cleanedAt: Date.now(),
      };
    },
  };

  function personalPreviewOf(
    file: PersonalFile,
    kind: 'image' | 'text' | 'csv' | 'markdown',
  ): PersonalPreview {
    const base = {
      fileId: file.id,
      kind,
      fileName: file.name,
      mime: file.mime,
      size: file.size,
      truncated: false,
      encryption: PERSONAL_ENCRYPTION,
    };
    if (kind === 'image') {
      return { ...base, text: null, dataUrl: mockImageDataUrl(file.name) };
    }
    let text: string;
    if (kind === 'csv') {
      text =
        'name,size,kind\n' +
        `${file.name},${file.size},${kind}\n` +
        'photo.png,2048000,image\nnotes.md,1024,markdown\n';
    } else if (kind === 'markdown') {
      text =
        `# ${file.name}\n\n` +
        '- 个人文件加密存储\n' +
        '- **本机 mock 预览**\n\n' +
        '```text\nCryHub mock preview\n```\n';
    } else {
      text = `这是 ${file.name} 的 mock 预览内容。\n\n文件以密文保存；预览明文仅保存在内存中。`;
    }
    return { ...base, text, dataUrl: null };
  }

  function mimeOfPersonalName(name: string): string | null {
    const dot = name.lastIndexOf('.');
    if (dot < 0) return null;
    const ext = name.slice(dot + 1).toLowerCase();
    switch (ext) {
      case 'txt':
        return 'text/plain';
      case 'md':
      case 'markdown':
        return 'text/markdown';
      case 'csv':
        return 'text/csv';
      case 'png':
        return 'image/png';
      case 'jpg':
      case 'jpeg':
        return 'image/jpeg';
      case 'gif':
        return 'image/gif';
      case 'bmp':
        return 'image/bmp';
      default:
        return null;
    }
  }

  function validatePersonalName(raw: string): string {
    const name = typeof raw === 'string' ? raw.trim() : '';
    const length = Array.from(name).length;
    if (length < 1 || length > 120) throw new BridgeError('INTERNAL', '名称无效');
    if (name === '.' || name === '..') throw new BridgeError('INTERNAL', '名称无效');
    if (/[\\/]/.test(name) || /[\u0000-\u001f\u007f]/.test(name)) {
      throw new BridgeError('INTERNAL', '名称无效');
    }
    return name;
  }

  function normalizePersonalId(raw: string | null | undefined): string | null {
    if (raw === null || raw === undefined) return null;
    const id = String(raw).trim().toLowerCase();
    if (!/^[0-9a-f]{32}$/.test(id)) return null;
    return id;
  }

  function requirePersonalDir(dirId: string): PersonalDir {
    const id = normalizePersonalId(dirId);
    if (id === null) throw new BridgeError('INTERNAL', '目录不存在');
    const dir = state.personalDirs.find((item) => item.id === id);
    if (!dir) throw new BridgeError('INTERNAL', '目录不存在');
    return dir;
  }

  function resolveDirParam(raw: string | null): PersonalDir | null {
    if (raw === null) return null;
    return requirePersonalDir(raw);
  }

  function requirePersonalFile(fileId: string): PersonalFile {
    const id = normalizePersonalId(fileId);
    if (id === null) throw new BridgeError('INTERNAL', '个人文件不存在');
    const file = state.personalFiles.find((item) => item.id === id);
    if (!file) throw new BridgeError('INTERNAL', '个人文件不存在');
    return file;
  }

  function isDescendantDir(candidateId: string, ancestorId: string): boolean {
    let cursor: string | null = candidateId;
    let guard = 0;
    while (cursor !== null && guard < 1000) {
      if (cursor === ancestorId) return true;
      const node: PersonalDir | undefined = state.personalDirs.find((item) => item.id === cursor);
      cursor = node?.parentId ?? null;
      guard += 1;
    }
    return false;
  }

  function personalDirDto(dir: PersonalDir): PersonalDir {
    return {
      ...dir,
      fileCount: state.personalFiles.filter((item) => item.dirId === dir.id).length,
      dirCount: state.personalDirs.filter((item) => item.parentId === dir.id).length,
    };
  }

  function makePersonalFile(
    dirId: string | null,
    name: string,
    size: number,
    mime: string | null,
    sourceKind: 'upload' | 'attachment',
    source: { channelId: string | null; peerId: string | null; messageId: string | null },
    now: number,
  ): PersonalFile {
    const kind = previewKindOf(name, mime);
    return {
      id: nextHex32(),
      dirId,
      name,
      size,
      mime,
      blake3: mockBlake3(`${name}:${size}:${now}`),
      totalChunks: size <= 0 ? 0 : Math.ceil(size / (256 * 1024)),
      createdAt: now,
      updatedAt: now,
      sourceKind,
      sourceChannelId: source.channelId,
      sourcePeerId: source.peerId,
      sourceMessageId: source.messageId,
      previewKind: kind,
      previewable: size <= PREVIEW_MAX_BYTES && kind !== 'unsupported',
      encryption: PERSONAL_ENCRYPTION,
    };
  }

  function dirHasChildren(dirId: string): boolean {
    return (
      state.personalDirs.some((item) => item.parentId === dirId) ||
      state.personalFiles.some((item) => item.dirId === dirId)
    );
  }

  const personalFiles: PersonalFilesApi = {
    async dirs() {
      await delay('personalFiles.dirs');
      requireUnlocked();
      const ordered = [...state.personalDirs].sort((a, b) => {
        if (a.createdAt !== b.createdAt) return a.createdAt - b.createdAt;
        return a.id < b.id ? -1 : a.id > b.id ? 1 : 0;
      });
      return clone(ordered.map(personalDirDto));
    },
    async createDir(name: string, parentId: string | null) {
      await delay('personalFiles.createDir');
      requireUnlocked();
      const parent = resolveDirParam(parentId);
      const cleanName = validatePersonalName(name);
      const targetParent = parent?.id ?? null;
      const siblings = state.personalDirs.filter((item) => (item.parentId ?? null) === targetParent);
      if (siblings.some((item) => item.name.toLowerCase() === cleanName.toLowerCase())) {
        throw new BridgeError('INTERNAL', '同级目录名称已存在');
      }
      const now = Date.now();
      const created: PersonalDir = {
        id: nextHex32(),
        parentId: targetParent,
        name: cleanName,
        createdAt: now,
        updatedAt: now,
        fileCount: 0,
        dirCount: 0,
      };
      state.personalDirs = [...state.personalDirs, created];
      return clone(personalDirDto(created));
    },
    async renameDir(dirId: string, name: string) {
      await delay('personalFiles.renameDir');
      requireUnlocked();
      const dir = requirePersonalDir(dirId);
      const cleanName = validatePersonalName(name);
      const siblings = state.personalDirs.filter(
        (item) => item.id !== dir.id && (item.parentId ?? null) === (dir.parentId ?? null),
      );
      if (siblings.some((item) => item.name.toLowerCase() === cleanName.toLowerCase())) {
        throw new BridgeError('INTERNAL', '同级目录名称已存在');
      }
      dir.name = cleanName;
      dir.updatedAt = Date.now();
      return clone(personalDirDto(dir));
    },
    async moveDir(dirId: string, parentId: string | null) {
      await delay('personalFiles.moveDir');
      requireUnlocked();
      const dir = requirePersonalDir(dirId);
      const target = resolveDirParam(parentId);
      if (target !== null && (target.id === dir.id || isDescendantDir(target.id, dir.id))) {
        throw new BridgeError('INTERNAL', '不能移动到自身或子目录');
      }
      const targetParent = target?.id ?? null;
      const siblings = state.personalDirs.filter(
        (item) => item.id !== dir.id && (item.parentId ?? null) === targetParent,
      );
      if (siblings.some((item) => item.name.toLowerCase() === dir.name.toLowerCase())) {
        throw new BridgeError('INTERNAL', '同级目录名称已存在');
      }
      dir.parentId = targetParent;
      dir.updatedAt = Date.now();
      return clone(personalDirDto(dir));
    },
    async deleteDir(dirId: string, recursive: boolean) {
      await delay('personalFiles.deleteDir');
      requireUnlocked();
      const dir = requirePersonalDir(dirId);
      if (!recursive && dirHasChildren(dir.id)) {
        throw new BridgeError('INTERNAL', '目录非空');
      }
      const removeDirs = new Set<string>();
      const stack: string[] = [dir.id];
      while (stack.length > 0) {
        const current = stack.pop() as string;
        removeDirs.add(current);
        for (const item of state.personalDirs) {
          if (item.parentId === current) stack.push(item.id);
        }
      }
      state.personalDirs = state.personalDirs.filter((item) => !removeDirs.has(item.id));
      state.personalFiles = state.personalFiles.filter(
        (item) => item.dirId === null || !removeDirs.has(item.dirId),
      );
    },
    async listFiles(dirId: string | null) {
      await delay('personalFiles.listFiles');
      requireUnlocked();
      const target = resolveDirParam(dirId);
      const targetId = target?.id ?? null;
      const list = state.personalFiles
        .filter((item) => (item.dirId ?? null) === targetId)
        .sort((a, b) => {
          if (a.createdAt !== b.createdAt) return b.createdAt - a.createdAt;
          return a.id < b.id ? 1 : a.id > b.id ? -1 : 0;
        });
      return clone(list);
    },
    async uploadFiles(dirId: string | null, paths: string[]) {
      await delay('personalFiles.uploadFiles');
      requireUnlocked();
      const target = resolveDirParam(dirId);
      const list = Array.isArray(paths) ? paths : [];
      if (list.length === 0) throw new BridgeError('INTERNAL', '未选择文件');
      const created: PersonalFile[] = [];
      for (const rawPath of list) {
        const path = typeof rawPath === 'string' ? rawPath.trim() : '';
        if (path === '') throw new BridgeError('INTERNAL', '文件不存在');
        const base = path.split(/[\\/]/).pop() ?? '';
        const name = validatePersonalName(base);
        const mime = mimeOfPersonalName(name);
        const size = Math.max(1024, Array.from(name).length * 512);
        const file = makePersonalFile(
          target?.id ?? null,
          name,
          size,
          mime,
          'upload',
          { channelId: null, peerId: null, messageId: null },
          Date.now(),
        );
        created.push(file);
      }
      state.personalFiles = [...state.personalFiles, ...created];
      return clone(created);
    },
    async renameFile(fileId: string, name: string) {
      await delay('personalFiles.renameFile');
      requireUnlocked();
      const file = requirePersonalFile(fileId);
      const cleanName = validatePersonalName(name);
      file.name = cleanName;
      file.mime = mimeOfPersonalName(cleanName);
      const kind = previewKindOf(file.name, file.mime);
      file.previewKind = kind;
      file.previewable = file.size <= PREVIEW_MAX_BYTES && kind !== 'unsupported';
      file.updatedAt = Date.now();
      return clone(file);
    },
    async moveFile(fileId: string, dirId: string | null) {
      await delay('personalFiles.moveFile');
      requireUnlocked();
      const file = requirePersonalFile(fileId);
      const target = resolveDirParam(dirId);
      file.dirId = target?.id ?? null;
      file.updatedAt = Date.now();
      return clone(file);
    },
    async deleteFile(fileId: string) {
      await delay('personalFiles.deleteFile');
      requireUnlocked();
      const file = requirePersonalFile(fileId);
      state.personalFiles = state.personalFiles.filter((item) => item.id !== file.id);
    },
    async previewFile(fileId: string): Promise<PersonalPreview> {
      await delay('personalFiles.previewFile');
      requireUnlocked();
      const file = requirePersonalFile(fileId);
      if (file.size > PREVIEW_MAX_BYTES) {
        throw new BridgeError('INTERNAL', '文件超过 20 MiB，仅支持另存为或本地软件打开');
      }
      const kind = previewKindOf(file.name, file.mime);
      if (kind === 'unsupported') {
        throw new BridgeError('INTERNAL', '该文件类型不支持内联预览，请用本地软件打开');
      }
      return personalPreviewOf(file, kind);
    },
    async importAttachment(transferId: string, dirId: string | null) {
      await delay('personalFiles.importAttachment');
      requireUnlocked();
      const target = resolveDirParam(dirId);
      const rawId = typeof transferId === 'string' ? transferId.trim() : '';
      const normalized = normalizePersonalId(rawId);
      const transfer = state.transfers.find(
        (item) => item.id === rawId || (normalized !== null && item.id.toLowerCase() === normalized),
      );
      if (!transfer) throw new BridgeError('INTERNAL', '传输不存在');
      if (transfer.state !== 'done') throw new BridgeError('INTERNAL', '传输尚未完成');
      const now = Date.now();
      const file = makePersonalFile(
        target?.id ?? null,
        transfer.file.name,
        transfer.file.size,
        transfer.file.mime,
        'attachment',
        {
          channelId: transfer.channelId,
          peerId: transfer.peerId ?? null,
          messageId: transfer.messageId ? uuidOfMessageId(transfer.messageId) : null,
        },
        now,
      );
      file.blake3 = transfer.file.blake3;
      file.totalChunks = transfer.file.totalChunks;
      state.personalFiles = [...state.personalFiles, file];
      return clone(file);
    },
  };

  let clipboardTimer: number | null = null;
  let mockAutoReceiveMaxBytes = 10 << 20;
  let clipboardState: ClipboardState = { pending: false, sensitive: false, clearAt: null };
  const mockUpdate: UpdateInfo = {
    currentVersion: '0.1.0',
    latestVersion: 'v0.1.1',
    hasUpdate: true,
    title: 'CryHub 0.1.1',
    notes: '模拟更新说明：修复若干问题并优化体验。',
    publishedAt: new Date(baseNow).toISOString(),
    assetName: 'CryHub-Setup-0.1.1.exe',
    assetSize: 8_800_000,
    canInstall: true,
    checkedAt: baseNow,
  };

  const system: SystemApi = {
    async clipboardCopy(text: string, sensitive: boolean) {
      await delay('system.clipboardCopy');
      if (!text) throw new BridgeError('INTERNAL', '剪贴板内容为空');
      if (typeof window !== 'undefined') {
        void navigator.clipboard?.writeText(text).catch(() => undefined);
      }
      const ttl = sensitive ? 60_000 : 30_000;
      const clearAt = Date.now() + ttl;
      if (clipboardTimer !== null) window.clearTimeout(clipboardTimer);
      clipboardState = { pending: true, sensitive, clearAt };
      clipboardTimer = window.setTimeout(() => {
        clipboardState = { pending: false, sensitive: false, clearAt: null };
        void navigator.clipboard?.writeText('').catch(() => undefined);
        emit('clipboard:cleared', { cleared: true, reason: 'timeout' });
      }, ttl);
      return clone(clipboardState);
    },
    async clipboardCancel() {
      await delay('system.clipboardCancel');
      if (clipboardTimer !== null) {
        window.clearTimeout(clipboardTimer);
        clipboardTimer = null;
      }
      const wasPending = clipboardState.pending;
      clipboardState = { pending: false, sensitive: false, clearAt: null };
      if (wasPending) emit('clipboard:cleared', { cleared: false, reason: 'canceled' });
      return clone(clipboardState);
    },
    async clipboardState() {
      await delay('system.clipboardState');
      return clone(clipboardState);
    },
    async screenshotProtection() {
      await delay('system.screenshotProtection');
      return clone(state.screenshot);
    },
    async setScreenshotProtection(enabled: boolean) {
      await delay('system.setScreenshotProtection');
      state.screenshot = {
        enabled: state.screenshot.supported ? enabled : false,
        supported: state.screenshot.supported,
      };
      return clone(state.screenshot);
    },
    async savePastedImage(dataBase64: string, _mime: string, name: string) {
      await delay('system.savePastedImage');
      const clean = (name || 'screenshot.png').trim() || 'screenshot.png';
      return {
        path: `mock://paste/${clean}`,
        name: clean,
        size: Math.max(0, Math.floor((dataBase64?.length ?? 0) * 0.75)),
      };
    },
    async notify(request: NotifyRequest): Promise<NotifyResult> {
      await delay('system.notify');
      if (!state.notifications.enabled) {
        return { shown: false, transport: 'none', reason: 'disabled' };
      }
      emit('notify:show', clone(request));
      return { shown: false, transport: 'in-app', reason: 'mock' };
    },
    async notifications() {
      await delay('system.notifications');
      return clone(state.notifications);
    },
    async setNotificationsEnabled(enabled: boolean) {
      await delay('system.setNotificationsEnabled');
      state.notifications = { enabled };
      if (!enabled) state.attention = { active: false, unread: 0 };
      return clone(state.notifications);
    },
    async setAttention(active: boolean, unread: number) {
      await delay('system.setAttention');
      state.attention = {
        active: state.notifications.enabled ? active : false,
        unread: active ? Math.max(0, Math.floor(unread)) : 0,
      };
    },
    async language(): Promise<LanguageState> {
      await delay('system.language');
      return { language: state.language };
    },
    async setLanguage(value: Language): Promise<LanguageState> {
      await delay('system.setLanguage');
      state.language = value === 'en' ? 'en' : 'zh-CN';
      return { language: state.language };
    },
    async pickFiles(): Promise<PickedFile[]> {
      await delay('system.pickFiles');
      pickSeq += 1;
      const name = `attachment-${pickSeq}.txt`;
      return [{ path: `C:\\\\mock\\\\${name}`, name, size: 1024 }];
    },
    async pickSaveFile(defaultName: string): Promise<string | null> {
      await delay('system.pickSaveFile');
      const safe = defaultName.trim() || 'download.bin';
      return `C:\\\\mock\\\\Downloads\\\\${safe}`;
    },
    async pickDirectory(initialDir: string): Promise<string | null> {
      await delay('system.pickDirectory');
      pickSeq += 1;
      const base = initialDir.trim().replace(/[\\/]+$/, '');
      const parent = base.includes('\\')
        ? base.slice(0, base.lastIndexOf('\\')) || base
        : base.slice(0, base.lastIndexOf('/')) || base;
      return `${parent}\\picked-dir-${pickSeq}`;
    },
    async profile(): Promise<ProfileSettings> {
      await delay('system.profile');
      return clone(normalizeProfile(state.profile));
    },
    async setProfile(nickname: string): Promise<ProfileSettings> {
      await delay('system.setProfile');
      const trimmed = nickname.trim();
      validateNickname(trimmed);
      state.profile = normalizeProfile({ ...state.profile, nickname: trimmed });
      syncSelfDisplayName();
      return clone(state.profile);
    },
    async setChannelNickname(channelId: string, nickname: string): Promise<ProfileSettings> {
      await delay('system.setChannelNickname');
      const id = channelId.trim().toUpperCase();
      if (!CROCKFORD_RE.test(id)) throw new BridgeError('CHANNEL_INVALID', '信道 ID 无效');
      const trimmed = nickname.trim();
      validateNickname(trimmed);
      const next: Record<string, string> = { ...state.profile.channelNicknames };
      if (trimmed === '') delete next[id];
      else next[id] = trimmed;
      state.profile = normalizeProfile({ ...state.profile, channelNicknames: next });
      syncSelfDisplayName();
      return clone(state.profile);
    },
    async debugCiphertext(): Promise<CiphertextDebugState> {
      await delay('system.debugCiphertext');
      return { enabled: state.debugCiphertext };
    },
    async setDebugCiphertext(enabled: boolean): Promise<CiphertextDebugState> {
      await delay('system.setDebugCiphertext');
      state.debugCiphertext = enabled;
      return { enabled: state.debugCiphertext };
    },
    async autoReceiveLimit() {
      await delay('system.autoReceiveLimit');
      return { maxBytes: mockAutoReceiveMaxBytes };
    },
    async setAutoReceiveLimit(maxBytes: number) {
      await delay('system.setAutoReceiveLimit');
      mockAutoReceiveMaxBytes = Math.max(1 << 20, Math.min(1 << 30, Math.floor(maxBytes)));
      return { maxBytes: mockAutoReceiveMaxBytes };
    },
    async checkUpdate(): Promise<UpdateInfo> {
      await delay('system.checkUpdate');
      return clone({ ...mockUpdate, checkedAt: Date.now() });
    },
    async downloadUpdate(): Promise<void> {
      await delay('system.downloadUpdate');
      const total = mockUpdate.assetSize;
      for (const percent of [18, 46, 74, 100]) {
        emit('update:progress', {
          phase: 'downloading',
          downloaded: Math.round((total * percent) / 100),
          total,
          percent,
        });
        await new Promise((resolve) => setTimeout(resolve, latencyMs > 0 ? 120 : 0));
      }
      emit('update:progress', {
        phase: 'installing',
        downloaded: total,
        total,
        percent: 100,
      });
    },
  };

  const relay: RelayApi = {
    async status() {
      await delay('relay.status');
      return clone(state.relay);
    },
    async reconnect() {
      await delay('relay.reconnect');
      state.relay = { ...state.relay, state: 'connecting', attempt: state.relay.attempt + 1 };
      emit('relay:state', clone(state.relay));
      window.setTimeout(() => {
        state.relay = {
          ...state.relay,
          state: 'active',
          since: Date.now(),
          attempt: 0,
          nextRetryMs: 0,
          lastError: null,
        };
        emit('relay:state', clone(state.relay));
      }, 600);
    },
    async networks() {
      await delay('relay.networks');
      return clone(state.networks);
    },
    async upsertNetwork(profile: NetworkProfileInput) {
      await delay('relay.upsertNetwork');
      // 允许先保存尚未导入的信道；切换时 switchNetwork 再校验本地信道。
      const existing = profile.id ? state.networks.find((item) => item.id === profile.id) : undefined;
      const next: NetworkProfile = {
        id: existing?.id ?? nextId('net'),
        name: profile.name.trim(),
        host: profile.host.trim(),
        port: profile.port,
        wsPort:
          Number.isInteger(Number(profile.wsPort)) && Number(profile.wsPort) > 0
            ? Number(profile.wsPort)
            : profile.port === 9443
              ? 9444
              : Math.min(65535, profile.port + 1),
        channelId: '',
        insecure: profile.insecure,
        serverName: profile.serverName.trim(),
        tlsCaFile: profile.tlsCaFile.trim(),
        createdAt: existing?.createdAt ?? Date.now(),
        updatedAt: Date.now(),
      };
      if (!next.name || !next.host || next.port < 1 || next.port > 65535 || next.wsPort < 1 || next.wsPort > 65535) {
        throw new BridgeError('INTERNAL', '网络名称、主机与端口不合法');
      }
      state.networks = existing
        ? state.networks.map((item) => (item.id === existing.id ? next : item))
        : [...state.networks, next];
      return clone(next);
    },
    async removeNetwork(id: string) {
      await delay('relay.removeNetwork');
      const profile = state.networks.find((item) => item.id === id);
      if (!profile) throw new BridgeError('INTERNAL', '网络配置不存在');
      if (state.channels.some((item) => item.networkId === profile.id)) {
        throw new BridgeError('INTERNAL', '该网络已绑定信道，请先为信道切换其他网络');
      }
      state.networks = state.networks.filter((item) => item.id !== id);
      if (state.activeNetworkId === id) {
        state.activeNetworkId = '';
        state.relay = {
          ...state.relay,
          state: 'disconnected',
          networkId: '',
          networkName: '',
          channelId: '',
        };
        emit('relay:state', clone(state.relay));
      }
    },
    async testNetwork(profile: NetworkProfileInput): Promise<NetworkTestResult> {
      await delay('relay.testNetwork');
      const started = Date.now();
      await new Promise((resolve) => window.setTimeout(resolve, 320));
      if (!profile.host.trim() || profile.port < 1 || profile.port > 65535) {
        throw new BridgeError('INTERNAL', '网络名称、主机与端口不合法');
      }
      const unreachable = profile.host.includes('bad') || profile.port === 1;
      return {
        ok: !unreachable,
        latencyMs: Date.now() - started,
        message: unreachable ? '连接被拒绝' : '连接成功',
        tlsFingerprint: profile.insecure || unreachable ? '' : '7A:2B:91:D4:00:6C:A8:4F:1E:33:90:BD:52:77:EF:11',
      };
    },
    async switchNetwork(id: string): Promise<RelaySwitchResult> {
      await delay('relay.switchNetwork');
      const profile = state.networks.find((item) => item.id === id);
      if (!profile) throw new BridgeError('INTERNAL', '网络配置不存在');
      const boundChannel =
        state.channels.find((item) => item.networkId === profile.id) ??
        state.channels.find((item) => item.id === profile.channelId);
      if (!boundChannel) throw new BridgeError('CHANNEL_INVALID', '该网络未绑定任何信道，请先为信道绑定该网络');
      const channel = requireChannel(boundChannel.id);
      state.activeNetworkId = profile.id;
      state.relay = {
        ...state.relay,
        state: 'active',
        addr: `${profile.host}:${profile.port}`,
        since: Date.now(),
        attempt: 0,
        nextRetryMs: 0,
        lastError: null,
        networkId: profile.id,
        networkName: profile.name,
        channelId: channel.id,
      };
      emit('relay:state', clone(state.relay));
      for (const item of state.channels) {
        const list = state.members[item.id] ?? [];
        state.members[item.id] = list.map((member) => ({
          ...member,
          status: item.id === channel.id ? (member.isSelf ? 'online' : 'online') : 'offline',
        }));
        item.onlineCount = state.members[item.id].filter((member) => member.status === 'online').length;
        emit('channel:update', clone(item));
        for (const member of state.members[item.id]) {
          emit('member:presence', { channelId: item.id, member: clone(member) });
        }
      }
      return {
        network: clone(profile),
        relay: clone(state.relay),
        channel: clone(channel),
        members: clone(state.members[channel.id] ?? []),
      };
    },
  };

  const bridge: MockBridge = {
    app,
    vault,
    channels,
    messages,
    transfers,
    relay,
    system,
    personalFiles,
    events,
    injectFailure(failure) {
      failures.push(failure);
    },
    reset() {
      failures.length = 0;
      clearBurnTimers();
      seq = 0;
      hexSeq = 0;
      state = seed();
      initSpaceRecords();
    },
    snapshot() {
      return {
        vault: clone(state.vault),
        relay: clone(state.relay),
        channels: clone(state.channels),
        messages: clone(state.messages),
        networks: clone(state.networks),
        activeNetworkId: state.activeNetworkId,
        language: state.language,
        attention: clone(state.attention),
      };
    },
  };

  return bridge;
}
