<script setup lang="ts">
import { computed } from 'vue';
import logoUrl from '@/static/logo.svg';
import { t } from '@/i18n';

withDefaults(
  defineProps<{
    size?: 'sm' | 'md' | 'lg';
    center?: boolean;
    subtitle?: boolean;
  }>(),
  { size: 'md', center: false, subtitle: true },
);

const logo = computed(() => logoUrl);
</script>

<template>
  <view class="brand" :class="[{ 'brand--center': center, 'brand--lg': size === 'lg' }]">
    <image class="brand__logo" :src="logo" mode="aspectFit" />
    <view class="brand__text">
      <text class="brand__name">{{ t('app.name') }}</text>
      <text v-if="subtitle" class="brand__sub">{{ t('app.subtitle') }}</text>
    </view>
  </view>
</template>

<style>
.brand__text {
  display: flex;
  flex-direction: column;
  gap: 2px;
  min-width: 0;
}

.brand--center .brand__text {
  align-items: center;
}

.brand--lg .brand__logo {
  width: 72px;
  height: 72px;
  border-radius: 20px;
}
</style>
