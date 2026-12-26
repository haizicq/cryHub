<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue';
import UiIcon from './ui/UiIcon.vue';
import WatermarkLayer from './WatermarkLayer.vue';
import { uiLabel } from './ui/labels';

const props = withDefaults(
  defineProps<{
    open: boolean;
    src: string;
    name: string;
    watermarkText?: string | null;
    /** 大图仍在下载：在缩略图上展示加载中标记。 */
    loading?: boolean;
  }>(),
  { watermarkText: null, loading: false },
);

const emit = defineEmits<{ (e: 'close'): void }>();

const MIN_SCALE = 0.5;
const MAX_SCALE = 4;

const SAFE_DATA_URL = /^data:image\/[a-z0-9.+-]+;base64,/i;

const scale = ref(1);
const tx = ref(0);
const ty = ref(0);
const dragging = ref(false);
const safeSrc = computed(() => (SAFE_DATA_URL.test(props.src ?? '') ? props.src : ''));
const percent = computed(() => Math.round(scale.value * 100));

const imgStyle = computed(() => ({
  transform: `translate(${tx.value}px, ${ty.value}px) scale(${scale.value})`,
}));

function clamp(v: number): number {
  return Math.min(MAX_SCALE, Math.max(MIN_SCALE, Math.round(v * 1000) / 1000));
}

function applyScale(next: number): void {
  scale.value = clamp(next);
  if (Math.abs(scale.value - 1) < 0.001) {
    tx.value = 0;
    ty.value = 0;
  }
}

function zoomIn(): void {
  applyScale(scale.value * 1.25);
}

function zoomOut(): void {
  applyScale(scale.value * 0.8);
}

function reset(): void {
  scale.value = 1;
  tx.value = 0;
  ty.value = 0;
  dragging.value = false;
}

function zoomTo(next: number): void {
  reset();
  applyScale(next);
}

function onWheel(e: WheelEvent): void {
  if (!props.open) return;
  applyScale(scale.value * (e.deltaY < 0 ? 1.1 : 0.9));
}

function onMaskTap(e: Event): void {
  const target = (e as unknown as { target?: unknown }).target;
  const current = (e as unknown as { currentTarget?: unknown }).currentTarget;
  if (!target || !current || target === current) emit('close');
}

/* ---- 触摸：单指拖拽（放大后）/ 双指捏合缩放 ---- */
type Point = { x: number; y: number };
let dragStart: Point | null = null;
let dragOrigin: Point = { x: 0, y: 0 };
let pinchStartDist = 0;
let pinchStartScale = 1;

function pointsOf(e: TouchEvent): Point[] {
  const list = e.touches;
  const out: Point[] = [];
  if (!list) return out;
  for (let i = 0; i < list.length; i += 1) {
    const tp = list.item ? list.item(i) : list[i];
    if (tp) out.push({ x: tp.clientX, y: tp.clientY });
  }
  return out;
}

function distance(a: Point, b: Point): number {
  return Math.hypot(a.x - b.x, a.y - b.y);
}

function onTouchStart(e: TouchEvent): void {
  if (!props.open) return;
  const pts = pointsOf(e);
  if (pts.length >= 2) {
    pinchStartDist = distance(pts[0]!, pts[1]!);
    pinchStartScale = scale.value;
    dragStart = null;
    dragging.value = false;
  } else if (pts.length === 1) {
    pinchStartDist = 0;
    if (scale.value > 1) {
      dragStart = { x: pts[0]!.x, y: pts[0]!.y };
      dragOrigin = { x: tx.value, y: ty.value };
      dragging.value = true;
    }
  }
}

function onTouchMove(e: TouchEvent): void {
  if (!props.open) return;
  const pts = pointsOf(e);
  if (pts.length >= 2 && pinchStartDist > 0) {
    const dist = distance(pts[0]!, pts[1]!);
    applyScale(pinchStartScale * (dist / pinchStartDist));
    return;
  }
  if (pts.length === 1 && dragStart && scale.value > 1) {
    const x = pts[0]!.x;
    const y = pts[0]!.y;
    tx.value = dragOrigin.x + (x - dragStart.x);
    ty.value = dragOrigin.y + (y - dragStart.y);
  }
}

function onTouchEnd(e: TouchEvent): void {
  const pts = pointsOf(e);
  if (pts.length < 2) pinchStartDist = 0;
  if (pts.length === 0) {
    dragStart = null;
    dragging.value = false;
  }
}

