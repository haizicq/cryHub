<script setup lang="ts">
import { computed, ref } from 'vue';
import { onLoad, onShow } from '@dcloudio/uni-app';
import '@/styles/index.css';
import type { Channel, NetworkProfile, NetworkTestResult } from '@/api';
import { t } from '@/i18n';
import { useChannelStore, useRelayStore, useToastStore, useVaultStore } from '@/stores';
import ActionSheet from '@/components/ui/ActionSheet.vue';
import AppModal from '@/components/ui/AppModal.vue';
import AppNav from '@/components/ui/AppNav.vue';
import ConfirmDialog from '@/components/ui/ConfirmDialog.vue';
import EmptyState from '@/components/ui/EmptyState.vue';
import TabBar from '@/components/ui/TabBar.vue';
import ToastHost from '@/components/ui/ToastHost.vue';
import UiIcon from '@/components/ui/UiIcon.vue';
import { navigateBackOr, useBackPress } from '@/components/ui/useBackPress';
import { useVaultGuard } from '@/components/ui/useVaultGuard';
import {
  formatUnread,
  initialOf,
  shortId,
  uiLabel,
} from '@/components/ui/labels';
import ChannelCreateSheet from '@/components/ChannelCreateSheet.vue';
import InviteExportSheet from '@/components/InviteExportSheet.vue';
import InviteImportSheet from '@/components/InviteImportSheet.vue';
import MemberPanel from '@/components/MemberPanel.vue';
import NetworkFormSheet from '@/components/NetworkFormSheet.vue';
import FailedBell from '@/components/FailedBell.vue';

useVaultGuard();

const relay = useRelayStore();
const channels = useChannelStore();
const toast = useToastStore();
const vault = useVaultStore();

const loaded = ref(false);
const refreshing = ref(false);
const switchingId = ref('');
const testingId = ref('');
const testResults = ref<Record<string, NetworkTestResult>>({});
const error = ref('');

const networkFormVisible = ref(false);
const editingNetwork = ref<NetworkProfile | null>(null);
const channelCreateVisible = ref(false);
const inviteImportVisible = ref(false);
const inviteExportVisible = ref(false);
const exportChannelId = ref('');
const exportChannelName = ref('');
const memberPanelVisible = ref(false);
const memberChannelId = ref('');
const channelMenuVisible = ref(false);
const menuChannelId = ref('');
const renameVisible = ref(false);
const renameTargetId = ref('');
const renameValue = ref('');
const renameBusy = ref(false);
const confirmKind = ref<'leave' | 'rotate' | 'deleteNetwork' | ''>('');
const confirmChannelId = ref('');
const confirmNetworkId = ref('');
const confirmBusy = ref(false);
const renameError = ref('');

const activeNetworkName = computed(() => relay.activeNetwork?.name ?? '');
const memberChannel = computed<Channel | null>(
  () => channels.channels.find((c) => c.id === memberChannelId.value) ?? null,
);
const menuChannel = computed<Channel | null>(
  () => channels.channels.find((c) => c.id === menuChannelId.value) ?? null,
);
const renameTarget = computed<Channel | null>(
  () => channels.channels.find((c) => c.id === renameTargetId.value) ?? null,
);
const confirmNetwork = computed<NetworkProfile | null>(
  () => relay.networks.find((n) => n.id === confirmNetworkId.value) ?? null,
);
const confirmChannel = computed<Channel | null>(
  () => channels.channels.find((c) => c.id === confirmChannelId.value) ?? null,
);

const relayActive = computed(() => relay.relayState.state === 'active');
const relayStateLabel = computed(() => t(`connect.relayState.${relay.relayState.state}`));

