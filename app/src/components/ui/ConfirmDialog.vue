<script setup lang="ts">
import { t } from '@/i18n';
import AppModal from './AppModal.vue';

withDefaults(
  defineProps<{
    visible: boolean;
    title?: string;
    message?: string;
    confirmText?: string;
    cancelText?: string;
    danger?: boolean;
    busy?: boolean;
  }>(),
  { title: '', message: '', confirmText: '', cancelText: '', danger: false, busy: false },
);

const emit = defineEmits<{
  (e: 'confirm'): void;
  (e: 'cancel'): void;
  (e: 'close'): void;
}>();

function onConfirm(): void {
  emit('confirm');
}

function onCancel(): void {
  if (emit) emit('cancel');
  emit('close');
}
</script>

<template>
  <AppModal :visible="visible" position="center" :title="title" :show-close="false" @close="onCancel">
    <view class="confirm__message">
      <slot>
        <text>{{ message }}</text>
      </slot>
    </view>
    <view class="confirm__actions">
      <view class="btn btn--ghost" role="button" @tap="onCancel">{{ cancelText || t('common.cancel') }}</view>
      <view
        class="btn"
        :class="[danger ? 'btn--danger-solid' : 'btn--primary', { 'btn--loading': busy }]"
        role="button"
        @tap="onConfirm"
      >
        <view v-if="busy" class="spinner spinner--sm spinner--light" />
        <text>{{ confirmText || t('common.confirm') }}</text>
      </view>
    </view>
  </AppModal>
</template>
