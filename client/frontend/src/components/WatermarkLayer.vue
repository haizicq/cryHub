<script setup lang="ts">
/**
 * 平铺水印层：显示「昵称 · 追溯码」，pointer-events:none 不拦截点击/滚动。
 * 安全：只用文本插值，禁止 v-html。
 */
import { computed } from 'vue';

const props = withDefaults(
  defineProps<{
    text: string;
    opacity?: number;
  }>(),
  { opacity: 0.08 },
);

const visible = computed(() => props.text.trim() !== '');
const cells = computed<number[]>(() => Array.from({ length: 60 }, (_item, index) => index + 1));
const layerStyle = computed(() => ({ '--wm-op': String(props.opacity) }));
</script>

<template>
  <div v-if="visible" class="watermark-layer" aria-hidden="true" :style="layerStyle">
    <div class="watermark-grid">
      <span v-for="n in cells" :key="n" class="watermark-cell">{{ text }}</span>
    </div>
  </div>
</template>

<style scoped>
.watermark-layer {
  position: fixed;
  inset: 0;
  overflow: hidden;
  pointer-events: none;
  user-select: none;
  -webkit-user-select: none;
  z-index: 150;
  color: var(--text-primary);
  opacity: 1;
  display: block;
  width: 100vw;
  height: 100vh;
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
