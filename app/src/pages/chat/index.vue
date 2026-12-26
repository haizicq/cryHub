<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue';
import { onHide, onLoad, onShow, onUnload } from '@dcloudio/uni-app';
import '@/styles/index.css';
import { getBridge, type Channel, type Message, type PickedFile, type Transfer, type UploadFileInput } from '@/api';
import { t } from '@/i18n';
import {
  conversationKey,
  useChannelStore,
  useChatStore,
  useFailedStore,
  useNotifyStore,
  usePersonalStore,
  useRelayStore,
  useSettingsStore,
  useToastStore,
  useTransferStore,
  useVaultStore,
} from '@/stores';
import { classifyPreview } from '@/utils/preview';
import { createImageThumbnail } from '@/utils/imageThumbnail';
import ActionSheet from '@/components/ui/ActionSheet.vue';
import AppNav from '@/components/ui/AppNav.vue';
import EmptyState from '@/components/ui/EmptyState.vue';
import TabBar from '@/components/ui/TabBar.vue';
import ToastHost from '@/components/ui/ToastHost.vue';
import UiIcon from '@/components/ui/UiIcon.vue';
import ConfirmDialog from '@/components/ui/ConfirmDialog.vue';
import { navigateBackOr, pageStackDepth, useBackPress } from '@/components/ui/useBackPress';
import { useVaultGuard } from '@/components/ui/useVaultGuard';
import {
  avatarGradient,
  fileKindIcon,
  formatBytes,
  formatUnread,
  initialOf,
  memberStatusText,
  previewBlockedReason,
  shortId,
  uiLabel,
} from '@/components/ui/labels';
import { copyText } from '@/components/ui/clipboard';
import {
  clearImagePreviewCache,
  loadImagePreview,
  pendingImageDataUrl,
} from '@/components/ui/imageCache';
import Composer from '@/components/Composer.vue';
import FolderPickerSheet from '@/components/FolderPickerSheet.vue';
import ImageThumb from '@/components/ImageThumb.vue';
import ImageViewer from '@/components/ImageViewer.vue';
import MemberPanel from '@/components/MemberPanel.vue';
import MessageList from '@/components/MessageList.vue';
import FailedBell from '@/components/FailedBell.vue';
import FilePickerSheet from '@/components/FilePickerSheet.vue';

useVaultGuard();

const vault = useVaultStore();
const channels = useChannelStore();
const chat = useChatStore();
const failedStore = useFailedStore();
const transfersStore = useTransferStore();
const personal = usePersonalStore();
const relay = useRelayStore();
const toast = useToastStore();
const notify = useNotifyStore();
const settings = useSettingsStore();

const channelId = ref('');
const peerId = ref<string | null>(null);
const locateMessageId = ref('');
const draft = ref('');
/** 阅后即焚秒数：0=关闭；开启默认 5，范围 1..30；切会话/锁定时归 0。 */
const ephemeralSec = ref(0);
/** 图片放大查看器（仅使用 previewContent 的 dataUrl）。 */
const imageViewer = ref<{ src: string; name: string; loading?: boolean; transferId?: string } | null>(null);
const error = ref('');
const loaded = ref(false);
/** 是否已进入具体会话（群聊或单聊）；false 时展示信道群聊 + 成员列表供选择。 */
const conversationChosen = ref(false);
const cameFromPicker = ref(false);
const loadingMore = ref(false);
const memberPanelVisible = ref(false);
const folderPickerVisible = ref(false);
const filePickerVisible = ref(false);
const folderTransferId = ref('');
const messageMenuVisible = ref(false);
const menuMessage = ref<Message | null>(null);
const retryTarget = ref<Message | null>(null);
const retryBusy = ref(false);
const networkSheetVisible = ref(false);
const channelSheetVisible = ref(false);
const lastReadId = ref('');
/** 聊天页是否处于前台可见（onShow 后、onHide/onUnload 前）。 */
const pageVisible = ref(true);
let locateTimer: ReturnType<typeof setTimeout> | null = null;
let markReadInFlight = false;
let lastReadAt = 0;

const convKey = computed(() => conversationKey(channelId.value, peerId.value));
const isDirect = computed(() => !!peerId.value);
const channel = computed(() => channels.channels.find((c) => c.id === channelId.value) ?? null);
const members = computed(() => channels.membersByChannel[channelId.value] ?? []);
const otherMembers = computed(() => members.value.filter((m) => !m.isSelf));
const pickerVisible = computed(() => !!channel.value && !conversationChosen.value);
const peerMember = computed(() => (peerId.value ? members.value.find((m) => m.id === peerId.value) ?? null : null));
const selfMember = computed(() => members.value.find((m) => m.isSelf) ?? null);
/** 水印展示名：当前信道有效昵称（成员 displayName）→ 全局昵称 → shortId。 */
const selfDisplayName = computed(() => {
  const m = selfMember.value;
  const name = m?.displayName || settings.nickname || (m?.id ? shortId(m.id, 4) : '');
  return name || uiLabel('我', 'Me');
});
const watermarkVisible = computed(() => {
  const ch = channel.value;
  return !!ch && ch.watermarkEnabled !== false;
});
const watermarkText = computed(() => {
  const code = (channel.value?.watermarkCode ?? '').trim();
  return code ? `${selfDisplayName.value} · ${code}` : selfDisplayName.value;
});
/** 当前会话未读：群聊看信道 unread，单聊只看该成员 unread。 */
const currentUnread = computed(() => {
  if (!channelId.value) return 0;
  if (isDirect.value) return peerMember.value?.unread ?? 0;
  return channel.value?.unread ?? 0;
});
const peerName = computed(
  () => peerMember.value?.displayName ?? (peerId.value ? shortId(peerId.value, 4) : ''),
);
const peerStatus = computed(() => (peerMember.value ? memberStatusText(peerMember.value.status) : ''));
const selfChat = computed(() => isDirect.value && !!selfMember.value && peerId.value === selfMember.value.id);
const peerOffline = computed(
  () => isDirect.value && !selfChat.value && !!peerMember.value && peerMember.value.status !== 'online',
);
const messages = computed<Message[]>(() => chat.messagesByConversation[convKey.value] ?? []);
const transfers = computed<Transfer[]>(() => transfersStore.transfersByChannel[channelId.value.toUpperCase()] ?? []);
const hasMore = computed(() => !!chat.hasMore[convKey.value]);
const historyLoading = computed(() => !!chat.loading[convKey.value]);
const replyToId = computed(() => chat.replyTo[convKey.value] ?? null);
const replyMessage = computed(() => messages.value.find((m) => m.id === replyToId.value) ?? null);
const pending = computed(() => transfersStore.pendingAttachments);
const pendingEntries = computed(() =>
  pending.value.map((file) => {
    const cls = classifyPreview(file.name, file.size);
    const isImage = cls.kind === 'image' && cls.previewable;
    return {
      file,
      isImage,
      thumbSrc: isImage ? pendingImageDataUrl(file.name, file.mime, file.bytes) : null,
      icon: fileKindIcon(cls.kind),
    };
  }),
);
const relayConnected = computed(() => relay.connected);
const activeNetworkName = computed(
  () => relay.activeNetwork?.name || relay.relayState.networkName || '',
);
const switchableChannels = computed<Channel[]>(() =>
  channels.sortedChannels.filter((c) => !c.archived),
);

