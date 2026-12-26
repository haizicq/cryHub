<script setup lang="ts">
import { computed, ref, watch } from 'vue';
import type { GlobalAttachment } from '@/api';
import { t } from '@/i18n';
import { useTransferStore } from '@/stores';
import AppModal from './ui/AppModal.vue';
import EmptyState from './ui/EmptyState.vue';
import UiIcon from './ui/UiIcon.vue';
import { fileKindIcon, formatBytes, formatDateTime, uiLabel } from './ui/labels';

const props = defineProps<{ visible: boolean }>();
const emit = defineEmits<{
  (e: 'select', attachment: GlobalAttachment): void;
  (e: 'close'): void;
}>();

const transfers = useTransferStore();
const loading = ref(false);
const error = ref('');

const doneAttachments = computed(() => transfers.allAttachments.filter((a) => a.state === 'done'));

watch(
  () => props.visible,
  async (open) => {
    if (!open) return;
    loading.value = true;
    error.value = '';
    try {
      await transfers.loadAllAttachments();
    } catch (err) {
      const e = err as { code?: string; message?: string };
      error.value = e.message ?? t('error.INTERNAL');
    } finally {
      loading.value = false;
    }
  },
);

function contextText(a: GlobalAttachment): string {
  if (a.conversation === 'direct') {
    return `${a.channelName || uiLabel('信道', 'Channel')} · ${uiLabel('单聊', 'Direct')}${a.peerName ? ` · ${a.peerName}` : ''}`;
  }
  return `${a.channelName || uiLabel('信道', 'Channel')} · ${uiLabel('群聊', 'Group')}`;
}

function pick(a: GlobalAttachment): void {
  emit('select', a);
  emit('close');
}
</script>

<template>
  <AppModal :visible="visible" :title="uiLabel('从聊天附件转存', 'Save from chat attachments')" @close="emit('close')">
    <view class="sheet-stack">
      <view v-if="loading" class="flex items-center justify-center gap-2 py-3">
        <view class="spinner" />
        <text class="muted fs-compact">{{ t('common.loading') }}</text>
      </view>
      <template v-else>
        <view v-if="doneAttachments.length > 0" class="option-list">
          <view
            v-for="att in doneAttachments"
            :key="att.id"
            class="option-item"
            role="button"
            @tap="pick(att)"
          >
            <view class="file-icon" :class="`file-icon--${att.previewKind}`">
              <UiIcon :name="fileKindIcon(att.previewKind)" :size="18" />
            </view>
            <view class="option-item__main">
              <text class="option-item__title">{{ att.file.name }}</text>
              <text class="option-item__desc">{{ contextText(att) }} · {{ formatBytes(att.file.size) }} · {{ formatDateTime(att.createdAt) }}</text>
            </view>
            <UiIcon name="download" :size="18" />
          </view>
        </view>
        <EmptyState
          v-else
          icon="inbox"
          :title="uiLabel('暂无可转存的聊天附件', 'No completed chat attachments')"
          :description="uiLabel('只有已完成的附件可转存到个人文件夹。', 'Only completed attachments can be saved to personal files.')"
        />
        <text v-if="error" class="error-text">{{ error }}</text>
        <text class="sheet-note">
          {{ uiLabel('内存中解密后重新加密写入，不产生明文临时文件。', 'Decrypted and re-encrypted in memory; no plaintext temp files.') }}
        </text>
      </template>
    </view>
  </AppModal>
</template>
