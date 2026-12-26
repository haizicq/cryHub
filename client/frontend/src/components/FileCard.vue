<script setup lang="ts">
/**
 * 文件卡：类型图标 + 名称 + 大小 + 进度环 + 操作（docs/06 §5 FileCard）。
 * 同一组件用于消息气泡与文件面板：状态由 `state` 驱动，动作为图标按钮（20px）。
 */
import {
  Check,
  CircleAlert,
  Download,
  ExternalLink,
  Eye,
  FileArchive,
  FileImage,
  FileText,
  Forward,
  Lock,
  ShieldCheck,
  X,
} from 'lucide-vue-next';
import { computed } from 'vue';
import type { Component } from 'vue';

import type { EncryptionState, FileInfo, TransferState } from '@/bridge/types';
import { t } from '@/i18n';
import { formatBytes } from '@/utils/format';
import { canPreview, encryptionOfDirection, encryptionSummary } from '@/utils/files';
import { classifyPreview } from '@/utils/imagePreview';

import IconButton from './IconButton.vue';
import ImageThumb from './ImageThumb.vue';

const props = withDefaults(
  defineProps<{
    file: FileInfo;
    /** 0..1；null 表示无进行中的传输 */
    progress?: number | null;
    done?: boolean;
    /** 传输状态；null 表示只有消息内的文件元数据 */
    state?: TransferState | null;
    direction?: 'in' | 'out' | null;
    /** 单聊会话不显示转发入口。 */
    allowForward?: boolean;
    /** 2.3：文件加密状态（缺省按方向推导）；展示加密徽标与说明。 */
    encryption?: EncryptionState | null;
    /** 聊天消息内嵌布局：名称占上一行，操作按钮占下一行，宽度随文件名自适应。 */
    stacked?: boolean;
    /** 对应传输 ID（图片缩略图懒加载 previewContent 用；缺省则不显示缩略图）。 */
    transferId?: string | null;
    /** 图片缩略图 data URL（大图未完成前快速展示）。 */
    thumbnail?: string | null;
  }>(),
  { progress: null, done: false, state: null, direction: null, allowForward: true, encryption: null, stacked: false, transferId: null, thumbnail: null },
);

