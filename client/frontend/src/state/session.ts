/**
 * 会话状态：唯一可变状态源（本轮不引 Pinia，够用且少一层依赖）。
 * 组件只读 state / computed，只通过这里的 action 改动数据。
 */

import { computed, reactive } from 'vue';

import { bridge, parseAppError } from '@/bridge';
import type { AppError, Channel, Member, Message, RelayState, VaultState } from '@/bridge/types';

import { pushToast } from './toast';

export interface ConfirmRequest {
  title: string;
  body: string;
  confirmLabel: string;
  danger: boolean;
  run: () => void | Promise<void>;
}

interface SessionState {
  ready: boolean;
  vault: VaultState;
  relay: RelayState;
  channels: Channel[];
  members: Record<string, Member[]>;
  messages: Record<string, Message[]>;
  activeChannelId: string | null;
  memberPanelOpen: boolean;
  paletteOpen: boolean;
  confirm: ConfirmRequest | null;
  lastError: AppError | null;
}

export const state = reactive<SessionState>({
  ready: false,
  vault: { state: 'uninitialized', autoLockMinutes: 10, vaultVersion: 1, lastError: null },
  relay: {
    state: 'disconnected',
    addr: '127.0.0.1:9443',
    tlsFingerprint: null,
    since: 0,
    attempt: 0,
    nextRetryMs: 0,
    lastError: null,
  },
  channels: [],
  members: {},
  messages: {},
  activeChannelId: null,
  memberPanelOpen: true,
  paletteOpen: false,
  confirm: null,
  lastError: null,
});

export const activeChannel = computed<Channel | null>(
  () => state.channels.find((channel) => channel.id === state.activeChannelId) ?? null,
);

export const activeMessages = computed<Message[]>(() => {
  const id = state.activeChannelId;
  return id === null ? [] : (state.messages[id] ?? []);
});

export const activeMembers = computed<Member[]>(() => {
  const id = state.activeChannelId;
  return id === null ? [] : (state.members[id] ?? []);
});

export const onlineMembers = computed<Member[]>(() =>
  activeMembers.value.filter((member) => member.status !== 'offline'),
);

export const offlineMembers = computed<Member[]>(() =>
  activeMembers.value.filter((member) => member.status === 'offline'),
);

export const relayOnline = computed(() => state.relay.state === 'active');

export const unreadTotal = computed(() =>
  state.channels.reduce((sum, channel) => sum + channel.unread, 0),
);

function handleError(error: unknown): AppError {
  const parsed = parseAppError(error);
  state.lastError = parsed;
  pushToast(parsed.message, 'danger');
  return parsed;
}

function upsertChannel(next: Channel): void {
  const index = state.channels.findIndex((channel) => channel.id === next.id);
  if (index >= 0) state.channels[index] = next;
  else state.channels = [next, ...state.channels];
}

function upsertMessage(message: Message): void {
  const list = [...(state.messages[message.channelId] ?? [])];
  const index = list.findIndex((item) => item.id === message.id);
  if (index >= 0) list[index] = message;
  else list.push(message);
  state.messages[message.channelId] = list;
}

function syncChannelPreview(message: Message): void {
  const channel = state.channels.find((item) => item.id === message.channelId);
  if (!channel) return;
  channel.lastMessage = {
    id: message.id,
    senderId: message.senderId,
    kind: message.kind,
    text: message.text,
    ts: message.ts,
  };
  channel.lastActiveAt = message.ts;
  if (!message.mine && message.channelId !== state.activeChannelId) {
    channel.unread += 1;
  }
}

let bound = false;

function bindEvents(): void {
  if (bound) return;
  bound = true;

  bridge.events.on('vault:state', (next) => {
    state.vault = next;
  });

  bridge.events.on('relay:state', (next) => {
    state.relay = next;
  });

  bridge.events.on('channel:update', (next) => {
    upsertChannel(next);
  });

  bridge.events.on('channel:removed', ({ channelId }) => {
    state.channels = state.channels.filter((channel) => channel.id !== channelId);
    delete state.messages[channelId];
    delete state.members[channelId];
    if (state.activeChannelId === channelId) {
      state.activeChannelId = state.channels[0]?.id ?? null;
    }
  });

  bridge.events.on('message:new', (message) => {
    upsertMessage(message);
    syncChannelPreview(message);
  });

  bridge.events.on('message:state', ({ channelId, messageId, state: next }) => {
    const list = state.messages[channelId];
    const target = list?.find((item) => item.id === messageId);
    if (target) target.state = next;
  });

  bridge.events.on('member:presence', ({ channelId, member }) => {
    const list = state.members[channelId];
    if (!list) return;
    const index = list.findIndex((item) => item.id === member.id);
    if (index >= 0) list[index] = member;
    else list.push(member);
  });

  bridge.events.on('key:rotated', ({ channelId, keyId }) => {
    const channel = state.channels.find((item) => item.id === channelId);
    if (channel) channel.keyId = keyId;
    pushToast(`密钥已轮换 #${keyId}`, 'success');
  });

  bridge.events.on('transfer:progress', (_transfer) => {
    // 本轮不做文件传输 UI（契约 §2 明确不做）；保留订阅点，避免后续改事件表。
  });

  bridge.events.on('error:toast', (error) => {
    pushToast(error.message, 'danger');
  });
}

