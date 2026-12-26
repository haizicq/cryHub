<script setup lang="ts">
/** 应用外壳：装配布局、快捷键、拖拽发送与全局弹层（docs/06 §2/§3/§7）。 */
import { computed, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue';
import { Plus } from 'lucide-vue-next';

import type {
  AppError,
  Attachment,
  Channel,
  GlobalAttachment,
  Message,
  MessageHit,
  Transfer,
  VaultCreateOptions,
} from '@/bridge/types';
import { t } from '@/i18n';
import AmbientBackground from '@/components/AmbientBackground.vue';
import AllAttachmentsView from '@/components/AllAttachmentsView.vue';
import ChannelHeader from '@/components/ChannelHeader.vue';
import ChannelList from '@/components/ChannelList.vue';
import ChatSearchDialog from '@/components/ChatSearchDialog.vue';
import ClipboardBar from '@/components/ClipboardBar.vue';
import CommandPalette from '@/components/CommandPalette.vue';
import Composer from '@/components/Composer.vue';
import ConfirmDialog from '@/components/ConfirmDialog.vue';
import ConnectView from '@/components/ConnectView.vue';
import EmptyState from '@/components/EmptyState.vue';
import FileDropOverlay from '@/components/FileDropOverlay.vue';
import ForwardDialog from '@/components/ForwardDialog.vue';
import ImageViewer from '@/components/ImageViewer.vue';
import InviteDialog from '@/components/InviteDialog.vue';
import LockScreen from '@/components/LockScreen.vue';
import MemberPanel from '@/components/MemberPanel.vue';
import MessageList from '@/components/MessageList.vue';
import PersonalFilePreviewDialog from '@/components/PersonalFilePreviewDialog.vue';
import PersonalFilesView from '@/components/PersonalFilesView.vue';
import PreviewDialog from '@/components/PreviewDialog.vue';
import RailNav from '@/components/RailNav.vue';
import SaveToPersonalDialog from '@/components/SaveToPersonalDialog.vue';
import SearchView from '@/components/SearchView.vue';
import SettingsView from '@/components/SettingsView.vue';
import TitleBar from '@/components/TitleBar.vue';
import Toast from '@/components/Toast.vue';
import WatermarkLayer from '@/components/WatermarkLayer.vue';
import {
  acceptTransfer,
  activateTransfer,
  activeChannel,
  activeMembers,
  activeMessages,
  activePeer,
  activeTransfers,
  askConfirm,
  cancelTransfer,
  clearFailedMessages,
  clearPendingAttachments,
  clearSearch,
  closeChatSearch,
  closeConfirm,
  closeImageViewer,
  closePalette,
  closePersonalPreview,
  closePreview,
  closeSaveToPersonal,
  confirmSaveToPersonal,
  copyText,
  createPersonalDir,
  createVault,
  createVaultSpace,
  deleteFailedMessage,
  deletePersonalDir,
  deletePersonalFile,
  effectiveNickname,
  exportInvite,
  exportInviteFile,
  findTransfer,
  forwardMessage,
  forwardTransfer,
  importInvite,
  inDirectChat,
  initSession,
  leaveChannel,
  loadAllAttachments,
  loadPersonalDirs,
  loadPersonalFiles,
  locateAttachment,
  lockVault,
  movePersonalDir,
  movePersonalFile,
  offlineMembers,
  onlineMembers,
  openChatSearch,
  openDirectConversation,
  openGroupConversation,
  openImageViewer,
  openPalette,
  openPersonalPreview,
  openPreview,
  openSaveToPersonal,
  openSearchHit,
  openTransferLocal,
  pickAttachments,
  previewPersonalFile,
  previewTransfer,
  recallMessage,
  reconnectRelay,
  rejectTransfer,
  removeMember,
  removePendingAttachment,
  renamePersonalDir,
  renamePersonalFile,
  resendMessage,
  resetViewerState,
  resolveTransferForMessage,
  retryPreview,
  rotateKey,
  runConfirm,
  saveTransfer,
  searchChatConversation,
  searchMessages,
  selectChannel,
  selectChatSearchHit,
  selectPersonalDir,
  sendMessage,
  setActiveView,
  setChannelWatermark,
  setDroppedFilesEnabled,
  setEphemeralSec,
  stageDroppedFiles,
  startUpdateDownload,
  state,
  switchVaultSpace,
  toggleMemberPanel,
  toggleEphemeralSec,
  unreadTotal,
  unlockVault,
  uploadPersonalFiles,
  type PendingAttachment,
} from '@/state/session';
import { cleanupPreviewCache, stagePastedImage } from '@/state/session';
import { pushToast } from '@/state/toast';
import type { RailView } from '@/utils/nav';
import { classifyPreview, loadImagePreview } from '@/utils/imagePreview';

const view = ref<RailView>('messages');
const appRoot = ref<HTMLElement | null>(null);
/** AmbientBackground 若已自带归墟场景层（.ambient .scene），App.vue 不再重复叠加背景。 */
const ambientHasScene = ref(false);

async function onCleanupPreviewCache(): Promise<void> {
  const result = await cleanupPreviewCache(0);
  if (result !== null) {
    pushToast(`已清理 ${result.removedFiles} 个缓存文件`, 'success');
  }
}
const replyTo = ref<Message | null>(null);
const watermarkBusyId = ref('');
let watermarkPending: Promise<Channel | null> | null = null;
const failedDialogOpen = ref(false);
/** 其他连接（非当前活动网络）下的未读合计：用于标题栏连接入口角标。 */
const otherNetworkUnreadTotal = computed<number>(() => {
  const activeNet = state.activeNetworkId || state.relay.networkId || '';
  return state.channels
    .filter((channel) => channel.networkId !== activeNet)
    .reduce((sum, channel) => sum + Math.max(0, channel.unread) + Math.max(0, channel.dmUnread ?? 0), 0);
});
const lockBusy = ref(false);
const lockError = ref<AppError | null>(null);
const dragDepth = ref(0);
const liveSummary = ref('');

interface ForwardRequest {
  message: Message | null;
  transfer: Transfer | null;
  label: string;
  busy: boolean;
}

const forwardRequest = ref<ForwardRequest | null>(null);

interface InviteDialogState {
  mode: 'export' | 'import';
  channelId: string;
  channelName: string;
  networkName: string;
  networkAddr: string;
  invite: string;
  inviteFile: string;
  busy: boolean;
  error: string;
}

const inviteDialog = ref<InviteDialogState | null>(null);
const inviteWatermarkEnabled = computed(() => {
  const channelId = inviteDialog.value?.channelId ?? '';
  if (channelId === '') return true;
  const channel = state.channels.find((item) => item.id === channelId);
  return channel?.watermarkEnabled !== false;
});

const vaultLocked = computed(
  () => state.vault.state !== 'unlocked' || state.vault.softLocked === true,
);
const hasConflict = computed(() =>
  Object.values(state.members).some((list) =>
    list.some((member) => member.trust === 'conflict' || member.keyChanged),
  ),
);
const showChannelList = computed(() => view.value === 'messages');
const memberPanelVisible = computed(
  () => state.memberPanelOpen && view.value === 'messages',
);
const selfName = computed(() => effectiveNickname(state.activeChannelId) || null);
const selfMemberId = computed(() => activeMembers.value.find((member) => member.isSelf)?.id ?? '');
/** 水印：信道开启即显示（回到本地/在线状态均应可见）；文本 = 昵称/短ID · 追溯码。 */
const watermarkVisible = computed(
  () => state.vault.state === 'unlocked' && activeChannel.value !== null && activeChannel.value.watermarkEnabled !== false,
);
const watermarkText = computed(() => {
  const channel = activeChannel.value;
  if (!channel) return '';
  const name = selfName.value || selfMemberId.value.slice(0, 8) || t('我');
  const code = (channel.watermarkCode ?? '').trim();
  return code ? `${name} · ${code}` : name;
});
const watermarkBusy = computed(() => watermarkBusyId.value !== '');
const composerEnabled = computed(
  () => state.vault.state === 'unlocked' && activeChannel.value !== null,
);
// 无在线成员/对方离线时仍允许发送（待接收，上线后自动重发）。
const composerOffline = computed(() => false);
const composerOfflineLabel = computed(() => '');
const composerDisabledPlaceholder = computed(() => {
  if (state.vault.state !== 'unlocked') return t('请先解锁');
  return t('请先选择信道');
});
const dragVisible = computed(
  () =>
    dragDepth.value > 0 &&
    state.vault.state === 'unlocked' &&
    activeChannel.value !== null &&
    view.value === 'messages',
);

const relayLabel = computed(() => {
  switch (state.relay.state) {
    case 'active':
      return t('已连接');
    case 'connecting':
      return t('连接中');
    case 'handshaking':
      return t('握手中');
    case 'backoff':
      return t('重连中');
    default:
      return t('已断开');
  }
});

const forwardLabel = computed(() => forwardRequest.value?.label ?? '');

watch(
  () => [state.activeChannelId, state.activePeerId] as const,
  () => {
    replyTo.value = null;
  },
);

watch(
  () => state.vault.state,
  (next) => {
    if (next === 'unlocked') return;
    replyTo.value = null;
    forwardRequest.value = null;
    dragDepth.value = 0;
    closeImageViewer();
  },
);

const lastOwnText = computed<string | null>(() => {
  const list = activeMessages.value;
  for (let index = list.length - 1; index >= 0; index -= 1) {
    const message = list[index];
    if (message && message.mine && !message.recalled && message.text !== null) return message.text;
  }
  return null;
});

async function onUnlock(password: string): Promise<void> {
  lockBusy.value = true;
  lockError.value = null;
  const ok = await unlockVault(password);
  if (!ok) lockError.value = state.lastError;
  lockBusy.value = false;
}

async function onCreate(password: string, hint: string, options: VaultCreateOptions): Promise<void> {
  lockBusy.value = true;
  lockError.value = null;
  const ok = await createVault(password, hint, options);
  if (!ok) lockError.value = state.lastError;
  lockBusy.value = false;
}

async function onSwitchSpace(id: string): Promise<void> {
  if (lockBusy.value) return;
  lockBusy.value = true;
  lockError.value = null;
  // 空间切换/新建失败已由 session 层提示（handleError），不占用密码错误位。
  await switchVaultSpace(id);
  lockBusy.value = false;
}

async function onCreateSpace(name: string): Promise<void> {
  if (lockBusy.value) return;
  lockBusy.value = true;
  lockError.value = null;
  await createVaultSpace(name);
  lockBusy.value = false;
}

function onLock(): void {
  if (state.vault.state !== 'unlocked') return;
  forwardRequest.value = null;
  replyTo.value = null;
  dragDepth.value = 0;
  lockError.value = null;
  resetViewerState();
  clearPendingAttachments();
  void lockVault();
}

function onSend(text: string): void {
  const reply = replyTo.value?.id ?? null;
  replyTo.value = null;
  const ttlSec = state.ephemeralSec > 0 ? state.ephemeralSec : 0;
  void sendMessage(text, reply, ttlSec);
}

function onToggleEphemeral(on: boolean): void {
  toggleEphemeralSec(on);
}

function onSetEphemeralSec(sec: number): void {
  setEphemeralSec(sec);
}

function onPreviewAttachment(attachment: PendingAttachment): void {
  if (!attachment.previewUrl) return;
  openImageViewer(attachment.previewUrl, attachment.name);
}

async function onSetWatermark(channelId: string, enabled: boolean): Promise<void> {
  if (channelId === '') return;
  watermarkBusyId.value = channelId;
  const run = (async (): Promise<Channel | null> => {
    const updated = await setChannelWatermark(channelId, enabled);
    if (!updated) return null;
    pushToast(enabled ? t('水印已开启') : t('水印已关闭'), 'success');
    const dlg = inviteDialog.value;
    if (dlg && dlg.channelId === channelId && dlg.mode === 'export') {
      const result = await exportInvite(channelId);
      if (inviteDialog.value === dlg && result) {
        dlg.invite = result.link;
        dlg.inviteFile = result.file;
      }
    }
    return updated;
  })();
  watermarkPending = run;
  try {
    await run;
  } finally {
    if (watermarkPending === run) watermarkPending = null;
    if (watermarkBusyId.value === channelId) watermarkBusyId.value = '';
  }
}

async function waitWatermarkPending(): Promise<void> {
  if (watermarkPending !== null) {
    try {
      await watermarkPending;
    } catch {
      // 错误已由 setChannelWatermark 处理
    }
  }
}

function onReply(messageId: string): void {
  const message = activeMessages.value.find((item) => item.id === messageId);
  if (message) replyTo.value = message;
}

function onCopy(text: string): void {
  void copyText(text);
}

function openForwardMessage(message: Message): void {
  forwardRequest.value = {
    message,
    transfer: null,
    label: message.file?.name ?? message.text ?? t('消息'),
    busy: false,
  };
}

function openForwardTransfer(transfer: Transfer): void {
  forwardRequest.value = {
    message: null,
    transfer,
    label: transfer.file.name,
    busy: false,
  };
}

async function resolveMessageTransfer(message: Message): Promise<Transfer | null> {
  // 2.3：时间线合成的文件消息以 transfer.id 作为消息 id，直接命中。
  const direct = findTransfer(message.id);
  if (direct !== null) return direct;
  return resolveTransferForMessage(message.channelId, message.id);
}

async function onFileForward(message: Message): Promise<void> {
  const transfer = await resolveMessageTransfer(message);
  if (transfer === null) {
    pushToast(t('文件传输记录未就绪'), 'warning');
    return;
  }
  openForwardTransfer(transfer);
}

async function onFileDownload(message: Message): Promise<void> {
  const transfer = await resolveMessageTransfer(message);
  if (transfer === null) {
    pushToast(t('文件传输记录未就绪'), 'warning');
    return;
  }
  saveTransfer(transfer.id);
}

async function onFilePreview(message: Message): Promise<void> {
  const transfer = await resolveMessageTransfer(message);
  if (transfer === null) {
    pushToast(t('文件传输记录未就绪'), 'warning');
    return;
  }
  if (message.file && classifyPreview(message.file.name, message.file.size).kind === 'image') {
    if (transfer.state !== 'done') {
      if (transfer.thumbnail) {
        // 大图未完成：先展示随 OFFER 到达的压缩缩略图，并显示加载中；完成后自动替换。
        openImageViewer(transfer.thumbnail, message.file.name, {
          loading: true,
          transferId: transfer.id,
        });
      } else {
        pushToast(t('传输未完成'), 'warning');
      }
      return;
    }
    const src = await loadImagePreview(transfer.id);
    if (src === null) {
      pushToast(t('图片预览加载失败'), 'warning');
      return;
    }
    openImageViewer(src, message.file.name);
    return;
  }
  await activateTransfer(transfer.id);
}

async function onFileOpenLocal(message: Message): Promise<void> {
  const transfer = await resolveMessageTransfer(message);
  if (transfer === null) {
    pushToast(t('文件传输记录未就绪'), 'warning');
    return;
  }
  await openTransferLocal(transfer.id);
}

async function onFileAccept(message: Message): Promise<void> {
  const transfer = await resolveMessageTransfer(message);
  if (transfer !== null) await acceptTransfer(transfer.id);
}

async function onFileReject(message: Message): Promise<void> {
  const transfer = await resolveMessageTransfer(message);
  if (transfer !== null) await rejectTransfer(transfer.id);
}

async function onFileCancel(message: Message): Promise<void> {
  const transfer = await resolveMessageTransfer(message);
  if (transfer !== null) await cancelTransfer(transfer.id);
}

/* ------------------------------------------------------------------ */
/* 2.3 右栏附件 / 预览弹窗动作                                          */
/* ------------------------------------------------------------------ */

function onAttachmentAccept(transferId: string): void {
  void acceptTransfer(transferId);
}

function onAttachmentReject(transferId: string): void {
  void rejectTransfer(transferId);
}

function onAttachmentCancel(transferId: string): void {
  void cancelTransfer(transferId);
}

function onAttachmentPreview(transferId: string): void {
  void activateTransfer(transferId);
}

function onAttachmentOpenLocal(transferId: string): void {
  void openTransferLocal(transferId);
}

function onAttachmentSave(transferId: string): void {
  saveTransfer(transferId);
}

function onAttachmentForward(transferId: string): void {
  const transfer = findTransfer(transferId);
  if (transfer !== null) openForwardTransfer(transfer);
}

function onPreviewRetry(): void {
  void retryPreview();
}

function onCopyFingerprint(fingerprint: string): void {
  if (fingerprint) void copyText(fingerprint);
}

function onRecall(message: Message): void {
  askConfirm({
    title: t('撤回消息'),
    body: t('撤回后双方都会看到「已撤回」，不可恢复。'),
    confirmLabel: t('撤回'),
    danger: true,
    run: () => recallMessage(message),
  });
}

async function onForwardPick(channelId: string): Promise<void> {
  const request = forwardRequest.value;
  if (!request) return;
  request.busy = true;
  try {
    if (request.message !== null) await forwardMessage(request.message, channelId);
    else if (request.transfer !== null) await forwardTransfer(request.transfer.id, channelId);
  } finally {
    forwardRequest.value = null;
  }
}

function onRetry(messageId: string): void {
  const message = activeMessages.value.find((item) => item.id === messageId);
  if (message) void resendMessage(message);
}

function onImportInvite(): void {
  openInviteImport();
}

function openInviteImport(): void {
  inviteDialog.value = {
    mode: 'import',
    channelId: '',
    channelName: '',
    networkName: '',
    networkAddr: '',
    invite: '',
    inviteFile: '',
    busy: false,
    error: '',
  };
}

async function openInviteExport(channelId: string): Promise<void> {
  const channel = state.channels.find((item) => item.id === channelId);
  // 必须用 reactive 创建：ref 会把普通对象包成 Proxy，若拿原始对象与 inviteDialog.value 比较会永远不相等。
  const dlg = reactive<InviteDialogState>({
    mode: 'export',
    channelId,
    channelName: channel?.name ?? '',
    networkName: channel?.networkName ?? '',
    networkAddr: channel?.relayAddr ?? '',
    invite: '',
    inviteFile: '',
    busy: true,
    error: '',
  });
  inviteDialog.value = dlg;
  try {
    const result = await exportInvite(channelId);
    if (inviteDialog.value !== dlg) return;
    if (result) {
      dlg.invite = result.link;
      dlg.inviteFile = result.file;
      dlg.networkName = result.network?.name ?? dlg.networkName;
      dlg.networkAddr = result.network ? `${result.network.host}:${result.network.port}` : dlg.networkAddr;
    } else {
      dlg.error = t('导出邀请失败，请确认保险库已解锁');
    }
  } finally {
    if (inviteDialog.value === dlg) dlg.busy = false;
  }
}

function onExportInvite(channelId: string): void {
  void openInviteExport(channelId);
}

function switchInviteMode(mode: 'export' | 'import'): void {
  if (mode === 'import') {
    openInviteImport();
    return;
  }
  const channelId = inviteDialog.value?.channelId || state.activeChannelId;
  if (channelId) void openInviteExport(channelId);
}

async function onInviteSubmit(inviteText: string): Promise<void> {
  const dlg = inviteDialog.value;
  if (!dlg) return;
  dlg.busy = true;
  dlg.error = '';
  const channel = await importInvite(inviteText);
  if (inviteDialog.value !== dlg) return;
  if (channel) {
    inviteDialog.value = null;
    return;
  }
  dlg.busy = false;
  dlg.error = t(state.lastError?.message ?? '邀请无效或已过期');
}

function onInviteCopy(text: string): void {
  if (!text) return;
  void (async () => {
    await waitWatermarkPending();
    await copyText(text, 'sensitive');
  })();
}

async function onInviteExportFile(): Promise<void> {
  const dlg = inviteDialog.value;
  if (!dlg || dlg.busy || dlg.channelId === '') return;
  dlg.busy = true;
  dlg.error = '';
  await waitWatermarkPending();
  const outcome = await exportInviteFile(dlg.channelId);
  if (inviteDialog.value !== dlg) return;
  dlg.busy = false;
  if (outcome.canceled) return;
  if (outcome.result) {
    dlg.invite = outcome.result.link;
    dlg.inviteFile = outcome.result.file;
    dlg.networkName = outcome.result.network?.name ?? dlg.networkName;
    dlg.networkAddr = outcome.result.network
      ? `${outcome.result.network.host}:${outcome.result.network.port}`
      : dlg.networkAddr;
  } else {
    dlg.error = t(state.lastError?.message ?? '导出邀请失败，请确认保险库已解锁');
  }
}

function onCopyChannelId(channelId: string): void {
  if (channelId) void copyText(channelId);
}

function onOpenDirect(memberId: string): void {
  const channelId = state.activeChannelId;
  if (channelId === null) return;
  replyTo.value = null;
  resetViewerState();
  clearPendingAttachments();
  view.value = 'messages';
  void openDirectConversation(channelId, memberId);
}

function onOpenGroup(): void {
  replyTo.value = null;
  resetViewerState();
  clearPendingAttachments();
  void openGroupConversation();
}

function onSelectChannel(channelId: string): void {
  replyTo.value = null;
  resetViewerState();
  clearPendingAttachments();
  view.value = 'messages';
  void selectChannel(channelId);
}

function onRotateKey(channelId: string): void {
  askConfirm({
    title: t('轮换密钥'),
    body: t('轮换后新消息使用新密钥，历史消息仍可读。'),
    confirmLabel: t('轮换'),
    danger: false,
    run: () => rotateKey(channelId),
  });
}

function onLeaveChannel(channelId: string): void {
  askConfirm({
    title: t('离开信道'),
    body: t('离开后本地消息将被清除，需要重新邀请才能加入。'),
    confirmLabel: t('离开'),
    danger: true,
    run: () => leaveChannel(channelId),
  });
}

function onRemoveMember(memberId: string): void {
  const channelId = state.activeChannelId;
  if (channelId === null) return;
  askConfirm({
    title: t('移除成员'),
    body: t('移除后立即轮换密钥，旧成员无法解密新消息。'),
    confirmLabel: t('移除'),
    danger: true,
    run: () => removeMember(channelId, memberId),
  });
}

function onSearchOpen(hit: MessageHit): void {
  void openSearchHit(hit);
  view.value = 'messages';
}

function onMemberAttachmentSavePersonal(payload: Attachment | string): void {
  const transferId = typeof payload === 'string' ? payload : payload.id;
  const attachment =
    typeof payload === 'string'
      ? (state.attachments.find((item) => item.id === payload) ?? null)
      : payload;
  openSaveToPersonal(transferId, attachment?.file.name ?? t('附件'));
}

function onLocateAttachment(item: GlobalAttachment): void {
  view.value = 'messages';
  void locateAttachment(item);
}

function onFailedDelete(item: { channelId: string; id: string }): void {
  void deleteFailedMessage(item.channelId, item.id);
}

function onFailedClearAll(): void {
  void clearFailedMessages();
}

function onAllAttachmentPreview(item: GlobalAttachment): void {
  void openPreview(item.id);
}

function onAllAttachmentOpenLocal(item: GlobalAttachment): void {
  void openTransferLocal(item.id);
}

function onAllAttachmentDownload(item: GlobalAttachment): void {
  saveTransfer(item.id);
}

function onAllAttachmentActivate(item: GlobalAttachment): void {
  if (item.state !== 'done') return;
  if (item.previewable) {
    void openPreview(item.id);
    return;
  }
  askConfirm({
    title: t('使用外部工具打开'),
    body: t('该文件格式不支持直接预览，将解密到临时文件并使用本地默认软件打开，确定继续？'),
    confirmLabel: t('打开'),
    danger: false,
    run: () => {
      void openTransferLocal(item.id);
    },
  });
}

function onAllAttachmentSaveToPersonal(item: GlobalAttachment): void {
  openSaveToPersonal(item.id, item.file.name);
}

function onRefreshAttachments(): void {
  void loadAllAttachments(true);
}

function onPersonalPreviewRetry(): void {
  const id = state.personal.previewFileId;
  if (id !== null) void openPersonalPreview(id);
}

function onPaletteChannel(channelId: string): void {
  view.value = 'messages';
  void selectChannel(channelId);
}

function onAttach(): void {
  void pickAttachments();
}

function hasFiles(event: DragEvent): boolean {
  const types = event.dataTransfer?.types;
  return types !== undefined && Array.from(types).includes('Files');
}

function onDragEnter(event: DragEvent): void {
  if (!hasFiles(event)) return;
  event.preventDefault();
  dragDepth.value += 1;
}

function onDragOver(event: DragEvent): void {
  if (!hasFiles(event)) return;
  // 必须 preventDefault，否则 WebView 直接导航到文件（docs/06 §7.2）。
  event.preventDefault();
  if (event.dataTransfer !== null) event.dataTransfer.dropEffect = 'copy';
}

function onDragLeave(event: DragEvent): void {
  if (!hasFiles(event)) return;
  dragDepth.value = Math.max(0, dragDepth.value - 1);
}

function onDrop(event: DragEvent): void {
  event.preventDefault();
  dragDepth.value = 0;
  if (state.vault.state !== 'unlocked') return;
  if (view.value !== 'messages') return;
  if (state.activeChannelId === null) return;
  const transfer = event.dataTransfer;
  if (transfer === null) return;

  const files: File[] = [];
  const items = Array.from(transfer.items);
  if (items.length > 0) {
    for (const item of items) {
      if (item.kind !== 'file') continue;
      const entry = item.webkitGetAsEntry();
      if (entry !== null && entry.isDirectory) continue; // 文件夹不递归
      const file = item.getAsFile();
      if (file !== null) files.push(file);
    }
  } else {
    files.push(...Array.from(transfer.files));
  }

  if (files.length > 0) stageDroppedFiles(files);
}

function onGlobalKeydown(event: KeyboardEvent): void {
  if (state.vault.state !== 'unlocked') return;
  const withCtrl = event.ctrlKey || event.metaKey;
  if (withCtrl && event.key.toLowerCase() === 'k') {
    event.preventDefault();
    openPalette();
    return;
  }
  if (withCtrl && event.key.toLowerCase() === 'f') {
    event.preventDefault();
    view.value = 'search';
    return;
  }
  if (withCtrl && event.key === ',') {
    event.preventDefault();
    view.value = 'settings';
    return;
  }
  if (withCtrl && event.key.toLowerCase() === 'l') {
    event.preventDefault();
    onLock();
    return;
  }
  if (withCtrl && event.shiftKey && event.key.toLowerCase() === 'r') {
    event.preventDefault();
    void reconnectRelay();
    return;
  }
  if (event.key === 'Escape') {
    closePalette();
    closePreview();
    closeChatSearch();
    closeSaveToPersonal();
    closePersonalPreview();
    forwardRequest.value = null;
    inviteDialog.value = null;
    replyTo.value = null;
    dragDepth.value = 0;
  }
}

watch(
  () => [state.activeChannelId, state.activePeerId] as const,
  () => {
    replyTo.value = null;
  },
);

watch(
  () => view.value,
  (next) => {
    setActiveView(next);
    if (next !== 'messages') dragDepth.value = 0;
    setDroppedFilesEnabled(next === 'messages');
    if (next === 'personal') {
      void loadPersonalDirs();
      void loadPersonalFiles();
    }
    if (next === 'files') {
      void loadAllAttachments();
    }
  },
  { immediate: true },
);

// 会话层（如点击新消息通知 Toast）可反向请求切换到消息视图。
watch(
  () => state.activeView,
  (next) => {
    if (view.value !== next) view.value = next;
  },
);

watch(
  () => activeMessages.value[activeMessages.value.length - 1]?.id,
  () => {
    const last = activeMessages.value[activeMessages.value.length - 1];
    if (last && !last.mine) liveSummary.value = t('{name} 发来消息', { name: last.senderName });
  },
);

onMounted(() => {
  ambientHasScene.value = appRoot.value?.querySelector('.ambient .scene') != null;
  void initSession();
  window.addEventListener('keydown', onGlobalKeydown);
  window.addEventListener('dragenter', onDragEnter);
  window.addEventListener('dragover', onDragOver);
  window.addEventListener('dragleave', onDragLeave);
  window.addEventListener('drop', onDrop);
});

onBeforeUnmount(() => {
  window.removeEventListener('keydown', onGlobalKeydown);
  window.removeEventListener('dragenter', onDragEnter);
  window.removeEventListener('dragover', onDragOver);
  window.removeEventListener('dragleave', onDragLeave);
  window.removeEventListener('drop', onDrop);
});
</script>

<template>
  <div ref="appRoot" class="app" :data-skin="state.preferences.theme === 'guixu' ? 'guixu' : undefined" :aria-busy="!state.ready">
    <!-- 归墟秘境皮肤：主界面低透明度 pc1-5 场景背景（叠加于 AmbientBackground 光斑/网格之下）；AmbientBackground 已自带场景层时不重复渲染 -->
    <div v-if="state.preferences.theme === 'guixu' && !ambientHasScene" class="guixu-scene" aria-hidden="true">
      <span class="guixu-scene-img" />
      <span class="guixu-scene-veil" />
      <span class="guixu-scene-rune" />
    </div>
    <AmbientBackground />
    <template v-if="!vaultLocked">
    <TitleBar
      :relay-online="state.relay.state === 'active'"
      :relay-label="relayLabel"
      :network-name="state.relay.networkName || ''"
      :has-conflict="hasConflict"
      :update-available="state.update.info?.hasUpdate === true"
      :update-downloading="
        state.update.downloading || state.update.progress?.phase === 'installing'
      "
      :update-version="state.update.info?.latestVersion ?? ''"
      :update-progress="state.update.progress?.percent ?? 0"
      :failed-count="state.failedMessages.length"
      :network-unread="otherNetworkUnreadTotal"
      @open-connect="view = 'connect'"
      @download-update="startUpdateDownload"
      @open-failed="failedDialogOpen = true"
    />

    <div v-if="failedDialogOpen" class="failed-overlay" @click.self="failedDialogOpen = false">
      <div class="failed-dialog" role="dialog" aria-modal="true" :aria-label="t('发送失败的消息')">
        <header class="failed-head">
          <h2 class="failed-title">{{ t('发送失败的消息') }} ({{ state.failedMessages.length }})</h2>
          <div class="failed-head-actions">
            <button
              v-if="state.failedMessages.length > 0"
              type="button"
              class="failed-clear"
              @click="onFailedClearAll"
            >
              {{ t('一键清理') }}
            </button>
            <button type="button" class="failed-close" @click="failedDialogOpen = false">{{ t('关闭') }}</button>
          </div>
        </header>
        <ul v-if="state.failedMessages.length > 0" class="failed-list">
          <li v-for="item in state.failedMessages" :key="item.id" class="failed-item">
            <div class="failed-top">
              <span class="failed-channel">{{ item.channelName }}</span>
              <span class="failed-tag">
                {{ item.conversation === 'direct' ? t('单聊') : t('群聊') }}
                <template v-if="item.peerName"> · {{ item.peerName }}</template>
              </span>
              <span class="failed-time">{{ new Date(item.ts).toLocaleString() }}</span>
            </div>
            <div class="failed-body">
              <span v-if="item.text !== null">{{ item.text }}</span>
              <span v-else>{{ item.kind === 2 || item.kind === 3 ? t('[文件]') : t('[消息]') }}</span>
            </div>
            <div class="failed-reason">{{ item.reason }}</div>
            <button
              type="button"
              class="failed-item-clear"
              :aria-label="t('清理') + '：' + item.channelName"
              :title="t('清理')"
              @click="onFailedDelete(item)"
            >
              {{ t('清理') }}
            </button>
          </li>
        </ul>
        <p v-else class="failed-empty">{{ t('暂无发送失败的消息') }}</p>
      </div>
    </div>

    <div class="body">
      <RailNav
        :active="view"
        :unread-total="unreadTotal"
        @select="view = $event"
        @lock="onLock"
      />

      <ChannelList
        v-if="showChannelList"
        :channels="state.channels"
        :active-channel-id="state.activeChannelId"
        :members="activeMembers"
        :active-peer-id="state.activePeerId"
        @select-channel="onSelectChannel"
        @select-group="onOpenGroup"
        @select-peer="onOpenDirect"
        @open-connect="view = 'connect'"
      />

      <main class="main" :data-file-drop-target="view === 'messages' ? '' : undefined">
        <template v-if="view === 'messages'">
          <template v-if="activeChannel">
            <ChannelHeader
              :channel="activeChannel"
              :relay="state.relay"
              :member-panel-open="state.memberPanelOpen"
              :direct="inDirectChat"
              :peer="activePeer"
              :self-name="selfName"
              @toggle-members="toggleMemberPanel"
              @reconnect="reconnectRelay"
              @copy-channel-id="onCopyChannelId"
              @copy-fingerprint="onCopyFingerprint"
              @open-search="openChatSearch"
            />

            <div class="message-area">
              <MessageList
                :messages="activeMessages"
                :transfers="activeTransfers"
                :members="activeMembers"
                :highlight-id="state.highlightMessageId"
                :direct="inDirectChat"
                :direct-peer-name="activePeer?.displayName ?? null"
                :self-name="selfName"
                :empty-text="inDirectChat ? t('暂无单聊消息') : ''"
                :debug-ciphertext="state.debugCiphertext"
                :debug-messages="state.debugMessages"
                @reply="onReply"
                @retry="onRetry"
                @copy="onCopy"
                @forward="openForwardMessage"
                @recall="onRecall"
                @file-download="onFileDownload"
                @file-forward="onFileForward"
                @file-preview="onFilePreview"
                @file-open-local="onFileOpenLocal"
                @file-accept="onFileAccept"
                @file-reject="onFileReject"
                @file-cancel="onFileCancel"
              />
            </div>

            <Composer
              :disabled="!composerEnabled"
              :offline="composerOffline"
              :offline-label="composerOfflineLabel"
              :disabled-placeholder="composerDisabledPlaceholder"
              :placeholder="inDirectChat ? t('输入单聊消息…') : ''"
              :allow-attach="true"
              :attachments="state.pendingAttachments"
              :reply-to="replyTo"
              :last-own-text="lastOwnText"
              :ephemeral-sec="state.ephemeralSec"
              @send="onSend"
              @cancel-reply="replyTo = null"
              @attach="onAttach"
              @paste-image="stagePastedImage"
              @remove-attachment="removePendingAttachment"
              @preview-attachment="onPreviewAttachment"
              @toggle-ephemeral="onToggleEphemeral"
              @set-ephemeral-sec="onSetEphemeralSec"
              @reconnect="reconnectRelay"
            />
          </template>

          <div v-else class="no-channel">
            <EmptyState :text="t('还没有信道')" :icon="Plus" />
            <button type="button" class="no-channel-btn" @click="view = 'connect'">
              {{ t('去连接页') }}
            </button>
          </div>
        </template>

        <template v-else-if="view === 'files'">
          <AllAttachmentsView
            :items="state.allAttachments.items"
            :channels="state.channels"
            :loading="state.allAttachments.loading"
            :error="state.allAttachments.error"
            @locate="onLocateAttachment"
            @preview="onAllAttachmentPreview"
            @open-local="onAllAttachmentOpenLocal"
            @download="onAllAttachmentDownload"
            @activate="onAllAttachmentActivate"
            @save-to-personal="onAllAttachmentSaveToPersonal"
            @refresh="onRefreshAttachments"
          />
        </template>

        <template v-else-if="view === 'personal'">
          <PersonalFilesView
            :dirs="state.personal.dirs"
            :files="state.personal.files"
            :current-dir-id="state.personal.currentDirId"
            :loading="state.personal.loading"
            :busy="state.personal.busy"
            :error="state.personal.error"
            @select-dir="selectPersonalDir"
            @create-dir="createPersonalDir"
            @rename-dir="renamePersonalDir"
            @move-dir="movePersonalDir"
            @delete-dir="deletePersonalDir"
            @upload="uploadPersonalFiles"
            @rename-file="renamePersonalFile"
            @move-file="movePersonalFile"
            @delete-file="deletePersonalFile"
            @preview-file="openPersonalPreview"
            @cleanup-cache="onCleanupPreviewCache"
          />
        </template>

        <ConnectView
          v-else-if="view === 'connect'"
          :vault="state.vault"
          :relay="state.relay"
          :networks="state.networks"
          :active-network-id="state.activeNetworkId"
          :channels="state.channels"
          :active-channel-id="state.activeChannelId"
          :watermark-busy-id="watermarkBusyId"
          @import-invite="onImportInvite"
          @export-invite="onExportInvite"
          @rotate-key="onRotateKey"
          @leave-channel="onLeaveChannel"
          @copy-channel-id="onCopyChannelId"
          @set-watermark="onSetWatermark"
        />

        <SearchView
          v-else-if="view === 'search'"
          :query="state.search.query"
          :hits="state.search.hits"
          :busy="state.search.busy"
          :ran="state.search.ran"
          :channels="state.channels"
          @search="searchMessages"
          @open="onSearchOpen"
          @clear="clearSearch"
        />

        <SettingsView
          v-else
          :vault="state.vault"
          :relay="state.relay"
          :app-info="state.appInfo"
          :preferences="state.preferences"
          :networks="state.networks"
          :active-network-id="state.activeNetworkId"
          :channels="state.channels"
          :screenshot="state.screenshot"
          :profile="state.profile"
        />
      </main>

      <MemberPanel
        v-if="memberPanelVisible"
        :online="onlineMembers"
        :offline="offlineMembers"
        :is-owner="activeChannel?.role === 'owner'"
        :channel-id="activeChannel?.id ?? ''"
        :attachments="state.attachments"
        :is-direct="inDirectChat"
        @close="toggleMemberPanel"
        @remove="onRemoveMember"
        @direct="onOpenDirect"
        @copy-channel-id="onCopyChannelId"
        @attachment-accept="onAttachmentAccept"
        @attachment-reject="onAttachmentReject"
        @attachment-cancel="onAttachmentCancel"
        @attachment-preview="onAttachmentPreview"
        @attachment-open-local="onAttachmentOpenLocal"
        @attachment-save="onAttachmentSave"
        @attachment-save-personal="onMemberAttachmentSavePersonal"
        @attachment-forward="onAttachmentForward"
      />
    </div>
    </template>

    <LockScreen
      v-if="vaultLocked"
      :vault="state.vault"
      :spaces="state.spaces"
      :busy="lockBusy"
      :error="lockError"
      :update-available="state.update.info?.hasUpdate === true"
      :update-downloading="
        state.update.downloading || state.update.progress?.phase === 'installing'
      "
      :update-version="state.update.info?.latestVersion ?? ''"
      :update-progress="state.update.progress?.percent ?? 0"
      @unlock="onUnlock"
      @create="onCreate"
      @switch-space="onSwitchSpace"
      @create-space="onCreateSpace"
      @download-update="startUpdateDownload"
    />

    <CommandPalette
      :open="state.paletteOpen"
      :channels="state.channels"
      :members="onlineMembers.concat(offlineMembers)"
      :relay-addr="state.relay.addr"
      @close="closePalette"
      @select-channel="onPaletteChannel"
      @lock="onLock"
      @reconnect="reconnectRelay"
      @settings="view = 'settings'"
    />

    <ForwardDialog
      :open="forwardRequest !== null"
      :channels="state.channels"
      :source="forwardLabel"
      :busy="forwardRequest?.busy ?? false"
      @close="forwardRequest = null"
      @pick="onForwardPick"
    />

    <InviteDialog
      :open="inviteDialog !== null"
      :mode="inviteDialog?.mode ?? 'export'"
      :channel-id="inviteDialog?.channelId ?? ''"
      :channel-name="inviteDialog?.channelName ?? ''"
      :network-name="inviteDialog?.networkName ?? ''"
      :network-addr="inviteDialog?.networkAddr ?? ''"
      :invite="inviteDialog?.invite ?? ''"
      :invite-file="inviteDialog?.inviteFile ?? ''"
      :watermark-enabled="inviteWatermarkEnabled"
      :watermark-busy="watermarkBusy"
      :busy="inviteDialog?.busy ?? false"
      :error="inviteDialog?.error ?? ''"
      @close="inviteDialog = null"
      @copy="onInviteCopy"
      @copy-channel-id="onCopyChannelId"
      @export-file="onInviteExportFile"
      @switch-mode="switchInviteMode"
      @set-watermark="onSetWatermark(inviteDialog?.channelId ?? '', $event)"
      @submit="onInviteSubmit"
    />

    <PreviewDialog
      :open="state.previewTransferId !== null"
      :transfer="previewTransfer"
      :content="state.previewContent"
      :loading="state.previewLoading"
      :error="state.previewError"
      @close="closePreview"
      @save="saveTransfer"
      @open-local="openTransferLocal"
      @retry="onPreviewRetry"
    />

    <ImageViewer
      :open="state.imageViewer !== null"
      :src="state.imageViewer?.src ?? ''"
      :name="state.imageViewer?.name ?? ''"
      :loading="state.imageViewer?.loading ?? false"
      :watermark-text="watermarkVisible ? watermarkText : null"
      @close="closeImageViewer"
    />

    <ChatSearchDialog
      :open="state.chatSearch.open"
      :channel-name="activeChannel?.name ?? ''"
      :direct="inDirectChat"
      :peer-name="activePeer?.displayName ?? null"
      :query="state.chatSearch.query"
      :hits="state.chatSearch.hits"
      :busy="state.chatSearch.busy"
      :ran="state.chatSearch.ran"
      @close="closeChatSearch"
      @search="searchChatConversation"
      @select="selectChatSearchHit"
    />

    <PersonalFilePreviewDialog
      :open="state.personal.previewFileId !== null"
      :file="previewPersonalFile"
      :preview="state.personal.preview"
      :loading="state.personal.previewLoading"
      :error="state.personal.previewError"
      @close="closePersonalPreview"
      @retry="onPersonalPreviewRetry"
    />

    <SaveToPersonalDialog
      :open="state.saveToPersonal !== null"
      :dirs="state.personal.dirs"
      :source-label="state.saveToPersonal?.label ?? ''"
      :busy="state.saveToPersonal?.busy ?? false"
      :error="state.saveToPersonal?.error ?? ''"
      @close="closeSaveToPersonal"
      @pick="confirmSaveToPersonal"
    />

    <FileDropOverlay :visible="dragVisible" />

    <ClipboardBar />

    <ConfirmDialog :request="state.confirm" @confirm="runConfirm" @cancel="closeConfirm" />

    <div class="too-small" role="alert">
      <span class="glyph" aria-hidden="true">▭</span>
      <p>{{ t('窗口过小') }}</p>
      <p class="hint">{{ t('最小 1180 × 720') }}</p>
    </div>

    <div class="sr-only" aria-live="polite">{{ liveSummary }}</div>

    <Teleport to="body">
      <WatermarkLayer v-if="watermarkVisible" :text="watermarkText" :opacity="0.12" />
    </Teleport>

    <Toast />
  </div>
</template>

<style scoped>
.app {
  position: relative;
  display: flex;
  flex-direction: column;
  height: 100%;
  min-height: 0;
  background: transparent;
  border-radius: var(--radius-window);
  /* clip：不产生滚动容器，避免焦点滚动把标题栏顶出视口 */
  overflow: clip;
}

/* 归墟秘境皮肤：主界面低透明度 pc1-5 场景（由 applyPreferences 注入的 --gui-scene 驱动） */
.guixu-scene {
  position: absolute;
  inset: 0;
  z-index: 0;
  overflow: hidden;
  pointer-events: none;
}

.guixu-scene-img {
  position: absolute;
  inset: 0;
  background-image: var(--gui-scene, none);
  background-size: cover;
  background-position: center;
  background-repeat: no-repeat;
  opacity: var(--gui-scene-opacity, 0.3);
  filter: saturate(0.86) brightness(0.92);
}

.guixu-scene-veil {
  position: absolute;
  inset: 0;
  background: var(--gui-scrim, transparent);
}

.guixu-scene-rune {
  position: absolute;
  inset: 0;
  background-image: var(--gui-rune, none);
  mix-blend-mode: screen;
  opacity: 0.9;
}

.body {
  position: relative;
  z-index: 2;
  display: flex;
  flex: 1;
  gap: 10px;
  min-height: 0;
  padding: 10px 12px 12px;
}

.body :deep(.rail),
.body :deep(.channel-list),
.body > .main,
.body :deep(.panel) {
  border: 1px solid var(--surface-border);
  border-radius: var(--radius-window);
  background: var(--surface-1);
  box-shadow: var(--shadow-soft);
  backdrop-filter: blur(18px) saturate(120%);
  overflow: hidden;
}

/* 图标栏 tooltip 向右展开，不能被圆角裁切；抬高层级避免被右侧会话列表/主区域遮挡。 */
.body :deep(.rail) {
  overflow: visible;
  position: relative;
  z-index: 10;
}

.main {
  position: relative;
  display: flex;
  flex: 1;
  flex-direction: column;
  min-width: 0;
  min-height: 0;
  background: var(--surface-1);
}

.message-area {
  position: relative;
  display: flex;
  flex: 1 1 auto;
  flex-direction: column;
  min-height: 0;
  overflow: hidden;
}

.main::before {
  content: '';
  position: absolute;
  inset: 0;
  z-index: 0;
  pointer-events: none;
  background:
    radial-gradient(700px 300px at 20% 0%, var(--ambient-a), transparent 70%),
    radial-gradient(600px 260px at 100% 0%, var(--ambient-b), transparent 70%);
  opacity: 0.35;
}

.main > * {
  position: relative;
  z-index: 1;
}

/* ---- 归墟秘境皮肤：外壳面板鎏金描边 + 主区青金/鎏金顶光（仅装饰，不改可读性） ---- */
.app[data-skin='guixu'] .body :deep(.rail),
.app[data-skin='guixu'] .body :deep(.channel-list),
.app[data-skin='guixu'] .body > .main,
.app[data-skin='guixu'] .body :deep(.panel) {
  border-color: rgba(217, 180, 90, 0.22);
  box-shadow: var(--shadow-soft), inset 0 1px 0 rgba(217, 180, 90, 0.1);
}

.app[data-skin='guixu'] .main::before {
  opacity: 0.7;
  background:
    radial-gradient(760px 320px at 18% 0%, var(--gui-cyan-soft), transparent 70%),
    radial-gradient(620px 280px at 100% 0%, var(--gui-gold-soft), transparent 70%);
}

.no-channel {
  position: relative;
  z-index: 1;
  display: flex;
  flex: 1;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: var(--space-3);
  min-height: 0;
}

.no-channel-btn {
  height: 34px;
  padding: 0 16px;
  border-radius: var(--radius-control);
  background: var(--accent);
  color: var(--on-accent);
  font-size: var(--fs-compact);
  font-weight: 600;
}

.no-channel-btn:hover {
  filter: brightness(1.06);
}

.too-small {
  /* 由媒体查询控制显隐：低于最小窗口 1180×720 时才出现（docs/06 §3） */
  display: none;
  position: fixed;
  inset: 0;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: var(--space-2);
  background: var(--bg-base);
  color: var(--text-secondary);
  z-index: calc(var(--z-overlay) + 1);
}

.too-small .glyph {
  font-size: 40px;
  line-height: 1;
  color: var(--text-muted);
}

.too-small .hint {
  color: var(--text-muted);
  font-size: var(--fs-badge);
}

@media (max-width: 1179px) {
  .too-small {
    display: flex;
  }
}

.failed-overlay {
  position: fixed;
  inset: 0;
  z-index: 60;
  display: flex;
  align-items: center;
  justify-content: center;
  background: rgba(0, 0, 0, 0.55);
}

.failed-dialog {
  width: min(560px, 92vw);
  max-height: 72vh;
  display: flex;
  flex-direction: column;
  padding: 16px;
  border-radius: 14px;
  background: var(--surface-1, var(--bg-elevated, #161b26));
  border: 1px solid var(--surface-border);
  box-shadow: 0 24px 60px rgba(0, 0, 0, 0.45);
  color: var(--text-primary);
}

.failed-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  margin-bottom: 10px;
}

.failed-head-actions {
  display: inline-flex;
  align-items: center;
  gap: 8px;
}

.failed-clear,
.failed-item-clear {
  border: 1px solid var(--surface-border);
  border-radius: 8px;
  background: transparent;
  color: var(--danger);
  padding: 3px 8px;
  font-size: 12px;
  cursor: pointer;
}

.failed-item-clear {
  margin-top: 6px;
}

.failed-title {
  margin: 0;
  font-size: 15px;
  font-weight: 650;
}

.failed-close {
  border: 1px solid var(--surface-border);
  border-radius: 8px;
  background: transparent;
  color: var(--text-secondary);
  padding: 4px 10px;
  cursor: pointer;
}

.failed-list {
  list-style: none;
  margin: 0;
  padding: 0;
  overflow-y: auto;
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.failed-item {
  padding: 10px 12px;
  border-radius: 10px;
  background: var(--surface-2, rgba(255, 255, 255, 0.04));
  border: 1px solid var(--surface-border);
}

.failed-top {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 8px;
  font-size: 11px;
  color: var(--text-muted);
}

.failed-channel {
  font-weight: 600;
  color: var(--text-primary);
}

.failed-time {
  margin-left: auto;
}

.failed-body {
  margin-top: 4px;
  font-size: 13px;
  word-break: break-word;
}

.failed-reason {
  margin-top: 4px;
  font-size: 11px;
  color: var(--danger);
}

.failed-empty {
  padding: 24px 0;
  text-align: center;
  color: var(--text-muted);
  font-size: 13px;
}
</style>
