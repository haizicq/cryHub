<script setup lang="ts">
/**
 * 全局淡水印：只要当前活动信道开启水印，整个 App 任意页面都覆盖平铺水印。
 * pointer-events:none 不拦截交互；Teleport 到 body 避免被页面容器裁剪/层叠遮挡。
 */
import { computed } from 'vue';
import { useChannelStore, useSettingsStore } from '@/stores';
import WatermarkLayer from './WatermarkLayer.vue';

const channels = useChannelStore();
const settings = useSettingsStore();

const activeChannel = computed(() => {
  if (channels.activeChannel) return channels.activeChannel;
  const id = (channels.activeChannelId ?? '').toUpperCase();
  if (!id) return null;
  return channels.channels.find((c) => c.id.toUpperCase() === id) ?? null;
});

const visible = computed(
  () => !!activeChannel.value && activeChannel.value.watermarkEnabled !== false,
);
const text = computed(() => {
  const code = (activeChannel.value?.watermarkCode ?? '').trim();
  const name = settings.nickname?.trim() || '我';
  return code ? `${name} · ${code}` : name;
});
</script>

<template>
  <Teleport to="body">
    <WatermarkLayer v-if="visible" :text="text" :opacity="0.12" />
  </Teleport>
</template>
