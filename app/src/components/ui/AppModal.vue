<script setup lang="ts">
import { t } from '@/i18n';
import UiIcon from './UiIcon.vue';

withDefaults(
  defineProps<{
    visible: boolean;
    title?: string;
    position?: 'bottom' | 'center';
    showClose?: boolean;
    flush?: boolean;
  }>(),
  { title: '', position: 'bottom', showClose: true, flush: false },
);

const emit = defineEmits<{ (e: 'close'): void }>();

function close(): void {
  emit('close');
}
</script>

<template>
  <view v-if="visible" class="modal-root" :class="{ 'modal-root--center': position === 'center' }">
    <view class="modal-mask" @tap="close" />
    <view class="modal-panel" :class="[`modal-panel--${position}`]" @tap.stop>
      <view v-if="position === 'bottom'" class="modal-handle" />
      <view v-if="title || showClose" class="modal-head">
        <text class="modal-title">{{ title }}</text>
        <view v-if="showClose" class="icon-btn icon-btn--plain" role="button" :aria-label="t('common.close')" @tap="close">
          <UiIcon name="close" :size="20" />
        </view>
      </view>
      <scroll-view scroll-y class="modal-body" :class="{ 'modal-body--flush': flush }">
        <slot />
      </scroll-view>
      <view v-if="$slots.footer" class="modal-foot">
        <slot name="footer" />
      </view>
    </view>
  </view>
</template>
