<script setup lang="ts">
/** 右上角更新提示：有新版本时显示下载图标+红点，下载中显示进度。 */
import { Download, LoaderCircle } from 'lucide-vue-next';
import { computed } from 'vue';

import { t } from '@/i18n';

import IconButton from './IconButton.vue';

const props = withDefaults(
  defineProps<{
    show?: boolean;
    downloading?: boolean;
    version?: string;
    progress?: number;
  }>(),
  { show: false, downloading: false, version: '', progress: 0 },
);

const emit = defineEmits<{ download: [] }>();

const label = computed(() => {
  if (props.downloading) {
    return t('正在下载更新 {percent}%', { percent: props.progress });
  }
  return props.version
    ? t('发现新版本 {version}，点击下载更新', { version: props.version })
    : t('发现新版本，点击下载更新');
});
</script>

<template>
  <span v-if="show" class="update-wrap">
    <IconButton
      :label="label"
      :tip="label"
      :disabled="downloading"
      tone="accent"
      @click="emit('download')"
    >
      <LoaderCircle v-if="downloading" class="spin" aria-hidden="true" />
      <Download v-else aria-hidden="true" />
    </IconButton>
    <span v-if="!downloading" class="update-dot" aria-hidden="true" />
  </span>
</template>

<style scoped>
.update-wrap {
  position: relative;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  -webkit-app-region: no-drag;
  app-region: no-drag;
  --wails-draggable: no-drag;
}

.update-dot {
  position: absolute;
  top: 3px;
  right: 3px;
  width: 8px;
  height: 8px;
  border-radius: 999px;
  background: var(--danger);
  box-shadow: 0 0 0 2px var(--bg-elevated), 0 0 10px rgba(248, 113, 113, 0.65);
  pointer-events: none;
}

.update-dot::after {
  content: '';
  position: absolute;
  inset: -4px;
  border-radius: 999px;
  border: 1px solid rgba(248, 113, 113, 0.45);
  animation: update-pulse 1.8s ease-out infinite;
}

@keyframes update-pulse {
  0% {
    opacity: 0.9;
    transform: scale(0.6);
  }
  100% {
    opacity: 0;
    transform: scale(1.6);
  }
}
</style>
