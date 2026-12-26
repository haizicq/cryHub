<script setup lang="ts">
/**
 * 图片放大查看器：全屏遮罩 + 缩放 50%–400% + 拖拽平移 + Esc/遮罩/关闭按钮 + 焦点陷阱 +
 * 信道水印叠加（pointer-events:none）。src 仅接受本地 data:image 或 blob:（由工具层生成）。
 */
import { RotateCcw, X, ZoomIn, ZoomOut } from 'lucide-vue-next';
import { computed, nextTick, onBeforeUnmount, ref, watch } from 'vue';

import { t } from '@/i18n';

import IconButton from './IconButton.vue';
import WatermarkLayer from './WatermarkLayer.vue';

const props = withDefaults(
  defineProps<{
    open: boolean;
    src: string;
    name: string;
    watermarkText?: string | null;
    /** 大图未完成：显示缩略图并在其上叠加加载中标记。 */
    loading?: boolean;
  }>(),
  { watermarkText: null, loading: false },
);

const emit = defineEmits<{
  close: [];
}>();

const MIN_SCALE = 0.5;
const MAX_SCALE = 4;

const dialog = ref<HTMLElement | null>(null);
const scale = ref(1);
const tx = ref(0);
const ty = ref(0);
const dragging = ref(false);
let dragStartX = 0;
let dragStartY = 0;
let dragOriginX = 0;
let dragOriginY = 0;
let previousFocus: HTMLElement | null = null;
let justDragged = false;

const safeSrc = computed<string>(() => {
  const value = typeof props.src === 'string' ? props.src.trim() : '';
  if (/^data:image\/(?:png|jpe?g|gif|bmp|webp);base64,/i.test(value)) return value;
  if (/^blob:/i.test(value)) return value;
  return '';
});

const imageStyle = computed(() => ({
  transform: `translate(${tx.value}px, ${ty.value}px) scale(${scale.value})`,
}));

const watermark = computed<string>(() => (props.watermarkText ?? '').trim());

function clamp(value: number, min: number, max: number): number {
  return Math.min(max, Math.max(min, value));
}

function setScale(next: number): void {
  scale.value = clamp(next, MIN_SCALE, MAX_SCALE);
  if (scale.value <= 1) {
    tx.value = 0;
    ty.value = 0;
  }
}

function zoomIn(): void {
  setScale(scale.value * 1.25);
}

function zoomOut(): void {
  setScale(scale.value / 1.25);
}

function resetView(): void {
  scale.value = 1;
  tx.value = 0;
  ty.value = 0;
}

function close(): void {
  emit('close');
}

function onWheel(event: WheelEvent): void {
  if (!props.open) return;
  event.preventDefault();
  setScale(scale.value * (event.deltaY < 0 ? 1.1 : 0.9));
}

function onPointerDown(event: PointerEvent): void {
  if (!props.open || scale.value <= 1) return;
  if (event.button !== 0) return;
  dragging.value = true;
  dragStartX = event.clientX;
  dragStartY = event.clientY;
  dragOriginX = tx.value;
  dragOriginY = ty.value;
  (event.currentTarget as HTMLElement | null)?.setPointerCapture?.(event.pointerId);
}

function onPointerMove(event: PointerEvent): void {
  if (!dragging.value) return;
  tx.value = dragOriginX + (event.clientX - dragStartX);
  ty.value = dragOriginY + (event.clientY - dragStartY);
}

function onPointerUp(event: PointerEvent): void {
  if (!dragging.value) return;
  dragging.value = false;
  justDragged = true;
  window.setTimeout(() => {
    justDragged = false;
  }, 0);
  (event.currentTarget as HTMLElement | null)?.releasePointerCapture?.(event.pointerId);
}

function onOverlayClick(event: MouseEvent): void {
  if (justDragged) return;
  const target = event.target as HTMLElement | null;
  if (
    target === event.currentTarget ||
    target?.classList.contains('viewer') ||
    target?.classList.contains('viewer-stage')
  ) {
    close();
  }
}

function focusableNodes(): HTMLElement[] {
  if (!dialog.value) return [];
  return Array.from(
    dialog.value.querySelectorAll<HTMLElement>(
      'button:not([disabled]), [href], input:not([disabled]), select:not([disabled]), textarea:not([disabled]), [tabindex]:not([tabindex="-1"])',
    ),
  );
}

function onKeydown(event: KeyboardEvent): void {
  if (!props.open) return;
  if (event.key === 'Escape') {
    event.preventDefault();
    close();
    return;
  }
  if (event.key === '+' || event.key === '=') {
    event.preventDefault();
    zoomIn();
    return;
  }
  if (event.key === '-') {
    event.preventDefault();
    zoomOut();
    return;
  }
  if (event.key === '0') {
    event.preventDefault();
    resetView();
    return;
  }
  if (event.key === 'Tab') {
    const nodes = focusableNodes();
    if (nodes.length === 0) {
      event.preventDefault();
      return;
    }
    const first = nodes[0];
    const last = nodes[nodes.length - 1];
    const active = document.activeElement as HTMLElement | null;
    if (event.shiftKey) {
      if (active === first || active === dialog.value) {
        event.preventDefault();
        last?.focus();
      }
    } else if (active === last) {
      event.preventDefault();
      first?.focus();
    }
  }
}

