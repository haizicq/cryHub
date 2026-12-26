<script setup lang="ts">
/**
 * 图片缩略图按钮：懒加载 `transfers.previewContent` 的 dataUrl（LRU 缓存由 imagePreview 管理）。
 * 失败/加载中回退占位图标，不阻塞文件卡动作。
 */
import { FileText } from 'lucide-vue-next';
import { onBeforeUnmount, ref, watch } from 'vue';

import { t } from '@/i18n';
import { loadImagePreview } from '@/utils/imagePreview';

const props = withDefaults(
  defineProps<{
    transferId: string;
    name: string;
    size: number;
    /** 缩略图 data URL（大图未完成前先行展示）。 */
    thumbnail?: string | null;
    /** 是否加载完整大图预览（未完成时仅展示 thumbnail）。 */
    loadFull?: boolean;
    maxWidth?: number;
    maxHeight?: number;
  }>(),
  { thumbnail: null, loadFull: true, maxWidth: 220, maxHeight: 160 },
);

const emit = defineEmits<{
  open: [];
}>();

const src = ref<string | null>(null);
const loading = ref(false);
let disposed = false;
let requestSeq = 0;

async function load(): Promise<void> {
  const id = props.transferId;
  if (!id || !props.loadFull) {
    src.value = null;
    loading.value = false;
    return;
  }
  const seq = ++requestSeq;
  loading.value = true;
  const url = await loadImagePreview(id);
  if (disposed || seq !== requestSeq) return;
  src.value = url;
  loading.value = false;
}

watch(
  () => [props.transferId, props.loadFull] as const,
  () => {
    src.value = null;
    void load();
  },
);

void load();

onBeforeUnmount(() => {
  disposed = true;
  requestSeq += 1;
});
</script>

<template>
  <button
    type="button"
    class="thumb"
    :style="{ width: `${maxWidth}px`, maxWidth: '100%', maxHeight: `${maxHeight}px` }"
    :aria-label="`${t('放大查看')} ${name}`"
    @click="emit('open')"
  >
    <img
      v-if="src || thumbnail"
      :src="src ?? thumbnail ?? undefined"
      :alt="name"
      :style="{ maxHeight: `${maxHeight}px` }"
      draggable="false"
    />
    <span v-else-if="loading" class="thumb-skeleton" aria-hidden="true" />
    <FileText v-else class="thumb-fallback" aria-hidden="true" />
  </button>
</template>

<style scoped>
.thumb {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  padding: 0;
  border: 0;
  border-radius: 8px;
  background: var(--surface-2);
  overflow: hidden;
  cursor: zoom-in;
  flex: 0 0 auto;
  min-height: 48px;
}
.thumb:focus-visible {
  outline: 2px solid var(--focus, var(--accent));
  outline-offset: 2px;
}
.thumb img {
  width: 100%;
  height: auto;
  object-fit: contain;
  display: block;
  user-select: none;
}
.thumb-skeleton {
  width: 100%;
  height: 64px;
  background: linear-gradient(
    90deg,
    var(--surface-2) 25%,
    var(--surface-3) 50%,
    var(--surface-2) 75%
  );
  background-size: 200% 100%;
  animation: thumb-shimmer 1.2s linear infinite;
}
.thumb-fallback {
  width: 18px;
  height: 18px;
  stroke-width: var(--icon-stroke);
  color: var(--text-muted);
}
@keyframes thumb-shimmer {
  from {
    background-position: 200% 0;
  }
  to {
    background-position: -200% 0;
  }
}
@media (prefers-reduced-motion: reduce) {
  .thumb-skeleton {
    animation: none;
  }
}
</style>
