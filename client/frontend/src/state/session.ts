/**
 * 会话状态：唯一可变状态源（本轮不引 Pinia，够用且少一层依赖）。
 * 组件只读 state / computed，只通过这里的 action 改动数据。
 *
 * 边界：只调用 `@/bridge` 导出的类型化 API；文件对话框/系统通知等宿主能力缺失时降级并提示，
 * 不在组件里私自访问 window 运行时（缺口统一记在黑板 ui/gap-bridge）。
 */

import { computed, reactive, watch } from 'vue';

import { bridge, bridgeMode, parseAppError } from '@/bridge';
import type {
  AppError,
  AppInfo,
  Attachment,
  AutoLockMinutes,
  Channel,
  ChannelSAS,
  ClipboardState,
  FailedMessage,
  GlobalAttachment,
  InviteExport,
  Language,
  Member,
  Message,
  MessageDebug,
  MessageHit,
  NetworkProfile,
  NetworkProfileInput,
  NetworkTestResult,
  NotifyRequest,
  PersonalDir,
  PersonalFile,
  PersonalPreview,
  PickedFile,
  PreviewCacheCleanup,
  PreviewContent,
  ProfileSettings,
  RelayState,
  ScreenshotProtectionState,
  SpaceInfo,
  StorageMigrationRequest,
  StorageMigrationResult,
  StorageSettings,
  Transfer,
  UpdateInfo,
  UpdateProgress,
  VaultCreateOptions,
  VaultSetupDefaults,
  VaultState,
} from '@/bridge/types';

import { appName, setLanguage, t } from '@/i18n';
import { canPreview, isDirectoryLike, localPathOf, mockPathFor } from '@/utils/files';
import { formatBytes, formatClock, formatUnread } from '@/utils/format';
import { clearImagePreviewCache } from '@/utils/imagePreview';
import type { RailView } from '@/utils/nav';
import {
  normalizeNotificationSound,
  playNotificationSound,
  unlockNotificationSound,
  type NotificationSoundId,
} from '@/utils/sound';

import { pushToast } from './toast';

export interface PendingAttachment {
  key: string;
  path: string;
  name: string;
  size: number;
  source: 'picker' | 'drop' | 'mock';
  /** 本地待发图片的临时缩略图（blob: URL；仅内存，不落盘）。 */
  previewUrl?: string;
}

export interface ConfirmRequest {
  title: string;
  body: string;
  confirmLabel: string;
  danger: boolean;
  run: () => void | Promise<void>;
}

export type ThemeMode = 'system' | 'dark' | 'light' | 'guixu';
export const THEME_MODES: readonly ThemeMode[] = ['system', 'dark', 'light', 'guixu'];
/** 旧偏好/非法值统一回退到跟随系统（兼容历史持久化数据与损坏的 localStorage）。 */
export function normalizeThemeMode(value: unknown): ThemeMode {
  return THEME_MODES.includes(value as ThemeMode) ? (value as ThemeMode) : 'system';
}
export type FontScale = 'small' | 'normal' | 'large';
export type CopyKind = 'normal' | 'sensitive';

export interface UiPreferences {
  theme: ThemeMode;
  fontScale: FontScale;
  motion: boolean;
  /** 剪贴板到期自动清除（敏感项仍按 60s 计时，可在设置里关闭普通项） */
  clipboardClear: boolean;
  /** 新消息提示音开关（仍受通知总开关与信道静音约束） */
  soundEnabled: boolean;
  /** 内置提示音样式（默认 chime）。 */
  soundId: NotificationSoundId;
}

export interface SearchState {
  query: string;
  hits: MessageHit[];
  busy: boolean;
  ran: boolean;
}

export interface PersonalState {
  dirs: PersonalDir[];
  files: PersonalFile[];
  currentDirId: string | null;
  loading: boolean;
  busy: boolean;
  error: AppError | null;
  previewFileId: string | null;
  preview: PersonalPreview | null;
  previewLoading: boolean;
  previewError: AppError | null;
}

export interface ChatSearchState {
  open: boolean;
  query: string;
  hits: MessageHit[];
  busy: boolean;
  ran: boolean;
}

export interface AllAttachmentsState {
  items: GlobalAttachment[];
  loading: boolean;
  error: AppError | null;
  loaded: boolean;
}

export interface UpdateState {
  checking: boolean;
  downloading: boolean;
  info: UpdateInfo | null;
  progress: UpdateProgress | null;
  error: AppError | null;
  checked: boolean;
}

export interface SaveToPersonalState {
  transferId: string;
  label: string;
  busy: boolean;
  error: string;
}

interface SessionState {
  ready: boolean;
  vault: VaultState;
  relay: RelayState;
  channels: Channel[];
  networks: NetworkProfile[];
  activeNetworkId: string;
  spaces: SpaceInfo[];
  members: Record<string, Member[]>;
  messages: Record<string, Message[]>;
  /** 2.1：单聊会话消息，按 channelId → peerId → 消息列表隔离存储。 */
  dmMessages: Record<string, Record<string, Message[]>>;
  transfers: Record<string, Transfer[]>;
  sas: Record<string, ChannelSAS>;
  sasBusy: boolean;
  activeChannelId: string | null;
  /** 2.1：当前会话对象；null 表示群聊，非 null 表示与该 memberID 的单聊。 */
  activePeerId: string | null;
  memberPanelOpen: boolean;
  paletteOpen: boolean;
  confirm: ConfirmRequest | null;
  lastError: AppError | null;
  search: SearchState;
  personal: PersonalState;
  chatSearch: ChatSearchState;
  allAttachments: AllAttachmentsState;
  saveToPersonal: SaveToPersonalState | null;
  highlightMessageId: string | null;
  previewTransferId: string | null;
  /** 2.3：当前会话附件（右栏附件区；来源 bridge.transfers.attachments）。 */
  attachments: Attachment[];
  /** 2.3：预览内容/状态（仅内存，锁定/关闭即清空）。 */
  previewContent: PreviewContent | null;
  previewLoading: boolean;
  previewError: AppError | null;
  /** 2.3：正在调用本地软件打开的传输 ID。 */
  openingLocalId: string | null;
  preferences: UiPreferences;
  appInfo: AppInfo | null;
  screenshot: ScreenshotProtectionState;
  clipboard: ClipboardState;
  /** 2.2：当前会话的待发送附件（切换会话/锁定/切网络即清空）。 */
  pendingAttachments: PendingAttachment[];
  /** 发送失败消息列表（跨信道/单聊，右上角铃铛徽标与失败列表展示）。 */
  failedMessages: FailedMessage[];
  /** 2.2：个人昵称配置（全局 + 按信道覆盖）。 */
  profile: ProfileSettings;
  /** 2.4：当前空间目录设置（解锁后加载；锁定/切换空间清空）。 */
  storage: StorageSettings | null;
  /** 2.6：版本更新检查与下载进度。 */
  update: UpdateState;
  /** 2.7：密文调试开关（默认关闭）。 */
  debugCiphertext: boolean;
  /** 2.7：最近实时消息的发送/接收密文，key=messageId。 */
  debugMessages: Record<string, MessageDebug>;
  /** 当前左侧导航视图：只有消息视图里的当前会话才视为「可见」。 */
  activeView: RailView;
  /** 新消息通知总开关（提示音/系统通知共用，后端持久化）。 */
  notificationsEnabled: boolean;
  /** 窗口是否聚焦且页面可见（失焦/最小化时触发任务栏注意态）。 */
  windowFocused: boolean;
  /** 阅后即焚开关（0=关；1..30=TTL 秒）；切换会话/锁定后重置为 0。 */
  ephemeralSec: number;
  /** 图片放大查看器（仅 dataUrl 来自 transfers.previewContent）。 */
  imageViewer: { src: string; name: string; loading?: boolean; transferId?: string | null } | null;
}

export const state = reactive<SessionState>({
  ready: false,
  vault: {
    state: 'uninitialized',
    autoLockMinutes: 10,
    vaultVersion: 1,
    lastError: null,
    spaceId: 'default',
    spaceName: '默认空间',
    passwordHint: '',
  },
  relay: {
    state: 'disconnected',
    addr: '127.0.0.1:9443',
    tlsFingerprint: null,
    since: 0,
    attempt: 0,
    nextRetryMs: 0,
    lastError: null,
    networkId: '',
    networkName: '',
    channelId: '',
  },
  channels: [],
  networks: [],
  activeNetworkId: '',
  spaces: [],
  members: {},
  messages: {},
  dmMessages: {},
  transfers: {},
  sas: {},
  sasBusy: false,
  activeChannelId: null,
  activePeerId: null,
  memberPanelOpen: true,
  paletteOpen: false,
  confirm: null,
  lastError: null,
  search: { query: '', hits: [], busy: false, ran: false },
  personal: {
    dirs: [],
    files: [],
    currentDirId: null,
    loading: false,
    busy: false,
    error: null,
    previewFileId: null,
    preview: null,
    previewLoading: false,
    previewError: null,
  },
  chatSearch: { open: false, query: '', hits: [], busy: false, ran: false },
  allAttachments: { items: [], loading: false, error: null, loaded: false },
  update: { checking: false, downloading: false, info: null, progress: null, error: null, checked: false },
  debugCiphertext: false,
  debugMessages: {},
  saveToPersonal: null,
  highlightMessageId: null,
  previewTransferId: null,
  attachments: [],
  previewContent: null,
  previewLoading: false,
  previewError: null,
  openingLocalId: null,
  preferences: { theme: 'system', fontScale: 'normal', motion: true, clipboardClear: true, soundEnabled: true, soundId: 'chime' },
  appInfo: null,
  screenshot: { enabled: false, supported: false },
  clipboard: { pending: false, sensitive: false, clearAt: null },
  pendingAttachments: [],
  failedMessages: [],
  profile: { nickname: '', channelNicknames: {} },
  storage: null,
  activeView: 'messages',
  notificationsEnabled: true,
  windowFocused: true,
  ephemeralSec: 0,
  imageViewer: null,
});

export const activeChannel = computed<Channel | null>(
  () => state.channels.find((channel) => channel.id === state.activeChannelId) ?? null,
);

export const activeMessages = computed<Message[]>(() => {
  const id = state.activeChannelId;
  if (id === null) return [];
  const peerId = state.activePeerId;
  if (peerId !== null) return state.dmMessages[id]?.[peerId] ?? [];
  return state.messages[id] ?? [];
});

/** 2.1：当前单聊对象（群聊时为 null）。 */
export const activePeer = computed<Member | null>(() => {
  const peerId = state.activePeerId;
  if (peerId === null) return null;
  return activeMembers.value.find((member) => member.id === peerId) ?? null;
});

/** 2.1：当前是否处于单聊会话。 */
export const inDirectChat = computed(() => state.activePeerId !== null);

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

/** 当前信道除自己以外的在线成员数；为 0 时消息/文件不可发送（服务端不存储）。 */
export const onlinePeerCount = computed(
  () => activeMembers.value.filter((member) => !member.isSelf && member.status !== 'offline').length,
);

export const unreadTotal = computed(() =>
  state.channels.reduce((sum, channel) => sum + channel.unread + (channel.dmUnread ?? 0), 0),
);

/** 提醒用未读（attentionUnread）：仅统计非静音信道的 unread + dmUnread（不含静音信道）。 */
export const attentionUnread = computed(() =>
  state.channels.reduce((sum, channel) => {
    if (channel.muted) return sum;
    return sum + Math.max(0, channel.unread) + Math.max(0, channel.dmUnread ?? 0);
  }, 0),
);

/** 任务栏/原生注意态：解锁 + 通知总开关开 + 窗口失焦/不可见 + 存在提醒用未读。 */
const attentionActive = computed(
  () =>
    state.vault.state === 'unlocked' &&
    state.notificationsEnabled &&
    !state.windowFocused &&
    attentionUnread.value > 0,
);

let lastAttentionActive: boolean | null = null;
let lastAttentionUnread = -1;

function pushAttentionState(active: boolean, unread: number): void {
  const nextUnread = active ? Math.max(0, Math.floor(unread)) : 0;
  if (lastAttentionActive === active && lastAttentionUnread === nextUnread) return;
  lastAttentionActive = active;
  lastAttentionUnread = nextUnread;
  try {
    void bridge.system.setAttention(active, nextUnread).catch(() => undefined);
  } catch {
    // 旧宿主未提供 setAttention 时静默降级，不影响应用内未读与提示音。
  }
}

watch(
  () => (attentionActive.value ? `1:${attentionUnread.value}` : '0:0'),
  (snapshot) => {
    const [flag, rawCount] = snapshot.split(':');
    const active = flag === '1';
    if (!state.ready && !active) return;
    pushAttentionState(active, Number(rawCount) || 0);
  },
);

/** 窗口标题未读数：`(3) 归墟`；清零/锁定时恢复产品名。 */
function updateDocumentTitle(): void {
  if (typeof document === 'undefined') return;
  const base = appName();
  const total = unreadTotal.value;
  document.title = total > 0 ? `(${formatUnread(total)}) ${base}` : base;
}

watch(
  () => `${unreadTotal.value}:${appName()}`,
  () => updateDocumentTitle(),
  { immediate: true },
);

export const activeTransfers = computed<Transfer[]>(() => {
  const id = state.activeChannelId;
  if (id === null) return [];
  const list = state.transfers[id] ?? [];
  const peerId = state.activePeerId;
  return peerId === null
    ? list.filter((transfer) => (transfer.peerId ?? null) === null)
    : list.filter((transfer) => transfer.peerId === peerId);
});

export const activeSas = computed<ChannelSAS | null>(() => {
  const id = state.activeChannelId;
  return id === null ? null : (state.sas[id] ?? null);
});

export const previewTransfer = computed<Transfer | null>(() => {
  const id = state.previewTransferId;
  return id === null ? null : findTransfer(id);
});

export const previewPersonalFile = computed<PersonalFile | null>(() => {
  const id = state.personal.previewFileId;
  if (id === null) return null;
  return state.personal.files.find((file) => file.id === id) ?? null;
});

/* ------------------------------------------------------------------ */
/* 非响应式本地记录：File / 路径 / ObjectURL 不进 reactive，避免代理开销 */
/* ------------------------------------------------------------------ */

