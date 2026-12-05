<script setup lang="ts">
/** 顶部 40px 自定义拖拽区 + 窗口按钮（docs/06 §3、§5 TitleBar）。 */
import { Circle, Minus, Square, X } from 'lucide-vue-next';

import IconButton from './IconButton.vue';

defineProps<{
  relayOnline: boolean;
  relayLabel: string;
}>();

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
  <header class="titlebar">
    <div class="brand">
      <span class="mark" aria-hidden="true">◈</span>
      <span class="name">CryHub</span>
    </div>

    <div class="drag-fill" />

    <div class="relay" :class="{ online: relayOnline }">
      <Circle :size="8" :stroke-width="0" fill="currentColor" aria-hidden="true" />
      <span>{{ relayLabel }}</span>
    </div>

    <div class="controls">
      <IconButton label="最小化" :disabled="!hasShell" tip="最小化" @click="control('minimize')">
        <Minus />
      </IconButton>
      <IconButton label="最大化" :disabled="!hasShell" tip="最大化" @click="control('toggleMaximize')">
        <Square />
      </IconButton>
      <IconButton label="关闭" tone="danger" :disabled="!hasShell" tip="关闭" @click="control('close')">
        <X />
      </IconButton>
    </div>
  </header>
</template>

<style scoped>
.titlebar {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  height: var(--titlebar-height);
  padding: 0 var(--space-2) 0 var(--space-3);
  background: var(--bg-base);
  border-bottom: 1px solid var(--border-subtle);
  -webkit-app-region: drag;
  app-region: drag;
  /* Wails v3 拖拽约定 */
  --wails-draggable: drag;
  user-select: none;
}

.brand {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  color: var(--text-primary);
  font-size: var(--fs-compact);
  letter-spacing: 0.4px;
}

.mark {
  color: var(--accent);
  font-size: 14px;
}

.name {
  font-weight: 600;
}

.drag-fill {
  flex: 1;
  height: 100%;
}

.relay {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  padding-right: var(--space-2);
  color: var(--text-muted);
  font-size: var(--fs-badge);
}

.relay.online {
  color: var(--success);
}

.controls {
  display: flex;
  align-items: center;
  gap: 2px;
  -webkit-app-region: no-drag;
  app-region: no-drag;
  --wails-draggable: no-drag;
}
</style>
