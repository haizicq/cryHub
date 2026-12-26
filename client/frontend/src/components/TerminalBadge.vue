<script setup lang="ts">
/** 终端类型标识：电脑端 / 手机端（手机与电脑是独立成员，各自有独立 memberID）。 */
import { Monitor, Smartphone } from 'lucide-vue-next';
import { computed } from 'vue';

import type { TerminalType } from '@/bridge/types';
import { t } from '@/i18n';

const props = withDefaults(
  defineProps<{
    type?: TerminalType;
    /** 紧凑模式只展示图标（用于会话列表等窄区域）。 */
    compact?: boolean;
  }>(),
  { type: 'desktop', compact: false },
);

const isMobile = computed(() => props.type === 'mobile');
const label = computed(() => (isMobile.value ? t('手机端') : t('电脑端')));
</script>

<template>
  <span
    class="terminal-badge"
    :class="[isMobile ? 'mobile' : 'desktop', { compact }]"
    :title="label"
    :aria-label="label"
  >
    <Smartphone v-if="isMobile" class="terminal-glyph" aria-hidden="true" />
    <Monitor v-else class="terminal-glyph" aria-hidden="true" />
    <span v-if="!compact" class="terminal-label">{{ label }}</span>
  </span>
</template>

<style scoped>
.terminal-badge {
  display: inline-flex;
  align-items: center;
  gap: 3px;
  flex: 0 0 auto;
  height: 18px;
  padding: 0 6px;
  border-radius: 999px;
  border: 1px solid var(--border-subtle);
  background: var(--surface-2);
  color: var(--text-secondary);
  font-size: 11px;
  line-height: 1;
  white-space: nowrap;
}

.terminal-badge.compact {
  width: 20px;
  height: 20px;
  padding: 0;
  justify-content: center;
  border-color: transparent;
  background: transparent;
}

.terminal-badge.mobile {
  color: var(--accent);
  border-color: var(--accent-soft-strong);
  background: var(--accent-soft);
}

.terminal-badge.mobile.compact {
  background: transparent;
}

.terminal-glyph {
  width: 12px;
  height: 12px;
  stroke-width: 2;
}

.terminal-badge.compact .terminal-glyph {
  width: 14px;
  height: 14px;
}
</style>