const channelMenuActions = computed(() => {
  const wmOn = menuChannel.value ? menuChannel.value.watermarkEnabled !== false : true;
  return [
    { key: 'members', label: t('connect.members'), icon: 'users' },
    {
      key: 'watermark',
      label: wmOn ? uiLabel('关闭消息水印', 'Turn watermark off') : uiLabel('开启消息水印', 'Turn watermark on'),
      icon: 'shield',
    },
    { key: 'export', label: t('connect.exportInvite'), icon: 'link' },
    { key: 'rename', label: t('connect.renameChannel'), icon: 'edit' },
    { key: 'rotate', label: t('connect.rotateKey'), icon: 'refresh' },
    { key: 'leave', label: t('connect.leave'), icon: 'log-out', danger: true },
  ];
});

const confirmTitle = computed(() => {
  if (confirmKind.value === 'leave') return t('connect.leave');
  if (confirmKind.value === 'rotate') return t('connect.rotateKey');
  if (confirmKind.value === 'deleteNetwork') return uiLabel('删除网络', 'Delete network');
  return '';
});
const confirmMessage = computed(() => {
  if (confirmKind.value === 'leave') {
    return uiLabel(
      '离开后将删除本机该信道的密钥与本地记录，无法继续解密历史消息，确认离开？',
      'Leaving deletes this device’s channel keys and local history; confirm?',
    );
  }
  if (confirmKind.value === 'rotate') {
    return uiLabel(
      '轮换密钥会生成新的信道密钥，用于后续消息与文件加密；请确认其他成员可重新同步。',
      'Rotating derives a new channel key for future messages/files; confirm members can resync.',
    );
  }
  if (confirmKind.value === 'deleteNetwork') {
    const name = confirmNetwork.value?.name ?? '';
    return uiLabel(`确认删除网络「${name}」？绑定信道的网络不可删除。`, `Delete network 「${name}」? Networks bound to a channel cannot be removed.`);
  }
  return '';
});
const confirmActionLabel = computed(() => {
  if (confirmKind.value === 'leave' || confirmKind.value === 'deleteNetwork') return t('common.delete');
  if (confirmKind.value === 'rotate') return t('common.confirm');
  return t('common.confirm');
});

useBackPress(() => {
  if (networkFormVisible.value) {
    networkFormVisible.value = false;
    return true;
  }
  if (channelCreateVisible.value) {
    channelCreateVisible.value = false;
    return true;
  }
  if (inviteImportVisible.value) {
    inviteImportVisible.value = false;
    return true;
  }
  if (inviteExportVisible.value) {
    inviteExportVisible.value = false;
    return true;
  }
  if (renameVisible.value) {
    renameVisible.value = false;
    return true;
  }
  if (confirmKind.value) {
    confirmKind.value = '';
    return true;
  }
  if (channelMenuVisible.value) {
    channelMenuVisible.value = false;
    return true;
  }
  if (memberPanelVisible.value) {
    memberPanelVisible.value = false;
    return true;
  }
  navigateBackOr('/pages/chat/index');
  return true;
});

onLoad(async () => {
  const st = await vault.init().catch(() => null);
  if (st && st.state !== 'unlocked') return;
  await reloadAll();
});

onShow(() => {
  if (loaded.value) void reloadQuiet();
});

async function reloadAll(): Promise<void> {
  error.value = '';
  try {
    await relay.load();
    await channels.load();
  } catch (err) {
    const e = err as { code?: string; message?: string };
    error.value = e.message ?? t('error.INTERNAL');
    toast.pushError({ code: e.code ?? 'INTERNAL', message: error.value });
  } finally {
    loaded.value = true;
  }
}

async function reloadQuiet(): Promise<void> {
  try {
    await relay.load();
    await channels.load();
    error.value = '';
  } catch {
    // 保留上次数据，由用户下拉重试
  }
}

async function onRefresherRefresh(): Promise<void> {
  if (refreshing.value) return;
  refreshing.value = true;
  try {
    await reloadAll();
  } finally {
    refreshing.value = false;
  }
}

function goSearch(): void {
  uni.navigateTo({ url: '/pages/search/index' });
}

function openNetworkForm(network: NetworkProfile | null): void {
  if (network && networkHidden(network)) return;
  editingNetwork.value = network;
  networkFormVisible.value = true;
}

function onNetworkSaved(): void {
  editingNetwork.value = null;
}

