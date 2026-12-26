<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue';
import { classifyPreview } from '@/utils/preview';
import UiIcon from './ui/UiIcon.vue';
import { uiLabel } from './ui/labels';
import { defaultImagePreviewLoader, loadImagePreview } from './ui/imageCache';

const props = withDefaults(
  defineProps<{
    /** 消息附件对应的 transferId；待发本地图片可改用 src 传入内存 data URL。 */
    transferId?: string;
    name: string;
    size: number;
    /** 仅接受 data:image/...;base64（例如待发附件内存预览/传输缩略图）。 */
    src?: string | null;
    /** 是否加载完整预览（未完成时可先只显示 src 缩略图）。 */
    loadFull?: boolean;
    maxWidth?: number;
    maxHeight?: number;
    /** 宽度固定、高度按图片比例自适应（最大不超过 maxHeight）；用于聊天内大图预览。 */
    autoHeight?: boolean;
  }>(),
  { transferId: '', src: null, loadFull: true, maxWidth: 96, maxHeight: 72, autoHeight: false },
);

const emit = defineEmits<{ (e: 'open'): void }>();

const SAFE_DATA_URL = /^data:image\/[a-z0-9.+-]+;base64,/i;

const cls = computed(() => classifyPreview(props.name, props.size));
const safeSrc = computed(() => (typeof props.src === 'string' && SAFE_DATA_URL.test(props.src) ? props.src : null));
const canPreview = computed<boolean>(() => {
  if (safeSrc.value) return true;
  return cls.value.kind === 'image' && cls.value.previewable && !!props.transferId;
});

const resolvedSrc = ref<string | null>(null);
const loading = ref<boolean>(!safeSrc.value && canPreview.value);
const failed = ref(false);
let loadToken = 0;

async function load(): Promise<void> {
  const token = ++loadToken;
  failed.value = false;
  if (safeSrc.value && (!props.loadFull || !props.transferId || !canPreview.value)) {
    resolvedSrc.value = safeSrc.value;
    loading.value = false;
    return;
  }
  if (!props.loadFull) {
    resolvedSrc.value = safeSrc.value;
    loading.value = false;
    return;
  }
  resolvedSrc.value = safeSrc.value;
  if (!canPreview.value) {
    loading.value = false;
    return;
  }
  loading.value = true;
  const result = await loadImagePreview(props.transferId, defaultImagePreviewLoader);
  if (token !== loadToken) return;
  loading.value = false;
  if (result) resolvedSrc.value = result;
  else if (safeSrc.value) resolvedSrc.value = safeSrc.value;
  else failed.value = true;
}

function onError(): void {
  // 解码失败回退到文件/图片图标，不阻塞文件卡其它动作
  resolvedSrc.value = null;
  loading.value = false;
  failed.value = true;
}

function onOpen(): void {
  if (!canPreview.value) return;
  emit('open');
}

onMounted(() => {
  void load();
});

watch(
  () => [props.transferId, props.src, props.loadFull, props.name, props.size] as const,
  () => {
    void load();
  },
);

const boxStyle = computed(() =>
  props.autoHeight
    ? { width: `${props.maxWidth}px`, maxWidth: '100%', maxHeight: `${props.maxHeight}px` }
    : { width: `${props.maxWidth}px`, height: `${props.maxHeight}px` },
);

const fallbackIcon = computed(() => (cls.value.kind === 'image' ? 'image' : 'file-text'));
</script>

<template>
  <view
    class="thumb"
    :class="{ 'thumb--fallback': !resolvedSrc, 'thumb--auto': autoHeight }"
    role="button"
    :aria-label="`${uiLabel('放大查看', 'View larger')} ${name}`"
    :title="uiLabel('放大查看', 'View larger')"
    :style="boxStyle"
    @tap.stop="onOpen"
  >
    <image
      v-if="resolvedSrc"
      class="thumb__img"
      :src="resolvedSrc"
      :mode="autoHeight ? 'widthFix' : 'aspectFill'"
      @error="onError"
    />
    <view v-else-if="loading" class="thumb__skeleton" aria-hidden="true" />
    <UiIcon v-else :name="fallbackIcon" :size="22" />
  </view>
</template>

<style scoped>
.thumb {
  position: relative;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  flex-shrink: 0;
  padding: 0;
  border: 0;
  border-radius: 10px;
  overflow: hidden;
  background: var(--bg-input);
  color: var(--text-muted);
  cursor: zoom-in;
  touch-action: manipulation;
}

.thumb--fallback {
  border: 1px solid var(--border-subtle);
  background: var(--accent-soft);
  color: var(--accent-text);
}

.thumb__img {
  width: 100%;
  height: 100%;
  display: block;
  object-fit: cover;
  user-select: none;
  -webkit-user-select: none;
}

.thumb--auto {
  display: block;
  height: auto;
  min-height: 80px;
  overflow: hidden;
}

.thumb--auto .thumb__img {
  width: 100%;
  height: auto;
  max-height: 100%;
  object-fit: contain;
}

.thumb__skeleton {
  width: 100%;
  height: 100%;
  background: linear-gradient(100deg, var(--bg-input) 20%, var(--hover) 45%, var(--bg-input) 70%);
  background-size: 200% 100%;
  animation: thumb-shimmer 1.2s linear infinite;
}

@keyframes thumb-shimmer {
  from {
    background-position: 160% 0;
  }
  to {
    background-position: -40% 0;
  }
}

@media (prefers-reduced-motion: reduce) {
  .thumb__skeleton {
    animation: none;
  }
}
</style>