function channelUnreadTotal(ch: Channel): number {
  return Math.max(0, ch.unread ?? 0) + Math.max(0, ch.dmUnread ?? 0);
}

const activeNetworkIdSafe = computed(
  () => relay.activeNetworkId || relay.activeNetwork?.id || channel.value?.networkId || '',
);
const otherChannelUnreadTotal = computed(() =>
  channels.channels
    .filter((ch) => ch.networkId === activeNetworkIdSafe.value && ch.id !== channelId.value)
    .reduce((sum, ch) => sum + channelUnreadTotal(ch), 0),
);
const otherNetworkUnreadTotal = computed(() =>
  channels.channels
    .filter((ch) => ch.networkId !== activeNetworkIdSafe.value)
    .reduce((sum, ch) => sum + channelUnreadTotal(ch), 0),
);
function networkUnreadTotal(netId: string): number {
  if (netId === activeNetworkIdSafe.value) return 0;
  return channels.channels.filter((ch) => ch.networkId === netId).reduce((sum, ch) => sum + channelUnreadTotal(ch), 0);
}
function channelBadge(ch: Channel): string {
  return ch.id === channelId.value ? '' : formatUnread(channelUnreadTotal(ch));
}
const networkActions = computed(() => {
  const actions: Array<{ key: string; label: string; icon?: string; badge?: string; disabled?: boolean }> = relay.networks.map(
    (net) => ({
      key: `net:${net.id}`,
      label: `${net.name}${net.id === relay.activeNetworkId ? uiLabel('（当前）', ' (current)') : ''}`,
      icon: 'wifi',
      badge: formatUnread(networkUnreadTotal(net.id)),
      disabled: relay.switching,
    }),
  );
  actions.push({
    key: 'manage',
    label: uiLabel('管理连接与信道', 'Manage connections & channels'),
    icon: 'settings',
  });
  return actions;
});
const channelActions = computed(() => {
  const actions: Array<{ key: string; label: string; icon?: string; badge?: string; disabled?: boolean }> = switchableChannels.value.map(
    (ch) => ({
      key: `ch:${ch.id}`,
      label: `${ch.name}${ch.id === channelId.value ? uiLabel('（当前）', ' (current)') : ''}`,
      icon: 'message',
      badge: channelBadge(ch),
    }),
  );
  actions.push({
    key: 'manage',
    label: uiLabel('管理连接与信道', 'Manage connections & channels'),
    icon: 'settings',
  });
  return actions;
});
const emptyTitle = computed(() => {
  if (error.value) return error.value;
  if (!loaded.value) return t('common.loading');
  if (channels.channels.length === 0) return uiLabel('还没有信道', 'No channels yet');
  return t('chat.noChannel');
});
const emptyDesc = computed(() => {
  if (error.value) return '';
  if (channels.channels.length === 0) {
    return uiLabel('到「连接」页新建或加入信道', 'Create or join a channel on Connect');
  }
  return uiLabel('信道未选择或已离开', 'Channel not selected or left');
});
const title = computed(() => {
  if (pickerVisible.value) return channel.value?.name || uiLabel('聊天', 'Chat');
  if (isDirect.value) return peerName.value || uiLabel('单聊', 'Direct chat');
  return channel.value?.name ?? uiLabel('会话', 'Chat');
});
const subtitle = computed(() => {
  if (pickerVisible.value) return uiLabel('选择群聊或成员', 'Choose group or member');
  if (isDirect.value) {
    return `${t('chat.direct')}${peerMember.value ? ` · ${peerStatus.value}` : ''}`;
  }
  const total = channel.value?.memberCount ?? members.value.length;
  const online = channel.value?.onlineCount ?? members.value.filter((m) => m.status === 'online').length;
  return `${t('chat.group')} · ${total} ${uiLabel('成员', 'members')} · ${online} ${t('connect.online')}`;
});
const replyLabel = computed(() => {
  const m = replyMessage.value;
  if (!m) return replyToId.value ? uiLabel('引用消息', 'Quoted message') : '';
  if (m.recalled || m.state === 'recalled') return `${m.senderName}: ${t('chat.recalled')}`;
  if (m.burnState === 'burned' || (m.text === null && (m.ttlSec ?? 0) > 0)) {
    return `${m.senderName}: ${uiLabel('已销毁', 'Burned')}`;
  }
  if (m.file) return `${m.senderName}: [${uiLabel('文件', 'File')}] ${m.file.name}`;
  const text = m.text ?? '';
  return `${m.senderName}: ${text.length > 36 ? `${text.slice(0, 36)}…` : text}`;
});
const composerDisabled = computed(() => {
  if (!channel.value && loaded.value) return true;
  if (isDirect.value) return selfChat.value;
  return false;
});
const composerPlaceholder = computed(() => {
  if (isDirect.value) {
    if (selfChat.value) return t('chat.selfChatTip');
    return uiLabel(`发送给 ${peerName.value}…`, `Message ${peerName.value}…`);
  }
  return t('chat.placeholder');
});

const menuActions = computed(() => {
  const m = menuMessage.value;
  if (!m) return [];
  const recalled = m.recalled || m.state === 'recalled';
  const burnState = m.burnState ?? 'none';
  if (burnState === 'burned') return [];
  const counting = burnState === 'counting';
  const actions: Array<{ key: string; label: string; icon?: string; danger?: boolean }> = [];
  if (!recalled) {
    if (!counting) actions.push({ key: 'reply', label: t('chat.reply'), icon: 'message' });
    if (!counting && m.text) actions.push({ key: 'copy', label: t('common.copy'), icon: 'copy' });
  }
  if (m.mine && !recalled && !counting) actions.push({ key: 'recall', label: t('chat.recall'), icon: 'trash', danger: true });
  if (m.file && !recalled) {
    const tr = transferFor(m);
    const state = tr?.state ?? 'done';
    if (state === 'done') {
      actions.push({ key: 'preview', label: t('attachments.preview'), icon: 'eye' });
      actions.push({ key: 'forward', label: t('attachments.forward'), icon: 'arrow-right' });
      actions.push({ key: 'savePersonal', label: t('attachments.savePersonal'), icon: 'folder' });
      actions.push({ key: 'saveAs', label: t('attachments.saveAs'), icon: 'download' });
    }
    const dir = tr?.direction ?? (m.mine ? 'out' : 'in');
    if (dir === 'in' && ['queued', 'offering', 'paused', 'failed'].includes(state)) {
      actions.push({
        key: 'accept',
        label: ['paused', 'failed'].includes(state) ? uiLabel('重试', 'Retry') : t('attachments.accept'),
        icon: 'check',
      });
      actions.push({ key: 'reject', label: t('attachments.reject'), icon: 'close', danger: true });
    }
    if (!['done', 'canceled'].includes(state)) {
      actions.push({ key: 'cancel', label: t('attachments.cancel'), icon: 'close', danger: true });
    }
  }
  return actions;
});