async function onTestNetwork(net: NetworkProfile): Promise<void> {
  if (testingId.value) return;
  testingId.value = net.id;
  try {
    const res = await relay.testNetwork({
      id: net.id,
      name: net.name,
      host: net.host,
      port: net.port,
      wsPort: net.wsPort,
      channelId: net.channelId,
      insecure: net.insecure,
      serverName: net.serverName,
      tlsCaFile: net.tlsCaFile,
    });
    testResults.value = { ...testResults.value, [net.id]: res };
  } finally {
    testingId.value = '';
  }
}

async function onSwitchNetwork(net: NetworkProfile): Promise<void> {
  if (switchingId.value) return;
  switchingId.value = net.id;
  try {
    const res = await relay.switchNetwork(net.id);
    toast.success(uiLabel(`已切换到网络「${net.name}」`, `Switched to network "${net.name}"`));
    if (res.channel?.id) {
      channels.setActiveChannel(res.channel.id);
      uni.navigateTo({ url: `/pages/chat/index?channelId=${res.channel.id}` });
    }
  } catch (err) {
    const e = err as { code?: string; message?: string };
    toast.pushError({ code: e.code ?? 'INTERNAL', message: e.message ?? t('error.INTERNAL') });
  } finally {
    switchingId.value = '';
  }
}

function askDeleteNetwork(net: NetworkProfile): void {
  confirmNetworkId.value = net.id;
  confirmKind.value = 'deleteNetwork';
}

function openChannelMenu(channel: Channel): void {
  menuChannelId.value = channel.id;
  channelMenuVisible.value = true;
}

async function toggleChannelWatermark(ch: Channel): Promise<void> {
  const next = ch.watermarkEnabled === false;
  try {
    const updated = await channels.setWatermark(ch.id, next);
    channels.upsertChannel(updated);
    toast.success(next ? uiLabel('已开启消息水印', 'Watermark enabled') : uiLabel('已关闭消息水印', 'Watermark disabled'));
  } catch (err) {
    const e = err as { code?: string; message?: string };
    toast.pushError({ code: e.code ?? 'INTERNAL', message: e.message ?? t('error.INTERNAL') });
  }
}

function onChannelMenuSelect(key: string): void {
  const ch = menuChannel.value;
  if (!ch) return;
  if (key === 'members') openMembers(ch);
  else if (key === 'watermark') void toggleChannelWatermark(ch);
  else if (key === 'export') openExport(ch);
  else if (key === 'rename') openRename(ch);
  else if (key === 'rotate') {
    confirmChannelId.value = ch.id;
    confirmKind.value = 'rotate';
  } else if (key === 'leave') {
    confirmChannelId.value = ch.id;
    confirmKind.value = 'leave';
  }
}

function openMembers(ch: Channel): void {
  memberChannelId.value = ch.id;
  memberPanelVisible.value = true;
}

function openExport(ch: Channel): void {
  exportChannelId.value = ch.id;
  exportChannelName.value = ch.name;
  inviteExportVisible.value = true;
}

function openRename(ch: Channel): void {
  renameTargetId.value = ch.id;
  renameValue.value = ch.name;
  renameError.value = '';
  renameVisible.value = true;
}

async function submitRename(): Promise<void> {
  if (renameBusy.value) return;
  const ch = renameTarget.value;
  if (!ch) return;
  const name = renameValue.value.trim();
  if (!name) {
    renameError.value = uiLabel('请输入信道名称', 'Enter a channel name');
    return;
  }
  renameBusy.value = true;
  try {
    await channels.rename(ch.id, name);
    toast.success(uiLabel('信道已重命名', 'Channel renamed'));
    renameVisible.value = false;
  } catch (err) {
    const e = err as { code?: string; message?: string };
    renameError.value = e.message ?? t('error.INTERNAL');
    toast.pushError({ code: e.code ?? 'INTERNAL', message: renameError.value });
  } finally {
    renameBusy.value = false;
  }
}

