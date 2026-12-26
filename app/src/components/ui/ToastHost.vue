<script setup lang="ts">
import { useToastStore } from '@/stores';
import UiIcon from './UiIcon.vue';

const toast = useToastStore();

function iconOf(kind: string): string {
  if (kind === 'error') return 'alert';
  if (kind === 'success') return 'check';
  return 'info';
}

function onTap(item: { id: number; action?: () => void }): void {
  if (typeof item.action === 'function') {
    try {
      item.action();
    } catch {
      // ignore
    }
  }
  toast.remove(item.id);
}
</script>

<template>
  <view class="toast-host">
    <view
      v-for="item in toast.items"
      :key="item.id"
      class="toast-item"
      :class="`toast-item--${item.kind}`"
      @tap="onTap(item)"
    >
      <view class="toast-item__icon">
        <UiIcon :name="iconOf(item.kind)" :size="18" />
      </view>
      <text class="toast-item__text">{{ item.message }}</text>
      <view class="toast-item__close" @tap.stop="toast.remove(item.id)">
        <UiIcon name="close" :size="14" />
      </view>
    </view>
  </view>
</template>