function attachListeners(): void {
  document.addEventListener('keydown', onKeydown);
}

function detachListeners(): void {
  document.removeEventListener('keydown', onKeydown);
}

function restoreFocus(): void {
  const target = previousFocus;
  previousFocus = null;
  if (target && typeof target.focus === 'function' && document.contains(target)) {
    target.focus();
  }
}

watch(
  () => props.open,
  async (open) => {
    if (open) {
      previousFocus = (document.activeElement as HTMLElement | null) ?? null;
      resetView();
      attachListeners();
      await nextTick();
      dialog.value?.focus();
    } else {
      detachListeners();
      dragging.value = false;
      restoreFocus();
    }
  },
  { immediate: true },
);

onBeforeUnmount(() => {
  detachListeners();
  restoreFocus();
});
</script>

<template>
  <div
    v-if="open"
    class="viewer-overlay"
    role="dialog"
    aria-modal="true"
    :aria-label="t('图片预览')"
    @click="onOverlayClick"
  >
    <div
      ref="dialog"
      class="viewer"
      tabindex="-1"
      @wheel="onWheel"
      @pointerdown="onPointerDown"
      @pointermove="onPointerMove"
      @pointerup="onPointerUp"
      @pointercancel="onPointerUp"
    >
      <header class="viewer-bar" @click.stop>
        <div class="viewer-tools">
          <IconButton :label="t('缩小')" :tip="t('缩小')" @click="zoomOut">
            <ZoomOut />
          </IconButton>
          <span class="viewer-scale" aria-live="polite">{{ Math.round(scale * 100) }}%</span>
          <IconButton :label="t('放大')" :tip="t('放大')" @click="zoomIn">
            <ZoomIn />
          </IconButton>
          <IconButton :label="t('重置')" :tip="t('重置')" @click="resetView">
            <RotateCcw />
          </IconButton>
          <IconButton :label="t('关闭')" :tip="t('关闭')" @click="close">
            <X />
          </IconButton>
        </div>
      </header>

      <div class="viewer-stage">
        <img
          v-if="safeSrc"
          class="viewer-img"
          :class="{ dragging }"
          :src="safeSrc"
          :alt="name"
          draggable="false"
          :style="imageStyle"
        />
        <WatermarkLayer v-if="watermark" :text="watermark" :opacity="0.1" />
        <div v-if="loading" class="viewer-loading" aria-live="polite">
          <span class="viewer-spinner" aria-hidden="true" />
          <span>{{ t('大图传输中…') }}</span>
        </div>
      </div>
    </div>
  </div>
</template>

<style scoped>
.viewer-overlay {
  position: fixed;
  inset: 0;
  z-index: 2000;
  background: rgba(0, 0, 0, 0.85);
  display: flex;
  align-items: center;
  justify-content: center;
  padding: 24px;
  box-sizing: border-box;
}
.viewer {
  position: relative;
  width: 100%;
  height: 100%;
  display: flex;
  flex-direction: column;
  overflow: hidden;
  border-radius: var(--radius-card);
  outline: none;
  touch-action: none;
}
.viewer-bar {
  position: relative;
  z-index: 2;
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  padding: 8px 12px;
  color: var(--text-secondary);
  background: rgba(12, 16, 24, 0.72);
  border-bottom: 1px solid rgba(255, 255, 255, 0.08);
  flex: 0 0 auto;
}
.viewer-tools {
  margin-left: auto;
}

.viewer-name {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-family: 'JetBrains Mono', ui-monospace, SFMono-Regular, Menlo, monospace;
  font-size: var(--fs-compact);
}
.viewer-tools {
  display: flex;
  align-items: center;
  gap: 4px;
  flex: 0 0 auto;
}
.viewer-scale {
  min-width: 44px;
  text-align: center;
  font-size: var(--fs-badge);
  font-variant-numeric: tabular-nums;
  color: var(--text-muted);
}
.viewer-stage {
  position: relative;
  flex: 1 1 auto;
  display: flex;
  align-items: center;
  justify-content: center;
  overflow: hidden;
  min-height: 0;
  touch-action: none;
}

.viewer-loading {
  position: absolute;
  right: 16px;
  bottom: 16px;
  z-index: 3;
  display: inline-flex;
  align-items: center;
  gap: 8px;
  padding: 8px 12px;
  border-radius: 999px;
  background: rgba(0, 0, 0, 0.62);
  color: #fff;
  font-size: 12px;
}

.viewer-spinner {
  width: 14px;
  height: 14px;
  border: 2px solid rgba(255, 255, 255, 0.35);
  border-top-color: #fff;
  border-radius: 50%;
  animation: viewer-spin 0.8s linear infinite;
}

@keyframes viewer-spin {
  to {
    transform: rotate(360deg);
  }
}
.viewer-img {
  position: relative;
  z-index: 0;
  max-width: 100%;
  max-height: 100%;
  object-fit: contain;
  transform-origin: center center;
  user-select: none;
  -webkit-user-drag: none;
  transition: transform 60ms var(--ease-out);
  will-change: transform;
}
.viewer-img.dragging {
  cursor: grabbing;
  transition: none;
}
.viewer-stage :deep(.watermark-layer) {
  color: #fff;
}
@media (prefers-reduced-motion: reduce) {
  .viewer-img {
    transition: none;
  }
}
</style>
