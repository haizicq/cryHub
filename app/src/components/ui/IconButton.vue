<script setup lang="ts">
import UiIcon from './UiIcon.vue';

/**
 * 可复用的纯图标按钮基元（44px 触控区，必须传 label 作为 aria-label）。
 * 用法：
 *   <IconButton name="refresh" :label="t('common.retry')" @tap="reload" />
 *   <IconButton name="trash" :label="t('common.delete')" variant="danger" :disabled="busy" @tap="remove" />
 * variant: default（次级图标）/ plain（36px 紧凑）/ accent（主色）/ danger（危险色）
 */
const props = withDefaults(
  defineProps<{
    name: string;
    label: string;
    iconSize?: number | string;
    strokeWidth?: number;
    variant?: 'default' | 'plain' | 'accent' | 'danger';
    disabled?: boolean;
  }>(),
  { iconSize: 20, strokeWidth: 1.8, variant: 'default', disabled: false },
);

const emit = defineEmits<{ (e: 'tap'): void }>();

function onTap(): void {
  if (props.disabled) return;
  emit('tap');
}
</script>

<template>
  <view
    class="icon-btn"
    :class="[variant !== 'default' ? `icon-btn--${variant}` : '', { 'icon-btn--disabled': disabled }]"
    role="button"
    :aria-label="label"
    :aria-disabled="disabled"
    @tap="onTap"
  >
    <UiIcon :name="name" :size="iconSize" :stroke-width="strokeWidth" />
  </view>
</template>
