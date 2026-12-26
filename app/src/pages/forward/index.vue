<script setup lang="ts">
import { computed, ref } from 'vue';
import { onLoad } from '@dcloudio/uni-app';
import '@/styles/index.css';
import type { GlobalAttachment } from '@/api';
import { t } from '@/i18n';
import {
  useChannelStore,
  useToastStore,
  useTransferStore,
  useVaultStore,
} from '@/stores';
import { classifyPreview } from '@/utils/preview';
import AppNav from '@/components/ui/AppNav.vue';
import EmptyState from '@/components/ui/EmptyState.vue';
import ToastHost from '@/components/ui/ToastHost.vue';
import UiIcon from '@/components/ui/UiIcon.vue';
import { useVaultGuard } from '@/components/ui/useVaultGuard';
import { navigateBackOr, useBackPress } from '@/components/ui/useBackPress';
import {
  fileKindIcon,
  formatBytes,
  initialOf,
  memberStatusText,
  shortId,
  uiLabel,
} from '@/components/ui/labels';

useVaultGuard();

const vault = useVaultStore();
const channels = useChannelStore();
const transfers = useTransferStore();
const toast = useToastStore();

const transferId = ref('');
const fromChannelId = ref('');

useBackPress(() => {
  const fallback = fromChannelId.value
    ? `/pages/chat/index?channelId=${fromChannelId.value}&group=1`
    : '/pages/chat/index';
  navigateBackOr(fallback);
  return true;
});
const loading = ref(true);
const error = ref('');
const targetChannelId = ref('');
const targetPeerId = ref<string | null>(null);
const forwarding = ref(false);

const source = computed<GlobalAttachment | null>(
  () => transfers.allAttachments.find((a) => a.id === transferId.value) ?? null,
);
const targetChannel = computed(
  () => channels.channels.find((c) => c.id === targetChannelId.value) ?? null,
);
const targetMembers = computed(() => {
  const list = channels.membersByChannel[targetChannelId.value] ?? [];
  return list.filter((m) => !m.isSelf).sort((a, b) => {
    const ra = a.status === 'online' ? 0 : 1;
    const rb = b.status === 'online' ? 0 : 1;
    return ra - rb || a.displayName.localeCompare(b.displayName);
  });
});
const targetPeerName = computed(() => {
  if (!targetPeerId.value) return '';
  return (
    targetMembers.value.find((m) => m.id === targetPeerId.value)?.displayName ??
    shortId(targetPeerId.value, 4)
  );
});
const targetSummary = computed(() => {
  if (!targetChannel.value) return uiLabel('请选择目标', 'Choose a target');
  if (targetPeerId.value) {
    return `${targetChannel.value.name} · ${uiLabel('单聊', 'Direct')} · ${targetPeerName.value}`;
  }
  return `${targetChannel.value.name} · ${uiLabel('群聊', 'Group')}`;
});
const sourcePreviewKind = computed(() => {
  if (source.value) return source.value.previewKind;
  return 'unsupported';
});

onLoad(async (query?: Record<string, unknown>) => {
  const st = await vault.init().catch(() => null);
  if (!st || st.state !== 'unlocked') return;
  transferId.value = String(query?.transferId ?? '');
  fromChannelId.value = String(query?.fromChannelId ?? '').toUpperCase();
  const messageId = String(query?.messageId ?? '');
  loading.value = true;
  error.value = '';
  try {
    if (channels.channels.length === 0) await channels.load();
    await transfers.loadAllAttachments();
    if (!transferId.value && messageId) {
      const hit = transfers.allAttachments.find(
        (a) =>
          a.messageId === messageId &&
          (!fromChannelId.value || a.channelId === fromChannelId.value),
      );
      if (hit) transferId.value = hit.id;
    }
    if (!transferId.value) {
      error.value = uiLabel('未找到要转发的附件，请从附件清单或消息文件卡片发起转发。', 'Attachment not found. Start forwarding from an attachment list or file card.');
    } else if (fromChannelId.value) {
      await channels.loadMembers(fromChannelId.value).catch(() => undefined);
    }
  } catch (err) {
    const e = err as { code?: string; message?: string };
    error.value = e.message ?? t('error.INTERNAL');
  } finally {
    loading.value = false;
  }
});

async function selectChannel(id: string): Promise<void> {
  targetChannelId.value = id;
  targetPeerId.value = null;
  try {
    await channels.loadMembers(id);
  } catch (err) {
    const e = err as { code?: string; message?: string };
    toast.pushError({ code: e.code ?? 'INTERNAL', message: e.message ?? t('error.INTERNAL') });
  }
}