/* ---- H5 鼠标拖拽（指针事件，触摸走上面的 touch 处理器） ---- */
let pointerId: number | null = null;
let pointerStart: Point | null = null;
let pointerOrigin: Point = { x: 0, y: 0 };

function onPointerDown(e: PointerEvent): void {
  if (!props.open || e.pointerType === 'touch' || scale.value <= 1) return;
  pointerId = e.pointerId;
  pointerStart = { x: e.clientX, y: e.clientY };
  pointerOrigin = { x: tx.value, y: ty.value };
  dragging.value = true;
  try {
    (e.currentTarget as HTMLElement | null)?.setPointerCapture?.(e.pointerId);
  } catch {
    // ignore
  }
}

function onPointerMove(e: PointerEvent): void {
  if (pointerId === null || e.pointerId !== pointerId || !pointerStart) return;
  tx.value = pointerOrigin.x + (e.clientX - pointerStart.x);
  ty.value = pointerOrigin.y + (e.clientY - pointerStart.y);
}

function onPointerUp(e: PointerEvent): void {
  if (pointerId !== null && e.pointerId !== pointerId) return;
  pointerId = null;
  pointerStart = null;
  dragging.value = false;
}

/* ---- 键盘：Esc 关闭 / +/- 缩放 / 0 重置 ---- */
function onKeydown(e: KeyboardEvent): void {
  if (!props.open) return;
  if (e.key === 'Escape') {
    e.preventDefault();
    emit('close');
  } else if (e.key === '+' || e.key === '=') {
    e.preventDefault();
    zoomIn();
  } else if (e.key === '-') {
    e.preventDefault();
    zoomOut();
  } else if (e.key === '0') {
    e.preventDefault();
    reset();
  }
}

let lastFocused: HTMLElement | null = null;

function attachKeydown(): void {
  if (typeof document === 'undefined') return;
  document.addEventListener('keydown', onKeydown);
}

function detachKeydown(): void {
  if (typeof document === 'undefined') return;
  document.removeEventListener('keydown', onKeydown);
}

function restoreFocus(): void {
  try {
    lastFocused?.focus?.();
  } catch {
    // ignore
  }
  lastFocused = null;
}

watch(
  () => props.open,
  (open) => {
    reset();
    if (open) {
      lastFocused =
        typeof document !== 'undefined' ? (document.activeElement as HTMLElement | null) : null;
      attachKeydown();
    } else {
      detachKeydown();
      restoreFocus();
    }
  },
);

onMounted(() => {
  if (props.open) {
    lastFocused =
      typeof document !== 'undefined' ? (document.activeElement as HTMLElement | null) : null;
    attachKeydown();
  }
});

onBeforeUnmount(() => {
  detachKeydown();
  reset();
});
</script>

<template>
  <view
    v-if="open"
    class="iv-root"
    role="dialog"
    aria-modal="true"
    :aria-label="uiLabel('图片预览', 'Image preview')"
    @tap="onMaskTap"
    @wheel.prevent="onWheel"
  >
    <view class="iv-top" @tap.stop>
      <view
        class="iv-btn"
        role="button"
        :aria-label="uiLabel('关闭', 'Close')"
        :title="uiLabel('关闭', 'Close')"
        @tap.stop="emit('close')"
      >
        <UiIcon name="close" :size="20" />
      </view>
    </view>

    <view
      class="iv-stage"
      @tap.stop
      @touchstart="onTouchStart"
      @touchmove.stop.prevent="onTouchMove"
      @touchend="onTouchEnd"
      @touchcancel="onTouchEnd"
      @pointerdown="onPointerDown"
      @pointermove="onPointerMove"
      @pointerup="onPointerUp"
      @pointercancel="onPointerUp"
    >
      <view v-if="safeSrc" class="iv-img-wrap" :class="{ 'iv-img-wrap--dragging': dragging }" :style="imgStyle">
        <image class="iv-img" :src="safeSrc" mode="aspectFit" />
      </view>
      <view v-else class="iv-empty">
        <UiIcon name="alert" :size="22" />
        <text>{{ uiLabel('图片内容不可用', 'Image unavailable') }}</text>
      </view>
      <view v-if="loading" class="iv-loading" aria-live="polite">
        <view class="spinner spinner--sm spinner--light" />
        <text class="iv-loading__text">{{ uiLabel('大图传输中…', 'Loading full image…') }}</text>
      </view>
    </view>

    <view class="iv-watermark" aria-hidden="true">
      <WatermarkLayer :text="watermarkText || ''" :opacity="0.08" />
    </view>

    <view class="iv-toolbar" @tap.stop>
      <view
        class="iv-btn"
        @tap.stop="zoomOut"
        role="button"
        :aria-label="uiLabel('缩小', 'Zoom out')"
        :title="uiLabel('缩小', 'Zoom out')"
      >
        <UiIcon name="zoom-out" :size="20" />
      </view>
      <text class="iv-percent" @tap.stop="zoomTo(1)">{{ percent }}%</text>
      <view
        class="iv-btn"
        @tap.stop="zoomIn"
        role="button"
        :aria-label="uiLabel('放大', 'Zoom in')"
        :title="uiLabel('放大', 'Zoom in')"
      >
        <UiIcon name="zoom-in" :size="20" />
      </view>
      <view
        class="iv-btn"
        @tap.stop="reset"
        role="button"
        :aria-label="uiLabel('重置', 'Reset')"
        :title="uiLabel('重置', 'Reset')"
      >
        <UiIcon name="rotate-ccw" :size="19" />
      </view>
    </view>
  </view>
