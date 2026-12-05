<script setup lang="ts">
/** 应用外壳：装配布局、快捷键与全局状态（docs/06 §2/§3）。 */
import { FolderDown, Settings } from 'lucide-vue-next';
import { computed, onBeforeUnmount, onMounted, ref } from 'vue';

import type { AppError, Message } from '@/bridge/types';
import ChannelHeader from '@/components/ChannelHeader.vue';
import ChannelList from '@/components/ChannelList.vue';
import CommandPalette from '@/components/CommandPalette.vue';
import Composer from '@/components/Composer.vue';
import ConfirmDialog from '@/components/ConfirmDialog.vue';
import EmptyState from '@/components/EmptyState.vue';
import LockScreen from '@/components/LockScreen.vue';
import MemberPanel from '@/components/MemberPanel.vue';
import MessageList from '@/components/MessageList.vue';
import RailNav from '@/components/RailNav.vue';
import TitleBar from '@/components/TitleBar.vue';
import Toast from '@/components/Toast.vue';
import {
  activeChannel,
  activeMessages,
  askConfirm,
  closeConfirm,
  closePalette,
  createChannel,
  createVault,
  importInvite,
  initSession,
  leaveChannel,
  lockVault,
  offlineMembers,
  onlineMembers,
  openPalette,
  recallMessage,
  reconnectRelay,
  resendMessage,
  rotateKey,
  runConfirm,
  selectChannel,
  sendMessage,
  state,
  toggleMemberPanel,
  unreadTotal,
  unlockVault,
} from '@/state/session';
import type { RailView } from '@/utils/nav';
import { pushToast } from '@/state/toast';

const view = ref<RailView>('messages');
const replyTo = ref<Message | null>(null);
const lockBusy = ref(false);
const lockError = ref<AppError | null>(null);

const vaultLocked = computed(() => state.vault.state !== 'unlocked');
const composerEnabled = computed(
  () => state.vault.state === 'unlocked' && state.relay.state === 'active' && activeChannel.value !== null,
);

const relayLabel = computed(() => {
  switch (state.relay.state) {
    case 'active':
      return '已连接';
    case 'connecting':
      return '连接中';
    case 'handshaking':
      return '握手中';
    case 'backoff':
      return '重连中';
    default:
      return '已断开';
  }
});

async function onUnlock(password: string): Promise<void> {
  lockBusy.value = true;
  lockError.value = null;
  const ok = await unlockVault(password);
  if (!ok) lockError.value = state.lastError;
  lockBusy.value = false;
}

async function onCreate(password: string): Promise<void> {
  lockBusy.value = true;
  lockError.value = null;
  const ok = await createVault(password);
  if (!ok) lockError.value = state.lastError;
  lockBusy.value = false;
}

function onLock(): void {
  if (state.vault.state === 'unlocked') void lockVault();
}

function onSend(text: string): void {
  const reply = replyTo.value?.id ?? null;
  replyTo.value = null;
  void sendMessage(text, reply);
}

function onReply(messageId: string): void {
  const message = activeMessages.value.find((item) => item.id === messageId);
  if (message) replyTo.value = message;
}

function onMore(messageId: string): void {
  const message = activeMessages.value.find((item) => item.id === messageId);
  if (!message) return;

  if (message.mine && !message.recalled) {
    askConfirm({
      title: '撤回消息',
      body: '撤回后双方都会看到「已撤回」，不可恢复。',
      confirmLabel: '撤回',
      danger: true,
      run: () => recallMessage(message),
    });
    return;
  }

  if (message.text !== null) {
    void navigator.clipboard
      .writeText(message.text)
      .then(() => pushToast('已复制', 'success'))
      .catch(() => pushToast('复制失败', 'danger'));
  }
}

function onRetry(messageId: string): void {
  const message = activeMessages.value.find((item) => item.id === messageId);
  if (message) void resendMessage(message);
}

let channelSeq = 0;

function onCreateChannel(): void {
  channelSeq += 1;
  void createChannel(`新信道 ${channelSeq}`);
}

function onImportInvite(): void {
  void importInvite('cryhub://invite/demo');
}

function onRotateKey(channelId: string): void {
  askConfirm({
    title: '轮换密钥',
    body: '轮换后新消息使用新密钥，历史消息仍可读。',
    confirmLabel: '轮换',
    danger: false,
    run: () => rotateKey(channelId),
  });
}