/** 订阅 message:burned：把对应消息标记为已销毁（正文清空、不再允许复制/转发/回复/撤回）。 */
function applyBurnedEvent(payload: { channelId: string; messageId: string; peerId: string | null }): void {
  const prefix = `${payload.channelId.toUpperCase()}:`;
  let changed = false;
  const nextMap: Record<string, Message[]> = { ...chat.messagesByConversation };
  for (const [key, list] of Object.entries(nextMap)) {
    if (!key.startsWith(prefix)) continue;
    const idx = list.findIndex((m) => m.id === payload.messageId);
    if (idx < 0) continue;
    const next = [...list];
    next[idx] = { ...next[idx]!, text: null, burnState: 'burned', burnAt: null };
    nextMap[key] = next;
    changed = true;
  }
  if (changed) chat.messagesByConversation = nextMap;
  for (const [key, rid] of Object.entries(chat.replyTo)) {
    if (rid === payload.messageId) chat.replyTo[key] = null;
  }
  if (menuMessage.value && menuMessage.value.id === payload.messageId) {
    menuMessage.value = null;
    messageMenuVisible.value = false;
  }
}

let detachBurned: (() => void) | null = null;
try {
  detachBurned = getBridge().events.on('message:burned', applyBurnedEvent);
} catch {
  detachBurned = null;
}
function detachBurnedEvents(): void {
  if (detachBurned) {
    detachBurned();
    detachBurned = null;
  }
}

// 切换信道/单聊会话/锁定/切换空间：重置阅后即焚与查看器，清空缩略图缓存。
watch([channelId, peerId, conversationChosen], () => {
  ephemeralSec.value = 0;
  imageViewer.value = null;
  clearImagePreviewCache();
});

// 大图传输完成后：自动将预览中的缩略图换成清晰大图并取消加载中标记。
watch(transfers, (list) => {
  const viewer = imageViewer.value;
  if (!viewer?.transferId || !viewer.loading) return;
  const tr = list.find((item) => item.id === viewer.transferId);
  if (!tr) return;
  if (tr.state === 'failed' || tr.state === 'canceled') {
    imageViewer.value = { ...viewer, loading: false, transferId: undefined };
    return;
  }
  if (tr.state !== 'done') return;
  const transferId = viewer.transferId;
  void loadImagePreview(transferId).then((dataUrl) => {
    const current = imageViewer.value;
    if (!current || current.transferId !== transferId) return;
    imageViewer.value = dataUrl
      ? { ...current, src: dataUrl, loading: false, transferId: undefined }
      : { ...current, loading: false, transferId: undefined };
  });
});
watch(
  () => vault.state,
  (state) => {
    if (state !== 'unlocked') {
      ephemeralSec.value = 0;
      imageViewer.value = null;
      clearImagePreviewCache();
    }
  },
);

useBackPress(() => {
  if (imageViewer.value) {
    closeImageViewer();
    return true;
  }
  if (memberPanelVisible.value) {
    memberPanelVisible.value = false;
    return true;
  }
  if (folderPickerVisible.value) {
    folderPickerVisible.value = false;
    return true;
  }
  if (messageMenuVisible.value) {
    messageMenuVisible.value = false;
    return true;
  }
  if (filePickerVisible.value) {
    filePickerVisible.value = false;
    return true;
  }
  if (retryTarget.value) {
    cancelRetry();
    return true;
  }
  // 内层（从搜索/转发/附件页 navigateTo 而来）返回上一层；会话内返回聊天主界面；
  // 只有聊天主界面顶层才允许默认退出。
  if (pageStackDepth() > 1) {
    navigateBackOr('/pages/chat/index');
    return true;
  }
  if (conversationChosen.value) {
    backToPicker();
    return true;
  }
  return false;
});

onLoad(async (query?: Record<string, unknown>) => {
  pageVisible.value = true;
  const st = await vault.init().catch(() => null);
  if (!st || st.state !== 'unlocked') return;
  const requestedId = String(query?.channelId ?? '').toUpperCase();
  const requestedPeer = query?.peerId ? String(query.peerId).toLowerCase() : null;
  locateMessageId.value = query?.messageId ? String(query.messageId) : '';
  // 带 peerId / messageId / group=1 的深链接直接进会话；否则（聊天 Tab、选择连接/信道、邀请导入）先展示群聊 + 成员列表。
  const explicitConversation = !!requestedPeer || !!locateMessageId.value || String(query?.group ?? '') === '1';
  try {
    if (relay.networks.length === 0 || !relay.activeNetworkId) await relay.load();
  } catch {
    // 离线时使用本地缓存
  }
  try {
    if (channels.channels.length === 0) await channels.load();
  } catch {
    // 离线时使用本地缓存
  }
  const targetId = resolveInitialChannel(requestedId);
  if (!targetId) {
    peerId.value = null;
    syncVisibleConversation();
    loaded.value = true;
    return;
  }
  channelId.value = targetId;
  channels.setActiveChannel(channelId.value);
  if (!explicitConversation) {
    peerId.value = null;
    conversationChosen.value = false;
    cameFromPicker.value = false;
    syncVisibleConversation();
    await reloadMembers();
    try {
      await transfersStore.load(channelId.value);
    } catch {
      // 忽略传输列表加载失败
    }
    loaded.value = true;
    return;
  }
  conversationChosen.value = true;
  cameFromPicker.value = false;
  await loadConversation(requestedPeer);
});

/** 加载指定会话（peer=null 为信道群聊，非空为单聊）的历史、成员与待发草稿。 */
/** 当前可见会话判定：应用前台可见 + 聊天页可见 + 已进入对应会话。 */
function isConversationVisible(): boolean {
  if (!channelId.value || !conversationChosen.value || !pageVisible.value) return false;
  return notify.isConversationVisible(channelId.value, peerId.value);
}

/** 同步通知层“当前可见会话”状态（用于免打扰 + 角标/通知校正）。 */
function syncVisibleConversation(): void {
  const visible = pageVisible.value && conversationChosen.value && !!channelId.value;
  notify.setChatConversation(visible, channelId.value || null, visible ? peerId.value : null);
}

async function loadConversation(peer: string | null): Promise<void> {
  peerId.value = peer;
  error.value = '';
  channels.setActiveChannel(channelId.value);
  chat.setActiveConversation(channelId.value, peer);
  syncVisibleConversation();
  await reloadMembers();
  try {
    await chat.loadHistory(channelId.value, peer, 50);
  } catch (err) {
    const e = err as { code?: string; message?: string };
    error.value = e.message ?? t('error.INTERNAL');
  }
  try {
    await transfersStore.load(channelId.value);
  } catch {
    // 忽略传输列表加载失败
  }
  const savedDraft = chat.drafts[convKey.value] ?? '';
  draft.value = savedDraft;
  loaded.value = true;
  if (locateMessageId.value) await locateMessage(locateMessageId.value);
  syncVisibleConversation();
  await markLatestRead();
}

