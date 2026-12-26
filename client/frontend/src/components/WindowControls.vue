<script setup lang="ts">
/** 通用窗口控制：最小化 / 最大化 / 关闭（锁屏也可用）。 */
import { Minus, Square, X } from 'lucide-vue-next';

import { t } from '@/i18n';

import IconButton from './IconButton.vue';

withDefaults(defineProps<{ floating?: boolean }>(), { floating: false });

interface ShellWindow {
  minimize(): void;
  toggleMaximize(): void;
  close(): void;
}

const shell = (globalThis as { __CRYHUB_WINDOW__?: Partial<ShellWindow> }).__CRYHUB_WINDOW__;
const hasShell =
  typeof shell?.minimize === 'function' &&
  typeof shell?.toggleMaximize === 'function' &&
  typeof shell?.close === 'function';

function control(action: keyof ShellWindow): void {
  const fn = shell?.[action];
  if (typeof fn === 'function') fn.call(shell);
}
</script>

<template>
  <div class="window-controls" :class="{ floating }">
    <IconButton :label="t('最小化')" :disabled="!hasShell" :tip="t('最小化')" @click="control('minimize')">
      <Minus />
    </IconButton>
    <IconButton
      :label="t('最大化')"
      :disabled="!hasShell"
      :tip="t('最大化')"
      @click="control('toggleMaximize')"
    >
      <Square />
    </IconButton>
    <IconButton
      :label="t('关闭')"
      tone="danger"
      :disabled="!hasShell"
      :tip="t('关闭')"
      @click="control('close')"
    >
      <X />
    </IconButton>
  </div>
</template>

<style scoped>
.window-controls {
  display: flex;
  align-items: center;
  gap: 1px;
  -webkit-app-region: no-drag;
  app-region: no-drag;
  --wails-draggable: no-drag;
}

.window-controls.floating {
  gap: 3px;
  padding: 4px;
  border-radius: var(--radius-card);
  background: var(--surface-3);
  border: 1px solid var(--surface-border);
  box-shadow: var(--shadow-soft), 0 1px 0 var(--surface-highlight) inset;
  backdrop-filter: blur(18px) saturate(125%);
}
</style>