async function confirmSubmit(): Promise<void> {
  if (confirmBusy.value) return;
  const kind = confirmKind.value;
  confirmBusy.value = true;
  try {
    if (kind === 'leave' && confirmChannelId.value) {
      await channels.leave(confirmChannelId.value);
      toast.success(uiLabel('已离开信道', 'Left channel'));
    } else if (kind === 'rotate' && confirmChannelId.value) {
      await channels.rotateKey(confirmChannelId.value);
      toast.success(uiLabel('信道密钥已轮换', 'Channel key rotated'));
    } else if (kind === 'deleteNetwork' && confirmNetworkId.value) {
      await relay.removeNetwork(confirmNetworkId.value);
      toast.success(uiLabel('网络已删除', 'Network removed'));
    }
    confirmKind.value = '';
  } catch (err) {
    const e = err as { code?: string; message?: string };
    toast.pushError({ code: e.code ?? 'INTERNAL', message: e.message ?? t('error.INTERNAL') });
  } finally {
    confirmBusy.value = false;
  }
}

function openChat(ch: Channel): void {
  channels.setActiveChannel(ch.id);
  uni.navigateTo({ url: `/pages/chat/index?channelId=${ch.id}` });
}

function onStartDirect(peerId: string): void {
  const ch = memberChannel.value;
  memberPanelVisible.value = false;
  if (!ch) return;
  channels.setActiveChannel(ch.id);
  uni.navigateTo({ url: `/pages/chat/index?channelId=${ch.id}&peerId=${peerId}` });
}

function onChannelCreated(ch: Channel): void {
  channels.setActiveChannel(ch.id);
  uni.navigateTo({ url: `/pages/chat/index?channelId=${ch.id}` });
}

function onInviteImported(ch: Channel): void {
  toast.info(uiLabel(`已加入「${ch.name}」，点击卡片进入会话`, `Joined "${ch.name}"; tap the card to open chat`));
}

function previewText(ch: Channel): string {
  const m = ch.lastMessage;
  if (!m) return uiLabel('暂无消息', 'No messages yet');
  const body = m.text ?? uiLabel('[文件]', '[File]');
  return `${shortId(m.senderId, 4)}: ${body}`;
}

function networkTestResult(id: string): NetworkTestResult | null {
  return testResults.value[id] ?? null;
}

function testMessage(id: string): string {
  const res = testResults.value[id];
  if (!res) return '';
  return res.ok ? t('connect.testOk', { ms: res.latencyMs }) : t('connect.testFail', { message: res.message });
}

function unreadOf(ch: Channel): number {
  return (ch.unread ?? 0) + (ch.dmUnread ?? 0);
}

function networkHidden(net: NetworkProfile): boolean {
  return net.private === true && net.owned !== true;
}

function relayAddrText(net: NetworkProfile): string {
  if (networkHidden(net)) return uiLabel('私密服务 · 地址与端口已隐藏', 'Private service · address hidden');
  return `${net.insecure ? 'ws' : 'wss'}://${net.host}:${net.wsPort || (net.port === 9443 ? 9444 : Math.min(65535, net.port + 1))}/ws/relay`;
}
</script>