/** 从会话选择列表点击群聊或成员进入聊天。 */
async function pickConversation(peer: string | null): Promise<void> {
  if (conversationChosen.value && peer === peerId.value) return;
  locateMessageId.value = '';
  cameFromPicker.value = true;
  conversationChosen.value = true;
  await loadConversation(peer);
}

/** 返回信道会话选择列表。 */
function backToPicker(): void {
  conversationChosen.value = false;
  cameFromPicker.value = false;
  peerId.value = null;
  locateMessageId.value = '';
  draft.value = '';
  chat.setActiveConversation(channelId.value, null);
  syncVisibleConversation();
  void reloadMembers();
}

function onNavBack(): void {
  if (conversationChosen.value) {
    backToPicker();
  }
}

onShow(() => {
  pageVisible.value = true;
  syncVisibleConversation();
  if (!loaded.value || vault.state !== 'unlocked') return;
  void refreshAux();
});

onHide(() => {
  // 退到后台/切页：不再视为可见会话，禁止自动 markRead。
  pageVisible.value = false;
  syncVisibleConversation();
});

onUnload(() => {
  pageVisible.value = false;
  syncVisibleConversation();
  if (locateTimer) clearTimeout(locateTimer);
  detachBurnedEvents();
  imageViewer.value = null;
  clearImagePreviewCache();
});

onBeforeUnmount(() => {
  detachBurnedEvents();
  imageViewer.value = null;
  clearImagePreviewCache();
});

async function refreshAux(): Promise<void> {
  await reloadMembers();
  try {
    await transfersStore.load(channelId.value);
  } catch {
    // ignore
  }
  await markLatestRead();
}

async function reloadMembers(): Promise<void> {
  try {
    await channels.loadMembers(channelId.value);
  } catch {
    // 忽略成员列表加载失败
  }
}

function transferFor(message: Message): Transfer | null {
  if (!message.file) return null;
  return transfers.value.find((tr) => tr.id === message.file!.id) ?? null;
}

async function locateMessage(id: string): Promise<void> {
  let found = messages.value.some((m) => m.id === id);
  let rounds = 0;
  while (!found && hasMore.value && rounds < 8) {
    try {
      await chat.loadMore(channelId.value, peerId.value, 50);
    } catch {
      break;
    }
    rounds += 1;
    found = messages.value.some((m) => m.id === id);
  }
  if (!found) {
    locateMessageId.value = '';
    toast.info(uiLabel('该消息不在当前加载的记录中', 'Message is not in the loaded history'));
    return;
  }
  locateMessageId.value = '';
  await Promise.resolve();
  locateMessageId.value = id;
  if (locateTimer) clearTimeout(locateTimer);
  locateTimer = setTimeout(() => {
    if (locateMessageId.value === id) locateMessageId.value = '';
  }, 8000);
}

async function markLatestRead(): Promise<void> {
  if (!channelId.value) return;
  // 仅“当前可见会话”才自动清零；后台/失焦/非聊天页不得清未读。
  if (!isConversationVisible()) return;
  const incoming = [...messages.value]
    .reverse()
    .find(
      (m) =>
        !m.mine &&
        !m.recalled &&
        m.state !== 'recalled' &&
        m.burnState !== 'burned',
    );
  if (!incoming) {
    // 无有效入站消息 id：只做本地清零，绝不用空字符串调用 bridge.markRead。
    channels.clearLocalUnread(channelId.value, peerId.value);
    return;
  }
  if (markReadInFlight) return;
  if (incoming.id === lastReadId.value && currentUnread.value <= 0) return;
  if (incoming.id === lastReadId.value && Date.now() - lastReadAt < 1000) return;
  markReadInFlight = true;
  lastReadId.value = incoming.id;
  lastReadAt = Date.now();
  try {
    await chat.markRead(channelId.value, incoming.id);
  } catch {
    // 已读回执失败不阻塞聊天
  } finally {
    markReadInFlight = false;
  }
}

watch(
  () => messages.value[messages.value.length - 1]?.id,
  async (newId) => {
    if (!newId) return;
    const last = messages.value[messages.value.length - 1];
    if (last?.file && !transfers.value.some((tr) => tr.id === last.file!.id)) {
      try {
        await transfersStore.load(channelId.value);
      } catch {
        // ignore
      }
    }
    await markLatestRead();
  },
);

watch(
  [pageVisible, conversationChosen, channelId, peerId],
  () => {
    syncVisibleConversation();
    if (isConversationVisible()) void markLatestRead();
  },
);

// 应用回到前台可见（document.visibilitychange 由通知层维护）：恢复会话可见性并补一次已读。
watch(
  () => notify.appVisible,
  (visible) => {
    if (visible && pageVisible.value && conversationChosen.value) void markLatestRead();
  },
);

// channel:update 校正：当前可见会话未读被后端回写为 >0 时，用最后一条入站消息 id 再 markRead 一次（带节流）。
watch(currentUnread, (unread) => {
  if (unread > 0) void markLatestRead();
});

async function reloadHistory(): Promise<void> {
  try {
    await chat.loadHistory(channelId.value, peerId.value, 50);
    await transfersStore.load(channelId.value);
  } catch (err) {
    const e = err as { code?: string; message?: string };
    toast.pushError({ code: e.code ?? 'INTERNAL', message: e.message ?? t('error.INTERNAL') });
  }
}

async function onLoadMore(): Promise<void> {
  if (loadingMore.value || !hasMore.value) return;
  loadingMore.value = true;
  try {
    await chat.loadMore(channelId.value, peerId.value, 50);
  } catch (err) {
    const e = err as { code?: string; message?: string };
    toast.pushError({ code: e.code ?? 'INTERNAL', message: e.message ?? t('error.INTERNAL') });
  } finally {
    loadingMore.value = false;
  }
}

function updateDraft(value: string): void {
  draft.value = value;
  chat.setDraft(channelId.value, peerId.value, value);
}

function onToggleEphemeral(on: boolean): void {
  if (on) {
    if (ephemeralSec.value <= 0) ephemeralSec.value = 5;
  } else {
    ephemeralSec.value = 0;
  }
}

function onSetEphemeralSec(sec: number): void {
  if (!Number.isFinite(sec)) return;
  ephemeralSec.value = Math.min(30, Math.max(1, Math.round(sec)));
}

function onPasteImage(file: { name: string; mime: string | null; bytes: Uint8Array }): void {
  transfersStore.addPendingFiles([{ name: file.name, mime: file.mime, bytes: file.bytes }]);
}

function openPendingPreview(entry: { name: string; thumbSrc: string | null }): void {
  if (!entry.thumbSrc) return;
  imageViewer.value = { src: entry.thumbSrc, name: entry.name };
}

