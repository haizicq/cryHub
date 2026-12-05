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
  Bootstrap,
  Channel,
  ChannelApi,
  ChannelSAS,
  CryHubBridge,
  EventBus,
  EventMap,
  FileInfo,
  Member,
  Message,
  MessageHit,
  MessagePage,
  MessageState,
  RelayState,
  Transfer,
  TransferApi,
  VaultState,
  VaultApi,
  MessageApi,
  RelayApi,
} from './types';
import { CONTRACT_VERSION } from './types';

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
  snapshot(): { vault: VaultState; relay: RelayState; channels: Channel[] };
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
  },
];

const MINUTE = 60_000;
const HOUR = 60 * MINUTE;
const DAY = 24 * HOUR;

interface MockState {
  vault: VaultState;
  password: string | null;
  relay: RelayState;
  channels: Channel[];
  members: Record<string, Member[]>;
  messages: Record<string, Message[]>;
  transfers: Transfer[];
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
        muted: seedItem.muted,
        archived: false,
        relayAddr: '127.0.0.1:9443',
        lastMessage: null,
        createdAt: baseNow - (index + 3) * DAY,
        lastActiveAt: baseNow - (index + 1) * HOUR,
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

    for (const seedItem of channelSeed) {
      const channel = channels.find((c) => c.id === seedItem.id);
      if (!channel) continue;
      const list = messages[channel.id] ?? [];
      const last = list[list.length - 1];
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
      membersMap[channel.id] = clone(MEMBERS.filter((m) => channel.memberIds.includes(m.id)));
    }

