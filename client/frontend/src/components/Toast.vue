<script setup lang="ts">
/** 顶部居中 Toast：2s 自动消失，图标 + 一句话（docs/06 §5、§9）。 */
import { Check, CircleAlert, Info, TriangleAlert } from 'lucide-vue-next';
import { computed } from 'vue';
import type { Component } from 'vue';

import { activateToast, toasts } from '@/state/toast';
import type { ToastTone } from '@/state/toast';

const icons: Record<ToastTone, Component> = {
  success: Check,
  danger: CircleAlert,
  warning: TriangleAlert,
  info: Info,
};

const visible = computed(() => toasts.value);
</script>

<template>
  <div class="toasts" role="status" aria-live="polite">
    <div
      v-for="toast in visible"
      :key="toast.id"
      class="toast"
      :class="toast.tone"
      :title="toast.action?.label"
      @click="activateToast(toast.id)"
    >
      <component :is="icons[toast.tone]" class="glyph" aria-hidden="true" />
      <span class="msg">{{ toast.message }}</span>
    </div>
  </div>
</template>

<style scoped>
.toasts {
  position: fixed;
  top: calc(var(--titlebar-height) + var(--space-3));
  left: 50%;
  transform: translateX(-50%);
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
  pointer-events: none;
  z-index: var(--z-toast);
}

.toast {
  display: flex;
  align-items: center;
  gap: 9px;
  max-width: 460px;
  padding: 10px 14px;
  border-radius: 999px;
  background: var(--surface-3);
  border: 1px solid var(--surface-border);
  box-shadow: var(--shadow-panel), 0 1px 0 var(--surface-highlight) inset;
  backdrop-filter: blur(18px) saturate(125%);
  color: var(--text-primary);
  font-size: var(--fs-compact);
  pointer-events: auto;
  cursor: pointer;
  animation: fade-up var(--dur-fast) var(--ease-out);
}

.glyph {
  width: 16px;
  height: 16px;
  stroke-width: 2;
  flex: 0 0 auto;
}

.toast.success .glyph {
  color: var(--success);
}

.toast.danger .glyph {
  color: var(--danger);
}

.toast.warning .glyph {
  color: var(--warning);
}

.toast.info .glyph {
  color: var(--accent);
}

.msg {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
</style>
