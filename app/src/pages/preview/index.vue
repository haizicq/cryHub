<script setup lang="ts">
import { computed, ref } from 'vue';
import { onLoad, onUnload } from '@dcloudio/uni-app';
import '@/styles/index.css';
import { t } from '@/i18n';
import { usePreviewStore, useVaultStore } from '@/stores';
import AppNav from '@/components/ui/AppNav.vue';
import ToastHost from '@/components/ui/ToastHost.vue';
import UiIcon from '@/components/ui/UiIcon.vue';
import { useVaultGuard } from '@/components/ui/useVaultGuard';
import { navigateBackOr, useBackPress } from '@/components/ui/useBackPress';
import { uiLabel } from '@/components/ui/labels';
import PreviewViewer from '@/components/PreviewViewer.vue';

useVaultGuard();

const vault = useVaultStore();
const preview = usePreviewStore();

const source = ref<'transfer' | 'personal'>('transfer');
const fileId = ref('');
const localError = ref<string | null>(null);
const ready = ref(false);

useBackPress(() => {
  navigateBackOr('/pages/chat/index');
  return true;
});

const content = computed(() => preview.active?.content ?? null);
const loading = computed(() => preview.loading || (!ready.value && !localError.value));
const error = computed(() => localError.value || preview.error || null);
const subtitle = computed(() => content.value?.fileName ?? '');

onLoad(async (query?: Record<string, unknown>) => {
  const st = await vault.init().catch(() => null);
  if (!st || st.state !== 'unlocked') return;
  source.value = query?.source === 'personal' ? 'personal' : 'transfer';
  fileId.value = String(query?.id ?? '');
  await open();
});

onUnload(() => {
  preview.close();
});

async function open(): Promise<void> {
  localError.value = null;
  ready.value = false;
  preview.close();
  if (!fileId.value) {
    localError.value = uiLabel('缺少文件编号', 'Missing file id');
    ready.value = true;
    return;
  }
  try {
    if (source.value === 'personal') await preview.openPersonal(fileId.value);
    else await preview.openTransfer(fileId.value);
  } finally {
    ready.value = true;
  }
}
</script>

<template>
  <view class="page preview-page">
    <AppNav :title="t('preview.title')" :subtitle="subtitle" fallback="/pages/chat/index">
      <template #right>
        <view v-if="error" class="icon-btn" role="button" :aria-label="t('common.retry')" @tap="open">
          <UiIcon name="refresh" :size="20" />
        </view>
      </template>
    </AppNav>

    <scroll-view scroll-y class="preview-scroll">
      <PreviewViewer :content="content" :loading="loading" :error="error" />
    </scroll-view>
    <ToastHost />
  </view>
</template>
