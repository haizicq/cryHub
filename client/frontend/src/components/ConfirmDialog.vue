<script setup lang="ts">
/** 破坏性二次确认（docs/06 §5 ConfirmDialog）：aria-modal + Esc 关闭 + 焦点归还由父级处理。 */
import { TriangleAlert } from 'lucide-vue-next';
import { ref } from 'vue';

import { t } from '@/i18n';
import type { ConfirmRequest } from '@/state/session';
import { useDialogFocus } from '@/utils/dialog';

const props = defineProps<{ request: ConfirmRequest | null }>();

const emit = defineEmits<{
  confirm: [];
  cancel: [];
}>();

const cancelButton = ref<HTMLButtonElement | null>(null);
const dialog = ref<HTMLElement | null>(null);
const { onTab } = useDialogFocus(() => props.request !== null, dialog, cancelButton);
</script>

<template>
  <div v-if="request" class="overlay" @click.self="emit('cancel')">
    <div
      ref="dialog"
      class="dialog"
      role="dialog"
      aria-modal="true"
      aria-labelledby="confirm-title"
      aria-describedby="confirm-body"
      @keydown.tab="onTab"
      @keydown.esc.prevent="emit('cancel')"
    >
      <div class="head">
        <TriangleAlert class="glyph" :class="request.danger ? 'danger' : 'warning'" aria-hidden="true" />
        <h2 id="confirm-title" class="title">{{ request.title }}</h2>
      </div>

      <p id="confirm-body" class="body">{{ request.body }}</p>

      <div class="actions">
        <button ref="cancelButton" type="button" class="btn" @click="emit('cancel')">{{ t('取消') }}</button>
        <button
          type="button"
          class="btn primary"
          :class="{ danger: request.danger }"
          @click="emit('confirm')"
        >
          {{ request.confirmLabel }}
        </button>
      </div>
    </div>
  </div>
</template>

<style scoped>
.overlay {
  position: fixed;
  inset: 0;
  display: flex;
  align-items: center;
  justify-content: center;
  background: var(--overlay);
  animation: fade-in var(--dur-fast) var(--ease-out);
  z-index: var(--z-overlay);
}

.dialog {
  width: min(420px, 90vw);
  padding: var(--space-4);
  border-radius: var(--radius-card);
  background: var(--bg-elevated);
  border: 1px solid var(--border-subtle);
  box-shadow: var(--shadow-panel);
  animation: fade-up var(--dur-fast) var(--ease-out);
}

.head {
  display: flex;
  align-items: center;
  gap: var(--space-2);
}

.glyph {
  width: 20px;
  height: 20px;
  stroke-width: var(--icon-stroke);
}

.glyph.danger {
  color: var(--danger);
}

.glyph.warning {
  color: var(--warning);
}

.title {
  font-size: var(--fs-title);
  font-weight: 600;
}

.body {
  margin-top: var(--space-2);
  color: var(--text-secondary);
  font-size: var(--fs-compact);
  line-height: var(--lh-body);
}

.actions {
  display: flex;
  justify-content: flex-end;
  gap: var(--space-2);
  margin-top: var(--space-4);
}

.btn {
  height: 32px;
  padding: 0 var(--space-3);
  border-radius: var(--radius-control);
  background: var(--hover);
  color: var(--text-primary);
  font-size: var(--fs-compact);
}

.btn:hover {
  background: var(--active);
}

.btn.primary {
  background: var(--accent);
  color: var(--on-accent);
}

.btn.primary.danger {
  background: var(--danger);
  color: var(--on-danger);
}
</style>