async function loadMessages(channelId: string): Promise<void> {
  if (state.messages[channelId] !== undefined && state.messages[channelId].length > 0) return;
  try {
    const page = await bridge.messages.history(channelId, null, 50);
    state.messages[channelId] = page.items;
  } catch (error) {
    handleError(error);
  }
}

async function loadMembers(channelId: string): Promise<void> {
  try {
    state.members[channelId] = await bridge.channels.members(channelId);
  } catch (error) {
    handleError(error);
  }
}

export async function initSession(): Promise<void> {
  bindEvents();
  try {
    const bootstrap = await bridge.app.bootstrap();
    state.vault = bootstrap.vault;
    state.channels = bootstrap.channels;
    state.relay = bootstrap.relay;
    state.ready = true;
    if (state.vault.state === 'unlocked') {
      const first = state.channels[0];
      if (first) await selectChannel(first.id);
    }
  } catch (error) {
    handleError(error);
  }
}

export async function selectChannel(channelId: string): Promise<void> {
  state.activeChannelId = channelId;
  const channel = state.channels.find((item) => item.id === channelId);
  const unread = channel?.unread ?? 0;
  if (channel) channel.unread = 0;
  await Promise.all([loadMessages(channelId), loadMembers(channelId)]);

  if (unread > 0) {
    const last = state.messages[channelId]?.[state.messages[channelId].length - 1];
    try {
      await bridge.messages.markRead(channelId, last?.id ?? '');
    } catch (error) {
      handleError(error);
    }
  }
}

export async function sendMessage(text: string, replyTo: string | null = null): Promise<boolean> {
  const channelId = state.activeChannelId;
  if (channelId === null) return false;
  try {
    const message = await bridge.messages.send(channelId, text, replyTo);
    upsertMessage(message);
    syncChannelPreview(message);
    return true;
  } catch (error) {
    handleError(error);
    return false;
  }
}

export async function createVault(password: string): Promise<boolean> {
  try {
    state.vault = await bridge.vault.create(password);
    await initSessionAfterUnlock();
    return true;
  } catch (error) {
    handleError(error);
    return false;
  }
}

export async function unlockVault(password: string): Promise<boolean> {
  try {
    state.vault = await bridge.vault.unlock(password);
    await initSessionAfterUnlock();
    return true;
  } catch (error) {
    handleError(error);
    return false;
  }
}

async function initSessionAfterUnlock(): Promise<void> {
  const channels = await bridge.channels.list();
  state.channels = channels;
  const first = channels[0];
  if (first && state.activeChannelId === null) await selectChannel(first.id);
}

export async function lockVault(): Promise<void> {
  try {
    await bridge.vault.lock();
    state.messages = {};
    state.members = {};
    state.activeChannelId = null;
    state.paletteOpen = false;
  } catch (error) {
    handleError(error);
  }
}

export async function createChannel(name: string): Promise<void> {
  try {
    const channel = await bridge.channels.create(name);
    upsertChannel(channel);
    await selectChannel(channel.id);
  } catch (error) {
    handleError(error);
  }
}

export async function importInvite(invite: string): Promise<void> {
  try {
    const channel = await bridge.channels.importInvite(invite);
    upsertChannel(channel);
    await selectChannel(channel.id);
  } catch (error) {
    handleError(error);
  }
}

export async function rotateKey(channelId: string): Promise<void> {
  try {
    const channel = await bridge.channels.rotateKey(channelId);
    upsertChannel(channel);
  } catch (error) {
    handleError(error);
  }
}

export async function leaveChannel(channelId: string): Promise<void> {
  try {
    await bridge.channels.leave(channelId);
    state.channels = state.channels.filter((channel) => channel.id !== channelId);
    delete state.messages[channelId];
    delete state.members[channelId];
    if (state.activeChannelId === channelId) {
      state.activeChannelId = state.channels[0]?.id ?? null;
      const next = state.activeChannelId;
      if (next !== null) await selectChannel(next);
    }
    pushToast('已离开信道', 'success');
  } catch (error) {
    handleError(error);
  }
}

export async function recallMessage(message: Message): Promise<void> {
  try {
    await bridge.messages.recall(message.channelId, message.id);
  } catch (error) {
    handleError(error);
  }
}

export async function resendMessage(message: Message): Promise<void> {
  if (message.text === null) {
    pushToast('本轮不支持重发文件', 'warning');
    return;
  }
  await sendMessage(message.text, message.replyTo);
}

export async function reconnectRelay(): Promise<void> {
  try {
    await bridge.relay.reconnect();
  } catch (error) {
    handleError(error);
  }
}

export function toggleMemberPanel(): void {
  state.memberPanelOpen = !state.memberPanelOpen;
}

export function openPalette(): void {
  state.paletteOpen = true;
}

export function closePalette(): void {
  state.paletteOpen = false;
}

export function askConfirm(request: ConfirmRequest): void {
  state.confirm = request;
}

export function closeConfirm(): void {
  state.confirm = null;
}

export async function runConfirm(): Promise<void> {
  const request = state.confirm;
  if (!request) return;
  state.confirm = null;
  try {
    await request.run();
  } catch (error) {
    handleError(error);
  }
}
