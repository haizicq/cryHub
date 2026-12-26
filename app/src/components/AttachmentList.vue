<script setup lang="ts">
import type { Attachment, GlobalAttachment } from '@/api';
import { t } from '@/i18n';
import { classifyPreview } from '@/utils/preview';
import UiIcon from './ui/UiIcon.vue';
import {
  fileKindIcon,
  formatBytes,
  formatDateTime,
  previewBlockedReason,
  shortId,
  transferStateKey,
  uiLabel,
} from './ui/labels';

type AnyAttachment = Attachment | GlobalAttachment;

const props = withDefaults(
  defineProps<{
    items: AnyAttachment[];
    mode?: 'conversation' | 'global';
  }>(),
  { mode: 'conversation' },
);

const emit = defineEmits<{
  (e: 'locate', item: AnyAttachment): void;
  (e: 'preview', item: AnyAttachment): void;
  (e: 'forward', item: AnyAttachment): void;
  (e: 'savePersonal', item: AnyAttachment): void;
  (e: 'saveAs', item: AnyAttachment): void;
  (e: 'accept', id: string): void;
  (e: 'reject', id: string): void;
  (e: 'cancel', id: string): void;
  (e: 'retry', id: string): void;
}>();

function isGlobal(item: AnyAttachment): item is GlobalAttachment {
  return (item as GlobalAttachment).channelName !== undefined;
}

function previewKindOf(item: AnyAttachment): string {
  return item.previewKind || classifyPreview(item.file.name, item.file.size).kind;
}

function blockedReason(item: AnyAttachment): string | null {
  return previewBlockedReason(item.previewable, previewKindOf(item), item.file.size);
}

function contextLine(item: AnyAttachment): string {
  if (isGlobal(item)) {
    const conv = item.conversation === 'direct'
      ? `${uiLabel('单聊', 'Direct')}${item.peerName ? ` · ${item.peerName}` : item.peerId ? ` · ${shortId(item.peerId)}` : ''}`
      : uiLabel('群聊', 'Group');
    return `${item.channelName || uiLabel('信道', 'Channel')} · ${conv} · ${item.senderName}`;
  }
  return `${item.direction === 'in' ? t('attachments.directionIn') : t('attachments.directionOut')} · ${formatDateTime(item.createdAt)}`;
}

function canAccept(item: AnyAttachment): boolean {
  return item.direction === 'in' && ['queued', 'offering', 'paused', 'failed'].includes(item.state);
}

function acceptLabel(item: AnyAttachment): string {
  return ['paused', 'failed'].includes(item.state) ? uiLabel('重试', 'Retry') : t('attachments.accept');
}

function onAccept(item: AnyAttachment): void {
  if (['paused', 'failed'].includes(item.state)) emit('retry', item.id);
  else emit('accept', item.id);
}

function canReject(item: AnyAttachment): boolean {
  return item.direction === 'in' && ['queued', 'offering', 'paused', 'failed'].includes(item.state);
}

function canCancel(item: AnyAttachment): boolean {
  return !['done', 'canceled'].includes(item.state);
}

function isDone(item: AnyAttachment): boolean {
  return item.state === 'done';
}

function stateClass(item: AnyAttachment): string {
  return `att-state att-state--${item.state}`;
}
</script>

<template>
  <view v-if="items.length > 0" class="stack">
    <view v-for="item in items" :key="item.id" class="card att-card">
      <view class="att-card__head" @tap="emit('locate', item)">
        <view class="file-icon" :class="`file-icon--${previewKindOf(item)}`">
          <UiIcon :name="fileKindIcon(previewKindOf(item))" :size="20" />
        </view>
        <view class="att-card__main">
          <text class="att-card__name">{{ item.file.name }}</text>
          <view class="att-card__meta">
            <text>{{ formatBytes(item.file.size) }}</text>
            <text>{{ formatDateTime(item.createdAt) }}</text>
            <text class="tag" :class="item.direction === 'in' ? 'tag--muted' : 'tag--accent'">
              {{ item.direction === 'in' ? t('attachments.directionIn') : t('attachments.directionOut') }}
            </text>
          </view>
        </view>
        <view :class="stateClass(item)">
          <UiIcon v-if="item.state === 'done'" name="check" :size="13" />
          <UiIcon v-else-if="item.state === 'failed'" name="alert" :size="13" />
          <UiIcon v-else-if="item.state === 'canceled'" name="close" :size="13" />
          <UiIcon v-else name="clock" :size="13" />
          <text>{{ t(transferStateKey(item.state)) }}</text>
        </view>
      </view>

      <view class="att-card__context" role="button" @tap="emit('locate', item)">
        <UiIcon name="message" :size="14" />
        <text class="att-card__context-text">{{ contextLine(item) }}</text>
        <view
          class="icon-btn icon-btn--plain att-card__locate"
          role="button"
          :aria-label="uiLabel('定位会话', 'Locate chat')"
          :title="uiLabel('定位会话', 'Locate chat')"
          @tap.stop="emit('locate', item)"
        >
          <UiIcon name="chevron-right" :size="16" />
        </view>
      </view>

      <view v-if="blockedReason(item)" class="file-card__unsupported">
        <UiIcon name="eye-off" :size="14" />
        <text>{{ blockedReason(item) }}</text>
      </view>

      <view class="att-card__actions">
        <view
          v-if="isDone(item)"
          class="btn btn--xs att-icon-btn"
          :class="item.previewable ? 'btn--soft' : 'btn--ghost'"
          role="button"
          :aria-label="t('attachments.preview')"
          :title="t('attachments.preview')"
          @tap="emit('preview', item)"
        >
          <UiIcon name="eye" :size="15" />
        </view>
        <view
          v-if="isDone(item)"
          class="btn btn--xs btn--ghost att-icon-btn"
          role="button"
          :aria-label="t('attachments.forward')"
          :title="t('attachments.forward')"
          @tap="emit('forward', item)"
        >
          <UiIcon name="arrow-right" :size="15" />
        </view>
        <view
          v-if="isDone(item)"
          class="btn btn--xs btn--ghost att-icon-btn"
          role="button"
          :aria-label="t('attachments.savePersonal')"
          :title="t('attachments.savePersonal')"
          @tap="emit('savePersonal', item)"
        >
          <UiIcon name="folder" :size="15" />
        </view>
        <view
          v-if="isDone(item)"
          class="btn btn--xs btn--ghost att-icon-btn"
          role="button"
          :aria-label="t('attachments.saveAs')"
          :title="t('attachments.saveAs')"
          @tap="emit('saveAs', item)"
        >
          <UiIcon name="download" :size="15" />
        </view>
        <view v-if="canAccept(item)" class="btn btn--xs btn--primary" role="button" @tap="onAccept(item)">
          <UiIcon :name="['paused', 'failed'].includes(item.state) ? 'refresh' : 'check'" :size="14" />
          <text>{{ acceptLabel(item) }}</text>
        </view>
        <view v-if="canReject(item)" class="btn btn--xs btn--ghost" role="button" @tap="emit('reject', item.id)">
          <UiIcon name="close" :size="14" />
          <text>{{ t('attachments.reject') }}</text>
        </view>
        <view v-if="canCancel(item)" class="btn btn--xs btn--danger att-icon-btn" role="button" :aria-label="t('attachments.cancel')" :title="t('attachments.cancel')" @tap="emit('cancel', item.id)">
          <UiIcon name="close" :size="14" />
        </view>
      </view>
    </view>
  </view>
</template>

<style scoped>
.att-icon-btn {
  width: 34px;
  padding: 0;
  justify-content: center;
}
</style>
