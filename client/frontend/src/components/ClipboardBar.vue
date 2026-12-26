<script setup lang="ts">
/** 剪贴板清除倒计时条（docs/06 §9）：剩余秒数 + 可撤销。 */
import { ClipboardX, Undo2 } from 'lucide-vue-next';
import { computed, onBeforeUnmount, onMounted, ref } from 'vue';

import { t } from '@/i18n';
import { cancelClipboardClear, state } from '@/state/session';

import IconButton from './IconButton.vue';

const now = ref(Date.now());
let timer: number | null = null;

const remaining = computed(() => {
  const clearAt = state.clipboard.clearAt;
  if (clearAt === null) return 0;
  return Math.max(0, Math.ceil((clearAt - now.value) / 1000));
});

onMounted(() => {
  timer = window.setInterval(() => {
    now.value = Date.now();
  }, 500);
});

onBeforeUnmount(() => {
  if (timer !== null) window.clearInterval(timer);
});
</script>

<template>
  <div
    v-if="state.clipboard.pending && state.clipboard.clearAt !== null"
    class="clipboard-bar"
    role="region"
    :aria-label="t('剪贴板清除倒计时')"
  >
    <ClipboardX class="glyph" aria-hidden="true" />
    <span class="text">{{ t('剪贴板 {seconds}s 后清除', { seconds: remaining }) }}</span>
    <IconButton :label="t('撤销')" :tip="t('撤销')" @click="cancelClipboardClear">
      <Undo2 />
    </IconButton>
  </div>
</template>

<style scoped>
.clipboard-bar {
  position: fixed;
  left: 50%;
  bottom: 16px;
  z-index: var(--z-overlay);
  display: flex;
  align-items: center;
  gap: var(--space-2);
  padding: 5px 6px 5px 12px;
  border-radius: 999px;
  border: 1px solid var(--surface-border);
  background: var(--surface-3);
  box-shadow: var(--shadow-panel);
  backdrop-filter: blur(18px) saturate(125%);
  color: var(--text-secondary);
  font-size: var(--fs-compact);
  transform: translateX(-50%);
  animation: fade-up var(--dur-fast) var(--ease-out);
}

.glyph {
  width: 15px;
  height: 15px;
  flex: 0 0 auto;
  color: var(--warning);
  stroke-width: var(--icon-stroke);
}

.text {
  white-space: nowrap;
  font-variant-numeric: tabular-nums;
}
</style>
