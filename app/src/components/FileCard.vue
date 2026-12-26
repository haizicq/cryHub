<script setup lang="ts">
import { computed } from 'vue';
import type { TransferState } from '@/api';
import { t } from '@/i18n';
import { classifyPreview } from '@/utils/preview';
import ImageThumb from './ImageThumb.vue';
import UiIcon from './ui/UiIcon.vue';
import {
  fileKindIcon,
  formatBytes,
  percentOf,
  previewBlockedReason,
  transferStateKey,
  uiLabel,
} from './ui/labels';

const props = withDefaults(
  defineProps<{
    fileName: string;
    fileSize: number;
    previewable: boolean;
    previewKind?: string;
    transferId?: string;
    state?: TransferState | null;
    bytesDone?: number;
    bytesTotal?: number;
    direction?: 'in' | 'out';
    errorText?: string | null;
    compact?: boolean;
    /** 图片缩略图 data URL（大图未完成前快速展示）。 */
    thumbnail?: string | null;
  }>(),
  {
    previewKind: 'unsupported',
    transferId: '',
    state: null,
    bytesDone: 0,
    bytesTotal: 0,
    direction: 'in',
    errorText: null,
    compact: false,
    thumbnail: null,
  },
);

const emit = defineEmits<{
  (e: 'preview'): void;
  (e: 'forward'): void;
  (e: 'savePersonal'): void;
  (e: 'saveAs'): void;
  (e: 'accept'): void;
  (e: 'reject'): void;
  (e: 'cancel'): void;
  (e: 'retry'): void;
}>();

const effective = computed<TransferState>(() => props.state ?? 'done');
const hasState = computed(() => props.state !== null && props.state !== undefined);
const blockedReason = computed(() => previewBlockedReason(props.previewable, props.previewKind, props.fileSize));
const iconName = computed(() => fileKindIcon(props.previewKind));
const activeTransfer = computed(() =>
  ['queued', 'offering', 'transferring', 'paused', 'verifying'].includes(effective.value),
);
const percent = computed(() => {
  if (effective.value === 'done') return 100;
  if (props.bytesTotal > 0) return percentOf(props.bytesDone, props.bytesTotal);
  if (effective.value === 'transferring' && props.fileSize > 0) return percentOf(props.bytesDone, props.fileSize);
  return 0;
});
const showAccept = computed(
  () => props.direction === 'in' && ['queued', 'offering', 'paused', 'failed'].includes(effective.value),
);
const acceptLabel = computed(() =>
  ['paused', 'failed'].includes(effective.value) ? uiLabel('重试', 'Retry') : t('attachments.accept'),
);
const showReject = computed(
  () => props.direction === 'in' && ['queued', 'offering', 'paused', 'failed'].includes(effective.value),
);
const showCancel = computed(() => !['done', 'canceled'].includes(effective.value));
const isDone = computed(() => effective.value === 'done');
const isImage = computed(
  () => props.previewKind === 'image' || classifyPreview(props.fileName, props.fileSize).kind === 'image',
);
const showThumb = computed(
  () =>
    !!props.transferId &&
    isImage.value &&
    (isDone.value ? props.previewable : !!props.thumbnail),
);
const stateLabel = computed(() => {
  if (effective.value === 'offering' && props.direction === 'in') {
    return uiLabel('等待对方发送', 'Waiting for sender');
  }
  return t(transferStateKey(effective.value));
});
const stateClass = computed(() => `att-state att-state--${effective.value}`);

function onPreviewAction(): void {
  if (props.previewable) emit('preview');
}

function onAccept(): void {
  if (['paused', 'failed'].includes(effective.value)) emit('retry');
  else emit('accept');
}
</script>

