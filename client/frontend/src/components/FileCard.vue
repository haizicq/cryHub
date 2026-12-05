<script setup lang="ts">
/** 文件卡：类型图标 + 名称 + 大小 + 进度环 + 操作（docs/06 §5 FileCard）。 */
import { Download, FileArchive, FileImage, FileText, X } from 'lucide-vue-next';
import { computed } from 'vue';
import type { Component } from 'vue';

import type { FileInfo } from '@/bridge/types';
import { formatBytes } from '@/utils/format';

import IconButton from './IconButton.vue';

const props = withDefaults(
  defineProps<{
    file: FileInfo;
    /** 0..1；null 表示无进行中的传输 */
    progress?: number | null;
    done?: boolean;
  }>(),
  { progress: null, done: false },
);

const emit = defineEmits<{
  download: [];
  cancel: [];
}>();

const RADIUS = 9;
const CIRCUMFERENCE = 2 * Math.PI * RADIUS;

const icon = computed<Component>(() => {
  const mime = props.file.mime ?? '';
  const name = props.file.name.toLowerCase();
  if (mime.startsWith('image/') || /\.(png|jpe?g|gif|webp|svg|fig)$/.test(name)) return FileImage;
  if (/\.(zip|7z|rar|tar|gz)$/.test(name)) return FileArchive;
  return FileText;
});

const percent = computed<number>(() => {
  if (props.progress === null) return props.done ? 1 : 0;
  return Math.min(1, Math.max(0, props.progress));
});

const dashOffset = computed(() => CIRCUMFERENCE * (1 - percent.value));
const active = computed(() => props.progress !== null && !props.done);
</script>

<template>
  <div class="file-card">
    <span class="type" aria-hidden="true">
      <component :is="icon" class="glyph" />
    </span>

    <span class="meta">
      <span class="name" :title="file.name">{{ file.name }}</span>
      <span class="size">{{ formatBytes(file.size) }}</span>
    </span>

    <span v-if="active" class="ring" :aria-label="`传输 ${Math.round(percent * 100)}%`">
      <svg viewBox="0 0 24 24" width="24" height="24" aria-hidden="true">
        <circle cx="12" cy="12" :r="RADIUS" class="track" />
        <circle
          cx="12"
          cy="12"
          :r="RADIUS"
          class="bar"
          :stroke-dasharray="CIRCUMFERENCE"
          :stroke-dashoffset="dashOffset"
        />
      </svg>
      <span class="pct">{{ Math.round(percent * 100) }}</span>
    </span>

    <IconButton v-else-if="done" label="下载或另存为" tip="另存为" @click="emit('download')">
      <Download />
    </IconButton>

    <IconButton v-if="active" label="取消传输" tip="取消" @click="emit('cancel')">
      <X />
    </IconButton>
  </div>
</template>

<style scoped>
.file-card {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  min-width: 220px;
  max-width: 100%;
  padding: var(--space-2) var(--space-3);
  border-radius: var(--radius-card);
  background: var(--bg-panel);
  border: 1px solid var(--border-subtle);
}

.type {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 32px;
  height: 32px;
  border-radius: var(--radius-control);
  background: var(--hover);
  color: var(--text-secondary);
  flex: 0 0 auto;
}

.glyph {
  width: 18px;
  height: 18px;
  stroke-width: var(--icon-stroke);
}

.meta {
  display: flex;
  flex-direction: column;
  min-width: 0;
  flex: 1;
}

.name {
  font-size: var(--fs-compact);
  color: var(--text-primary);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.size {
  font-size: var(--fs-badge);
  color: var(--text-muted);
  font-variant-numeric: tabular-nums;
}

.ring {
  position: relative;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 24px;
  height: 24px;
  flex: 0 0 auto;
}

.ring svg {
  transform: rotate(-90deg);
}

.track {
  fill: none;
  stroke: var(--border-strong);
  stroke-width: 2;
}

.bar {
  fill: none;
  stroke: var(--accent);
  stroke-width: 2;
  stroke-linecap: round;
  transition: stroke-dashoffset var(--dur-fast) linear;
}

.pct {
  position: absolute;
  font-size: 9px;
  color: var(--text-secondary);
  font-variant-numeric: tabular-nums;
}
</style>