const localTransferPaths = new Map<string, string>();
const savedTransferPaths = new Map<string, string>();
const savingTransferIds = new Set<string>();
const previewRecords = new Map<string, { file: File; url: string | null }>();
const mockTimers = new Map<string, number>();
/** 2.2：待发附件对应的本地 File 预览/拖拽来源（不进入 reactive）。 */
const pendingAttachmentFiles = new Map<string, File>();
let pendingAttachmentSeq = 0;
let attachmentsSeq = 0;
let previewSeq = 0;
let personalPreviewSeq = 0;
let chatSearchSeq = 0;
/** 2.1：已拉取过的单聊会话 key（channelId:peerId），不含消息明文。 */
const dmLoaded = new Set<string>();

export function clearDmLoaded(): void {
  dmLoaded.clear();
}

/* ------------------------------------------------------------------ */
/* 阅后即焚 / 图片查看器（会话级 UI 状态，集中重置）                        */
/* ------------------------------------------------------------------ */

export function toggleEphemeralSec(on: boolean): void {
  if (on) {
    if (state.ephemeralSec <= 0) state.ephemeralSec = 5;
    return;
  }
  state.ephemeralSec = 0;
}

export function setEphemeralSec(sec: number): void {
  if (!Number.isFinite(sec)) return;
  state.ephemeralSec = Math.min(30, Math.max(1, Math.round(sec)));
}

export function openImageViewer(
  src: string,
  name: string,
  options?: { loading?: boolean; transferId?: string | null },
): void {
  state.imageViewer = { src, name, ...(options ?? {}) };
}

export function closeImageViewer(): void {
  state.imageViewer = null;
}

/** 切换会话/锁定/切空间：关闭阅后即焚开关与图片查看器，清缩略图缓存。 */
export function resetViewerState(): void {
  state.ephemeralSec = 0;
  state.imageViewer = null;
  clearImagePreviewCache();
}

/* ------------------------------------------------------------------ */
/* 未读口径 / 当前可见会话 / 提示音与通知去重（跨端契约 §1-§2）          */
/* ------------------------------------------------------------------ */

let stateEpoch = 0;
const readInFlight = new Set<string>();
const readPending = new Map<string, string>();
const readFailed = new Map<string, string>();
const lastMarkedRead = new Map<string, string>();
const soundSeen = new Set<string>();
const soundSeenQueue: string[] = [];
const notifySeen = new Set<string>();
const notifySeenQueue: string[] = [];
let lastSoundAt = 0;
let soundTimer: number | null = null;
const SOUND_COALESCE_MS = 500;
const SOUND_THROTTLE_MS = 1000;
const SEEN_LIMIT = 500;

function clearSoundTimer(): void {
  if (soundTimer !== null) {
    window.clearTimeout(soundTimer);
    soundTimer = null;
  }
}

/** 500ms 内连续消息合并为一次；两次提示音最小间隔 1s（超过 500ms 不足 1s 时延后响）。 */
function triggerNotificationSound(): void {
  const now = Date.now();
  if (lastSoundAt !== 0 && now - lastSoundAt < SOUND_COALESCE_MS) return;
  if (lastSoundAt !== 0 && now - lastSoundAt < SOUND_THROTTLE_MS) {
    if (soundTimer === null) {
      const wait = SOUND_THROTTLE_MS - (now - lastSoundAt);
      soundTimer = window.setTimeout(() => {
        soundTimer = null;
        if (state.vault.state !== 'unlocked') return;
        if (!state.notificationsEnabled || !state.preferences.soundEnabled) return;
        lastSoundAt = Date.now();
        playNotificationSound(state.preferences.soundId);
      }, wait);
    }
    return;
  }
  lastSoundAt = now;
  playNotificationSound(state.preferences.soundId);
}

function rememberSeen(set: Set<string>, queue: string[], id: string): boolean {
  if (set.has(id)) return false;
  set.add(id);
  queue.push(id);
  while (queue.length > SEEN_LIMIT) {
    const oldest = queue.shift();
    if (oldest !== undefined) set.delete(oldest);
  }
  return true;
}

function conversationKey(channelId: string, peerId: string | null): string {
  return `${channelId}:${peerId ?? 'group'}`;
}

/**
 * 「当前可见会话」判定（PC 契约）：已解锁 + 处于消息视图 + 页面可见 + 窗口有焦点 +
 * 当前信道/群聊或单聊对端匹配。失焦但页面可见不算可见。
 */
function isConversationVisible(channelId: string, peerId: string | null): boolean {
  if (state.vault.state !== 'unlocked') return false;
  if (state.activeView !== 'messages') return false;
  if (state.activeChannelId !== channelId) return false;
  if (peerId === null) {
    if (state.activePeerId !== null) return false;
  } else if (state.activePeerId !== peerId) {
    return false;
  }
  if (typeof document !== 'undefined') {
    if (document.visibilityState !== 'visible') return false;
    if (typeof document.hasFocus === 'function' && !document.hasFocus()) return false;
  }
  return true;
}

/** 单聊未读合计始终由各成员未读重算，保证左侧人员栏、成员栏与信道总数一致。 */
function recomputeDmUnread(channelId: string): void {
  const channel = state.channels.find((item) => item.id === channelId);
  const members = state.members[channelId];
  if (!channel || !members) return;
  channel.dmUnread = members.reduce((sum, member) => sum + (member.unread ?? 0), 0);
}

function clearLocalUnread(channelId: string, peerId: string | null): void {
  const channel = state.channels.find((item) => item.id === channelId);
  if (peerId === null) {
    if (channel && channel.unread !== 0) channel.unread = 0;
    return;
  }
  const members = state.members[channelId];
  const member = members?.find((item) => item.id === peerId);
  if (member && (member.unread ?? 0) !== 0) member.unread = 0;
  if (members) recomputeDmUnread(channelId);
}

/** 会话最后一条入站消息 id；无有效 id 时只做本地清零，绝不以空串调用 markRead。 */
function lastIncomingMessageId(channelId: string, peerId: string | null): string | null {
  const list =
    peerId === null
      ? (state.messages[channelId] ?? [])
      : (state.dmMessages[channelId]?.[peerId] ?? []);
  for (let index = list.length - 1; index >= 0; index -= 1) {
    const message = list[index];
    if (!message || message.mine || message.recalled) continue;
    if (peerId !== null && peerOfMessage(message) !== peerId) continue;
    if (typeof message.id === 'string' && message.id.trim() !== '') return message.id;
  }
  return null;
}

function conversationHasUnread(channelId: string, peerId: string | null): boolean {
  const channel = state.channels.find((item) => item.id === channelId);
  if (!channel) return false;
  if (peerId === null) return channel.unread > 0;
  const member = state.members[channelId]?.find((item) => item.id === peerId);
  return (member?.unread ?? 0) > 0;
}

function clearConversationReadState(channelId: string): void {
  const prefix = `${channelId}:`;
  for (const key of Array.from(readInFlight)) {
    if (key.startsWith(prefix)) readInFlight.delete(key);
  }
  for (const key of Array.from(readPending.keys())) {
    if (key.startsWith(prefix)) readPending.delete(key);
  }
  for (const key of Array.from(readFailed.keys())) {
    if (key.startsWith(prefix)) readFailed.delete(key);
  }
  for (const key of Array.from(lastMarkedRead.keys())) {
    if (key.startsWith(prefix)) lastMarkedRead.delete(key);
  }
}

async function runMarkRead(
  key: string,
  channelId: string,
  peerId: string | null,
  messageId: string,
): Promise<void> {
  const epoch = stateEpoch;
  readInFlight.add(key);
  try {
    await bridge.messages.markRead(channelId, messageId);
    if (epoch !== stateEpoch) return;
    lastMarkedRead.set(key, messageId);
    readFailed.delete(key);
  } catch (error) {
    if (epoch !== stateEpoch) return;
    readFailed.set(key, messageId);
    handleError(error);
  } finally {
    if (epoch === stateEpoch) {
      readInFlight.delete(key);
      const pending = readPending.get(key);
      readPending.delete(key);
      if (pending !== undefined && pending !== messageId && state.vault.state === 'unlocked') {
        requestConversationRead(channelId, peerId);
      }
    }
  }
}

/**
 * 清零本地未读并向宿主发送已读回执（按会话归属：群聊清 unread，单聊只清该 peer）。
 * 同一会话并发请求合并，同一最后入站消息成功标记后不重复调用；失败记录后可被新消息重试。
 */
function requestConversationRead(channelId: string, peerId: string | null, force = false): void {
  clearLocalUnread(channelId, peerId);
  const key = conversationKey(channelId, peerId);
  if (force) readFailed.delete(key);
  const messageId = lastIncomingMessageId(channelId, peerId);
  if (messageId === null) return;
  if (readInFlight.has(key)) {
    readPending.set(key, messageId);
    return;
  }
  if (readFailed.get(key) === messageId) return;
  if (lastMarkedRead.get(key) === messageId) return;
  void runMarkRead(key, channelId, peerId, messageId);
}

/** 仅在当前会话真正可见时清零该会话（窗口重新聚焦 / 返回消息视图 / 事件回写校正）。 */
function markVisibleConversationRead(): void {
  if (state.vault.state !== 'unlocked') return;
  const channelId = state.activeChannelId;
  if (channelId === null) return;
  const peerId = state.activePeerId;
  if (!isConversationVisible(channelId, peerId)) return;
  if (!conversationHasUnread(channelId, peerId)) return;
  requestConversationRead(channelId, peerId);
}

function reconcileVisibleConversation(channelId: string): void {
  if (state.vault.state !== 'unlocked') return;
  const peerId = state.activePeerId;
  if (!isConversationVisible(channelId, peerId)) return;
  const channel = state.channels.find((item) => item.id === channelId);
  if (!channel) return;
  if (peerId === null) {
    if (channel.unread > 0) requestConversationRead(channelId, null);
    return;
  }
  const member = state.members[channelId]?.find((item) => item.id === peerId);
  if ((member?.unread ?? 0) > 0) requestConversationRead(channelId, peerId);
}

function readWindowFocused(): boolean {
  if (typeof document === 'undefined') return true;
  if (document.visibilityState !== 'visible') return false;
  return typeof document.hasFocus === 'function' ? document.hasFocus() : true;
}

function onWindowBlur(): void {
  state.windowFocused = false;
}

function onWindowActivity(): void {
  state.windowFocused = readWindowFocused();
  if (state.vault.state !== 'unlocked') return;
  if (!state.windowFocused) return;
  markVisibleConversationRead();
}

/** 切换左侧导航视图（App 监听 view 后调用）。 */
export function setActiveView(view: RailView): void {
  if (state.activeView === view) return;
  state.activeView = view;
  if (view === 'messages') onWindowActivity();
}

function findMessageById(messageId: string): Message | null {
  for (const list of Object.values(state.messages)) {
    const found = list.find((item) => item.id === messageId);
    if (found) return found;
  }
  for (const byPeer of Object.values(state.dmMessages)) {
    for (const list of Object.values(byPeer)) {
      const found = list.find((item) => item.id === messageId);
      if (found) return found;
    }
  }
  return null;
}

export function previewFileOf(transferId: string): File | null {
  return previewRecords.get(transferId)?.file ?? null;
}

export function previewUrlOf(transferId: string): string | null {
  const record = previewRecords.get(transferId);
  if (!record) return null;
  if (record.url === null) {
    try {
      record.url = URL.createObjectURL(record.file);
    } catch {
      return null;
    }
  }
  return record.url;
}

function revokePreview(transferId: string): void {
  const record = previewRecords.get(transferId);
  if (record?.url) URL.revokeObjectURL(record.url);
  previewRecords.delete(transferId);
}

function clearLocalRecords(): void {
  for (const timer of mockTimers.values()) window.clearInterval(timer);
  mockTimers.clear();
  for (const transferId of Array.from(previewRecords.keys())) revokePreview(transferId);
  localTransferPaths.clear();
  savedTransferPaths.clear();
}

/* ------------------------------------------------------------------ */
/* 基础工具                                                            */
/* ------------------------------------------------------------------ */

function handleError(error: unknown): AppError {
  const parsed = parseAppError(error);
  state.lastError = parsed;
  pushToast(t(parsed.message), 'danger');
  return parsed;
}

function upsertChannel(next: Channel): void {
  const index = state.channels.findIndex((channel) => channel.id === next.id);
  const previous = index >= 0 ? state.channels[index] : undefined;
  const members = state.members[next.id];
  // 成员已加载时以各成员未读重算 dmUnread，避免后端聚合值与人员栏/成员栏暂时不一致。
  const dmUnread =
    members !== undefined
      ? members.reduce((sum, member) => sum + (member.unread ?? 0), 0)
      : (next.dmUnread ?? previous?.dmUnread ?? 0);
  const merged: Channel = { ...next, dmUnread };
  if (index >= 0) state.channels[index] = merged;
  else state.channels = [merged, ...state.channels];
}

/** 单聊消息的会话对象：自己发的看 targetId，对方发的看 senderId。 */
export function peerOfMessage(message: Message): string | null {
  if (message.kind !== 12) return null;
  if (message.mine) return message.targetId ?? null;
  return message.senderId;
}

function upsertDirectMessage(message: Message, peerId: string): boolean {
  const byPeer = state.dmMessages[message.channelId] ?? {};
  const list = [...(byPeer[peerId] ?? [])];
  const index = list.findIndex((item) => item.id === message.id);
  const isNew = index < 0;
  if (index >= 0) list[index] = message;
  else list.push(message);
  state.dmMessages[message.channelId] = { ...byPeer, [peerId]: list };

  if (!isNew) return false;
  if (message.mine || message.recalled) return true;
  if (isConversationVisible(message.channelId, peerId)) return true;

  const members = state.members[message.channelId];
  const peer = members?.find((member) => member.id === peerId);
  if (peer) peer.unread = (peer.unread ?? 0) + 1;
  recomputeDmUnread(message.channelId);
  return true;
}

function upsertMessage(message: Message): boolean {
  if (message.kind === 12) {
    const peerId = peerOfMessage(message) ?? '';
    if (peerId !== '') {
      return upsertDirectMessage(message, peerId);
    }
  }
  const list = [...(state.messages[message.channelId] ?? [])];
  const index = list.findIndex((item) => item.id === message.id);
  const isNew = index < 0;
  if (index >= 0) list[index] = message;
  else list.push(message);
  state.messages[message.channelId] = list;
  return isNew;
}

