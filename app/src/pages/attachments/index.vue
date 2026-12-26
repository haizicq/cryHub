<script setup lang="ts">
import { computed, ref } from 'vue';
import { onLoad } from '@dcloudio/uni-app';
import '@/styles/index.css';
import type { Attachment, GlobalAttachment } from '@/api';
import { t } from '@/i18n';
import {
  useChannelStore,
  usePersonalStore,
  useToastStore,
  useTransferStore,
  useVaultStore,
} from '@/stores';
import { classifyPreview } from '@/utils/preview';
import AppNav from '@/components/ui/AppNav.vue';
import EmptyState from '@/components/ui/EmptyState.vue';
import SegmentedTabs from '@/components/ui/SegmentedTabs.vue';
import ToastHost from '@/components/ui/ToastHost.vue';
import UiIcon from '@/components/ui/UiIcon.vue';
import { navigateBackOr, useBackPress } from '@/components/ui/useBackPress';
import { useVaultGuard } from '@/components/ui/useVaultGuard';
import { previewBlockedReason, shortId, uiLabel } from '@/components/ui/labels';
import AttachmentList from '@/components/AttachmentList.vue';
import FolderPickerSheet from '@/components/FolderPickerSheet.vue';

useVaultGuard();

type AnyAttachment = Attachment | GlobalAttachment;

const vault = useVaultStore();
const channels = useChannelStore();
const transfers = useTransferStore();
const personal = usePersonalStore();
const toast = useToastStore();

const tab = ref<string>('conversation');
const channelId = ref('');
const peerId = ref<string | null>(null);
const convAttachments = ref<Attachment[]>([]);
const loading = ref(false);
const refreshing = ref(false);
const error = ref('');
const loaded = ref(false);
const folderPickerVisible = ref(false);
const folderTransferId = ref('');

const tabs = computed(() => [
  { key: 'conversation', label: t('attachments.tabConversation') },
  { key: 'global', label: t('attachments.tabGlobal') },
]);
const channel = computed(() => channels.channels.find((c) => c.id === channelId.value) ?? null);
const peerName = computed(() => {
  if (!peerId.value) return '';
  const list = channels.membersByChannel[channelId.value] ?? [];
  return list.find((m) => m.id === peerId.value)?.displayName ?? shortId(peerId.value, 4);
});
const conversationLabel = computed(() => {
  if (!channelId.value) return t('attachments.tabConversation');
  const name = channel.value?.name ?? shortId(channelId.value, 4);
  return peerId.value
    ? `${name} · ${uiLabel('单聊', 'Direct')} · ${peerName.value}`
    : `${name} · ${uiLabel('群聊', 'Group')}`;
});
const convTitle = computed(
  () => channel.value?.name ?? (channelId.value ? shortId(channelId.value, 4) : ''),
);
/** 返回时回到原聊天会话（栈无法返回时也可回到原会话）。 */
const backFallback = computed(() => {
  if (!channelId.value) return '/pages/chat/index';
  const peer = peerId.value ? `&peerId=${peerId.value}` : '&group=1';
  return `/pages/chat/index?channelId=${channelId.value}${peer}`;
});
const activeItems = computed<AnyAttachment[]>(() =>
  tab.value === 'global' ? transfers.allAttachments : convAttachments.value,
);
const isEmpty = computed(() => activeItems.value.length === 0 && !loading.value);

useBackPress(() => {
  if (folderPickerVisible.value) {
    folderPickerVisible.value = false;
    return true;
  }
  navigateBackOr(backFallback.value);
  return true;
});

onLoad(async (query?: Record<string, unknown>) => {
  const st = await vault.init().catch(() => null);
  if (!st || st.state !== 'unlocked') return;
  channelId.value = String(query?.channelId ?? channels.activeChannelId ?? '').toUpperCase();
  peerId.value = query?.peerId ? String(query.peerId).toLowerCase() : null;
  tab.value = query?.tab === 'global' ? 'global' : 'conversation';
  try {
    if (channels.channels.length === 0) await channels.load();
  } catch {
    // ignore
  }
  if (channelId.value) {
    await channels.loadMembers(channelId.value).catch(() => undefined);
  }
  loaded.value = true;
  await refreshActive();
});