const emit = defineEmits<{
  download: [];
  cancel: [];
  accept: [];
  reject: [];
  forward: [];
  preview: [];
  /** 2.3：调用本地软件打开（入站解密到临时目录，出站直接打开源文件）。 */
  openLocal: [];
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

const active = computed<boolean>(
  () =>
    props.progress !== null ||
    props.state === 'queued' ||
    props.state === 'offering' ||
    props.state === 'transferring' ||
    props.state === 'verifying' ||
    props.state === 'paused',
);

const offering = computed<boolean>(() => props.state === 'offering');
const failed = computed<boolean>(() => props.state === 'failed');
const completed = computed<boolean>(
  () => props.done || props.state === 'done',
);

const percent = computed<number>(() => {
  if (props.progress !== null) return Math.min(1, Math.max(0, props.progress));
  if (completed.value) return 1;
  return 0;
});

const dashOffset = computed(() => CIRCUMFERENCE * (1 - percent.value));

const stateText = computed<string>(() => {
  switch (props.state) {
    case 'queued':
      return t('排队中');
    case 'offering':
      return props.direction === 'in' ? t('等待对方发送') : t('等待对方接收');
    case 'transferring':
      return t('传输中 {percent}%', { percent: Math.round(percent.value * 100) });
    case 'paused':
      return t('已暂停');
    case 'verifying':
      return t('校验中');
    case 'done':
      return t('已完成');
    case 'failed':
      return t('传输失败');
    case 'canceled':
      return t('已取消');
    default:
      return formatBytes(props.file.size);
  }
});

const previewable = computed(() =>
  canPreview(props.file.name, props.file.mime, props.file.size),
);

const isImage = computed(
  () => props.file !== null && classifyPreview(props.file.name, props.file.size).kind === 'image',
);
const showThumb = computed(
  () => (completed.value || !!props.thumbnail) && isImage.value && !!props.transferId,
);

/** 缩略图点击：已完成进入预览；只有缩略图时也允许预览（展示加载中）。 */
function onThumbOpen(): void {
  if (completed.value && !active.value && !offering.value) {
    if (previewable.value) emit('preview');
    else emit('openLocal');
    return;
  }
  if (props.thumbnail) emit('preview');
}

const encryptionState = computed<EncryptionState>(() =>
  props.encryption ?? encryptionOfDirection(props.direction),
);
const encryptionNote = computed<string>(() => encryptionSummary(encryptionState.value));

/** 2.3：点击文件卡——可预览类型直接预览，其余调用本地软件打开。 */
function onCardClick(): void {
  if (!completed.value || active.value || offering.value) return;
  if (previewable.value) emit('preview');
  else emit('openLocal');
}
</script>

<template>
  <div
    class="file-card"
    :class="{ failed, offering, clickable: completed, stacked, 'has-image': showThumb }"
    @click="onCardClick"
  >
    <span v-if="showThumb" class="type thumb-type" @click.stop>
      <ImageThumb
        :transfer-id="transferId ?? ''"
        :name="file.name"
        :size="file.size"
        :thumbnail="thumbnail"
        :load-full="completed"
        :max-width="240"
        :max-height="220"
        @open="onThumbOpen"
      />
    </span>
    <span v-else class="type" aria-hidden="true">
      <component :is="icon" class="glyph" />
    </span>

    <button
      type="button"
      class="meta"
      :disabled="!completed"
      :aria-label="completed ? (previewable ? t('预览文件') : t('用本地软件打开')) : undefined"
      :title="completed ? (previewable ? t('预览文件') : t('用本地软件打开')) : file.name"
    >
      <span class="name-row" v-if="!showThumb">
        <span
          class="enc"
          :aria-label="t('加密状态') + '：' + encryptionNote"
          :title="encryptionNote"
        >
          <Lock
            v-if="encryptionState.atRest === 'encrypted'"
            class="enc-glyph encrypted"
            aria-hidden="true"
          />
          <ShieldCheck v-else class="enc-glyph source" aria-hidden="true" />
        </span>
        <span class="name" :title="file.name">{{ file.name }}</span>
      </span>
      <span class="size" :class="{ danger: failed }">{{ stateText }}</span>
    </button>

    <span v-if="active" class="ring" role="img" :aria-label="t('传输 {percent}%', { percent: Math.round(percent * 100) })">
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

    <span v-if="failed" class="badge" role="img" :aria-label="t('传输失败')">
      <CircleAlert class="status-glyph" aria-hidden="true" />
    </span>

    <span class="actions" @click.stop>
      <template v-if="offering">
        <IconButton :label="t('接收文件')" :tip="t('接收')" tone="accent" @click="emit('accept')">
          <Check />
        </IconButton>
        <IconButton :label="t('拒绝文件')" :tip="t('拒绝')" @click="emit('reject')">
          <X />
        </IconButton>
      </template>

      <IconButton
        v-if="active && !offering && state !== 'done'"
        :label="t('取消传输')"
        :tip="t('取消')"
        @click="emit('cancel')"
      >
        <X />
      </IconButton>

      <template v-if="completed">
        <IconButton v-if="previewable" :label="t('预览文件')" :tip="t('预览')" @click="emit('preview')">
          <Eye />
        </IconButton>
        <IconButton
          :label="t('用本地软件打开')"
          :tip="t('本地打开')"
          @click="emit('openLocal')"
        >
          <ExternalLink />
        </IconButton>
        <IconButton
          v-if="allowForward"
          :label="t('转发到其他信道')"
          :tip="t('转发')"
          @click="emit('forward')"
        >
          <Forward />
        </IconButton>
        <IconButton :label="t('下载或另存为')" :tip="t('另存为')" @click="emit('download')">
          <Download />
        </IconButton>
      </template>
    </span>
  </div>
</template>

<style scoped>
.file-card {
  display: flex;
  align-items: center;
  gap: 12px;
  min-width: 240px;
  max-width: 100%;
  padding: 10px 12px;
  border-radius: var(--radius-card);
  background: var(--surface-2);
  border: 1px solid var(--surface-border);
  box-shadow: 0 1px 0 var(--surface-highlight) inset;
}

.file-card.failed {
  border-color: var(--danger);
}

.file-card.stacked {
  display: grid;
  grid-template-columns: auto minmax(0, 1fr) auto auto;
  grid-template-areas:
    'type meta ring badge'
    'actions actions actions actions';
  align-items: center;
  row-gap: 8px;
  column-gap: 10px;
  width: fit-content;
  min-width: 0;
  max-width: 100%;
}

.file-card.stacked .type {
  grid-area: type;
}

.file-card.stacked .meta {
  grid-area: meta;
  min-width: 0;
}

.file-card.stacked .ring {
  grid-area: ring;
}

.file-card.stacked .badge {
  grid-area: badge;
}

.file-card.stacked .actions {
  grid-area: actions;
  justify-content: flex-end;
  flex-wrap: wrap;
  padding-top: 2px;
  border-top: 1px solid var(--surface-border);
}

.file-card.stacked .name-row {
  min-width: 0;
}

.file-card.stacked .name {
  flex: 0 1 auto;
  min-width: 0;
}

.file-card.has-image {
  flex-direction: column;
  align-items: stretch;
  width: 260px;
  max-width: 100%;
  gap: 8px;
}

.file-card.stacked.has-image {
  display: flex;
  flex-direction: column;
  align-items: stretch;
}

.file-card.has-image .type.thumb-type {
  width: 100%;
}

.file-card.has-image .type.thumb-type :deep(.thumb) {
  width: 240px;
  max-width: 100%;
  height: auto;
}

.file-card.has-image .meta {
  flex-direction: row;
  align-items: center;
  gap: 8px;
}

.file-card.has-image .actions {
  justify-content: flex-end;
  border-top: 1px solid var(--surface-border);
  padding-top: 4px;
}

.file-card.clickable {
  cursor: pointer;
  transition: border-color var(--dur-fast) var(--ease-out), background var(--dur-fast) var(--ease-out);
}

.file-card.clickable:hover {
  border-color: var(--border-strong);
  background: var(--surface-3);
}

.file-card.clickable:focus-within {
  border-color: var(--accent);
}

.file-card.offering {
  border-color: var(--accent);
}

.type {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 36px;
  height: 36px;
  border-radius: var(--radius-control);
  background: var(--accent-soft);
  border: 1px solid var(--surface-border);
  color: var(--accent);
  flex: 0 0 auto;
}

.type.thumb-type {
  width: auto;
  height: auto;
  padding: 0;
  border: 0;
  background: transparent;
  border-radius: 8px;
  overflow: hidden;
}
.type.thumb-type :deep(.thumb) {
  width: 64px;
  height: 48px;
  border-radius: 8px;
  border: 1px solid var(--surface-border);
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
  padding: 0;
  border: 0;
  background: transparent;
  color: inherit;
  font: inherit;
  text-align: left;
}

.meta:disabled {
  cursor: default;
}

.name-row {
  display: flex;
  align-items: center;
  gap: 4px;
  min-width: 0;
}

.enc {
  display: inline-flex;
  align-items: center;
  flex: 0 0 auto;
}

.enc-glyph {
  width: 12px;
  height: 12px;
  stroke-width: 2;
}

.enc-glyph.encrypted {
  color: var(--success);
}

.enc-glyph.source {
  color: var(--warning);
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

.size.danger {
  color: var(--danger);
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
  font-size: var(--fs-numeric);
  color: var(--text-secondary);
  font-variant-numeric: tabular-nums;
}

.badge {
  display: inline-flex;
  align-items: center;
  color: var(--danger);
}

.status-glyph {
  width: 16px;
  height: 16px;
  stroke-width: 2;
}

.actions {
  display: inline-flex;
  align-items: center;
  gap: 2px;
  flex: 0 0 auto;
}
</style>
