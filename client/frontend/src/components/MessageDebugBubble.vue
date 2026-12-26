<script setup lang="ts">
/** 密文调试气泡：仅在设置中开启「调试模式」后，随实时发送/接收的文本消息显示。 */
import { Lock } from 'lucide-vue-next';
import { computed } from 'vue';

import { t } from '@/i18n';
import { formatClock } from '@/utils/format';

const props = defineProps<{
  direction: 'in' | 'out';
  ciphertext: string;
  ts: number;
}>();

const label = computed(() =>
  props.direction === 'out' ? t('已发送消息，发送密文为：') : t('收到新消息，内容为：'),
);
</script>

<template>
  <div class="debug-row" :class="direction">
    <div class="debug-bubble">
      <div class="debug-head">
        <Lock class="debug-glyph" aria-hidden="true" />
        <span class="debug-label">{{ label }}</span>
        <span class="debug-time">{{ formatClock(ts) }}</span>
      </div>
      <code class="debug-cipher">{{ ciphertext }}</code>
    </div>
  </div>
</template>

<style scoped>
.debug-row {
  display: flex;
  padding: 2px var(--space-4);
  animation: fade-in var(--dur-fast) var(--ease-out);
}

.debug-row.out {
  justify-content: flex-end;
}

.debug-bubble {
  max-width: var(--bubble-max);
  min-width: 0;
  padding: 7px 11px 8px;
  border-radius: var(--radius-control);
  border: 1px dashed var(--border-strong);
  background: color-mix(in srgb, var(--surface-2) 72%, transparent);
  color: var(--text-secondary);
}

.debug-row.out .debug-bubble {
  border-color: color-mix(in srgb, var(--accent) 45%, var(--border-strong));
  background: color-mix(in srgb, var(--accent-soft) 55%, transparent);
}

.debug-head {
  display: flex;
  align-items: center;
  gap: 5px;
  font-size: var(--fs-badge);
  color: var(--text-secondary);
}

.debug-glyph {
  width: 12px;
  height: 12px;
  flex: 0 0 auto;
  stroke-width: 2;
  color: var(--text-muted);
}

.debug-label {
  font-weight: 550;
}

.debug-time {
  margin-left: auto;
  color: var(--text-muted);
  font-size: var(--fs-numeric);
  font-variant-numeric: tabular-nums;
}

.debug-cipher {
  display: block;
  margin-top: 5px;
  color: var(--text-primary);
  font-family: ui-monospace, Consolas, 'Courier New', monospace;
  font-size: 11px;
  line-height: 1.5;
  white-space: pre-wrap;
  word-break: break-all;
  user-select: text;
}
</style>