async function loadConversation(): Promise<void> {
  if (!channelId.value) {
    convAttachments.value = [];
    return;
  }
  convAttachments.value = await transfers.loadAttachments(channelId.value, peerId.value);
}

async function loadGlobal(): Promise<void> {
  await transfers.loadAllAttachments();
}

async function refreshActive(silent = false): Promise<void> {
  if (!loaded.value) return;
  if (!silent) loading.value = true;
  error.value = '';
  try {
    if (tab.value === 'global') await loadGlobal();
    else await loadConversation();
  } catch (err) {
    const e = err as { code?: string; message?: string };
    error.value = e.message ?? t('error.INTERNAL');
    if (!silent) toast.pushError({ code: e.code ?? 'INTERNAL', message: error.value });
  } finally {
    loading.value = false;
  }
}

async function onTabChange(next: string): Promise<void> {
  tab.value = next;
  await refreshActive();
}

async function onRefresherRefresh(): Promise<void> {
  if (refreshing.value) return;
  refreshing.value = true;
  try {
    await refreshActive(true);
  } finally {
    refreshing.value = false;
  }
}

function isGlobal(item: AnyAttachment): item is GlobalAttachment {
  return (item as GlobalAttachment).channelName !== undefined;
}

function onPreview(item: AnyAttachment): void {
  if (item.state !== 'done') {
    toast.info(t('preview.notDone'));
    return;
  }
  const cls = classifyPreview(item.file.name, item.file.size);
  if (!item.previewable || !cls.previewable) {
    toast.info(previewBlockedReason(false, item.previewKind || cls.kind, item.file.size) ?? uiLabel('该格式暂不支持在线查看', 'Online preview is not supported for this format'));
    return;
  }
  uni.navigateTo({ url: `/pages/preview/index?source=transfer&id=${item.id}` });
}

function onForward(item: AnyAttachment): void {
  if (item.state !== 'done') {
    toast.info(uiLabel('仅已完成的附件可转发', 'Only completed attachments can be forwarded'));
    return;
  }
  uni.navigateTo({ url: `/pages/forward/index?transferId=${item.id}&fromChannelId=${item.channelId}` });
}