function closeImageViewer(): void {
  imageViewer.value = null;
}

async function onSend(text: string): Promise<void> {
  if (chat.sending || composerDisabled.value) return;
  const ttl = ephemeralSec.value;
  try {
    if (ttl > 0 && text.trim() !== '') {
      if (isDirect.value && peerId.value) {
        await chat.sendDirectEphemeral(channelId.value, peerId.value, text, replyToId.value, ttl);
      } else {
        await chat.sendEphemeral(channelId.value, text, replyToId.value, ttl);
      }
    } else if (isDirect.value && peerId.value) {
      await chat.sendDirect(channelId.value, peerId.value, text, replyToId.value);
    } else {
      await chat.send(channelId.value, text, replyToId.value);
    }
    draft.value = '';
  } catch (err) {
    const e = err as { code?: string; message?: string };
    toast.pushError({ code: e.code ?? 'INTERNAL', message: e.message ?? t('error.INTERNAL') });
  }
}

async function onPickImages(): Promise<void> {
  if (composerDisabled.value) {
    toast.info(composerPlaceholder.value);
    return;
  }
  try {
    const files = await getBridge().system.pickImages();
    if (files.length === 0) return;
    // 选择图片后直接发送，不进入待发附件区。
    const ok = await sendPickedDirect(files);
    if (ok) toast.success(uiLabel(`已发送 ${files.length} 张图片`, `Sent ${files.length} image(s)`));
  } catch (err) {
    const e = err as { code?: string; message?: string };
    toast.pushError({ code: e.code ?? 'INTERNAL', message: e.message ?? t('error.INTERNAL') });
  }
}

function onPickFiles(): void {
  if (composerDisabled.value) {
    toast.info(composerPlaceholder.value);
    return;
  }
  filePickerVisible.value = true;
}

async function onFilePickerSend(files: PickedFile[]): Promise<void> {
  filePickerVisible.value = false;
  if (files.length === 0) return;
  try {
    const ok = await sendPickedDirect(files);
    if (ok) toast.success(uiLabel(`已发送 ${files.length} 个文件`, `Sent ${files.length} file(s)`));
  } catch (err) {
    const e = err as { code?: string; message?: string };
    toast.pushError({ code: e.code ?? 'INTERNAL', message: e.message ?? t('error.INTERNAL') });
  }
}

/** 选择后直接通过传输通道发送，不写入待发附件。 */
async function sendPickedDirect(files: PickedFile[]): Promise<boolean> {
  if (!channelId.value || files.length === 0) return false;
  const uploads: UploadFileInput[] = [];
  for (const file of files) {
    if (!file.bytes) continue;
    const thumbnail = await createImageThumbnail(file.bytes, file.mime ?? null, file.name);
    uploads.push({ name: file.name, mime: file.mime ?? null, bytes: file.bytes, thumbnail });
  }
  if (uploads.length === 0) return false;
  await transfersStore.sendUploads(channelId.value, uploads, peerId.value);
  await chat.loadHistory(channelId.value, peerId.value, 50).catch(() => undefined);
  return true;
}

async function onSendAttachments(): Promise<void> {
  if (transfersStore.uploading) return;
  if (composerDisabled.value) {
    toast.info(composerPlaceholder.value);
    return;
  }
  try {
    await transfersStore.sendPending(channelId.value, peerId.value);
    // 发送后刷新当前会话历史，确保当前窗口立刻显示新附件（无需退出重进）。
    await chat.loadHistory(channelId.value, peerId.value, 50).catch(() => undefined);
    toast.success(uiLabel('附件已发送', 'Attachments sent'));
  } catch (err) {
    const e = err as { code?: string; message?: string };
    toast.pushError({ code: e.code ?? 'INTERNAL', message: e.message ?? t('error.INTERNAL') });
  }
}

function onCancelReply(): void {
  chat.setReplyTo(channelId.value, peerId.value, null);
}

function goSearch(): void {
  const q = peerId.value ? `&peerId=${peerId.value}` : '';
  uni.navigateTo({ url: `/pages/search/index?channelId=${channelId.value}${q}` });
}

function goAttachments(): void {
  const q = peerId.value ? `&peerId=${peerId.value}` : '';
  uni.navigateTo({ url: `/pages/attachments/index?channelId=${channelId.value}${q}&tab=conversation` });
}

function goConnect(): void {
  uni.reLaunch({ url: '/pages/connect/index' });
}

/** 从底部「聊天」Tab 进入（无 channelId）时，沿用上次信道 / 当前连接绑定的信道 / 第一个信道。 */
function resolveInitialChannel(requestedId: string): string {
  if (requestedId) return requestedId;
  const exists = (id: string): boolean =>
    !!id && channels.channels.some((c) => c.id === id.toUpperCase());
  const candidates = [
    channels.activeChannelId ?? '',
    relay.activeNetwork?.channelId ?? '',
    switchableChannels.value[0]?.id ?? '',
    channels.sortedChannels[0]?.id ?? '',
  ];
  for (const id of candidates) {
    if (exists(id)) return id.toUpperCase();
  }
  return '';
}

function openNetworkSheet(): void {
  networkSheetVisible.value = true;
}

function openChannelSheet(): void {
  channelSheetVisible.value = true;
}

async function onNetworkAction(key: string): Promise<void> {
  if (key === 'manage') {
    goConnect();
    return;
  }
  const netId = key.startsWith('net:') ? key.slice(4) : '';
  if (!netId || relay.switching) return;
  await switchConnection(netId);
}

async function switchConnection(netId: string, preferredChannelId = ''): Promise<void> {
  try {
    const res = await relay.switchNetwork(netId);
    toast.success(uiLabel(`已切换连接「${res.network.name}」`, `Switched to "${res.network.name}"`));
    await channels.load().catch(() => undefined);
    const netChannels = channels.sortedChannels.filter((c) => c.networkId === netId && !c.archived);
    const unreadChannel = netChannels.find((c) => channelUnreadTotal(c) > 0);
    const targetId = preferredChannelId || unreadChannel?.id || res.channel?.id || netChannels[0]?.id || '';
    if (!targetId) {
      await reloadHistory();
      return;
    }
    channels.setActiveChannel(targetId);
    if (targetId !== channelId.value || isDirect.value) {
      uni.redirectTo({ url: `/pages/chat/index?channelId=${targetId}` });
      return;
    }
    await reloadHistory();
    await reloadMembers();
  } catch (err) {
    const e = err as { code?: string; message?: string };
    toast.pushError({ code: e.code ?? 'INTERNAL', message: e.message ?? t('error.INTERNAL') });
  }
}

async function onChannelAction(key: string): Promise<void> {
  if (key === 'manage') {
    goConnect();
    return;
  }
  const id = key.startsWith('ch:') ? key.slice(3) : '';
  if (!id) return;
  await switchChannel(id);
}