<template>
  <view class="file-card" :class="{ 'file-card--compact': compact, 'file-card--image': showThumb }">
    <view class="file-card__head">
      <ImageThumb
        v-if="showThumb"
        :transfer-id="transferId"
        :name="fileName"
        :size="fileSize"
        :src="thumbnail"
        :load-full="isDone"
        :max-width="220"
        :max-height="240"
        auto-height
        @open="onPreviewAction"
      />
      <view v-else class="file-icon" :class="`file-icon--${previewKind}`">
        <UiIcon :name="iconName" :size="20" />
      </view>
      <view class="file-card__info">
        <text v-if="!showThumb" class="file-card__name">{{ fileName }}</text>
        <view class="file-card__meta">
          <text>{{ formatBytes(fileSize) }}</text>
          <text v-if="direction" class="tag" :class="direction === 'in' ? 'tag--muted' : 'tag--accent'">
            {{ direction === 'in' ? t('attachments.directionIn') : t('attachments.directionOut') }}
          </text>
          <text v-if="hasState" :class="stateClass">
            <UiIcon v-if="effective === 'done'" name="check" :size="12" />
            <UiIcon v-else-if="effective === 'failed'" name="alert" :size="12" />
            <UiIcon v-else-if="activeTransfer" name="clock" :size="12" />
            <text>{{ stateLabel }}</text>
          </text>
        </view>
      </view>
    </view>

    <view v-if="blockedReason" class="file-card__unsupported">
      <UiIcon name="eye-off" :size="14" />
      <text>{{ blockedReason }}</text>
    </view>

    <view v-if="hasState && activeTransfer" class="file-card__progress">
      <view class="progress">
        <view class="progress__bar" :style="{ width: `${percent}%` }" />
      </view>
      <view class="file-card__meta mt-1">
        <text v-if="bytesTotal > 0">{{ formatBytes(bytesDone) }} / {{ formatBytes(bytesTotal) }}</text>
        <text>{{ percent }}%</text>
      </view>
    </view>

    <text v-if="errorText" class="file-card__err">{{ errorText }}</text>

    <view v-if="isDone || showAccept || showReject || showCancel" class="file-card__actions">
      <view
        v-if="isDone"
        class="btn btn--xs btn--soft file-icon-btn"
        role="button"
        :aria-label="t('attachments.preview')"
        :title="t('attachments.preview')"
        @tap.stop="emit('preview')"
      >
        <UiIcon name="eye" :size="15" />
      </view>
      <view
        v-if="isDone"
        class="btn btn--xs btn--ghost file-icon-btn"
        role="button"
        :aria-label="t('attachments.forward')"
        :title="t('attachments.forward')"
        @tap.stop="emit('forward')"
      >
        <UiIcon name="arrow-right" :size="15" />
      </view>
      <view
        v-if="isDone"
        class="btn btn--xs btn--ghost file-icon-btn"
        role="button"
        :aria-label="t('attachments.savePersonal')"
        :title="t('attachments.savePersonal')"
        @tap.stop="emit('savePersonal')"
      >
        <UiIcon name="folder" :size="15" />
      </view>
      <view
        v-if="isDone"
        class="btn btn--xs btn--ghost file-icon-btn"
        role="button"
        :aria-label="t('attachments.saveAs')"
        :title="t('attachments.saveAs')"
        @tap.stop="emit('saveAs')"
      >
        <UiIcon name="download" :size="15" />
      </view>
      <view v-if="showAccept" class="btn btn--xs btn--primary" role="button" @tap.stop="onAccept">
        <UiIcon :name="['paused', 'failed'].includes(effective) ? 'refresh' : 'check'" :size="14" />
        <text>{{ acceptLabel }}</text>
      </view>
      <view v-if="showReject" class="btn btn--xs btn--ghost" role="button" @tap.stop="emit('reject')">
        <UiIcon name="close" :size="14" />
        <text>{{ t('attachments.reject') }}</text>
      </view>
      <view
        v-if="showCancel"
        class="btn btn--xs btn--danger file-icon-btn"
        role="button"
        :aria-label="t('attachments.cancel')"
        :title="t('attachments.cancel')"
        @tap.stop="emit('cancel')"
      >
        <UiIcon name="close" :size="14" />
      </view>
    </view>
  </view>
</template>

<style scoped>
.file-icon-btn {
  width: 34px;
  padding: 0;
  justify-content: center;
}
</style>