function selectMember(peerId: string | null): void {
  targetPeerId.value = peerId;
}

async function confirmForward(): Promise<void> {
  if (forwarding.value) return;
  if (!transferId.value) {
    error.value = uiLabel('缺少附件编号', 'Missing attachment id');
    return;
  }
  if (!targetChannelId.value) {
    toast.info(uiLabel('请选择目标信道', 'Choose a target channel'));
    return;
  }
  forwarding.value = true;
  error.value = '';
  try {
    await transfers.forward(transferId.value, targetChannelId.value, targetPeerId.value);
    toast.success(t('forward.done'));
    try {
      const pages = (globalThis as unknown as { getCurrentPages?: () => unknown[] }).getCurrentPages?.() ?? [];
      if (pages.length > 1) uni.navigateBack({ delta: 1 });
      else {
        uni.reLaunch({
          url: fromChannelId.value
            ? `/pages/chat/index?channelId=${fromChannelId.value}&group=1`
            : '/pages/chat/index',
        });
      }
    } catch {
      uni.reLaunch({
        url: fromChannelId.value
          ? `/pages/chat/index?channelId=${fromChannelId.value}&group=1`
          : '/pages/chat/index',
      });
    }
  } catch (err) {
    const e = err as { code?: string; message?: string };
    error.value = e.message ?? t('error.INTERNAL');
    toast.pushError({ code: e.code ?? 'INTERNAL', message: error.value });
  } finally {
    forwarding.value = false;
  }
}

function kindOfSource(): string {
  if (source.value?.previewKind) return source.value.previewKind;
  return classifyPreview(source.value?.file.name ?? '', source.value?.file.size ?? 0).kind;
}

function goConnect(): void {
  uni.reLaunch({ url: '/pages/connect/index' });
}
</script>