async function switchChannel(id: string): Promise<void> {
  const ch = channels.channels.find((c) => c.id === id);
  if (!ch) return;
  if (id === channelId.value && !isDirect.value) return;
  // 信道绑定在其他连接上时，先切换连接（switchNetwork 会自动激活该连接绑定的信道）
  if (ch.networkId && ch.networkId !== relay.activeNetworkId) {
    if (relay.switching) return;
    await switchConnection(ch.networkId, id);
    return;
  }
  channels.setActiveChannel(id);
  chat.setActiveConversation(id, null);
  uni.redirectTo({ url: `/pages/chat/index?channelId=${id}` });
}

function backToGroup(): void {
  uni.redirectTo({ url: `/pages/chat/index?channelId=${channelId.value}` });
}

function openMembers(): void {
  memberPanelVisible.value = true;
}

function onStartDirect(nextPeerId: string): void {
  memberPanelVisible.value = false;
  uni.redirectTo({ url: `/pages/chat/index?channelId=${channelId.value}&peerId=${nextPeerId}` });
}

async function reconnect(): Promise<void> {
  try {
    await relay.reconnect();
  } catch (err) {
    const e = err as { code?: string; message?: string };
    toast.pushError({ code: e.code ?? 'INTERNAL', message: e.message ?? t('error.INTERNAL') });
  }
}

function openMessageMenu(msg: Message): void {
  const burn = msg.burnState ?? 'none';
  // 已销毁/倒计时中的消息不提供复制/转发/回复/撤回菜单
  if (burn === 'burned' || burn === 'counting') return;
  menuMessage.value = msg;
  messageMenuVisible.value = true;
}

function openRetryConfirm(msg: Message): void {
  if (msg.burnState === 'burned') return;
  if (msg.text === null) {
    toast.info(uiLabel('文件消息需重新发送文件', 'File messages must be resent as a file'));
    return;
  }
  retryTarget.value = msg;
}

function cancelRetry(): void {
  if (retryBusy.value) return;
  retryTarget.value = null;
}

async function confirmRetry(): Promise<void> {
  const msg = retryTarget.value;
  if (!msg || retryBusy.value) return;
  retryBusy.value = true;
  try {
    await chat.retryFailedMessage(msg, peerId.value);
    await failedStore.load();
    retryTarget.value = null;
    toast.success(uiLabel('已重新发送', 'Resent'));
  } catch (err) {
    const e = err as { code?: string; message?: string };
    toast.pushError({ code: e.code ?? 'INTERNAL', message: e.message ?? t('error.INTERNAL') });
  } finally {
    retryBusy.value = false;
  }
}

async function onMenuSelect(key: string): Promise<void> {
  const msg = menuMessage.value;
  menuMessage.value = null;
  if (!msg) return;
  if (key === 'reply') {
    chat.setReplyTo(channelId.value, peerId.value, msg.id);
  } else if (key === 'copy') {
    await copyText(msg.text ?? '', false, t('toast.copied'));
  } else if (key === 'recall') {
    await doRecall(msg);
  } else if (key === 'preview') {
    void onFilePreview(msg);
  } else if (key === 'forward') {
    onFileForward(msg);
  } else if (key === 'savePersonal') {
    onFileSavePersonal(msg);
  } else if (key === 'saveAs') {
    await onFileSaveAs(msg);
  } else if (key === 'accept') {
    const tr = transferFor(msg);
    if (tr) await doTransferAction(tr.direction === 'in' && ['paused', 'failed'].includes(tr.state) ? 'retry' : 'accept', tr.id);
  } else if (key === 'reject') {
    const tr = transferFor(msg);
    if (tr) await doTransferAction('reject', tr.id);
  } else if (key === 'cancel') {
    const tr = transferFor(msg);
    if (tr) await doTransferAction('cancel', tr.id);
  }
}

async function doRecall(msg: Message): Promise<void> {
  try {
    await chat.recall(channelId.value, msg.id);
    chat.upsertMessage({ ...msg, recalled: true, state: 'recalled', text: null }, peerId.value);
    toast.success(t('chat.recalled'));
  } catch (err) {
    const e = err as { code?: string; message?: string };
    toast.pushError({ code: e.code ?? 'INTERNAL', message: e.message ?? t('error.INTERNAL') });
  }
}

async function onFilePreview(msg: Message): Promise<void> {
  const f = msg.file;
  if (!f) return;
  const cls = classifyPreview(f.name, f.size);
  if (!cls.previewable) {
    toast.info(previewBlockedReason(false, cls.kind, f.size) ?? uiLabel('该格式暂不支持在线查看', 'Online preview is not supported for this format'));
    return;
  }
  const tr = transferFor(msg);
  if (cls.kind === 'image') {
    const atChannel = channelId.value;
    if (tr && tr.state !== 'done') {
      // 大图未完成：先展示 OFFER 里随带的压缩缩略图，并等待大图完成自动替换。
      if (tr.thumbnail) {
        imageViewer.value = { src: tr.thumbnail, name: f.name, loading: true, transferId: tr.id };
      } else {
        toast.info(t('preview.notDone'));
      }
      return;
    }
    // 图片仅使用 previewContent 返回的 data:image/...;base64，经缩略图缓存取同一份数据
    const dataUrl = await loadImagePreview(f.id);
    if (atChannel !== channelId.value) return;
    if (!dataUrl) {
      toast.info(uiLabel('图片内容不可用', 'Image unavailable'));
      return;
    }
    imageViewer.value = { src: dataUrl, name: f.name, loading: false };
    return;
  }
  if (tr && tr.state !== 'done') {
    toast.info(t('preview.notDone'));
    return;
  }
  uni.navigateTo({ url: `/pages/preview/index?source=transfer&id=${f.id}` });
}

function onFileForward(msg: Message): void {
  const f = msg.file;
  if (!f) return;
  const tr = transferFor(msg);
  if (tr && tr.state !== 'done') {
    toast.info(uiLabel('仅已完成的附件可转发', 'Only completed attachments can be forwarded'));
    return;
  }
  uni.navigateTo({ url: `/pages/forward/index?transferId=${f.id}&fromChannelId=${channelId.value}` });
}

function onFileSavePersonal(msg: Message): void {
  const f = msg.file;
  if (!f) return;
  const tr = transferFor(msg);
  if (tr && tr.state !== 'done') {
    toast.info(uiLabel('仅已完成的附件可存入个人文件', 'Only completed attachments can be saved'));
    return;
  }
  folderTransferId.value = f.id;
  folderPickerVisible.value = true;
}

async function onFolderSelect(dirId: string | null): Promise<void> {
  const id = folderTransferId.value;
  folderTransferId.value = '';
  if (!id) return;
  try {
    await personal.importAttachment(id, dirId);
    toast.success(uiLabel('已存入个人文件', 'Saved to personal files'));
  } catch (err) {
    const e = err as { code?: string; message?: string };
    toast.pushError({ code: e.code ?? 'INTERNAL', message: e.message ?? t('error.INTERNAL') });
  }
}