function upsertTransfer(next: Transfer): void {
  const list = [...(state.transfers[next.channelId] ?? [])];
  const index = list.findIndex((item) => item.id === next.id);
  if (index >= 0) list[index] = next;
  else list.push(next);
  state.transfers[next.channelId] = list;
  syncAttachmentState(next);
}

/** 2.3：传输状态变化时局部同步右栏附件，避免每块 progress 重拉附件列表。 */
function syncAttachmentState(next: Transfer): void {
  const index = state.attachments.findIndex((item) => item.id === next.id);
  if (index < 0) return;
  const current = state.attachments[index];
  if (!current) return;
  state.attachments[index] = {
    ...current,
    state: next.state,
    file: next.file,
    previewable:
      next.state === 'done' &&
      current.previewKind !== 'unsupported' &&
      canPreview(next.file.name, next.file.mime, next.file.size),
    openable: next.state === 'done',
  };
}

export function findTransfer(transferId: string): Transfer | null {
  for (const list of Object.values(state.transfers)) {
    const found = list.find((item) => item.id === transferId);
    if (found) return found;
  }
  // 全部聊天附件视图可能来自尚未加载该信道 transfers 的条目：按 GlobalAttachment 合成 DTO。
  const global = state.allAttachments.items.find((item) => item.id === transferId);
  if (global) {
    return {
      id: global.id,
      channelId: global.channelId,
      messageId: global.messageId,
      file: global.file,
      direction: global.direction,
      state: global.state,
      bytesDone: global.file.size,
      bytesTotal: global.file.size,
      chunksDone: global.file.totalChunks,
      chunksTotal: global.file.totalChunks,
      error: null,
      peerId: global.peerId,
      createdAt: global.createdAt,
      senderId: global.senderId,
    };
  }
  return null;
}

export function transferForMessage(messageId: string): Transfer | null {
  for (const list of Object.values(state.transfers)) {
    const found = list.find((item) => item.messageId === messageId);
    if (found) return found;
  }
  return null;
}

/** 文件消息的传输记录可能晚于消息到达；点击动作时再拉一次列表（不伪造记录）。 */
export async function resolveTransferForMessage(
  channelId: string,
  messageId: string,
): Promise<Transfer | null> {
  const cached = transferForMessage(messageId);
  if (cached !== null) return cached;
  await loadTransfers(channelId);
  return transferForMessage(messageId);
}

function syncChannelPreview(message: Message, isNew = true): void {
  if (message.kind === 12) return;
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
  if (
    isNew &&
    !message.mine &&
    !message.recalled &&
    !isConversationVisible(message.channelId, null)
  ) {
    channel.unread += 1;
  }
}

/* ------------------------------------------------------------------ */
/* 事件订阅                                                            */
/* ------------------------------------------------------------------ */

let bound = false;
let relayWasOnline = false;
/** 2.2：仅主界面（messages 视图）接收宿主原生 files:dropped 挂载；App 按当前视图设置。 */
let droppedFilesEnabled = true;

export function setDroppedFilesEnabled(enabled: boolean): void {
  droppedFilesEnabled = enabled;
}

function isIncomingNotifyCandidate(message: Message, channel: Channel): boolean {
  if (message.mine || message.recalled) return false;
  if (message.kind !== 1 && message.kind !== 12) return false;
  if (state.vault.state !== 'unlocked') return false;
  if (!state.notificationsEnabled) return false;
  if (channel.muted) return false;
  // 自动锁屏时界面被遮挡，即使停在当前会话也应正常提醒与播放提示音。
  if (state.vault.softLocked === true) return true;
  const peerId = message.kind === 12 ? peerOfMessage(message) : null;
  return !isConversationVisible(message.channelId, peerId);
}

function maybeShowIncomingToast(message: Message, channel: Channel): void {
  if (!isIncomingNotifyCandidate(message, channel)) return;
  if (!rememberSeen(notifySeen, notifySeenQueue, message.id)) return;
  const peerId = message.kind === 12 ? peerOfMessage(message) : null;
  const text =
    message.kind === 12
      ? t('新单聊 · {name}', { name: message.senderName })
      : t('新消息 · {name}', { name: channel.name });
  const action = {
    label: t('查看'),
    run: () => {
      void openNotificationTarget(message.channelId, peerId, message.id);
    },
  };
  pushToast(text, 'info', 5000, action);
}

function maybePlayIncomingSound(message: Message, channel: Channel): void {
  if (!isIncomingNotifyCandidate(message, channel)) return;
  if (!state.preferences.soundEnabled) return;
  if (!rememberSeen(soundSeen, soundSeenQueue, message.id)) return;
  triggerNotificationSound();
}

/** 宿主原生通知不可用时的应用内降级（尊重总开关、静音与锁定态，按 messageId 去重，点击跳转）。 */
function handleNotifyShow(request: NotifyRequest): void {
  if (state.vault.state !== 'unlocked') return;
  if (!state.notificationsEnabled) return;
  const channelId = typeof request.channelId === 'string' ? request.channelId : '';
  const messageId = typeof request.messageId === 'string' ? request.messageId : '';
  const peerId = typeof request.peerId === 'string' ? request.peerId : '';
  const channel = channelId !== ''
    ? (state.channels.find((item) => item.id === channelId) ?? null)
    : null;
  if (channel?.muted) return;
  const dedupeKey = messageId !== '' ? messageId : `${channelId}:${peerId}:${request.title}:${request.body}`;
  if (!rememberSeen(notifySeen, notifySeenQueue, dedupeKey)) return;

  let toastText = t('新消息 · {name}', { name: channel?.name ?? t('未知信道') });
  let actionPeer = peerId;
  if (messageId !== '') {
    const message = findMessageById(messageId);
    if (message && message.kind === 12) {
      toastText = t('新单聊 · {name}', { name: message.senderName });
      if (actionPeer === '') actionPeer = peerOfMessage(message) ?? '';
    } else if (actionPeer !== '') {
      const member = state.members[channelId]?.find((item) => item.id === actionPeer);
      if (member) toastText = t('新单聊 · {name}', { name: member.displayName });
    }
  } else if (actionPeer !== '') {
    const member = state.members[channelId]?.find((item) => item.id === actionPeer);
    if (member) toastText = t('新单聊 · {name}', { name: member.displayName });
  }

  const targetChannelId = channelId;
  const targetPeerId = actionPeer !== '' ? actionPeer : null;
  const targetMessageId = messageId !== '' ? messageId : null;
  const action =
    targetChannelId !== '' && channel !== null
      ? {
          label: t('查看'),
          run: () => {
            void openNotificationTarget(targetChannelId, targetPeerId, targetMessageId);
          },
        }
      : undefined;
  pushToast(toastText, 'info', 5000, action);
}

function resetPreviewState(): void {
  previewSeq += 1;
  state.previewTransferId = null;
  state.previewContent = null;
  state.previewLoading = false;
  state.previewError = null;
}

function resetPersonalPreviewState(): void {
  personalPreviewSeq += 1;
  state.personal.previewFileId = null;
  state.personal.preview = null;
  state.personal.previewLoading = false;
  state.personal.previewError = null;
}

export function resetPersonalState(): void {
  personalPreviewSeq += 1;
  state.personal = {
    dirs: [],
    files: [],
    currentDirId: null,
    loading: false,
    busy: false,
    error: null,
    previewFileId: null,
    preview: null,
    previewLoading: false,
    previewError: null,
  };
  state.saveToPersonal = null;
}

function resetChatSearchState(): void {
  chatSearchSeq += 1;
  state.chatSearch = { open: false, query: '', hits: [], busy: false, ran: false };
}

function resetAllAttachmentsState(): void {
  state.allAttachments = { items: [], loading: false, error: null, loaded: false };
}

function purgeSensitiveState(): void {
  state.messages = {};
  state.dmMessages = {};
  state.members = {};
  state.transfers = {};
  state.attachments = [];
  state.sas = {};
  state.channels = [];
  state.activeChannelId = null;
  state.activePeerId = null;
  dmLoaded.clear();
  state.paletteOpen = false;
  resetPreviewState();
  resetPersonalState();
  resetChatSearchState();
  resetAllAttachmentsState();
  receiptReminded.clear();
  state.openingLocalId = null;
  state.confirm = null;
  state.clipboard = { pending: false, sensitive: false, clearAt: null };
  clearPendingAttachments();
  state.failedMessages = [];
  state.lastError = null;
  state.search = { query: '', hits: [], busy: false, ran: false };
  state.highlightMessageId = null;
  state.storage = null;
  state.debugCiphertext = false;
  state.debugMessages = {};
  resetViewerState();
  clearLocalRecords();
  stateEpoch += 1;
  readInFlight.clear();
  readPending.clear();
  readFailed.clear();
  lastMarkedRead.clear();
  soundSeen.clear();
  soundSeenQueue.length = 0;
  notifySeen.clear();
  notifySeenQueue.length = 0;
  lastSoundAt = 0;
  clearSoundTimer();
}

const receiptReminded = new Set<string>();

function bindEvents(): void {
  if (bound) return;
  bound = true;

  bridge.events.on('vault:state', (next) => {
    state.vault = next;
    // 自动锁定/外部锁定同样要清空明文 DOM 状态（docs/06 §7.1「锁定即销毁」的前端兜底）。
    if (next.state !== 'unlocked') purgeSensitiveState();
  });

  bridge.events.on('relay:state', (next) => {
    state.relay = next;
    state.activeNetworkId = next.networkId;
    const online = next.state === 'active';
    if (online && !relayWasOnline && state.ready) pushToast(t('已连接'), 'success');
    relayWasOnline = online;
  });

  bridge.events.on('channel:update', (next) => {
    upsertChannel(next);
    reconcileVisibleConversation(next.id);
  });

  bridge.events.on('channel:removed', ({ channelId }) => {
    state.channels = state.channels.filter((channel) => channel.id !== channelId);
    delete state.messages[channelId];
    delete state.dmMessages[channelId];
    delete state.members[channelId];
    delete state.transfers[channelId];
    delete state.sas[channelId];
    clearConversationReadState(channelId);
    for (const key of Array.from(dmLoaded)) {
      if (key.startsWith(`${channelId}:`)) dmLoaded.delete(key);
    }
    if (state.activeChannelId === channelId) {
      state.activePeerId = null;
      state.activeChannelId = state.channels[0]?.id ?? null;
      state.attachments = [];
      resetPreviewState();
      clearPendingAttachments();
    }
  });

  bridge.events.on('message:new', (message) => {
    const isNew = upsertMessage(message);
    if (message.kind !== 12) syncChannelPreview(message, isNew);
    const channel = state.channels.find((item) => item.id === message.channelId);
    if (channel && isNew) {
      maybeShowIncomingToast(message, channel);
      maybePlayIncomingSound(message, channel);
    }
    if (!isNew || message.mine || !channel) return;
    if (message.kind === 12) {
      const peerId = peerOfMessage(message);
      if (peerId !== null && isConversationVisible(message.channelId, peerId)) {
        requestConversationRead(message.channelId, peerId);
      }
      return;
    }
    if (isConversationVisible(message.channelId, null)) {
      requestConversationRead(message.channelId, null);
    }
  });

  bridge.events.on('message:state', ({ channelId, messageId, state: next }) => {
    const list = state.messages[channelId];
    const target = list?.find((item) => item.id === messageId);
    if (target) target.state = next;
    if (next === 'failed') void loadFailedMessages();
  });

  bridge.events.on('message:burned', ({ channelId, messageId, peerId }) => {
    const mark = (message: Message): void => {
      message.text = null;
      message.burnState = 'burned';
      message.burnAt = null;
    };
    if (peerId === null) {
      const groupList = state.messages[channelId] ?? [];
      const groupTarget = groupList.find((item) => item.id === messageId);
      if (groupTarget) mark(groupTarget);
    } else {
      const dmList = state.dmMessages[channelId]?.[peerId] ?? [];
      const dmTarget = dmList.find((item) => item.id === messageId);
      if (dmTarget) mark(dmTarget);
    }
    // 兼容 peerId 异常时仍能定位并销毁。
    if (state.vault.state === 'unlocked') {
      const fallback = findMessageById(messageId);
      if (fallback && fallback.channelId === channelId) mark(fallback);
    }
    const channel = state.channels.find((item) => item.id === channelId);
    if (channel?.lastMessage?.id === messageId) {
      channel.lastMessage = { ...channel.lastMessage, text: null };
    }
    if (state.chatSearch.hits.length > 0) {
      state.chatSearch.hits = state.chatSearch.hits.filter(
        (hit) => !(hit.message.channelId === channelId && hit.message.id === messageId),
      );
    }
  });

  bridge.events.on('message:receipt', ({ channelId, messageId, deliveredTo }) => {
    const list = state.messages[channelId];
    const target = list?.find((item) => item.id === messageId);
    if (target) target.deliveredTo = deliveredTo;
    if (!target || !target.mine || target.kind !== 1) return;
    if (receiptReminded.has(messageId)) return;
    const delivered = new Set(deliveredTo.map((id) => id.toLowerCase()));
    const others = (state.members[channelId] ?? []).filter((m) => !m.isSelf);
    const missing = others.filter((m) => !delivered.has(m.id.toLowerCase()));
    if (missing.length > 0) {
      receiptReminded.add(messageId);
      pushToast(t('消息已发出，但还有 {count} 位成员未在线接收', { count: missing.length }), 'warning');
    }
  });

  bridge.events.on('member:presence', ({ channelId, member }) => {
    const list = state.members[channelId];
    if (!list) {
      // 尚未加载该信道成员（如新上线终端先于首次 loadMembers 到达）时补拉一次，避免丢弃在线状态。
      void loadMembers(channelId);
      return;
    }
    const index = list.findIndex((item) => item.id === member.id);
    if (index >= 0) {
      const previous = list[index];
      // 2.1：presence 事件不携带 DM 未读（JSON 缺省为 0），保留本地已有单聊未读，避免角标被误清零。
      const unread =
        (member.unread ?? 0) > 0 ? (member.unread ?? 0) : (previous?.unread ?? 0);
      list[index] = { ...member, unread };
    } else {
      list.push({ ...member, unread: member.unread ?? 0 });
    }
  });

  bridge.events.on('member:removed', ({ channelId, memberId }) => {
    const list = state.members[channelId];
    if (list) {
      state.members[channelId] = list.filter((member) => member.id !== memberId);
      recomputeDmUnread(channelId);
    }
    const byPeer = state.dmMessages[channelId];
    if (byPeer && memberId in byPeer) {
      const next = { ...byPeer };
      delete next[memberId];
      state.dmMessages[channelId] = next;
    }
    dmLoaded.delete(`${channelId}:${memberId}`);
    if (state.activeChannelId === channelId && state.activePeerId === memberId) {
      state.activePeerId = null;
      void loadAttachments(channelId);
    }
  });

  bridge.events.on('key:rotated', ({ channelId, keyId }) => {
    const channel = state.channels.find((item) => item.id === channelId);
    if (channel) channel.keyId = keyId;
    pushToast(t('密钥已轮换 #{key}', { key: keyId }), 'success');
    // 轮换后 SAS 必须重算（docs/09 §2）。
    void refreshSas(channelId);
  });

  bridge.events.on('transfer:progress', (transfer) => {
    upsertTransfer(transfer);
  });

  // 2.3：仅在状态变化时刷新附件列表（progress 只做局部同步，不重拉）。
  bridge.events.on('transfer:state', (transfer) => {
    upsertTransfer(transfer);
    // 缩略图预览等待大图：完成时自动替换并取消加载中标记。
    const viewer = state.imageViewer;
    if (viewer?.loading && viewer.transferId && viewer.transferId === transfer.id) {
      if (transfer.state === 'failed' || transfer.state === 'canceled') {
        viewer.loading = false;
      } else if (transfer.state === 'done') {
        void bridge.transfers
          .previewContent(transfer.id)
          .then((content) => {
            const cur = state.imageViewer;
            if (!cur || cur.transferId !== transfer.id || !cur.loading) return;
            state.imageViewer = content.dataUrl
              ? { src: content.dataUrl, name: cur.name }
              : { src: cur.src, name: cur.name };
          })
          .catch(() => {
            const cur = state.imageViewer;
            if (cur && cur.transferId === transfer.id) cur.loading = false;
          });
      }
    }
    state.allAttachments.loaded = false;
    if (transfer.channelId !== state.activeChannelId) return;
    const peerId = state.activePeerId;
    const belongs =
      peerId === null ? (transfer.peerId ?? null) === null : transfer.peerId === peerId;
    if (belongs) void loadAttachments(transfer.channelId);
  });

  bridge.events.on('sas:state', (sas) => {
    const previous = state.sas[sas.channelId];
    state.sas[sas.channelId] = sas;
    // 2.1：成员/密钥变更后 SAS 失效回到 waiting/unverified 时，清旧已核对态（由新 DTO 驱动）。
    if (
      previous?.state === 'verified' &&
      (sas.state === 'waiting' || sas.state === 'unverified')
    ) {
      pushToast(t('成员或密钥已变化，请重新核对 SAS'), 'warning');
    }
  });

  bridge.events.on('error:toast', (error) => {
    pushToast(t(error.message), 'danger');
  });

  bridge.events.on('notify:show', (request) => {
    handleNotifyShow(request);
  });

  bridge.events.on('clipboard:cleared', ({ cleared }) => {
    state.clipboard = { pending: false, sensitive: false, clearAt: null };
    if (cleared) pushToast(t('剪贴板已清除'), 'info');
  });

  bridge.events.on('files:dropped', (files) => {
    if (!droppedFilesEnabled) return;
    if (state.vault.state !== 'unlocked') return;
    if (state.activeChannelId === null) return;
    stageAttachments(files, 'drop');
  });

  bridge.events.on('storage:changed', (next) => {
    state.storage = normalizeStorageSettings(next);
  });

  bridge.events.on('update:progress', (progress) => {
    state.update.progress = progress;
  });

  bridge.events.on('message:debug', (entry) => {
    if (!state.debugCiphertext) return;
    state.debugMessages = { ...state.debugMessages, [entry.messageId]: entry };
  });

  window.addEventListener('focus', onWindowActivity);
  window.addEventListener('blur', onWindowBlur);
  document.addEventListener('visibilitychange', onWindowActivity);
  window.addEventListener('pointerdown', unlockNotificationSound, { passive: true });
  window.addEventListener('keydown', unlockNotificationSound);
}

