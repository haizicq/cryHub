<script setup lang="ts">
import { t } from '@/i18n';
import AppModal from './AppModal.vue';
import UiIcon from './UiIcon.vue';

interface SheetAction {
  key: string;
  label: string;
  icon?: string;
  banner?: string;
  badge?: string;
  danger?: boolean;
  disabled?: boolean;
}

withDefaults(
  defineProps<{
    visible: boolean;
    title?: string;
    actions: SheetAction[];
    cancelText?: string;
  }>(),
  { title: '', cancelText: '' },
);

const emit = defineEmits<{
  (e: 'select', key: string): void;
  (e: 'close'): void;
}>();

function pick(action: SheetAction): void {
  if (action.disabled) return;
  emit('select', action.key);
  emit('close');
}
</script>

<template>
  <AppModal :visible="visible" :title="title" :show-close="false" flush @close="emit('close')">
    <view class="action-sheet__group">
      <view
        v-for="action in actions"
        :key="action.key"
        class="action-sheet__item"
        :class="{
          'action-sheet__item--danger': action.danger,
          'action-sheet__item--disabled': action.disabled,
        }"
        role="button"
        @tap="pick(action)"
      >
        <UiIcon v-if="action.icon" :name="action.icon" :size="18" />
        <text>{{ action.label }}</text>
        <text v-if="action.badge" class="action-sheet__badge">{{ action.badge }}</text>
      </view>
    </view>
    <view class="action-sheet__cancel" role="button" @tap="emit('close')">
      {{ cancelText || t('common.cancel') }}
    </view>
  </AppModal>
</template>

<style scoped>
.action-sheet__badge {
  margin-left: auto;
  min-width: 20px;
  height: 20px;
  padding: 0 6px;
  border-radius: 999px;
  background: var(--danger);
  color: var(--on-danger);
  font-size: 11px;
  font-weight: 700;
  line-height: 20px;
  text-align: center;
}
</style>