<template>
  <view class="page">
    <AppNav :title="t('forward.title')" fallback="/pages/chat/index" />

    <scroll-view scroll-y class="page-body">
      <view class="page-content pt-3">
        <view v-if="loading" class="flex flex-col items-center gap-3" style="padding: 40px 0">
          <view class="spinner spinner--lg" />
          <text class="muted fs-compact">{{ t('common.loading') }}</text>
        </view>

        <EmptyState
          v-else-if="error && !transferId"
          icon="alert"
          tone="danger"
          :title="uiLabel('无法转发', 'Cannot forward')"
          :description="error"
        />

        <template v-else>
          <!-- 来源附件 -->
          <view class="card source-card mb-3">
            <view class="file-icon" :class="`file-icon--${kindOfSource()}`">
              <UiIcon :name="fileKindIcon(kindOfSource())" :size="20" />
            </view>
            <view class="att-card__main">
              <text class="att-card__name">{{ source?.file.name ?? uiLabel('未知附件', 'Unknown attachment') }}</text>
              <view class="att-card__meta">
                <text v-if="source">{{ formatBytes(source.file.size) }}</text>
                <text v-if="source && source.channelName">{{ source.channelName }}</text>
                <text v-if="source" class="tag tag--accent">{{ source.direction === 'out' ? t('attachments.directionOut') : t('attachments.directionIn') }}</text>
              </view>
            </view>
            <text class="tag tag--success">{{ uiLabel('已完成', 'Done') }}</text>
          </view>

          <view v-if="error" class="notice notice--danger mb-3">
            <view class="notice__icon"><UiIcon name="alert" :size="16" /></view>
            <text class="flex-1 fs-compact">{{ error }}</text>
          </view>

          <view class="notice mb-3">
            <view class="notice__icon"><UiIcon name="shield" :size="16" /></view>
            <text class="flex-1 fs-compact">{{ uiLabel('内存中重新加密转发，不产生明文临时文件', 'Re-encrypted in memory; no plaintext temp files') }}</text>
          </view>

          <!-- 目标信道 -->
          <view class="section-head">
            <text class="section-title">{{ t('forward.chooseChannel') }}</text>
            <text class="section-count">{{ channels.sortedChannels.length }}</text>
          </view>
          <EmptyState
            v-if="channels.sortedChannels.length === 0"
            icon="message"
            :title="uiLabel('还没有可转发的信道', 'No channels available')"
            :description="uiLabel('请先在「连接」页创建或加入信道。', 'Create or join a channel on the Connect page first.')"
          >
            <view class="btn btn--primary btn--sm" role="button" @tap="goConnect">
              <UiIcon name="wifi" :size="15" />
              <text>{{ t('connect.title') }}</text>
            </view>
          </EmptyState>
          <view v-else class="option-list mb-3">
            <view
              v-for="ch in channels.sortedChannels"
              :key="ch.id"
              class="option-item"
              :class="{ 'option-item--active': targetChannelId === ch.id }"
              role="button"
              @tap="selectChannel(ch.id)"
            >
              <view class="channel-avatar forward-avatar">
                <text>{{ initialOf(ch.name) }}</text>
              </view>
              <view class="option-item__main">
                <text class="option-item__title">{{ ch.name }}</text>
                <text class="option-item__desc">
                  {{ ch.memberCount }} {{ uiLabel('成员', 'members') }} · {{ ch.onlineCount }} {{ t('connect.online') }}
                  <template v-if="ch.networkName"> · {{ ch.networkName }}</template>
                </text>
              </view>
              <view v-if="targetChannelId === ch.id" class="option-item__check">
                <UiIcon name="check" :size="20" />
              </view>
            </view>
          </view>

          <!-- 单聊成员目标 -->
          <template v-if="targetChannelId">
            <view class="section-head">
              <text class="section-title">{{ t('forward.chooseMember') }}</text>
              <text class="section-count">{{ targetMembers.length }}</text>
            </view>
            <view class="option-list">
              <view
                class="option-item"
                :class="{ 'option-item--active': targetPeerId === null }"
                role="button"
                @tap="selectMember(null)"
              >
                <view class="list-row__icon forward-icon">
                  <UiIcon name="users" :size="18" />
                </view>
                <view class="option-item__main">
                  <text class="option-item__title">{{ t('forward.groupTarget') }}</text>
                  <text class="option-item__desc">{{ uiLabel('发送到所选信道的群聊', 'Send to the channel group') }}</text>
                </view>
                <view v-if="targetPeerId === null" class="option-item__check">
                  <UiIcon name="check" :size="20" />
                </view>
              </view>

              <view
                v-for="member in targetMembers"
                :key="member.id"
                class="option-item"
                :class="{
                  'option-item--active': targetPeerId === member.id,
                  'option-item--disabled': member.status !== 'online',
                }"
                role="button"
                @tap="member.status === 'online' && selectMember(member.id)"
              >
                <view class="avatar avatar--sm forward-avatar-dot">
                  <text>{{ initialOf(member.displayName) }}</text>
                  <view class="avatar__dot" :class="`avatar__dot--${member.status}`" />
                </view>
                <view class="option-item__main">
                  <text class="option-item__title">{{ member.displayName }}</text>
                  <text class="option-item__desc">
                    {{ memberStatusText(member.status) }} · {{ uiLabel('单聊', 'Direct') }}
                    <template v-if="member.terminalType"> · {{ member.terminalType === 'mobile' ? t('connect.terminal.mobile') : t('connect.terminal.desktop') }}</template>
                  </text>
                </view>
                <view v-if="targetPeerId === member.id" class="option-item__check">
                  <UiIcon name="check" :size="20" />
                </view>
              </view>
            </view>
            <text class="sheet-note mt-2">{{ uiLabel('离线成员不可单聊，可选择群聊', 'Offline members cannot receive direct forwards; use the group') }}</text>
          </template>
        </template>
      </view>
    </scroll-view>

    <view v-if="!loading && transferId" class="forward-footer">
      <view class="flex items-center justify-between mb-2">
        <text class="fs-compact muted">{{ uiLabel('转发目标', 'Target') }}</text>
        <text class="fs-compact strong ellipsis" style="max-width: 68%">{{ targetSummary }}</text>
      </view>
      <view
        class="btn btn--primary btn--lg btn--block"
        :class="{ 'btn--loading': forwarding, 'btn--disabled': !targetChannelId || forwarding }"
        role="button"
        @tap="confirmForward"
      >
        <view v-if="forwarding" class="spinner spinner--sm spinner--light" />
        <UiIcon v-else name="arrow-right" :size="18" />
        <text>{{ forwarding ? uiLabel('正在转发…', 'Forwarding…') : t('forward.confirm') }}</text>
      </view>
    </view>

    <ToastHost />
  </view>
</template>

<style scoped>
.forward-avatar {
  width: 36px;
  height: 36px;
  border-radius: var(--radius-sm);
  font-size: 15px;
  background: var(--accent-soft);
  color: var(--accent);
}

.forward-icon {
  width: 36px;
  height: 36px;
}

.forward-avatar-dot {
  background: var(--accent-soft);
  color: var(--accent);
}
</style>
