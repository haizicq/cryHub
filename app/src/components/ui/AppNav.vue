<script setup lang="ts">
import { t } from '@/i18n';
import GlobalWatermark from '@/components/GlobalWatermark.vue';
import UiIcon from './UiIcon.vue';

const props = withDefaults(
  defineProps<{
    title?: string;
    subtitle?: string;
    showBack?: boolean;
    fallback?: string;
    border?: boolean;
  }>(),
  {
    title: '',
    subtitle: '',
    showBack: true,
    fallback: '/pages/connect/index',
    border: true,
  },
);

const emit = defineEmits<{ (e: 'back'): void }>();

function onBack(): void {
  emit('back');
  try {
    const pages = (globalThis as unknown as { getCurrentPages?: () => unknown[] }).getCurrentPages?.() ?? [];
    if (pages.length > 1) {
      uni.navigateBack({ delta: 1 });
    } else {
      uni.reLaunch({ url: props.fallback });
    }
  } catch {
    uni.reLaunch({ url: props.fallback });
  }
}
</script>

<template>
  <view class="app-nav" :class="{ 'app-nav--border': border }">
    <view class="app-nav__inner">
      <view class="app-nav__side">
        <view
          v-if="showBack"
          class="icon-btn"
          role="button"
          :aria-label="t('common.back')"
          @tap="onBack"
        >
          <UiIcon name="back" :size="22" />
        </view>
        <slot name="left" />
      </view>
      <view class="app-nav__center">
        <slot name="title">
          <text class="app-nav__title">{{ title }}</text>
        </slot>
        <text v-if="subtitle" class="app-nav__subtitle">{{ subtitle }}</text>
      </view>
      <view class="app-nav__side app-nav__side--right">
        <slot name="right" />
      </view>
    </view>
    <GlobalWatermark />
  </view>
</template>