async function onFileSaveAs(msg: Message): Promise<void> {
  const f = msg.file;
  if (!f) return;
  try {
    const saved = await transfersStore.saveAs(f.id, f.name);
    toast.success(uiLabel(`已保存：${saved}`, `Saved: ${saved}`));
  } catch (err) {
    const e = err as { code?: string; message?: string };
    toast.pushError({ code: e.code ?? 'INTERNAL', message: e.message ?? t('error.INTERNAL') });
  }
}

async function doTransferAction(action: 'accept' | 'reject' | 'cancel' | 'retry', id: string): Promise<void> {
  try {
    if (action === 'accept' || action === 'retry') await transfersStore.accept(id);
    else if (action === 'reject') await transfersStore.reject(id);
    else await transfersStore.cancel(id);
  } catch (err) {
    const e = err as { code?: string; message?: string };
    toast.pushError({ code: e.code ?? 'INTERNAL', message: e.message ?? t('error.INTERNAL') });
  }
}

function sizeSummary(bytes: number): string {
  return formatBytes(bytes);
}
</script>

<template>
  <view class="page chat-page">
    <AppNav :show-back="false" fallback="/pages/connect/index">
      <template v-if="conversationChosen" #left>
        <view class="icon-btn" role="button" :aria-label="t('common.back')" @tap="onNavBack">
          <UiIcon name="back" :size="22" />
        </view>
      </template>
      <template #title>
        <view class="chat-title-wrap">
          <text class="chat-title">{{ title }}</text>
          <text class="chat-subtitle">{{ subtitle }}</text>
        </view>
      </template>
      <template #right>
        <FailedBell />
        <template v-if="conversationChosen">
          <view class="icon-btn" role="button" :aria-label="t('chat.searchIn')" @tap="goSearch">
            <UiIcon name="search" :size="20" />
          </view>
          <view class="icon-btn" role="button" :aria-label="t('attachments.title')" @tap="goAttachments">
            <UiIcon name="folder" :size="20" />
          </view>
          <view v-if="!isDirect" class="icon-btn" role="button" :aria-label="t('chat.members')" @tap="openMembers">
            <UiIcon name="users" :size="20" />
          </view>
        </template>
      </template>
    </AppNav>

    <!-- 切换连接 / 信道（仅聊天主界面显示，会话界面不显示） -->
    <view v-if="!conversationChosen" class="chat-switcher">
      <view
        class="chat-switcher__btn"
        role="button"
        :aria-label="uiLabel('切换连接', 'Switch connection')"
        @tap="openNetworkSheet"
      >
        <UiIcon name="wifi" :size="14" />
        <text class="chat-switcher__name">{{ activeNetworkName || uiLabel('选择连接', 'Select connection') }}</text>
        <text v-if="otherNetworkUnreadTotal > 0" class="chat-switcher__badge">{{ formatUnread(otherNetworkUnreadTotal) }}</text>
        <UiIcon name="chevron-down" :size="14" />
      </view>
      <view
        class="chat-switcher__btn"
        role="button"
        :aria-label="uiLabel('切换信道', 'Switch channel')"
        @tap="openChannelSheet"
      >
        <UiIcon name="message" :size="14" />
        <text class="chat-switcher__name">{{ channel?.name || uiLabel('选择信道', 'Select channel') }}</text>
        <text v-if="otherChannelUnreadTotal > 0" class="chat-switcher__badge">{{ formatUnread(otherChannelUnreadTotal) }}</text>
        <UiIcon name="chevron-down" :size="14" />
      </view>
    </view>

    <!-- 状态提示 -->
    <view v-if="!relayConnected" class="chat-banner">
      <UiIcon name="wifi_off" :size="16" />
      <text class="chat-banner__text">{{ t('chat.offlineTitle') }} · {{ t('chat.offlineTip') }}</text>
      <view
        class="icon-btn icon-btn--plain chat-banner__action"
        role="button"
        :aria-label="t('connect.reconnect')"
        :title="t('connect.reconnect')"
        @tap="reconnect"
      >
        <UiIcon name="refresh" :size="16" />
      </view>
    </view>
    <view v-if="selfChat" class="chat-banner chat-banner--danger">
      <UiIcon name="alert" :size="16" />
      <text class="chat-banner__text">{{ t('chat.selfChatTip') }}</text>
    </view>
    <view v-else-if="peerOffline" class="chat-banner">
      <UiIcon name="alert" :size="16" />
      <text class="chat-banner__text">{{ t('chat.peerOffline') }}</text>
    </view>

    <template v-if="channel && conversationChosen">
      <view class="chat-messages-wrap">
        <MessageList
          :messages="messages"
          :transfers="transfers"
          :has-more="hasMore"
          :loading="historyLoading || loadingMore"
          :conversation="isDirect ? 'direct' : 'group'"
          :highlight-id="locateMessageId || null"
          :members="members"
          @load-more="onLoadMore"
          @menu="openMessageMenu"
          @retry="openRetryConfirm"
          @file-preview="onFilePreview"
          @file-forward="onFileForward"
          @file-save-personal="onFileSavePersonal"
          @file-save-as="onFileSaveAs"
          @file-accept="doTransferAction('accept', $event)"
          @file-reject="doTransferAction('reject', $event)"
          @file-cancel="doTransferAction('cancel', $event)"
          @file-retry="doTransferAction('retry', $event)"
        />
        <!-- 全局淡水印由 AppNav 内的 GlobalWatermark 统一覆盖整个应用 -->
      </view>

      <Composer
        :model-value="draft"
        :placeholder="composerPlaceholder"
        :disabled="composerDisabled"
        :sending="chat.sending"
        :uploading="transfersStore.uploading"
        :pending-count="pending.length"
        :reply-label="replyLabel || null"
        :ephemeral-sec="ephemeralSec"
        :allow-attach="!transfersStore.uploading"
        @update:model-value="updateDraft"
        @send="onSend"
        @pick-files="onPickFiles"
        @pick-images="onPickImages"
        @send-attachments="onSendAttachments"
        @cancel-reply="onCancelReply"
        @toggle-ephemeral="onToggleEphemeral"
        @set-ephemeral-sec="onSetEphemeralSec"
        @paste-image="onPasteImage"
      >
        <template #pending>
          <view v-if="pendingEntries.length > 0" class="pending-panel chat-pending">
            <view class="pending-list pending-list--cards">
              <view v-for="entry in pendingEntries" :key="entry.file.path" class="pending-item">
                <view class="pending-item__preview">
                  <ImageThumb
                    v-if="entry.isImage && entry.thumbSrc"
                    :src="entry.thumbSrc"
                    :name="entry.file.name"
                    :size="entry.file.size"
                    :max-width="132"
                    :max-height="104"
                    @open="openPendingPreview({ name: entry.file.name, thumbSrc: entry.thumbSrc })"
                  />
                  <view v-else class="pending-item__icon" :class="{ 'pending-item__icon--image': entry.isImage }">
                    <UiIcon :name="entry.isImage ? 'image' : entry.icon" :size="24" />
                  </view>
                </view>
                <view class="pending-item__info">
                  <text class="pending-item__name">{{ entry.file.name }}</text>
                  <text class="pending-item__size">{{ sizeSummary(entry.file.size) }}</text>
                </view>
                <view class="pending-item__actions">
                  <view
                    v-if="entry.thumbSrc"
                    class="btn btn--xs btn--soft"
                    role="button"
                    @tap="openPendingPreview({ name: entry.file.name, thumbSrc: entry.thumbSrc })"
                  >
                    <UiIcon name="eye" :size="13" />
                    <text>{{ t('attachments.preview') }}</text>
                  </view>
                  <view
                    class="btn btn--xs btn--ghost"
                    role="button"
                    :aria-label="t('chat.removeAttachment')"
                    :title="t('chat.removeAttachment')"
                    @tap.stop="transfersStore.removePending(entry.file.path)"
                  >
                    <UiIcon name="close" :size="13" />
                    <text>{{ t('chat.removeAttachment') }}</text>
                  </view>
                </view>
              </view>
            </view>
          </view>
        </template>
      </Composer>
    </template>

    <!-- 信道会话选择：群聊入口 + 成员列表（点击进入对应聊天） -->
    <scroll-view v-else-if="channel" scroll-y class="page-body picker-scroll">
      <view class="picker-wrap">
        <view class="picker-card picker-group" role="button" :aria-label="uiLabel('信道群聊', 'Channel group chat')" @tap="pickConversation(null)">
          <view class="picker-avatar picker-avatar--group" :style="{ background: avatarGradient(channel.id) }">
            <text>{{ initialOf(channel.name) }}</text>
          </view>
          <view class="picker-main">
            <text class="picker-name">{{ uiLabel('信道群聊', 'Group chat') }}</text>
            <text class="picker-sub">{{ channel.name }} · {{ channel.memberCount }} {{ uiLabel('成员', 'members') }} · {{ channel.onlineCount }} {{ t('connect.online') }}</text>
          </view>
          <text v-if="channel.unread > 0" class="unread-badge">{{ formatUnread(channel.unread) }}</text>
          <UiIcon name="chevron-right" :size="16" />
        </view>

        <view class="picker-section">
          <text class="picker-section__title">{{ uiLabel('成员', 'Members') }}</text>
          <text class="picker-section__count">{{ otherMembers.length }}</text>
        </view>

        <view v-if="otherMembers.length === 0" class="picker-empty">
          <text>{{ uiLabel('暂无其他成员', 'No other members') }}</text>
        </view>
        <view
          v-for="m in otherMembers"
          :key="m.id"
          class="picker-row"
          role="button"
          :aria-label="`${uiLabel('与', 'Chat with ')}${m.displayName || shortId(m.id, 4)}${uiLabel('单聊', '')}`"
          @tap="pickConversation(m.id)"
        >
          <view class="picker-avatar" :style="{ background: avatarGradient(m.id) }">
            <text>{{ initialOf(m.displayName || m.id) }}</text>
          </view>
          <view class="picker-main">
            <view class="picker-name-row">
              <text class="picker-name">{{ m.displayName || shortId(m.id, 4) }}</text>
              <text class="tag" :class="m.status === 'online' ? 'tag--success' : 'tag--muted'">{{ memberStatusText(m.status) }}</text>
              <text class="tag tag--muted">{{ m.terminalType === 'mobile' ? uiLabel('手机', 'Mobile') : uiLabel('电脑', 'Desktop') }}</text>
            </view>
            <text class="picker-sub mono">{{ shortId(m.id, 4) }}</text>
          </view>
          <text v-if="(m.unread ?? 0) > 0" class="unread-badge">{{ formatUnread(m.unread) }}</text>
          <UiIcon name="chevron-right" :size="16" />
        </view>
      </view>
    </scroll-view>

    <view v-else class="page-body chat-empty">
      <EmptyState
        :icon="error ? 'alert' : 'message'"
        :tone="error ? 'danger' : 'default'"
        :title="emptyTitle"
        :description="emptyDesc"
      >
        <view class="flex gap-2">
          <view
            class="btn btn--primary btn--sm"
            role="button"
            :aria-label="t('connect.title')"
            :title="t('connect.title')"
            @tap="goConnect"
          >
            <UiIcon name="wifi" :size="15" />
            <text>{{ uiLabel('连接', 'Connect') }}</text>
          </view>
          <view v-if="error" class="btn btn--ghost btn--sm" role="button" @tap="reloadHistory">
            <UiIcon name="refresh" :size="15" />
            <text>{{ t('common.retry') }}</text>
          </view>
        </view>
      </EmptyState>
    </view>

    <TabBar active="chat" />

    <MemberPanel
      v-if="channel"
      :visible="memberPanelVisible"
      :channel="channel"
      :hide-sas="true"
      @close="memberPanelVisible = false"
      @start-direct="onStartDirect"
    />
    <FolderPickerSheet
      :visible="folderPickerVisible"
      :title="t('attachments.savePersonal')"
      @select="onFolderSelect"
      @close="folderPickerVisible = false"
    />
    <ActionSheet
      :visible="messageMenuVisible"
      :title="uiLabel('消息操作', 'Message actions')"
      :actions="menuActions"
      @select="onMenuSelect"
      @close="messageMenuVisible = false"
    />
    <ActionSheet
      :visible="networkSheetVisible"
      :title="uiLabel('切换连接', 'Switch connection')"
      :actions="networkActions"
      @select="onNetworkAction"
      @close="networkSheetVisible = false"
    />
    <ActionSheet
      :visible="channelSheetVisible"
      :title="uiLabel('切换信道', 'Switch channel')"
      :actions="channelActions"
      @select="onChannelAction"
      @close="channelSheetVisible = false"
    />
    <FilePickerSheet
      :visible="filePickerVisible"
      @send="onFilePickerSend"
      @close="filePickerVisible = false"
    />
    <ConfirmDialog
      :visible="retryTarget !== null"
      :title="uiLabel('重发消息', 'Resend message')"
      :message="uiLabel('确认重新发送这条消息？', 'Resend this message?')"
      :confirm-text="uiLabel('重发', 'Resend')"
      :busy="retryBusy"
      @confirm="confirmRetry"
      @cancel="cancelRetry"
      @close="cancelRetry"
    />
    <ImageViewer
      :open="imageViewer !== null"
      :src="imageViewer?.src ?? ''"
      :name="imageViewer?.name ?? ''"
      :watermark-text="watermarkVisible ? watermarkText : ''"
      :loading="imageViewer?.loading ?? false"
      @close="closeImageViewer"
    />
    <ToastHost />
  </view>
</template>

<style scoped>
.chat-pending {
  border-bottom: none;
  padding-bottom: 2px;
}

.pending-chip__remove {
  width: 32px;
  height: 32px;
  min-width: 32px;
  min-height: 32px;
}

.chat-empty {
  display: flex;
  align-items: center;
  justify-content: center;
}
</style>