/* ------------------------------------------------------------------ */
/* 首屏与会话                                                          */
/* ------------------------------------------------------------------ */

async function loadMessages(channelId: string): Promise<void> {
  if (state.messages[channelId] !== undefined && state.messages[channelId].length > 0) return;
  try {
    const page = await bridge.messages.history(channelId, null, 50);
    // 2.1：群聊历史只保留群消息，避免旧后端/异常数据把单聊混入。
    state.messages[channelId] = page.items.filter((item) => item.kind !== 12 && !item.targetId);
  } catch (error) {
    handleError(error);
  }
}

async function loadDmMessages(channelId: string, peerId: string, force = false): Promise<void> {
  const key = `${channelId}:${peerId}`;
  if (!force && dmLoaded.has(key)) return;
  try {
    const page = await bridge.messages.dmHistory(channelId, peerId, null, 50);
    const existing = state.dmMessages[channelId] ?? {};
    state.dmMessages[channelId] = { ...existing, [peerId]: page.items };
    dmLoaded.add(key);
  } catch (error) {
    handleError(error);
  }
}

async function loadMembers(channelId: string): Promise<void> {
  try {
    const previous = state.members[channelId] ?? [];
    const list = await bridge.channels.members(channelId);
    state.members[channelId] = list.map((member) => ({
      ...member,
      unread:
        member.unread ?? previous.find((item) => item.id === member.id)?.unread ?? 0,
    }));
    recomputeDmUnread(channelId);
  } catch (error) {
    handleError(error);
  }
}

async function loadAttachments(channelId: string): Promise<void> {
  const seq = ++attachmentsSeq;
  const peerId = state.activePeerId;
  try {
    const list = await bridge.transfers.attachments(channelId, peerId);
    if (seq !== attachmentsSeq) return;
    // 仍处于同一会话时才应用，避免切会话后旧响应覆盖。
    if (state.activeChannelId !== channelId || state.activePeerId !== peerId) return;
    state.attachments = list;
  } catch (error) {
    if (seq !== attachmentsSeq) return;
    state.lastError = parseAppError(error);
  }
}

async function loadTransfers(channelId: string): Promise<void> {
  try {
    const list = await bridge.transfers.list(channelId);
    state.transfers[channelId] = list;
    // mock 恢复：HMR/重新进入信道后，未完成的出站传输继续推进（真实模式由 transfer:progress 驱动）。
    for (const transfer of list) simulateMockTransfer(transfer);
  } catch (error) {
    // 打开信道时按需建连失败只记录错误（中继断开状态由 relay:state 展示），
    // 不在“新建信道/切换信道”时弹出连接错误 Toast。
    state.lastError = parseAppError(error);
    if (state.transfers[channelId] === undefined) state.transfers[channelId] = [];
  }
  if (state.activeChannelId === channelId) await loadAttachments(channelId);
}

export async function initSession(): Promise<void> {
  state.preferences = { ...state.preferences, ...loadUiPreferences() };
  applyPreferences(state.preferences);
  state.windowFocused = readWindowFocused();
  bindEvents();
  await loadNotificationSettings();
  await loadProfile();
  await loadDebugCiphertext();
  try {
    state.appInfo = await bridge.app.info();
  } catch (error) {
    state.lastError = parseAppError(error);
  }
  try {
    state.screenshot = await bridge.system.screenshotProtection();
  } catch {
    state.screenshot = { enabled: false, supported: false };
  }
  try {
    state.clipboard = await bridge.system.clipboardState();
  } catch {
    state.clipboard = { pending: false, sensitive: false, clearAt: null };
  }
  try {
    const bootstrap = await bridge.app.bootstrap();
    state.vault = bootstrap.vault;
    state.channels = bootstrap.channels;
    state.relay = bootstrap.relay;
    state.networks = bootstrap.networks;
    state.activeNetworkId = bootstrap.activeNetworkId;
    setLanguage(bootstrap.language === 'en' ? 'en' : 'zh-CN');
    relayWasOnline = bootstrap.relay.state === 'active';
    state.ready = true;
    if (state.vault.state === 'unlocked') {
      await loadStorageSettings();
      const first = state.channels[0];
      if (first) await selectChannel(first.id);
    }
  } catch (error) {
    handleError(error);
  }
  try {
    state.spaces = await bridge.vault.listSpaces();
  } catch {
    state.spaces = [];
  }
  // 2.6：每次启动进入程序检查一次版本；失败静默，不打断首屏。
  void checkForUpdate(false);
}

async function selectChannelInternal(
  channelId: string,
  peerId: string | null,
  clearGroupRead: boolean,
): Promise<void> {
  resetViewerState();
  clearPendingAttachments();
  closeChatSearch();
  state.activeChannelId = channelId;
  state.activePeerId = peerId;
  state.highlightMessageId = null;
  state.attachments = [];
  resetPreviewState();
  const hadUnread =
    clearGroupRead &&
    (state.channels.find((item) => item.id === channelId)?.unread ?? 0) > 0;
  if (clearGroupRead) clearLocalUnread(channelId, null);
  await Promise.all([loadMessages(channelId), loadMembers(channelId), loadTransfers(channelId)]);
  void refreshSas(channelId);
  if (hadUnread) requestConversationRead(channelId, null, true);
}

export async function selectChannel(channelId: string): Promise<void> {
  await selectChannelInternal(channelId, null, true);
}

/** 2.1：打开同一信道内与 peerId 的单聊会话（独立于群聊历史与未读）。 */
export async function openDirectConversation(channelId: string, peerId: string): Promise<void> {
  if (state.activeChannelId !== channelId) {
    // 切信道直接进单聊：只清该 peer 的单聊未读，不动目标信道的群聊未读。
    await selectChannelInternal(channelId, peerId, false);
  } else {
    resetViewerState();
    clearPendingAttachments();
    closeChatSearch();
    state.activePeerId = peerId;
    state.highlightMessageId = null;
    state.attachments = [];
    resetPreviewState();
  }
  await Promise.all([loadDmMessages(channelId, peerId), loadAttachments(channelId)]);
  const member = (state.members[channelId] ?? []).find((item) => item.id === peerId);
  const hadUnread = (member?.unread ?? 0) > 0;
  clearLocalUnread(channelId, peerId);
  if (hadUnread) requestConversationRead(channelId, peerId, true);
}

/** 2.1：切回当前信道的群聊会话。 */
export async function openGroupConversation(): Promise<void> {
  const channelId = state.activeChannelId;
  resetViewerState();
  clearPendingAttachments();
  closeChatSearch();
  state.activePeerId = null;
  state.highlightMessageId = null;
  resetPreviewState();
  if (channelId === null) return;
  await Promise.all([loadMessages(channelId), loadAttachments(channelId)]);
  const channel = state.channels.find((item) => item.id === channelId);
  const hadUnread = (channel?.unread ?? 0) > 0;
  clearLocalUnread(channelId, null);
  if (hadUnread) requestConversationRead(channelId, null, true);
}

export async function sendMessage(
  text: string,
  replyTo: string | null = null,
  ttlSec = 0,
): Promise<boolean> {
  const channelId = state.activeChannelId;
  if (channelId === null) {
    pushToast(t('先选择信道'), 'warning');
    return false;
  }
  const peerId = state.activePeerId;
  const body = text.trim();
  const hasAttachments = state.pendingAttachments.length > 0;
  if (body === '' && !hasAttachments) return false;

  // 无在线成员/对方离线时也允许发送：后端以待接收（pending）入 outbox，上线后自动重发。
  let sentAny = false;
  if (body !== '') {
    try {
      if (peerId !== null) {
        const message =
          ttlSec > 0
            ? await bridge.messages.sendDirectEphemeral(channelId, peerId, body, replyTo, ttlSec)
            : await bridge.messages.sendDirect(channelId, peerId, body, replyTo);
        upsertMessage(message);
      } else {
        const message =
          ttlSec > 0
            ? await bridge.messages.sendEphemeral(channelId, body, replyTo, ttlSec)
            : await bridge.messages.send(channelId, body, replyTo);
        upsertMessage(message);
        syncChannelPreview(message);
      }
      sentAny = true;
    } catch (error) {
      handleError(error);
      return false;
    }
  }

  if (state.pendingAttachments.length > 0) {
    const ok = await deliverPendingAttachments(channelId, peerId);
    sentAny = sentAny || ok;
  }
  return sentAny;
}

export async function sendTextToChannel(channelId: string, text: string): Promise<boolean> {
  if (text.trim() === '') return false;
  try {
    const message = await bridge.messages.send(channelId, text, null);
    upsertMessage(message);
    syncChannelPreview(message);
    return true;
  } catch (error) {
    handleError(error);
    return false;
  }
}