<template>
  <view class="page">
    <AppNav :title="t('connect.title')" :show-back="false">
      <template #right>
        <FailedBell />
        <view class="icon-btn" role="button" :aria-label="t('nav.search')" @tap="goSearch">
          <UiIcon name="search" :size="21" />
        </view>
      </template>
    </AppNav>

    <scroll-view
      scroll-y
      class="page-body"
      refresher-enabled
      :refresher-triggered="refreshing"
      @refresherrefresh="onRefresherRefresh"
    >
      <view class="page-content pt-3 connect-body">
        <!-- 中继连接状态 -->
        <view class="relay-banner" :class="`relay-banner--${relay.relayState.state}`">
          <view class="relay-banner__pulse">
            <UiIcon :name="relayActive ? 'wifi' : 'wifi_off'" :size="20" />
          </view>
          <view class="relay-banner__main">
            <view class="relay-banner__title">
              <text>{{ relayStateLabel }}</text>
              <text v-if="relayActive" class="tag tag--success">{{ uiLabel('加密通道就绪', 'Encrypted') }}</text>
              <text v-else class="tag tag--muted">{{ uiLabel('未连接', 'Offline') }}</text>
            </view>
            <text class="relay-banner__sub">
              {{ activeNetworkName || uiLabel('尚未选择网络', 'No active network') }}
              <template v-if="relay.relayState.addr"> · {{ relay.relayState.addr }}</template>
            </text>
            <text v-if="relay.relayState.lastError" class="relay-banner__sub text-danger">
              {{ relay.relayState.lastError.message }}
            </text>
          </view>
          <view
            class="icon-btn"
            role="button"
            :aria-label="t('connect.reconnect')"
            @tap="relay.reconnect().catch(() => undefined)"
          >
            <UiIcon name="refresh" :size="19" />
          </view>
        </view>

        <view v-if="error" class="notice notice--danger">
          <view class="notice__icon"><UiIcon name="alert" :size="16" /></view>
          <text class="flex-1 fs-compact">{{ error }}</text>
        </view>

        <!-- 网络列表 -->
        <view class="section-head">
          <view class="flex items-center gap-2">
            <text class="section-title">{{ t('connect.networks') }}</text>
            <text class="section-count">{{ relay.networks.length }}</text>
          </view>
          <view class="icon-btn icon-btn--plain icon-btn--accent" role="button" :aria-label="t('connect.newNetwork')" @tap="openNetworkForm(null)">
            <UiIcon name="plus" :size="20" />
          </view>
        </view>

        <view v-if="relay.networks.length === 0" class="card">
          <EmptyState
            icon="wifi"
            :title="uiLabel('还没有中继网络', 'No relay networks')"
            :description="uiLabel('添加中继地址后即可创建或加入信道。', 'Add a relay address to create or join channels.')"
          >
            <view class="btn btn--primary btn--sm" role="button" @tap="openNetworkForm(null)">
              <UiIcon name="plus" :size="15" />
              <text>{{ t('connect.newNetwork') }}</text>
            </view>
          </EmptyState>
        </view>

        <view
          v-for="net in relay.networks"
          :key="net.id"
          class="card net-card"
          :class="{ 'net-card--active': net.id === relay.activeNetworkId }"
        >
          <view class="net-card__head">
            <view class="net-card__icon">
              <UiIcon name="wifi" :size="19" />
            </view>
            <view class="net-card__main">
              <view class="net-card__name">
                <text>{{ net.name }}</text>
                <text v-if="net.private" class="tag tag--warning">{{ uiLabel('私密服务', 'Private') }}</text>
                <text v-if="net.id === relay.activeNetworkId" class="tag tag--accent">{{ t('connect.active') }}</text>
                <text v-if="!networkHidden(net) && net.insecure" class="tag tag--warning">{{ uiLabel('明文 ws', 'Insecure ws') }}</text>
              </view>
              <text class="net-card__addr">{{ relayAddrText(net) }}</text>
            </view>
            <view v-if="!networkHidden(net)" class="icon-btn icon-btn--plain" role="button" :aria-label="uiLabel('编辑网络', 'Edit network')" @tap="openNetworkForm(net)">
              <UiIcon name="edit" :size="18" />
            </view>
            <view v-if="!networkHidden(net)" class="icon-btn icon-btn--plain" role="button" :aria-label="uiLabel('删除网络', 'Delete network')" @tap="askDeleteNetwork(net)">
              <UiIcon name="trash" :size="18" />
            </view>
          </view>

          <view class="net-card__tags">
            <text class="tag">
              <UiIcon name="key" :size="12" />
              <text class="mono">{{ net.channelId || uiLabel('未绑定信道', 'No channel') }}</text>
            </text>
            <text v-if="!networkHidden(net) && net.serverName" class="tag">{{ uiLabel('SNI', 'SNI') }} {{ net.serverName }}</text>
            <text v-if="!networkHidden(net) && net.tlsCaFile" class="tag">{{ uiLabel('自定义 CA', 'Custom CA') }}</text>
          </view>

          <view
            v-if="networkTestResult(net.id)"
            class="test-result"
            :class="networkTestResult(net.id)?.ok ? 'test-result--ok' : 'test-result--fail'"
          >
            <UiIcon :name="networkTestResult(net.id)?.ok ? 'check' : 'alert'" :size="15" />
            <text class="flex-1">{{ testMessage(net.id) }}</text>
          </view>

          <view class="net-card__actions">
            <view
              v-if="!networkHidden(net)"
              class="icon-btn icon-btn--plain"
              :class="{ 'btn--loading': testingId === net.id }"
              role="button"
              :aria-label="testingId === net.id ? t('connect.testing') : t('connect.test')"
              @tap="onTestNetwork(net)"
            >
              <view v-if="testingId === net.id" class="spinner spinner--sm" />
              <UiIcon v-else name="wifi" :size="18" />
            </view>
            <view
              class="icon-btn"
              :class="[{ 'icon-btn--accent': net.id === relay.activeNetworkId }, { 'btn--loading': switchingId === net.id }]"
              role="button"
              :aria-label="net.id === relay.activeNetworkId ? uiLabel('重新连接', 'Reconnect') : t('connect.setActive')"
              @tap="onSwitchNetwork(net)"
            >
              <view v-if="switchingId === net.id" class="spinner spinner--sm" />
              <UiIcon v-else :name="net.id === relay.activeNetworkId ? 'refresh' : 'check'" :size="19" />
            </view>
          </view>
        </view>

        <!-- 信道列表 -->
        <view class="section-head connect-channels-head">
          <view class="flex items-center gap-2">
            <text class="section-title">{{ t('connect.channels') }}</text>
            <text class="section-count">{{ channels.sortedChannels.length }}</text>
          </view>
          <view class="flex gap-2">
            <view class="icon-btn icon-btn--plain" role="button" :aria-label="t('connect.joinInvite')" @tap="inviteImportVisible = true">
              <UiIcon name="link" :size="19" />
            </view>
            <view class="icon-btn icon-btn--plain icon-btn--accent" role="button" :aria-label="uiLabel('新建信道', 'New channel')" @tap="channelCreateVisible = true">
              <UiIcon name="plus" :size="20" />
            </view>
          </view>
        </view>

        <view v-if="channels.sortedChannels.length === 0" class="card">
          <EmptyState
            icon="message"
            :title="uiLabel('还没有信道', 'No channels yet')"
            :description="uiLabel('新建信道，或通过邀请加入。', 'Create a channel or join via invite.')"
          >
            <view class="flex gap-2">
              <view class="btn btn--primary btn--sm" role="button" @tap="channelCreateVisible = true">
                <UiIcon name="plus" :size="15" />
                <text>{{ t('connect.newChannel') }}</text>
              </view>
              <view class="btn btn--ghost btn--sm" role="button" @tap="inviteImportVisible = true">
                <UiIcon name="link" :size="15" />
                <text>{{ t('connect.joinInvite') }}</text>
              </view>
            </view>
          </EmptyState>
        </view>

        <view
          v-for="ch in channels.sortedChannels"
          :key="ch.id"
          class="card channel-card"
          @tap="openChat(ch)"
        >
          <view class="channel-card__head">
            <view class="channel-avatar channel-avatar--flat">
              <text>{{ initialOf(ch.name) }}</text>
            </view>
            <view class="channel-card__main">
              <view class="channel-card__name-row">
                <text class="channel-card__name">{{ ch.name }}</text>
                <text class="tag" :class="ch.role === 'owner' ? 'tag--warning' : 'tag--muted'">
                  {{ ch.role === 'owner' ? t('connect.role.owner') : t('connect.role.member') }}
                </text>
                <text v-if="unreadOf(ch) > 0" class="unread-badge">{{ formatUnread(unreadOf(ch)) }}</text>
              </view>
              <view class="channel-card__meta">
                <text>{{ ch.memberCount }} {{ uiLabel('成员', 'members') }} · {{ ch.onlineCount }} {{ t('connect.online') }}</text>
                <text v-if="ch.networkName">· {{ ch.networkName }}</text>
                <text class="mono">· {{ shortId(ch.id, 4) }}</text>
              </view>
            </view>
            <view class="icon-btn icon-btn--plain" role="button" :aria-label="t('common.more')" @tap.stop="openChannelMenu(ch)">
              <UiIcon name="more" :size="20" />
            </view>
          </view>

          <view class="channel-card__preview">
            <UiIcon name="message" :size="14" />
            <text class="channel-card__preview-text">{{ previewText(ch) }}</text>
          </view>

          <view class="channel-card__foot">
            <view class="channel-card__meta">
              <text class="mono">{{ uiLabel('密钥', 'Key') }} {{ shortId(ch.keyId, 4) }}</text>
            </view>
            <view class="channel-card__enter">
              <text>{{ uiLabel('进入会话', 'Open chat') }}</text>
              <UiIcon name="chevron-right" :size="15" />
            </view>
          </view>
        </view>

        <view style="height: 8px" />
      </view>
    </scroll-view>

    <TabBar active="connect" />

    <NetworkFormSheet
      :visible="networkFormVisible"
      :network="editingNetwork"
      @close="networkFormVisible = false"
      @saved="onNetworkSaved"
    />
    <ChannelCreateSheet
      :visible="channelCreateVisible"
      @close="channelCreateVisible = false"
      @created="onChannelCreated"
    />
    <InviteImportSheet
      :visible="inviteImportVisible"
      @close="inviteImportVisible = false"
      @imported="onInviteImported"
    />
    <InviteExportSheet
      :visible="inviteExportVisible"
      :channel-id="exportChannelId"
      :channel-name="exportChannelName"
      @close="inviteExportVisible = false"
    />
    <MemberPanel
      v-if="memberChannel"
      :visible="memberPanelVisible"
      :channel="memberChannel"
      :hide-sas="true"
      @close="memberPanelVisible = false"
      @start-direct="onStartDirect"
    />
    <ActionSheet
      :visible="channelMenuVisible"
      :title="menuChannel?.name || t('common.more')"
      :actions="channelMenuActions"
      @select="onChannelMenuSelect"
      @close="channelMenuVisible = false"
    />

    <!-- 重命名弹层 -->
    <AppModal :visible="renameVisible" :title="t('connect.renameChannel')" @close="renameVisible = false">
      <view class="sheet-stack">
        <view class="field">
          <text class="field-label">{{ t('connect.channelName') }}</text>
          <view class="input-wrap">
            <input v-model="renameValue" class="input-el" type="text" :maxlength="32" @confirm="submitRename" />
          </view>
        </view>
        <text v-if="renameError" class="error-text">{{ renameError }}</text>
      </view>
      <template #footer>
        <view class="btn btn--ghost" role="button" @tap="renameVisible = false">{{ t('common.cancel') }}</view>
        <view class="btn btn--primary" :class="{ 'btn--loading': renameBusy }" role="button" @tap="submitRename">
          <view v-if="renameBusy" class="spinner spinner--sm spinner--light" />
          <UiIcon v-else name="check" :size="17" />
          <text>{{ t('common.save') }}</text>
        </view>
      </template>
    </AppModal>

    <ConfirmDialog
      :visible="!!confirmKind"
      :title="confirmTitle"
      :message="confirmMessage"
      :confirm-text="confirmActionLabel"
      :danger="confirmKind !== 'rotate'"
      :busy="confirmBusy"
      @confirm="confirmSubmit"
      @cancel="confirmKind = ''"
    />
    <ToastHost />
  </view>
</template>

<style scoped>
.connect-body {
  display: flex;
  flex-direction: column;
  gap: 14px;
}

.connect-channels-head {
  margin-top: 6px;
}

.channel-avatar--flat {
  background: var(--accent-soft);
  color: var(--accent);
}
</style>