    return {
      vault: {
        state: 'uninitialized',
        autoLockMinutes: 10,
        vaultVersion: 1,
        lastError: null,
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
      },
      channels,
      members: membersMap,
      messages,
      transfers: [],
    };
  }

  let state: MockState = seed();

  function requireChannel(channelId: string): Channel {
    const channel = state.channels.find((c) => c.id === channelId);
    if (!channel) throw new BridgeError('CHANNEL_INVALID', '信道不存在或已离开');
    return channel;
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
      };
    },
  };

  const vault: VaultApi = {
    async status() {
      await delay('vault.status');
      return clone(state.vault);
    },
    async create(password: string) {
      await delay('vault.create');
      if (password.length < 8) {
        throw new BridgeError('INTERNAL', '密码至少 8 位');
      }
      state.password = password;
      state.vault = { state: 'unlocked', autoLockMinutes: 10, vaultVersion: 1, lastError: null };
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
    },
    async setAutoLock(minutes) {
      await delay('vault.setAutoLock');
      state.vault = { ...state.vault, autoLockMinutes: minutes };
      emit('vault:state', clone(state.vault));
      return clone(state.vault);
    },
  };

  function sasFor(channel: Channel, members: Member[]): ChannelSAS {
    const ordered = [...members].sort((a, b) => a.id.localeCompare(b.id));
    let h = 2166136261;
    for (const ch of channel.id + ordered.map((m) => m.id + m.fingerprint).join('')) {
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
      channelId: channel.id,
      code: groups.join('-'),
      state,
      keyId: channel.keyId,
      memberCount: members.length,
      verifiedAt: state === 'verified' ? Date.now() : null,
    };
  }

  const channels: ChannelApi = {
    async list() {
      await delay('channels.list');
      return clone(state.channels);
    },
    async create(name: string) {
      await delay('channels.create');
      const channel: Channel = {
        id: nextId('CH').toUpperCase().replace(/[^0-9A-Z]/g, '').padEnd(16, '0').slice(0, 16),
        name,
        role: 'owner',
        keyId: '00000001',
        memberCount: 1,
        onlineCount: 1,
        unread: 0,
        muted: false,
        archived: false,
        relayAddr: state.relay.addr,
        lastMessage: null,
        createdAt: Date.now(),
        lastActiveAt: Date.now(),
      };
      state.channels = [channel, ...state.channels];
      state.members[channel.id] = clone([MEMBERS[0] as Member]);
      state.messages[channel.id] = [];
      emit('channel:update', clone(channel));
      return clone(channel);
    },
    async importInvite(invite: string) {
      await delay('channels.importInvite');
      if (!invite.trim()) throw new BridgeError('CHANNEL_INVALID', '邀请为空');
      return channels.create('导入的信道');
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
      return clone(state.members[channelId] ?? []);
    },
    async rotateKey(channelId: string) {
      await delay('channels.rotateKey');
      const channel = requireChannel(channelId);
      const nextKeyId = (parseInt(channel.keyId, 16) + 1).toString(16).padStart(8, '0');
      channel.keyId = nextKeyId;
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
      state.members[channelId] = list.filter((m) => m.id !== memberId);
      channel.memberCount = Math.max(0, channel.memberCount - 1);
      channel.onlineCount = state.members[channelId].filter((m) => m.status === 'online').length;
      channel.lastActiveAt = Date.now();
      const nextKeyId = (parseInt(channel.keyId, 16) + 1).toString(16).padStart(8, '0');
      channel.keyId = nextKeyId;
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
      const digits = code.replace(/[^0-9]/g, '');
      if (digits.length !== 24) throw new BridgeError('INTERNAL', 'SAS 格式无效，应为 6 组 4 位数字');
      const list = state.members[channelId] ?? [];
      const expected = sasFor(channel, list);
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
  };

  const messages: MessageApi = {
    async history(channelId: string, before: string | null, limit: number) {
      await delay('messages.history');
      requireChannel(channelId);
      const all = state.messages[channelId] ?? [];
      const end = before === null ? all.length : Math.max(0, all.findIndex((m) => m.id === before));
      const start = Math.max(0, end - limit);
      const items = all.slice(start, end);
      const page: MessagePage = {
        items: clone(items),
        nextCursor: start > 0 ? (all[start] as Message).id : null,
        hasMore: start > 0,
      };
      return page;
    },
    async send(channelId: string, text: string, replyTo: string | null) {
      await delay('messages.send');
      const channel = requireChannel(channelId);
      const trimmed = text.trim();
      if (trimmed === '') throw new BridgeError('EMPTY_BODY', '不能发送空消息');
      const message: Message = {
        id: nextId('MSG').toUpperCase().replace(/[^0-9A-Z]/g, ''),
        channelId,
        senderId: '3F9A1C4B8D2E6A70',
        senderName: '我',
        kind: 1,
        ts: Date.now(),
        state: 'sending',
        mine: true,
        text: trimmed,
        file: null,
        replyTo,
        recalled: false,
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

      window.setTimeout(() => {
        if (message.state === 'sending') {
          patchMessageState(channelId, message.id, 'sent');
          emit('channel:update', clone(channel));
        }
      }, 420);

      return clone(message);
    },
    async recall(channelId: string, messageId: string) {
      await delay('messages.recall');
      const message = findMessage(channelId, messageId);
      if (!message.mine) throw new BridgeError('TARGET_FORBIDDEN', '只能撤回自己的消息');
      message.recalled = true;
      message.state = 'recalled';
      message.text = null;
      emit('message:state', { channelId, messageId, state: 'recalled', error: null });
    },
    async markRead(channelId: string, messageId: string) {
      await delay('messages.markRead');
      const channel = requireChannel(channelId);
      channel.unread = 0;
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
      const hits: MessageHit[] = [];
      for (const channel of state.channels) {
        for (const message of state.messages[channel.id] ?? []) {
          if (message.text && message.text.toLowerCase().includes(keyword)) {
            hits.push({ message: clone(message), snippet: message.text.slice(0, 80) });
            if (hits.length >= limit) return hits;
          }
        }
      }
      return hits;
    },
  };

  function newTransfer(channelId: string, file: FileInfo, direction: 'in' | 'out'): Transfer {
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
    };
  }

  const transfers: TransferApi = {
    async send(channelId: string, paths: string[]) {
      await delay('transfers.send');
      requireChannel(channelId);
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
        return newTransfer(channelId, file, 'out');
      });
      state.transfers = [...state.transfers, ...created];
      for (const transfer of created) {
        emit('transfer:progress', clone(transfer));
      }
      return clone(created);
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
          state: 'active',
          addr: state.relay.addr,
          tlsFingerprint: state.relay.tlsFingerprint,
          since: Date.now(),
          attempt: 0,
          nextRetryMs: 0,
          lastError: null,
        };
        emit('relay:state', clone(state.relay));
      }, 600);
    },
  };

  const bridge: MockBridge = {
    app,
    vault,
    channels,
    messages,
    transfers,
    relay,
    events,
    injectFailure(failure) {
      failures.push(failure);
    },
    reset() {
      failures.length = 0;
      seq = 0;
      state = seed();
    },
    snapshot() {
      return {
        vault: clone(state.vault),
        relay: clone(state.relay),
        channels: clone(state.channels),
      };
    },
  };

  return bridge;
}