</template>

<style scoped>
.iv-root {
  position: fixed;
  inset: 0;
  z-index: 2000;
  display: flex;
  align-items: center;
  justify-content: center;
  padding: calc(var(--safe-top) + 54px) calc(var(--safe-right) + 10px) calc(var(--safe-bottom) + 68px)
    calc(var(--safe-left) + 10px);
  background: rgba(0, 0, 0, 0.88);
  overflow: hidden;
  touch-action: none;
}

.iv-top {
  position: absolute;
  top: 0;
  left: 0;
  right: 0;
  z-index: 3;
  display: flex;
  align-items: center;
  justify-content: flex-end;
  gap: 8px;
  padding: calc(var(--safe-top) + 8px) calc(var(--safe-right) + 10px) 8px calc(var(--safe-left) + 14px);
  color: #fff;
  background: linear-gradient(180deg, rgba(0, 0, 0, 0.55), rgba(0, 0, 0, 0));
}

.iv-name {
  flex: 1;
  min-width: 0;
  font-size: 13px;
  color: rgba(255, 255, 255, 0.86);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.iv-btn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 42px;
  height: 42px;
  border-radius: 12px;
  color: #fff;
  background: rgba(255, 255, 255, 0.1);
  touch-action: manipulation;
}

.iv-btn:active {
  background: rgba(255, 255, 255, 0.2);
}

.iv-stage {
  position: relative;
  z-index: 1;
  display: flex;
  align-items: center;
  justify-content: center;
  max-width: 100%;
  max-height: 100%;
  touch-action: none;
}

.iv-img-wrap {
  display: flex;
  align-items: center;
  justify-content: center;
  transition: transform 0.12s ease-out;
  will-change: transform;
}

.iv-img-wrap--dragging {
  transition: none;
}

.iv-img {
  width: 94vw;
  height: 72vh;
  max-width: 94vw;
  max-height: 72vh;
  display: block;
}

.iv-loading {
  position: absolute;
  right: 12px;
  bottom: 12px;
  z-index: 3;
  display: inline-flex;
  align-items: center;
  gap: 6px;
  padding: 6px 10px;
  border-radius: 999px;
  background: rgba(0, 0, 0, 0.62);
  color: #fff;
  font-size: 12px;
}

.iv-loading__text {
  font-size: 12px;
  color: rgba(255, 255, 255, 0.9);
}

.iv-empty {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 8px;
  color: rgba(255, 255, 255, 0.78);
  font-size: 13px;
}

.iv-watermark {
  position: absolute;
  inset: 0;
  z-index: 2;
  color: #fff;
  pointer-events: none;
  overflow: hidden;
}

.iv-toolbar {
  position: absolute;
  left: 50%;
  bottom: calc(var(--safe-bottom) + 12px);
  z-index: 3;
  transform: translateX(-50%);
  display: inline-flex;
  align-items: center;
  gap: 6px;
  padding: 6px 8px;
  border-radius: 16px;
  background: rgba(20, 20, 22, 0.72);
  border: 1px solid rgba(255, 255, 255, 0.14);
  backdrop-filter: blur(10px);
  -webkit-backdrop-filter: blur(10px);
}

.iv-percent {
  min-width: 48px;
  text-align: center;
  font-size: 12px;
  font-weight: 600;
  font-variant-numeric: tabular-nums;
  color: rgba(255, 255, 255, 0.9);
}

@media (prefers-reduced-motion: reduce) {
  .iv-img-wrap {
    transition: none;
  }
}
</style>