function onLeaveChannel(channelId: string): void {
  askConfirm({
    title: '离开信道',
    body: '离开后本地消息将被清除，需要重新邀请才能加入。',
    confirmLabel: '离开',
    danger: true,
    run: () => leaveChannel(channelId),
  });
}

function onGlobalKeydown(event: KeyboardEvent): void {
  const withCtrl = event.ctrlKey || event.metaKey;
  if (withCtrl && event.key.toLowerCase() === 'k') {
    event.preventDefault();
    openPalette();
    return;
  }
  if (withCtrl && event.key.toLowerCase() === 'l') {
    event.preventDefault();
    onLock();
    return;
  }
  if (event.key === 'Escape') {
    closePalette();
    replyTo.value = null;
  }
}

onMounted(() => {
  void initSession();
  window.addEventListener('keydown', onGlobalKeydown);
});

onBeforeUnmount(() => {
  window.removeEventListener('keydown', onGlobalKeydown);
});
</script>

<template>
  <div class="app" :aria-busy="!state.ready">
    <TitleBar :relay-online="state.relay.state === 'active'" :relay-label="relayLabel" />

    <div class="body">
      <RailNav
        :active="view"
        :unread-total="unreadTotal"
        @select="view = $event"
        @search="openPalette"
        @lock="onLock"
      />

      <ChannelList
        v-if="view === 'messages'"
        :channels="state.channels"
        :active-id="state.activeChannelId"
        @select="selectChannel"
        @create="onCreateChannel"
        @import-invite="onImportInvite"
      />

      <main class="main">
        <template v-if="view === 'messages'">
          <ChannelHeader
            :channel="activeChannel"
            :relay="state.relay"
            :member-panel-open="state.memberPanelOpen"
            @toggle-members="toggleMemberPanel"
            @rotate-key="onRotateKey"
            @leave="onLeaveChannel"
            @reconnect="reconnectRelay"
          />

          <MessageList
            :messages="activeMessages"
            @reply="onReply"
            @more="onMore"
            @retry="onRetry"
          />

          <Composer
            :disabled="!composerEnabled"
            :offline="state.relay.state !== 'active'"
            :reply-to="replyTo"
            @send="onSend"
            @cancel-reply="replyTo = null"
            @attach="pushToast('本轮不做文件传输', 'warning')"
            @reconnect="reconnectRelay"
          />
        </template>

        <EmptyState
          v-else-if="view === 'files'"
          text="暂无文件"
          :icon="FolderDown"
        />

        <EmptyState v-else text="设置暂未实现" :icon="Settings" />
      </main>

      <MemberPanel
        v-if="view === 'messages' && state.memberPanelOpen"
        :online="onlineMembers"
        :offline="offlineMembers"
        :is-owner="activeChannel?.role === 'owner'"
        @close="toggleMemberPanel"
        @remove="pushToast('移除成员需 Go 内核支持', 'warning')"
      />
    </div>

    <LockScreen
      v-if="vaultLocked"
      :vault="state.vault"
      :busy="lockBusy"
      :error="lockError"
      @unlock="onUnlock"
      @create="onCreate"
    />

    <CommandPalette
      :open="state.paletteOpen"
      :channels="state.channels"
      :members="onlineMembers.concat(offlineMembers)"
      :relay-addr="state.relay.addr"
      @close="closePalette"
      @select-channel="selectChannel"
      @lock="onLock"
      @reconnect="reconnectRelay"
      @settings="view = 'settings'"
    />

    <ConfirmDialog :request="state.confirm" @confirm="runConfirm" @cancel="closeConfirm" />

    <div class="too-small" role="alert">
      <span class="glyph" aria-hidden="true">▭</span>
      <p>窗口过小</p>
      <p class="hint">最小 1180 × 720</p>
    </div>

    <Toast />
  </div>
</template>

<style scoped>
.app {
  display: flex;
  flex-direction: column;
  height: 100%;
  min-height: 0;
  background: var(--bg-base);
  border-radius: var(--radius-window);
  /* clip：不产生滚动容器，避免焦点滚动把 40px 标题栏顶出视口 */
  overflow: clip;
}

.body {
  position: relative;
  display: flex;
  flex: 1;
  min-height: 0;
}

.main {
  display: flex;
  flex: 1;
  flex-direction: column;
  min-width: 0;
  min-height: 0;
  background: var(--bg-base);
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
</style>
