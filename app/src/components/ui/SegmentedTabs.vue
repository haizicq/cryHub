<script setup lang="ts">
import UiIcon from './UiIcon.vue';

interface TabItem {
  key: string;
  label: string;
  /** 可选图标（UiIcon name），有图标时按钮为「图标 + 极简文字」 */
  icon?: string;
}

withDefaults(
  defineProps<{
    items: TabItem[];
    modelValue: string;
    small?: boolean;
  }>(),
  { small: false },
);

const emit = defineEmits<{ (e: 'update:modelValue', value: string): void }>();
</script>

<template>
  <view class="segmented" :class="{ 'segmented--sm': small }" role="tablist">
    <view
      v-for="item in items"
      :key="item.key"
      class="segmented__item"
      :class="{ 'segmented__item--active': item.key === modelValue }"
      role="tab"
      :aria-selected="item.key === modelValue"
      :aria-label="item.label"
      @tap="emit('update:modelValue', item.key)"
    >
      <UiIcon v-if="item.icon" :name="item.icon" :size="15" :stroke-width="1.8" />
      <text>{{ item.label }}</text>
    </view>
  </view>
</template>
