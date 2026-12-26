<script setup lang="ts">
/** 全窗拖拽蒙层（docs/06 §7.2）：dragenter/dragleave 计数由 App 维护，这里只负责视觉。 */
import { Upload } from 'lucide-vue-next';

import { t } from '@/i18n';

defineProps<{ visible: boolean }>();
</script>

<template>
  <div v-if="visible" class="drop" role="status" :aria-label="t('松开以添加附件')">
    <div class="card">
      <Upload class="glyph" aria-hidden="true" />
      <p class="text">{{ t('松开以添加附件') }}</p>
    </div>
  </div>
</template>

<style scoped>
.drop {
  position: fixed;
  inset: 0;
  display: flex;
  align-items: center;
  justify-content: center;
  background: var(--overlay);
  pointer-events: none;
  z-index: var(--z-overlay);
  animation: fade-in var(--dur-fast) var(--ease-out);
}

.card {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: var(--space-3);
  padding: var(--space-8) var(--space-8);
  border-radius: var(--radius-card);
  border: 2px dashed var(--accent);
  background: var(--bg-elevated);
  color: var(--accent);
  box-shadow: var(--shadow-panel);
}

.glyph {
  width: 40px;
  height: 40px;
  stroke-width: 1.5;
}

.text {
  font-size: var(--fs-compact);
  color: var(--text-primary);
}
</style>
