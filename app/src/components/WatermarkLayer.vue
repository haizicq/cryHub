<script setup lang="ts">
import { computed } from 'vue';

const props = withDefaults(
  defineProps<{
    text: string;
    opacity?: number;
  }>(),
  { opacity: 0.08 },
);

const CELLS = Array.from({ length: 72 }, (_, i) => i + 1);
const hasText = computed(() => (props.text ?? '').trim().length > 0);
const layerStyle = computed(() => ({ '--wm-op': String(props.opacity) }));
</script>

<template>
  <view v-if="hasText" class="watermark-layer" aria-hidden="true" :style="layerStyle">
    <view class="watermark-grid">
      <text v-for="n in CELLS" :key="n" class="watermark-cell">{{ text }}</text>
    </view>
  </view>
</template>

<style scoped>
.watermark-layer {
  position: fixed;
  top: 0;
  left: 0;
  right: 0;
  bottom: 0;
  width: 100vw;
  height: 100vh;
  overflow: hidden;
  pointer-events: none;
  user-select: none;
  -webkit-user-select: none;
  z-index: 150;
  color: var(--text-primary);
}

.watermark-grid {
  position: absolute;
  left: -25%;
  top: -25%;
  width: 150%;
  height: 150%;
  display: grid;
  grid-template-columns: repeat(5, minmax(0, 1fr));
  grid-template-rows: repeat(12, minmax(0, 1fr));
  gap: 18px 10px;
  padding: 16px 8px;
  box-sizing: border-box;
  transform: rotate(-24deg);
  transform-origin: center;
}

.watermark-cell {
  display: block;
  align-self: center;
  text-align: center;
  font-size: 13px;
  line-height: 1.3;
  white-space: nowrap;
  overflow: visible;
  color: currentColor;
  opacity: var(--wm-op, 0.12);
  pointer-events: none;
  user-select: none;
  -webkit-user-select: none;
}

@media (max-width: 640px) {
  .watermark-grid {
    grid-template-columns: repeat(3, minmax(0, 1fr));
    gap: 26px 6px;
  }

  .watermark-cell {
    font-size: 12px;
  }
}
</style>
