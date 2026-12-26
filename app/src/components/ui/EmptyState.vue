<script setup lang="ts">
import UiIcon from './UiIcon.vue';

withDefaults(
  defineProps<{
    icon?: string;
    title: string;
    description?: string;
    tone?: 'default' | 'danger';
  }>(),
  { icon: 'inbox', description: '', tone: 'default' },
);
</script>

<template>
  <view class="empty-state" :class="{ 'empty-state--danger': tone === 'danger' }">
    <view class="empty-state__icon">
      <UiIcon :name="icon" :size="30" :stroke-width="1.6" />
    </view>
    <text class="empty-state__title">{{ title }}</text>
    <text v-if="description" class="empty-state__desc">{{ description }}</text>
    <view v-if="$slots.default" class="empty-state__action">
      <slot />
    </view>
  </view>
</template>