function onSavePersonal(item: AnyAttachment): void {
  if (item.state !== 'done') {
    toast.info(uiLabel('仅已完成的附件可存入个人文件', 'Only completed attachments can be saved'));
    return;
  }
  folderTransferId.value = item.id;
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

async function onSaveAs(item: AnyAttachment): Promise<void> {
  try {
    const saved = await transfers.saveAs(item.id, item.file.name);
    toast.success(uiLabel(`已保存：${saved}`, `Saved: ${saved}`));
  } catch (err) {
    const e = err as { code?: string; message?: string };
    toast.pushError({ code: e.code ?? 'INTERNAL', message: e.message ?? t('error.INTERNAL') });
  }
}

async function onTransferAction(action: 'accept' | 'reject' | 'cancel' | 'retry', id: string): Promise<void> {
  try {
    if (action === 'accept' || action === 'retry') await transfers.accept(id);
    else if (action === 'reject') await transfers.reject(id);
    else await transfers.cancel(id);
    await refreshActive(true);
  } catch (err) {
    const e = err as { code?: string; message?: string };
    toast.pushError({ code: e.code ?? 'INTERNAL', message: e.message ?? t('error.INTERNAL') });
  }
}

function onLocate(item: AnyAttachment): void {
  let targetPeer: string | null;
  if (isGlobal(item)) {
    targetPeer = item.conversation === 'direct' ? (item.peerId ?? null) : null;
  } else {
    targetPeer = item.peerId;
  }
  const peerQuery = targetPeer ? `&peerId=${targetPeer}` : '';
  uni.navigateTo({
    url: `/pages/chat/index?channelId=${item.channelId.toUpperCase()}${peerQuery}&messageId=${item.messageId}`,
  });
}
</script>

<template>
  <view class="page">
    <AppNav :title="t('attachments.title')" :fallback="backFallback" />

    <view class="att-tabs">
      <SegmentedTabs :model-value="tab" :items="tabs" @update:model-value="onTabChange" />
    </view>

    <scroll-view
      scroll-y
      class="page-body"
      refresher-enabled
      :refresher-triggered="refreshing"
      @refresherrefresh="onRefresherRefresh"
    >
      <view class="page-content pt-2">
        <view v-if="tab === 'conversation' && channelId" class="notice mb-3">
          <view class="notice__icon"><UiIcon name="folder" :size="16" /></view>
          <view class="att-summary">
            <text class="fs-compact strong">{{ conversationLabel }}</text>
            <text class="block fs-compact faint">{{ convAttachments.length }} {{ uiLabel('个附件', 'attachments') }}</text>
          </view>
          <view class="icon-btn icon-btn--plain" role="button" :aria-label="t('common.refresh')" @tap="refreshActive()">
            <UiIcon name="refresh" :size="17" />
          </view>
        </view>
        <view v-else-if="tab === 'global'" class="notice mb-3">
          <view class="notice__icon"><UiIcon name="inbox" :size="16" /></view>
          <view class="att-summary">
            <text class="fs-compact strong">{{ t('attachments.tabGlobal') }}</text>
            <text class="block fs-compact faint">{{ activeItems.length }} {{ uiLabel('个附件', 'attachments') }}</text>
          </view>
          <view class="icon-btn icon-btn--plain" role="button" :aria-label="t('common.refresh')" @tap="refreshActive()">
            <UiIcon name="refresh" :size="17" />
          </view>
        </view>

        <view v-if="error" class="notice notice--danger mb-3">
          <view class="notice__icon"><UiIcon name="alert" :size="16" /></view>
          <text class="flex-1 fs-compact">{{ error }}</text>
          <view class="icon-btn icon-btn--plain" role="button" :aria-label="t('common.retry')" @tap="refreshActive()">
            <UiIcon name="refresh" :size="18" />
          </view>
        </view>

        <view v-if="loading" class="flex items-center justify-center gap-2 py-3" style="padding: 28px 0">
          <view class="spinner" />
          <text class="muted fs-compact">{{ t('common.loading') }}</text>
        </view>

        <template v-else>
          <EmptyState
            v-if="tab === 'conversation' && !channelId"
            icon="folder"
            :title="uiLabel('未指定当前会话', 'No conversation selected')"
            :description="uiLabel('从会话进入「聊天附件」，或切换到全量附件', 'Open Chat attachments from a conversation, or switch to all')"
          >
            <view class="btn btn--primary btn--sm" role="button" @tap="onTabChange('global')">
              <UiIcon name="inbox" :size="15" />
              <text>{{ t('attachments.tabGlobal') }}</text>
            </view>
          </EmptyState>

          <EmptyState
            v-else-if="isEmpty && !error"
            icon="inbox"
            :title="t('attachments.empty')"
            :description="uiLabel('仅已完成的附件可预览、转发或转存', 'Only completed attachments can be previewed, forwarded or saved')"
          />

          <AttachmentList
            v-else-if="activeItems.length > 0"
            :items="activeItems"
            :mode="tab === 'global' ? 'global' : 'conversation'"
            @locate="onLocate"
            @preview="onPreview"
            @forward="onForward"
            @save-personal="onSavePersonal"
            @save-as="onSaveAs"
            @accept="onTransferAction('accept', $event)"
            @reject="onTransferAction('reject', $event)"
            @cancel="onTransferAction('cancel', $event)"
            @retry="onTransferAction('retry', $event)"
          />

          <view v-if="activeItems.length > 0" class="notice mt-3">
            <view class="notice__icon"><UiIcon name="shield" :size="16" /></view>
            <text class="flex-1 fs-compact">{{ uiLabel('仅支持常见图片与文本预览，不调用外部应用', 'Images and text preview only; no external apps') }}</text>
          </view>
        </template>
      </view>
    </scroll-view>

    <FolderPickerSheet
      :visible="folderPickerVisible"
      :title="t('attachments.savePersonal')"
      @select="onFolderSelect"
      @close="folderPickerVisible = false"
    />
    <ToastHost />
  </view>
</template>

<style scoped>
.att-summary {
  flex: 1;
  min-width: 0;
}
</style>