export async function createVault(
  password: string,
  hint: string,
  options: VaultCreateOptions = { nickname: '', chatDir: '', filesDir: '' },
): Promise<boolean> {
  try {
    const payload: VaultCreateOptions = {
      nickname: typeof options?.nickname === 'string' ? options.nickname : '',
      chatDir: typeof options?.chatDir === 'string' ? options.chatDir : '',
      filesDir: typeof options?.filesDir === 'string' ? options.filesDir : '',
    };
    state.vault = await bridge.vault.createWithOptions(password, hint, payload);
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

/** 加载发送失败消息列表（跨信道/单聊）；失败列表不可用时静默保留原值。 */
export async function loadFailedMessages(): Promise<void> {
  try {
    state.failedMessages = await bridge.messages.failed();
  } catch {
    // 忽略失败列表加载错误
  }
}

/** 清理单条发送失败记录。 */
export async function deleteFailedMessage(channelId: string, messageId: string): Promise<void> {
  try {
    await bridge.messages.deleteFailed(channelId, messageId);
    state.failedMessages = state.failedMessages.filter((item) => item.id !== messageId);
  } catch (error) {
    handleError(error);
  }
}

/** 一键清理全部发送失败记录。 */
export async function clearFailedMessages(): Promise<void> {
  try {
    await bridge.messages.clearFailed();
    state.failedMessages = [];
  } catch (error) {
    handleError(error);
  }
}

async function initSessionAfterUnlock(): Promise<void> {
  await loadProfile();
  await loadDebugCiphertext();
  await loadStorageSettings();
  const channels = await bridge.channels.list();
  state.channels = channels;
  state.networks = await bridge.relay.networks();
  await loadFailedMessages();
  try {
    state.spaces = await bridge.vault.listSpaces();
  } catch {
    // 空间列表刷新失败不影响本次解锁
  }
  const first = channels[0];
  if (first && state.activeChannelId === null) await selectChannel(first.id);
}

export async function lockVault(): Promise<void> {
  try {
    await bridge.vault.lock();
    purgeSensitiveState();
  } catch (error) {
    handleError(error);
  }
}

async function refreshSpaceContext(): Promise<void> {
  await loadProfile();
  await loadDebugCiphertext();
  try {
    const bootstrap = await bridge.app.bootstrap();
    state.vault = bootstrap.vault;
    state.channels = bootstrap.channels;
    state.relay = bootstrap.relay;
    state.networks = bootstrap.networks;
    state.activeNetworkId = bootstrap.activeNetworkId;
    if (bootstrap.language) setLanguage(bootstrap.language === 'en' ? 'en' : 'zh-CN');
    if (bootstrap.vault.state === 'unlocked') await loadStorageSettings();
  } catch (error) {
    handleError(error);
  }
  try {
    state.spaces = await bridge.vault.listSpaces();
  } catch {
    // 保留旧的空间列表
  }
}

/** 新建独立数据空间并切换过去（需锁定）；成功后进入该空间的建库模式。 */
export async function createVaultSpace(name: string): Promise<boolean> {
  try {
    const next = await bridge.vault.createSpace(name);
    purgeSensitiveState();
    state.vault = next;
    await refreshSpaceContext();
    return true;
  } catch (error) {
    handleError(error);
    return false;
  }
}

/** 切换到指定数据空间（需锁定）；失败时保持当前空间不变。 */
export async function switchVaultSpace(id: string): Promise<boolean> {
  try {
    const next = await bridge.vault.switchSpace(id);
    purgeSensitiveState();
    state.vault = next;
    await refreshSpaceContext();
    return true;
  } catch (error) {
    handleError(error);
    return false;
  }
}

export async function createChannel(
  name: string,
  networkId: string,
  options?: { privateKeyPem?: string; publicKeyPem?: string; watermarkEnabled?: boolean },
): Promise<Channel | null> {
  try {
    const channel = options?.privateKeyPem && options?.publicKeyPem
      ? await bridge.channels.createWithOptions(
          name,
          networkId,
          options.privateKeyPem,
          options.publicKeyPem,
          options.watermarkEnabled !== false,
        )
      : await bridge.channels.create(name, networkId);
    upsertChannel(channel);
    state.networks = await bridge.relay.networks();
    if (channel.networkId) state.activeNetworkId = channel.networkId;
    await selectChannel(channel.id);
    pushToast(t('已新增信道并绑定网络'), 'success');
    return channel;
  } catch (error) {
    handleError(error);
    return null;
  }
}

/** 2.1：导入同一信道邀请（cryhub:// 链接或 .cryhub 内容）；成功后进入该信道。 */
export async function importInvite(invite: string): Promise<Channel | null> {
  try {
    const channel = await bridge.channels.importInvite(invite.trim());
    upsertChannel(channel);
    state.networks = await bridge.relay.networks();
    if (channel.networkId) state.activeNetworkId = channel.networkId;
    await selectChannel(channel.id);
    pushToast(t('已加入同一信道，成员同步后可核对 SAS'), 'success');
    return channel;
  } catch (error) {
    handleError(error);
    return null;
  }
}

/** 2.1：导出当前信道的邀请（交另一台设备导入同一邀请加入同一信道；不是拿 SAS 当配对入口）。 */
export async function exportInvite(channelId: string): Promise<InviteExport | null> {
  try {
    return await bridge.channels.exportInvite(channelId);
  } catch (error) {
    handleError(error);
    return null;
  }
}

/** 把邀请导出为本地 .cryhub 文件（原生保存对话框 + 后端写入）。 */
export async function exportInviteFile(
  channelId: string,
): Promise<{ canceled: boolean; result: InviteExport | null }> {
  try {
    const destPath = await bridge.system.pickSaveFile(`CryHub-Invite-${channelId.slice(-4)}.cryhub`);
    if (destPath === null) return { canceled: true, result: null };
    const result = await bridge.channels.exportInviteFile(channelId, destPath);
    pushToast(t('已导出邀请文件'), 'success');
    return { canceled: false, result };
  } catch (error) {
    handleError(error);
    return { canceled: false, result: null };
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

/** 切换信道水印开关（本地策略 + 邀请携带）；失败返回 null 并由调用方回滚 UI。 */
export async function setChannelWatermark(
  channelId: string,
  enabled: boolean,
): Promise<Channel | null> {
  try {
    const channel = await bridge.channels.setWatermark(channelId, enabled);
    upsertChannel(channel);
    return channel;
  } catch (error) {
    handleError(error);
    return null;
  }
}

export async function leaveChannel(channelId: string): Promise<void> {
  try {
    await bridge.channels.leave(channelId);
    state.channels = state.channels.filter((channel) => channel.id !== channelId);
    try {
      state.networks = await bridge.relay.networks();
      if (!state.networks.some((item) => item.id === state.activeNetworkId)) {
        state.activeNetworkId = '';
      }
    } catch {
      // 网络列表刷新失败不影响离开信道
    }
    delete state.messages[channelId];
    delete state.dmMessages[channelId];
    delete state.members[channelId];
    delete state.transfers[channelId];
    delete state.sas[channelId];
    clearConversationReadState(channelId);
    for (const key of Array.from(dmLoaded)) {
      if (key.startsWith(`${channelId}:`)) dmLoaded.delete(key);
    }
    if (state.activeChannelId === channelId) {
      state.activePeerId = null;
      state.activeChannelId = state.channels[0]?.id ?? null;
      state.attachments = [];
      resetPreviewState();
      clearPendingAttachments();
      const next = state.activeChannelId;
      if (next !== null) await selectChannel(next);
    }
    pushToast(t('已离开信道'), 'success');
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
  if (message.burnState === 'burned') {
    pushToast(t('消息已销毁'), 'warning');
    return;
  }
  if (message.text === null) {
    pushToast(t('文件消息需重新发送文件'), 'warning');
    return;
  }
  const ttlSec = message.ttlSec ?? 0;
  if (message.kind === 12) {
    const peerId = peerOfMessage(message);
    if (peerId === null || peerId === '') {
      pushToast(t('单聊目标缺失，无法重发'), 'warning');
      return;
    }
    try {
      const resent =
        ttlSec > 0
          ? await bridge.messages.sendDirectEphemeral(
              message.channelId,
              peerId,
              message.text,
              message.replyTo,
              ttlSec,
            )
          : await bridge.messages.sendDirect(message.channelId, peerId, message.text, message.replyTo);
      upsertMessage(resent);
    } catch (error) {
      handleError(error);
    }
    return;
  }
  try {
    const resent =
      ttlSec > 0
        ? await bridge.messages.sendEphemeral(message.channelId, message.text, message.replyTo, ttlSec)
        : await bridge.messages.send(message.channelId, message.text, message.replyTo);
    upsertMessage(resent);
    syncChannelPreview(resent);
  } catch (error) {
    handleError(error);
  }
}

export async function reconnectRelay(): Promise<void> {
  try {
    await bridge.relay.reconnect();
  } catch (error) {
    handleError(error);
  }
}

export async function testNetwork(profile: NetworkProfileInput): Promise<NetworkTestResult | null> {
  try {
    return await bridge.relay.testNetwork(profile);
  } catch (error) {
    handleError(error);
    return null;
  }
}

export async function reloadNetworks(): Promise<void> {
  try {
    state.networks = await bridge.relay.networks();
  } catch (error) {
    handleError(error);
  }
}

export async function saveNetwork(input: NetworkProfileInput): Promise<AppError | null> {
  try {
    const saved = await bridge.relay.upsertNetwork(input);
    const index = state.networks.findIndex((item) => item.id === saved.id);
    if (index >= 0) state.networks[index] = saved;
    else state.networks = [...state.networks, saved];
    pushToast(t('网络已保存'), 'success');
    return null;
  } catch (error) {
    return handleError(error);
  }
}

export async function removeNetwork(id: string): Promise<void> {
  try {
    await bridge.relay.removeNetwork(id);
    state.networks = state.networks.filter((item) => item.id !== id);
    if (state.activeNetworkId === id) state.activeNetworkId = '';
    pushToast(t('网络已删除'), 'success');
  } catch (error) {
    handleError(error);
  }
}

/** 切换信道/网络：后端校验收通后拉取成员并把本地好友状态校准。 */
export async function switchNetwork(id: string): Promise<void> {
  if (id === '') return;
  clearPendingAttachments();
  try {
    const result = await bridge.relay.switchNetwork(id);
    state.relay = result.relay;
    state.activeNetworkId = result.network.id;
    const index = state.networks.findIndex((item) => item.id === result.network.id);
    if (index >= 0) state.networks[index] = result.network;
    else state.networks = [...state.networks, result.network];
    upsertChannel(result.channel);
    state.activeChannelId = result.channel.id;
    state.activePeerId = null;
    state.attachments = [];
    resetPreviewState();
    state.members[result.channel.id] = result.members.map((member) => ({
      ...member,
      unread: member.unread ?? 0,
    }));
    recomputeDmUnread(result.channel.id);
    await Promise.all([
      loadMessages(result.channel.id),
      loadTransfers(result.channel.id),
    ]);
    reconcileVisibleConversation(result.channel.id);
    pushToast(t('已切换到 {name}', { name: result.network.name }), 'success');
  } catch (error) {
    handleError(error);
  }
}

/* ------------------------------------------------------------------ */
/* 2.2 个人昵称（全局 + 按信道覆盖）                                    */
/* ------------------------------------------------------------------ */

function normalizeProfile(input: ProfileSettings | null | undefined): ProfileSettings {
  const channelNicknames: Record<string, string> = {};
  const raw = input?.channelNicknames ?? {};
  if (typeof raw === 'object') {
    for (const [key, value] of Object.entries(raw)) {
      if (typeof value === 'string') channelNicknames[key.toUpperCase()] = value;
    }
  }
  return {
    nickname: typeof input?.nickname === 'string' ? input.nickname : '',
    channelNicknames,
  };
}

export async function loadProfile(): Promise<void> {
  try {
    state.profile = normalizeProfile(await bridge.system.profile());
  } catch {
    // 旧内核没有该能力时静默回退默认（不影响首屏）。
  }
}

export function effectiveNickname(channelId: string | null): string {
  if (channelId !== null && channelId !== '') {
    const override = state.profile.channelNicknames[channelId.toUpperCase()];
    if (typeof override === 'string' && override.trim() !== '') return override.trim();
  }
  return state.profile.nickname.trim();
}

export async function saveNickname(nickname: string): Promise<AppError | null> {
  try {
    state.profile = normalizeProfile(await bridge.system.setProfile(nickname));
    if (state.activeChannelId !== null) await loadMembers(state.activeChannelId);
    pushToast(t('昵称已保存'), 'success');
    return null;
  } catch (error) {
    return handleError(error);
  }
}

export async function saveChannelNickname(
  channelId: string,
  nickname: string,
): Promise<AppError | null> {
  try {
    state.profile = normalizeProfile(await bridge.system.setChannelNickname(channelId, nickname));
    if (state.activeChannelId !== null) await loadMembers(state.activeChannelId);
    pushToast(t('昵称已保存'), 'success');
    return null;
  } catch (error) {
    return handleError(error);
  }
}

/* ------------------------------------------------------------------ */
/* 2.4 存储目录配置与历史记录迁移                                       */
/* ------------------------------------------------------------------ */

function normalizeStorageSettings(input: StorageSettings | null | undefined): StorageSettings {
  const retained = Array.isArray(input?.retained)
    ? input.retained
        .filter((item) => item && (item.kind === 'chat' || item.kind === 'files') && typeof item.path === 'string')
        .map((item) => ({
          kind: item.kind,
          path: item.path,
          migratedAt: typeof item.migratedAt === 'number' ? item.migratedAt : 0,
          reason: 'migration' as const,
        }))
    : [];
  return {
    spaceId: typeof input?.spaceId === 'string' ? input.spaceId : '',
    spaceName: typeof input?.spaceName === 'string' ? input.spaceName : '',
    chatDir: typeof input?.chatDir === 'string' ? input.chatDir : '',
    filesDir: typeof input?.filesDir === 'string' ? input.filesDir : '',
    defaultChatDir: typeof input?.defaultChatDir === 'string' ? input.defaultChatDir : '',
    defaultFilesDir: typeof input?.defaultFilesDir === 'string' ? input.defaultFilesDir : '',
    retained,
  };
}

function normalizeMigrationResult(
  input: StorageMigrationResult,
  fallback: StorageSettings | null,
): StorageMigrationResult {
  return {
    chatDir: typeof input?.chatDir === 'string' ? input.chatDir : (fallback?.chatDir ?? ''),
    filesDir: typeof input?.filesDir === 'string' ? input.filesDir : (fallback?.filesDir ?? ''),
    chatMigrated: input?.chatMigrated === true,
    filesMigrated: input?.filesMigrated === true,
    migratedBlobs: typeof input?.migratedBlobs === 'number' ? input.migratedBlobs : 0,
    migratedBytes: typeof input?.migratedBytes === 'number' ? input.migratedBytes : 0,
    retained: Array.isArray(input?.retained) ? input.retained : (fallback?.retained ?? []),
    warnings: Array.isArray(input?.warnings) ? input.warnings : [],
  };
}

/** 解锁后读取当前空间目录设置；失败时保持 null（不影响主流程）。 */
export async function loadStorageSettings(): Promise<void> {
  if (state.vault.state !== 'unlocked') {
    state.storage = null;
    return;
  }
  try {
    state.storage = normalizeStorageSettings(await bridge.vault.storageSettings());
  } catch {
    state.storage = null;
  }
}

/** 首次建库前读取当前空间的默认目录（失败返回 null，由界面提示手动填写）。 */
export async function fetchSetupDefaults(): Promise<VaultSetupDefaults | null> {
  try {
    const defaults = await bridge.vault.setupDefaults();
    return {
      chatDir: typeof defaults?.chatDir === 'string' ? defaults.chatDir : '',
      filesDir: typeof defaults?.filesDir === 'string' ? defaults.filesDir : '',
      nickname: typeof defaults?.nickname === 'string' ? defaults.nickname : '',
    };
  } catch {
    return null;
  }
}

/** 原生目录选择：取消返回 null；宿主不支持/失败时提示错误。 */
export async function chooseDirectory(initialDir: string): Promise<string | null> {
  try {
    const picked = await bridge.system.pickDirectory(initialDir);
    if (typeof picked !== 'string') return null;
    const trimmed = picked.trim();
    return trimmed === '' ? null : trimmed;
  } catch (error) {
    handleError(error);
    return null;
  }
}

export interface StorageMigrationOutcome {
  result: StorageMigrationResult | null;
  error: AppError | null;
}

/** 复制迁移历史记录到新目录（保留原目录数据）；成功后刷新 storage 状态。 */
export async function migrateStorage(
  request: StorageMigrationRequest,
): Promise<StorageMigrationOutcome> {
  try {
    const raw = await bridge.vault.migrateStorage(request);
    await loadStorageSettings();
    const result = normalizeMigrationResult(raw, state.storage);
    if (state.storage !== null) {
      state.storage = {
        ...state.storage,
        chatDir: result.chatDir,
        filesDir: result.filesDir,
        retained: result.retained.length > 0 ? result.retained : state.storage.retained,
      };
    }
    pushToast(t('历史记录已迁移，原目录数据已保留'), 'success');
    return { result, error: null };
  } catch (error) {
    return { result: null, error: handleError(error) };
  }
}

/* ------------------------------------------------------------------ */
/* 成员 / SAS                                                          */
/* ------------------------------------------------------------------ */

export async function removeMember(channelId: string, memberId: string): Promise<void> {
  try {
    const channel = await bridge.channels.removeMember(channelId, memberId);
    upsertChannel(channel);
    const list = state.members[channelId];
    if (list) state.members[channelId] = list.filter((member) => member.id !== memberId);
    const byPeer = state.dmMessages[channelId];
    if (byPeer && memberId in byPeer) {
      const next = { ...byPeer };
      delete next[memberId];
      state.dmMessages[channelId] = next;
    }
    dmLoaded.delete(`${channelId}:${memberId}`);
    if (state.activeChannelId === channelId && state.activePeerId === memberId) {
      state.activePeerId = null;
      void loadAttachments(channelId);
    }
    pushToast(t('已移除成员并轮换密钥'), 'success');
  } catch (error) {
    handleError(error);
  }
}

export async function refreshSas(channelId: string): Promise<void> {
  state.sasBusy = true;
  try {
    state.sas[channelId] = await bridge.channels.sas(channelId);
  } catch (error) {
    state.lastError = parseAppError(error);
  } finally {
    state.sasBusy = false;
  }
}

export async function verifySasCode(channelId: string, code: string): Promise<void> {
  state.sasBusy = true;
  try {
    const result = await bridge.channels.verifySas(channelId, code);
    state.sas[channelId] = result;
    if (result.state === 'verified') pushToast(t('SAS 已核对'), 'success');
    else if (result.state === 'conflict') pushToast(t('SAS 不一致'), 'danger');
    else if (result.state === 'waiting') {
      pushToast(t('成员列表尚未同步完成，请稍后再核对'), 'warning');
    }
  } catch (error) {
    const parsed = parseAppError(error);
    if (parsed.code === 'SAS_NOT_READY') {
      pushToast(t(parsed.message), 'warning');
      state.lastError = parsed;
    } else {
      handleError(error);
    }
  } finally {
    state.sasBusy = false;
  }
}

/* ------------------------------------------------------------------ */
/* 文件传输                                                            */
/* ------------------------------------------------------------------ */

/**
 * mock 专用：内存 bridge 只发一次 queued 事件，为了让进度环/取消/完成态可验收，
 * 在 UI 侧按块推进；wails 模式完全依赖 bridge 的 transfer:progress，不做任何伪造。
 */
function simulateMockTransfer(transfer: Transfer): void {
  if (bridgeMode !== 'mock' || transfer.direction !== 'out') return;
  if (mockTimers.has(transfer.id)) return;
  if (transfer.state === 'done' || transfer.state === 'canceled' || transfer.state === 'failed') return;
  const total = Math.max(1, transfer.chunksTotal);
  const timer = window.setInterval(() => {
    const list = state.transfers[transfer.channelId] ?? [];
    const current = list.find((item) => item.id === transfer.id);
    if (!current || current.state === 'canceled' || current.state === 'failed' || current.state === 'done') {
      window.clearInterval(timer);
      mockTimers.delete(transfer.id);
      return;
    }
    current.state = 'transferring';
    current.chunksDone = Math.min(total, current.chunksDone + 1);
    current.bytesDone = Math.round((current.bytesTotal * current.chunksDone) / total);
    if (current.chunksDone >= total) {
      current.state = 'done';
      current.bytesDone = current.bytesTotal;
      window.clearInterval(timer);
      mockTimers.delete(transfer.id);
    }
    syncAttachmentState(current);
  }, 420);
  mockTimers.set(transfer.id, timer);
}

export function stageAttachments(
  files: PickedFile[],
  source: PendingAttachment['source'] = 'picker',
): void {
  addPickedEntries(files, source);
}

function addPickedEntries(
  files: PickedFile[],
  source: PendingAttachment['source'],
): PendingAttachment[] {
  const added: PendingAttachment[] = [];
  for (const file of files) {
    const path = typeof file.path === 'string' ? file.path.trim() : '';
    const name = typeof file.name === 'string' ? file.name.trim() : '';
    if (path === '' || name === '') continue;
    if (state.pendingAttachments.some((item) => item.path === path)) continue;
    if (added.some((item) => item.path === path)) continue;
    pendingAttachmentSeq += 1;
    added.push({
      key: `att-${pendingAttachmentSeq}`,
      path,
      name,
      size: Number.isFinite(file.size) && file.size > 0 ? Math.floor(file.size) : 0,
      source,
    });
  }
  if (added.length > 0) state.pendingAttachments = [...state.pendingAttachments, ...added];
  return added;
}

export async function pickAttachments(): Promise<void> {
  try {
    const files = await bridge.system.pickFiles();
    if (files.length > 0) stageAttachments(files, 'picker');
  } catch (error) {
    handleError(error);
  }
}

export function stageDroppedFiles(files: File[]): void {
  const picked: Array<{ picked: PickedFile; local: File }> = [];
  let missingPath = false;
  for (const file of files) {
    if (isDirectoryLike(file)) continue; // 文件夹不递归，直接忽略（docs/06 §7.2）
    const real = localPathOf(file);
    const path = real ?? (bridgeMode === 'mock' ? mockPathFor(file.name) : null);
    if (path === null) {
      missingPath = true;
      continue;
    }
    const fallbackName = path.split(/[\\/]/).pop() ?? 'file';
    picked.push({
      picked: { path, name: file.name.trim() || fallbackName, size: file.size },
      local: file,
    });
  }
  if (missingPath) pushToast(t('请先保存到本地'), 'warning');
  if (picked.length === 0) return;
  const added = addPickedEntries(
    picked.map((item) => item.picked),
    'drop',
  );
  for (const item of picked) {
    const entry = added.find((candidate) => candidate.path === item.picked.path.trim());
    if (entry) {
      pendingAttachmentFiles.set(entry.key, item.local);
      if (
        (item.local.type.startsWith('image/') && !item.local.type.includes('svg')) ||
        (item.local.type === '' && /\.(png|jpe?g|gif|bmp|webp)$/i.test(item.local.name))
      ) {
        try {
          const previewUrl = URL.createObjectURL(item.local);
          state.pendingAttachments = state.pendingAttachments.map((candidate) =>
            candidate.key === entry.key ? { ...candidate, previewUrl } : candidate,
          );
        } catch {
          // 无法生成缩略图时退化为普通附件条
        }
      }
    }
  }
}

function readFileAsDataUrl(file: File): Promise<string> {
  return new Promise((resolve, reject) => {
    const reader = new FileReader();
    reader.onload = () => resolve(String(reader.result ?? ''));
    reader.onerror = () => reject(new Error('read failed'));
    reader.readAsDataURL(file);
  });
}

/** 聊天输入框粘贴剪贴板截图：转存到预览缓存临时文件并加入待发送附件。 */
export async function stagePastedImage(file: File): Promise<void> {
  try {
    if (file.type && !file.type.startsWith('image/')) {
      pushToast(t('仅支持粘贴图片'), 'warning');
      return;
    }
    if (file.size <= 0) {
      pushToast(t('剪贴板图片为空'), 'warning');
      return;
    }
    if (file.size > 20 * 1024 * 1024) {
      pushToast(t('图片过大（最大 20 MB）'), 'warning');
      return;
    }
    const dataUrl = await readFileAsDataUrl(file);
    const now = new Date();
    const pad = (n: number): string => String(n).padStart(2, '0');
    const stamp = `${now.getFullYear()}${pad(now.getMonth() + 1)}${pad(now.getDate())}-${pad(now.getHours())}${pad(now.getMinutes())}${pad(now.getSeconds())}`;
    const mime = file.type || 'image/png';
    const ext = mime === 'image/jpeg' ? 'jpg' : ((mime.split('/')[1] || 'png').replace(/[^a-z0-9]/gi, '') || 'png');
    const picked = await bridge.system.savePastedImage(dataUrl, mime, `截图-${stamp}.${ext}`);
    const added = addPickedEntries([picked], 'picker');
    if (added[0]) {
      pendingAttachmentFiles.set(added[0].key, file);
      if (file.type.startsWith('image/') && !file.type.includes('svg')) {
        try {
          const previewUrl = URL.createObjectURL(file);
          state.pendingAttachments = state.pendingAttachments.map((candidate) =>
            candidate.key === added[0]!.key ? { ...candidate, previewUrl } : candidate,
          );
        } catch {
          // 无法生成缩略图时退化为普通附件条
        }
      }
    }
  } catch (error) {
    handleError(error);
  }
}

export function removePendingAttachment(key: string): void {
  const target = state.pendingAttachments.find((item) => item.key === key);
  if (target?.previewUrl) {
    try {
      URL.revokeObjectURL(target.previewUrl);
    } catch {
      // 忽略释放失败
    }
  }
  state.pendingAttachments = state.pendingAttachments.filter((item) => item.key !== key);
  pendingAttachmentFiles.delete(key);
}

export function clearPendingAttachments(): void {
  for (const item of state.pendingAttachments) {
    if (item.previewUrl) {
      try {
        URL.revokeObjectURL(item.previewUrl);
      } catch {
        // 忽略释放失败
      }
    }
  }
  if (state.pendingAttachments.length > 0) state.pendingAttachments = [];
  pendingAttachmentFiles.clear();
}

async function deliverPendingAttachments(channelId: string, peerId: string | null): Promise<boolean> {
  const batch = [...state.pendingAttachments];
  if (batch.length === 0) return false;
  try {
    const paths = batch.map((item) => item.path);
    const created =
      peerId === null
        ? await bridge.transfers.send(channelId, paths)
        : await bridge.transfers.sendDirect(channelId, peerId, paths);
    created.forEach((transfer, index) => {
      const source = batch[index] ?? batch[0];
      if (source) {
        localTransferPaths.set(transfer.id, source.path);
        const localFile = pendingAttachmentFiles.get(source.key);
        if (localFile) previewRecords.set(transfer.id, { file: localFile, url: null });
      }
      upsertTransfer(transfer);
      simulateMockTransfer(transfer);
    });
    const sentKeys = new Set(batch.map((item) => item.key));
    for (const item of batch) {
      if (item.previewUrl) {
        try {
          URL.revokeObjectURL(item.previewUrl);
        } catch {
          // 忽略释放失败
        }
      }
    }
    state.pendingAttachments = state.pendingAttachments.filter((item) => !sentKeys.has(item.key));
    for (const key of sentKeys) pendingAttachmentFiles.delete(key);
    void loadAttachments(channelId);
    pushToast(t('已发送 {count} 个文件', { count: created.length }), 'success');
    return true;
  } catch (error) {
    handleError(error);
    return false;
  }
}

export async function sendPendingAttachments(): Promise<boolean> {
  const channelId = state.activeChannelId;
  if (channelId === null) {
    pushToast(t('先选择信道'), 'warning');
    return false;
  }
  if (state.pendingAttachments.length === 0) return false;
  if (state.relay.state !== 'active') {
    pushToast(t('已断开，暂不可发送'), 'warning');
    return false;
  }
  const peerId = state.activePeerId;
  // 对方离线时不阻断：后端以 queued 入队，待成员上线后自动重发 OFFER。
  return deliverPendingAttachments(channelId, peerId);
}

export async function acceptTransfer(transferId: string): Promise<void> {
  try {
    await bridge.transfers.accept(transferId);
  } catch (error) {
    handleError(error);
  }
}

export async function rejectTransfer(transferId: string): Promise<void> {
  try {
    await bridge.transfers.reject(transferId);
  } catch (error) {
    handleError(error);
  }
}

export async function cancelTransfer(transferId: string): Promise<void> {
  const timer = mockTimers.get(transferId);
  if (timer !== undefined) {
    window.clearInterval(timer);
    mockTimers.delete(transferId);
  }
  try {
    await bridge.transfers.cancel(transferId);
    const transfer = findTransfer(transferId);
    if (transfer) transfer.state = 'canceled';
    pushToast(t('已取消传输'), 'info');
  } catch (error) {
    handleError(error);
  }
}

export function saveTransfer(transferId: string): void {
  const transfer = findTransfer(transferId);
  if (!transfer) return;
  if (transfer.state !== 'done') {
    pushToast(t('传输未完成'), 'warning');
    return;
  }
  if (savingTransferIds.has(transferId)) return;

  // 2.3：另存为/下载会输出解密后的明文文件，先做红色风险确认；取消则不弹保存框、不写文件。
  askConfirm({
    title: t('另存为明文文件'),
    body: t('将把文件解密并写入磁盘（明文），任何人可读取，确定继续？'),
    confirmLabel: t('解密并另存为'),
    danger: true,
    run: async () => {
      if (savingTransferIds.has(transferId)) return;
      savingTransferIds.add(transferId);
      try {
        const destPath = await bridge.system.pickSaveFile(transfer.file.name);
        if (destPath === null || destPath.trim() === '') return;
        const saved = await bridge.transfers.saveAs(transferId, destPath);
        savedTransferPaths.set(transferId, saved);
        pushToast(t('已另存为解密文件：{path}', { path: saved }), 'success');
      } catch (error) {
        handleError(error);
      } finally {
        savingTransferIds.delete(transferId);
      }
    },
  });
}

/** 2.3：打开内联预览（调用后端 previewContent）；不可内联类型转为本地软件打开。 */
export async function openPreview(transferId: string): Promise<void> {
  const transfer = findTransfer(transferId);
  if (!transfer) return;
  if (transfer.state !== 'done') {
    pushToast(t('传输未完成'), 'warning');
    return;
  }
  if (!canPreview(transfer.file.name, transfer.file.mime, transfer.file.size)) {
    await openTransferLocal(transferId);
    return;
  }
  const seq = ++previewSeq;
  state.previewTransferId = transferId;
  state.previewContent = null;
  state.previewError = null;
  state.previewLoading = true;
  try {
    const content = await bridge.transfers.previewContent(transferId);
    if (seq !== previewSeq || state.previewTransferId !== transferId) return;
    state.previewContent = content;
  } catch (error) {
    if (seq !== previewSeq || state.previewTransferId !== transferId) return;
    state.previewError = parseAppError(error);
  } finally {
    if (seq === previewSeq && state.previewTransferId === transferId) state.previewLoading = false;
  }
}

/** 2.3：重试当前预览。 */
export async function retryPreview(): Promise<void> {
  const id = state.previewTransferId;
  if (id !== null) await openPreview(id);
}

export function closePreview(): void {
  resetPreviewState();
}

/** 2.3：用本地软件打开（入站解密到临时目录，出站直接打开源文件）；带结果/临时副本过期提示。 */
export async function openTransferLocal(transferId: string): Promise<void> {
  const transfer = findTransfer(transferId);
  if (!transfer) return;
  if (transfer.state !== 'done') {
    pushToast(t('传输未完成'), 'warning');
    return;
  }
  if (state.openingLocalId === transferId) return;
  state.openingLocalId = transferId;
  try {
    const result = await bridge.transfers.openLocal(transferId);
    if (result.expiresAt !== null) {
      pushToast(
        t('已用本地软件打开，临时副本将于 {time} 自动清理', { time: formatClock(result.expiresAt) }),
        'success',
      );
    } else {
      pushToast(t('已用本地软件打开'), 'success');
    }
  } catch (error) {
    handleError(error);
  } finally {
    if (state.openingLocalId === transferId) state.openingLocalId = null;
  }
}

/** 2.3：文件点击统一入口——可预览类型直接预览，其余格式调用本地软件打开。 */
export async function activateTransfer(transferId: string): Promise<void> {
  const transfer = findTransfer(transferId);
  if (!transfer) return;
  if (transfer.state !== 'done') {
    pushToast(t('传输未完成'), 'warning');
    return;
  }
  if (canPreview(transfer.file.name, transfer.file.mime, transfer.file.size)) {
    await openPreview(transferId);
    return;
  }
  await openTransferLocal(transferId);
}

/** 清理预览/本地打开产生的明文临时缓存（olderThanMs=0 清空全部；缺省清理过期项）。 */
export async function cleanupPreviewCache(olderThanMs?: number | null): Promise<PreviewCacheCleanup | null> {
  try {
    return await bridge.transfers.cleanupPreviewCache(olderThanMs);
  } catch (error) {
    handleError(error);
    return null;
  }
}

export async function forwardTransfer(transferId: string, targetChannelId: string): Promise<void> {
  const transfer = findTransfer(transferId);
  if (!transfer) return;
  const source = localTransferPaths.get(transferId) ?? savedTransferPaths.get(transferId);
  if (source === undefined) {
    pushToast(t('先另存为再转发'), 'warning');
    return;
  }
  try {
    const created = await bridge.transfers.send(targetChannelId, [source]);
    const sourcePreview = previewRecords.get(transferId);
    created.forEach((item) => {
      localTransferPaths.set(item.id, source);
      if (sourcePreview) previewRecords.set(item.id, { file: sourcePreview.file, url: null });
      upsertTransfer(item);
      simulateMockTransfer(item);
    });
    pushToast(t('已转发'), 'success');
  } catch (error) {
    handleError(error);
  }
}

/** 转发消息：文本走 messages.send（重加密由内核完成）；文件走 transfer 的路径重发。 */
export async function forwardMessage(message: Message, targetChannelId: string): Promise<void> {
  if (message.burnState === 'burned') {
    pushToast(t('消息已销毁'), 'warning');
    return;
  }
  if (message.file !== null) {
    const transfer = await resolveTransferForMessage(message.channelId, message.id);
    if (transfer === null) {
      // 契约缺口：消息内文件没有对应 Transfer 记录时无法取到本地路径。
      pushToast(t('文件转发待传输记录'), 'warning');
      return;
    }
    await forwardTransfer(transfer.id, targetChannelId);
    return;
  }
  if (message.text === null) return;
  const ok = await sendTextToChannel(targetChannelId, message.text);
  if (ok) pushToast(t('已转发'), 'success');
}

/* ------------------------------------------------------------------ */
/* 个人文件（需求 1）                                                   */
/* ------------------------------------------------------------------ */

function failPersonal(error: unknown): false {
  const parsed = handleError(error);
  state.personal.error = parsed;
  return false;
}

export async function loadPersonalDirs(): Promise<boolean> {
  try {
    const dirs = await bridge.personalFiles.dirs();
    state.personal.dirs = dirs;
    state.personal.error = null;
    return true;
  } catch (error) {
    return failPersonal(error);
  }
}

export async function loadPersonalFiles(dirId?: string | null): Promise<boolean> {
  const target = dirId === undefined ? state.personal.currentDirId : dirId;
  if (dirId !== undefined) state.personal.currentDirId = dirId;
  state.personal.loading = true;
  try {
    const files = await bridge.personalFiles.listFiles(target);
    state.personal.files = files;
    state.personal.error = null;
    return true;
  } catch (error) {
    return failPersonal(error);
  } finally {
    state.personal.loading = false;
  }
}

export async function selectPersonalDir(dirId: string | null): Promise<boolean> {
  state.personal.currentDirId = dirId;
  resetPersonalPreviewState();
  return loadPersonalFiles(dirId);
}

async function refreshPersonalAfterMutation(): Promise<void> {
  await Promise.all([loadPersonalDirs(), loadPersonalFiles(state.personal.currentDirId)]);
}

export async function createPersonalDir(name: string): Promise<boolean> {
  state.personal.busy = true;
  try {
    await bridge.personalFiles.createDir(name, state.personal.currentDirId);
    state.personal.error = null;
    await refreshPersonalAfterMutation();
    return true;
  } catch (error) {
    return failPersonal(error);
  } finally {
    state.personal.busy = false;
  }
}

export async function renamePersonalDir(dirId: string, name: string): Promise<boolean> {
  state.personal.busy = true;
  try {
    await bridge.personalFiles.renameDir(dirId, name);
    state.personal.error = null;
    await refreshPersonalAfterMutation();
    return true;
  } catch (error) {
    return failPersonal(error);
  } finally {
    state.personal.busy = false;
  }
}

export async function movePersonalDir(dirId: string, parentId: string | null): Promise<boolean> {
  state.personal.busy = true;
  try {
    await bridge.personalFiles.moveDir(dirId, parentId);
    state.personal.error = null;
    await refreshPersonalAfterMutation();
    return true;
  } catch (error) {
    return failPersonal(error);
  } finally {
    state.personal.busy = false;
  }
}

export async function deletePersonalDir(dirId: string, recursive: boolean): Promise<boolean> {
  state.personal.busy = true;
  try {
    const current = state.personal.currentDirId;
    let currentRemoved = current !== null && current === dirId;
    if (current !== null && !currentRemoved) {
      let cursor: string | null = current;
      let guard = 0;
      while (cursor !== null && guard < 1000) {
        if (cursor === dirId) {
          currentRemoved = true;
          break;
        }
        cursor = state.personal.dirs.find((item) => item.id === cursor)?.parentId ?? null;
        guard += 1;
      }
    }
    await bridge.personalFiles.deleteDir(dirId, recursive);
    state.personal.error = null;
    if (currentRemoved) {
      state.personal.currentDirId = null;
      resetPersonalPreviewState();
    }
    await refreshPersonalAfterMutation();
    return true;
  } catch (error) {
    return failPersonal(error);
  } finally {
    state.personal.busy = false;
  }
}

export async function uploadPersonalFiles(dirId?: string | null): Promise<boolean> {
  const target = dirId === undefined ? state.personal.currentDirId : dirId;
  try {
    const picked = await bridge.system.pickFiles();
    if (picked.length === 0) return false;
    const paths = picked
      .map((file) => (typeof file.path === 'string' ? file.path.trim() : ''))
      .filter((path) => path !== '');
    if (paths.length === 0) return false;
    return uploadPersonalPaths(paths, target);
  } catch (error) {
    return failPersonal(error);
  }
}

export async function uploadPersonalPaths(
  paths: string[],
  dirId?: string | null,
): Promise<boolean> {
  const target = dirId === undefined ? state.personal.currentDirId : dirId;
  if (paths.length === 0) return false;
  state.personal.busy = true;
  try {
    const created = await bridge.personalFiles.uploadFiles(target, paths);
    state.personal.error = null;
    pushToast(t('已上传 {count} 个文件', { count: created.length }), 'success');
    await refreshPersonalAfterMutation();
    return true;
  } catch (error) {
    return failPersonal(error);
  } finally {
    state.personal.busy = false;
  }
}

export async function renamePersonalFile(fileId: string, name: string): Promise<boolean> {
  state.personal.busy = true;
  try {
    await bridge.personalFiles.renameFile(fileId, name);
    state.personal.error = null;
    await refreshPersonalAfterMutation();
    return true;
  } catch (error) {
    return failPersonal(error);
  } finally {
    state.personal.busy = false;
  }
}

export async function movePersonalFile(fileId: string, dirId: string | null): Promise<boolean> {
  state.personal.busy = true;
  try {
    await bridge.personalFiles.moveFile(fileId, dirId);
    state.personal.error = null;
    if (state.personal.previewFileId === fileId) resetPersonalPreviewState();
    await refreshPersonalAfterMutation();
    return true;
  } catch (error) {
    return failPersonal(error);
  } finally {
    state.personal.busy = false;
  }
}

export async function deletePersonalFile(fileId: string): Promise<boolean> {
  state.personal.busy = true;
  try {
    await bridge.personalFiles.deleteFile(fileId);
    state.personal.error = null;
    if (state.personal.previewFileId === fileId) resetPersonalPreviewState();
    await refreshPersonalAfterMutation();
    return true;
  } catch (error) {
    return failPersonal(error);
  } finally {
    state.personal.busy = false;
  }
}

export async function openPersonalPreview(fileId: string): Promise<void> {
  const seq = ++personalPreviewSeq;
  state.personal.previewFileId = fileId;
  state.personal.preview = null;
  state.personal.previewError = null;
  state.personal.previewLoading = true;
  try {
    const preview = await bridge.personalFiles.previewFile(fileId);
    if (seq !== personalPreviewSeq || state.personal.previewFileId !== fileId) return;
    state.personal.preview = preview;
  } catch (error) {
    if (seq !== personalPreviewSeq || state.personal.previewFileId !== fileId) return;
    state.personal.previewError = parseAppError(error);
  } finally {
    if (seq === personalPreviewSeq && state.personal.previewFileId === fileId) {
      state.personal.previewLoading = false;
    }
  }
}

export function closePersonalPreview(): void {
  resetPersonalPreviewState();
}

/* ------------------------------------------------------------------ */
/* 聊天附件转存到个人文件                                               */
/* ------------------------------------------------------------------ */

export function openSaveToPersonal(transferId: string, label: string): void {
  state.saveToPersonal = { transferId, label, busy: false, error: '' };
  if (state.personal.dirs.length === 0) void loadPersonalDirs();
}

export function closeSaveToPersonal(): void {
  state.saveToPersonal = null;
}

export async function confirmSaveToPersonal(dirId: string | null): Promise<boolean> {
  const current = state.saveToPersonal;
  if (current === null || current.busy) return false;
  current.busy = true;
  current.error = '';
  try {
    await bridge.personalFiles.importAttachment(current.transferId, dirId);
    pushToast(t('已转存到个人文件'), 'success');
    if (state.saveToPersonal === current) state.saveToPersonal = null;
    await refreshPersonalAfterMutation();
    return true;
  } catch (error) {
    const parsed = parseAppError(error);
    if (state.saveToPersonal === current) {
      current.busy = false;
      current.error = parsed.message;
    }
    return false;
  }
}

/* ------------------------------------------------------------------ */
/* 会话内搜索（需求 2）                                                 */
/* ------------------------------------------------------------------ */

export function openChatSearch(): void {
  if (state.activeChannelId === null) return;
  chatSearchSeq += 1;
  state.chatSearch = { open: true, query: '', hits: [], busy: false, ran: false };
}

export function closeChatSearch(): void {
  resetChatSearchState();
}

export async function searchChatConversation(query: string): Promise<void> {
  const channelId = state.activeChannelId;
  if (channelId === null) return;
  const peerId = state.activePeerId;
  state.chatSearch.query = query;
  const keyword = query.trim();
  if (keyword === '') {
    chatSearchSeq += 1;
    state.chatSearch.hits = [];
    state.chatSearch.busy = false;
    state.chatSearch.ran = false;
    return;
  }
  const seq = ++chatSearchSeq;
  state.chatSearch.busy = true;
  try {
    const hits = await bridge.messages.searchInConversation(channelId, peerId, keyword, 50);
    if (seq !== chatSearchSeq) return;
    if (state.activeChannelId !== channelId || state.activePeerId !== peerId) return;
    state.chatSearch.hits = hits;
    state.chatSearch.ran = true;
  } catch (error) {
    if (seq !== chatSearchSeq) return;
    handleError(error);
    state.chatSearch.hits = [];
    state.chatSearch.ran = true;
  } finally {
    if (seq === chatSearchSeq) state.chatSearch.busy = false;
  }
}

export function selectChatSearchHit(hit: MessageHit): void {
  const messageId = hit.message.id;
  closeChatSearch();
  state.highlightMessageId = messageId;
  window.setTimeout(() => {
    if (state.highlightMessageId === messageId) state.highlightMessageId = null;
  }, 1600);
}

/* ------------------------------------------------------------------ */
/* 全量聊天附件（需求 4）                                               */
/* ------------------------------------------------------------------ */

export async function loadAllAttachments(force = false): Promise<void> {
  if (!force && state.allAttachments.loaded) return;
  state.allAttachments.loading = true;
  state.allAttachments.error = null;
  try {
    const items = await bridge.transfers.allAttachments();
    state.allAttachments.items = items;
    state.allAttachments.loaded = true;
  } catch (error) {
    state.allAttachments.error = handleError(error);
  } finally {
    state.allAttachments.loading = false;
  }
}

export async function locateAttachment(item: GlobalAttachment): Promise<void> {
  if (item.peerId !== null && item.peerId !== '') {
    await openDirectConversation(item.channelId, item.peerId);
  } else {
    await selectChannel(item.channelId);
  }
  if (item.messageId !== '') {
    const messageId = item.messageId;
    state.highlightMessageId = messageId;
    window.setTimeout(() => {
      if (state.highlightMessageId === messageId) state.highlightMessageId = null;
    }, 1600);
  }
}

/* ------------------------------------------------------------------ */
/* 全局搜索                                                            */
/* ------------------------------------------------------------------ */

let searchSeq = 0;

export async function searchMessages(query: string): Promise<void> {
  state.search.query = query;
  const keyword = query.trim();
  if (keyword === '') {
    state.search = { query, hits: [], busy: false, ran: false };
    return;
  }
  const seq = ++searchSeq;
  state.search.busy = true;
  try {
    const hits = await bridge.messages.search(keyword, 50);
    if (seq !== searchSeq) return;
    state.search.hits = hits;
    state.search.ran = true;
  } catch (error) {
    if (seq !== searchSeq) return;
    handleError(error);
    state.search.hits = [];
  } finally {
    if (seq === searchSeq) state.search.busy = false;
  }
}

export async function openSearchHit(hit: MessageHit): Promise<void> {
  const message = hit.message;
  const peerId = hit.peerId ?? peerOfMessage(message);
  if (peerId !== null && peerId !== '') {
    await openDirectConversation(message.channelId, peerId);
    state.highlightMessageId = message.id;
    window.setTimeout(() => {
      if (state.highlightMessageId === message.id) state.highlightMessageId = null;
    }, 1600);
    return;
  }
  await revealMessage(message.channelId, message.id);
}

/** 通知点击/搜索结果定位：切换信道并高亮消息 1.6s。 */
export async function revealMessage(channelId: string, messageId: string): Promise<void> {
  await selectChannel(channelId);
  state.highlightMessageId = messageId;
  window.setTimeout(() => {
    if (state.highlightMessageId === messageId) state.highlightMessageId = null;
  }, 1600);
}

/** 应用内通知 Toast 点击：切换到对应信道/单聊并高亮目标消息。 */
export async function openNotificationTarget(
  channelId: string,
  peerId: string | null = null,
  messageId: string | null = null,
): Promise<void> {
  if (state.vault.state !== 'unlocked') return;
  if (!state.channels.some((item) => item.id === channelId)) return;
  let targetPeer = peerId !== null && peerId !== '' ? peerId : null;
  if (targetPeer === null && messageId !== null && messageId !== '') {
    const message = findMessageById(messageId);
    if (message && message.kind === 12) targetPeer = peerOfMessage(message);
  }
  if (targetPeer !== null) {
    await openDirectConversation(channelId, targetPeer);
  } else {
    await selectChannel(channelId);
  }
  state.activeView = 'messages';
  if (messageId !== null && messageId !== '') {
    state.highlightMessageId = messageId;
    window.setTimeout(() => {
      if (state.highlightMessageId === messageId) state.highlightMessageId = null;
    }, 1600);
  }
}

export function clearSearch(): void {
  state.search = { query: '', hits: [], busy: false, ran: false };
}

/* ------------------------------------------------------------------ */
/* 设置 / 偏好 / 剪贴板                                                 */
/* ------------------------------------------------------------------ */

/** 读取通知总开关（旧宿主未提供该能力时保持默认开启）。 */
async function loadNotificationSettings(): Promise<void> {
  try {
    const settings = await bridge.system.notifications();
    state.notificationsEnabled = settings.enabled !== false;
  } catch {
    state.notificationsEnabled = true;
  }
}

/** 切换新消息通知总开关（提示音与系统通知共用；静音信道与锁定态始终不提示）。 */
export async function setNotificationsEnabled(enabled: boolean): Promise<void> {
  try {
    const settings = await bridge.system.setNotificationsEnabled(enabled);
    state.notificationsEnabled = settings.enabled !== false;
    pushToast(
      state.notificationsEnabled ? t('已开启新消息通知') : t('已关闭新消息通知'),
      'success',
    );
  } catch (error) {
    handleError(error);
  }
}

export async function changeLanguage(next: Language): Promise<void> {
  try {
    const result = await bridge.system.setLanguage(next);
    setLanguage(result.language === 'en' ? 'en' : 'zh-CN');
    pushToast(t('语言修改后立即生效，并会在下次启动时保持。'), 'success');
  } catch (error) {
    handleError(error);
  }
}

export async function setAutoLock(minutes: AutoLockMinutes): Promise<void> {
  try {
    state.vault = await bridge.vault.setAutoLock(minutes);
  } catch (error) {
    handleError(error);
  }
}

/** 改密：成功返回 null，失败返回归一化错误供设置页就地展示。 */
export async function changePassword(
  oldPassword: string,
  newPassword: string,
): Promise<AppError | null> {
  try {
    await bridge.vault.changePassword(oldPassword, newPassword);
    pushToast(t('密码已修改'), 'success');
    return null;
  } catch (error) {
    return handleError(error);
  }
}

/** 导出加密备份（.crybak）：先弹原生保存框选择目标路径，再调用内核导出（需解锁态）。 */
export async function exportBackup(): Promise<void> {
  if (state.vault.state !== 'unlocked') {
    pushToast(t('请先解锁保险库再导出备份'), 'warning');
    return;
  }
  try {
    const d = new Date();
    const pad = (n: number): string => String(n).padStart(2, '0');
    const stamp = `${d.getFullYear()}${pad(d.getMonth() + 1)}${pad(d.getDate())}-${pad(d.getHours())}${pad(d.getMinutes())}`;
    const destPath = await bridge.system.pickSaveFile(`归墟备份-${stamp}.crybak`);
    if (destPath === null || destPath.trim() === '') return;
    const info = await bridge.vault.exportBackup(destPath);
    pushToast(t('备份已导出：{path}（{size}）', { path: info.path, size: formatBytes(info.sizeBytes) }), 'success');
  } catch (error) {
    handleError(error);
  }
}

const UI_PREFERENCES_KEY = 'cryhub.uiPreferences';

function loadUiPreferences(): Partial<UiPreferences> {
  try {
    if (typeof localStorage === 'undefined') return {};
    const raw = localStorage.getItem(UI_PREFERENCES_KEY);
    if (!raw) return {};
    const parsed = JSON.parse(raw) as Record<string, unknown>;
    const out: Partial<UiPreferences> = {};
    if (typeof parsed.theme === 'string') out.theme = normalizeThemeMode(parsed.theme);
    if (parsed.fontScale === 'small' || parsed.fontScale === 'normal' || parsed.fontScale === 'large') {
      out.fontScale = parsed.fontScale;
    }
    if (typeof parsed.motion === 'boolean') out.motion = parsed.motion;
    if (typeof parsed.clipboardClear === 'boolean') out.clipboardClear = parsed.clipboardClear;
    if (typeof parsed.soundEnabled === 'boolean') out.soundEnabled = parsed.soundEnabled;
    if (typeof parsed.soundId === 'string') out.soundId = normalizeNotificationSound(parsed.soundId);
    return out;
  } catch {
    return {};
  }
}

function persistUiPreferences(preferences: UiPreferences): void {
  try {
    if (typeof localStorage === 'undefined') return;
    localStorage.setItem(UI_PREFERENCES_KEY, JSON.stringify(preferences));
  } catch {
    // 偏好持久化失败不影响当前会话
  }
}

export function updatePreferences(patch: Partial<UiPreferences>): void {
  const next = { ...state.preferences, ...patch };
  next.theme = normalizeThemeMode(next.theme);
  state.preferences = next;
  applyPreferences(state.preferences);
  persistUiPreferences(state.preferences);
}

/** 截屏防护开关：平台不支持时后端返回 supported=false/enabled=false，不抛错（docs/09 §2）。 */
export async function setScreenshotProtectionEnabled(enabled: boolean): Promise<void> {
  try {
    state.screenshot = await bridge.system.setScreenshotProtection(enabled);
    if (!state.screenshot.supported) pushToast(t('当前平台不支持'), 'warning');
  } catch (error) {
    handleError(error);
  }
}

/** 2.6：检查 Gitee 最新发版；manual=true 时用 Toast 反馈检查结果。 */
export async function checkForUpdate(manual = false): Promise<void> {
  if (state.update.checking) return;
  state.update.checking = true;
  state.update.error = null;
  try {
    const info = await bridge.system.checkUpdate();
    state.update.info = info;
    state.update.checked = true;
    if (manual) {
      if (info.hasUpdate) {
        pushToast(t('发现新版本 {version}', { version: info.latestVersion }), 'info', 3000);
      } else {
        pushToast(t('已是最新版本 {version}', { version: info.currentVersion }), 'success');
      }
    }
  } catch (error) {
    const failure = parseAppError(error);
    state.update.error = failure;
    if (manual) pushToast(t(failure.message), 'danger', 4000);
  } finally {
    state.update.checking = false;
  }
}

/** 2.6：下载最新安装包并启动安装；成功后客户端会退出并由安装程序重启。 */
export async function startUpdateDownload(): Promise<void> {
  const info = state.update.info;
  if (info === null || !info.hasUpdate || state.update.downloading) return;
  if (!info.canInstall) {
    pushToast(t('该版本暂未提供 Windows 安装包'), 'warning');
    return;
  }
  state.update.downloading = true;
  state.update.error = null;
  state.update.progress = {
    phase: 'downloading',
    downloaded: 0,
    total: info.assetSize,
    percent: 0,
  };
  try {
    await bridge.system.downloadUpdate();
    pushToast(t('更新已下载，正在启动安装程序…'), 'success', 4000);
  } catch (error) {
    const failure = parseAppError(error);
    state.update.error = failure;
    pushToast(t(failure.message), 'danger', 4000);
  } finally {
    state.update.downloading = false;
  }
}

/** 2.7：读取密文调试开关（默认关闭）。 */
async function loadDebugCiphertext(): Promise<void> {
  try {
    const result = await bridge.system.debugCiphertext();
    state.debugCiphertext = result.enabled === true;
  } catch {
    state.debugCiphertext = false;
  }
  if (!state.debugCiphertext) state.debugMessages = {};
}

/** 2.7：切换密文调试开关；关闭时清空已显示的密文记录。 */
export async function setDebugCiphertextEnabled(enabled: boolean): Promise<void> {
  try {
    const result = await bridge.system.setDebugCiphertext(enabled);
    state.debugCiphertext = result.enabled === true;
    if (!state.debugCiphertext) state.debugMessages = {};
    pushToast(
      state.debugCiphertext ? t('已开启密文调试') : t('已关闭密文调试'),
      'success',
    );
  } catch (error) {
    handleError(error);
  }
}

const GUIXU_SCENE_KEY = 'cryhub.guixuScene';
const GUIXU_SCENES = ['/bg/pc1.webp', '/bg/pc2.webp', '/bg/pc3.webp', '/bg/pc4.webp', '/bg/pc5.webp'] as const;

/** 归墟秘境皮肤主界面背景：从 pc1-5 随机取一张，并在本次会话内保持稳定。 */
function pickGuixuScene(): string {
  try {
    if (typeof sessionStorage !== 'undefined') {
      const cached = sessionStorage.getItem(GUIXU_SCENE_KEY);
      if (cached !== null && (GUIXU_SCENES as readonly string[]).includes(cached)) return cached;
      const scene = GUIXU_SCENES[Math.floor(Math.random() * GUIXU_SCENES.length)];
      sessionStorage.setItem(GUIXU_SCENE_KEY, scene);
      return scene;
    }
  } catch {
    // 存储不可用时退回纯随机，不影响主题应用
  }
  return GUIXU_SCENES[Math.floor(Math.random() * GUIXU_SCENES.length)];
}

export function applyPreferences(preferences: UiPreferences): void {
  const root = document.documentElement;
  const theme = normalizeThemeMode(preferences.theme);
  root.dataset.theme = theme;
  root.dataset.font = preferences.fontScale;
  root.dataset.motion = preferences.motion ? 'on' : 'off';
  // 归墟秘境：仅在该皮肤下注入低透明度场景背景变量，其余主题移除。
  if (theme === 'guixu') {
    root.style.setProperty('--gui-scene', `url("${pickGuixuScene()}")`);
  } else {
    root.style.removeProperty('--gui-scene');
  }
}

export async function copyText(text: string, kind: CopyKind = 'normal'): Promise<void> {
  const sensitive = kind === 'sensitive';
  // 契约：剪贴板写入/定时清除/撤销一律走 bridge.system（docs/09 §2），普通项可在设置里关闭自动清除。
  const autoClear = sensitive || state.preferences.clipboardClear;
  try {
    state.clipboard = await bridge.system.clipboardCopy(text, sensitive);
    if (!autoClear) {
      state.clipboard = await bridge.system.clipboardCancel();
      pushToast(t('已复制'), 'success');
      return;
    }
    pushToast(sensitive ? t('已复制，60s 后清除') : t('已复制，30s 后清除'), 'success');
  } catch (error) {
    handleError(error);
  }
}

/** 撤销本次剪贴板自动清除（docs/06 §9 倒计时条）。 */
export async function cancelClipboardClear(): Promise<void> {
  try {
    state.clipboard = await bridge.system.clipboardCancel();
    pushToast(t('已取消自动清除'), 'info');
  } catch (error) {
    handleError(error);
  }
}

/* ------------------------------------------------------------------ */
/* 面板 / 确认框                                                       */
/* ------------------------------------------------------------------ */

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
