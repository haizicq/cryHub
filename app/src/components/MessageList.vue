<script setup lang="ts">
import { computed, nextTick, ref, watch } from 'vue';
import type { Member, Message, Transfer } from '@/api';
import { t } from '@/i18n';
import EmptyState from './ui/EmptyState.vue';
import UiIcon from './ui/UiIcon.vue';
import MessageBubble from './MessageBubble.vue';
import { formatDivider, uiLabel } from './ui/labels';

const props = withDefaults(
  defineProps<{
    messages: Message[];
    transfers?: Transfer[];
    hasMore?: boolean;
    loading?: boolean;
    conversation?: 'group' | 'direct';
    highlightId?: string | null;
    /** 信道成员列表（透传给气泡用于发送回执展示）。 */
    members?: Member[];
  }>(),
  { transfers: () => [], hasMore: false, loading: false, conversation: 'group', highlightId: null, members: () => [] },
);

const emit = defineEmits<{
  (e: 'loadMore'): void;
  (e: 'menu', message: Message): void;
  (e: 'retry', message: Message): void;
  (e: 'filePreview', message: Message): void;
  (e: 'fileForward', message: Message): void;
  (e: 'fileSavePersonal', message: Message): void;
  (e: 'fileSaveAs', message: Message): void;
  (e: 'fileAccept', transferId: string): void;
  (e: 'fileReject', transferId: string): void;
  (e: 'fileCancel', transferId: string): void;
  (e: 'fileRetry', transferId: string): void;
}>();

interface RenderItem {
  key: string;
  type: 'divider' | 'message';
  label?: string;
  message?: Message;
}

const anchor = ref('');
const lastId = ref('');
const transferMap = computed(() => {
  const map: Record<string, Transfer> = {};
  for (const tr of props.transfers) map[tr.id] = tr;
  return map;
});
const messageMap = computed(() => {
  const map: Record<string, Message> = {};
  for (const m of props.messages) map[m.id] = m;
  return map;
});
const renderItems = computed<RenderItem[]>(() => {
  const out: RenderItem[] = [];
  let prevTs = 0;
  for (const msg of props.messages) {
    const localTs = msg.localTs && msg.localTs > 0 ? msg.localTs : msg.ts;
    if (prevTs === 0 || localTs - prevTs > 5 * 60 * 1000) {
      out.push({ key: `t-${msg.id}`, type: 'divider', label: formatDivider(localTs) });
    }
    out.push({ key: msg.id, type: 'message', message: msg });
    prevTs = localTs;
  }
  return out;
});

function transferOf(message: Message): Transfer | null {
  if (!message.file) return null;
  return transferMap.value[message.file.id] ?? null;
}

function quoteOf(message: Message): Message | null {
  if (!message.replyTo) return null;
  return messageMap.value[message.replyTo] ?? null;
}

function scrollTo(id: string): void {
  anchor.value = '';
  setTimeout(() => {
    anchor.value = id;
  }, 40);
}

watch(
  () => {
    const list = props.messages;
    return list.length > 0 ? list[list.length - 1]!.id : '';
  },
  (newLastId) => {
    if (newLastId && newLastId !== lastId.value) {
      lastId.value = newLastId;
      nextTick(() => scrollTo(`msg-${newLastId}`));
    }
  },
  { immediate: true },
);

watch(
  () => props.highlightId,
  (id) => {
    if (!id) return;
    lastId.value = id;
    nextTick(() => scrollTo(`msg-${id}`));
  },
  { immediate: true },
);

function onTop(): void {
  if (props.hasMore && !props.loading) emit('loadMore');
}

function onLoadMoreTap(): void {
  if (props.hasMore && !props.loading) emit('loadMore');
}
</script>

<template>
  <scroll-view
    scroll-y
    class="msg-scroll"
    :scroll-into-view="anchor"
    :scroll-with-animation="false"
    @scrolltoupper="onTop"
  >
    <view class="msg-list-inner">
      <view
        v-if="hasMore || loading"
        class="msg-load-more"
        role="button"
        :aria-label="t('chat.loadMore')"
        :title="t('chat.loadMore')"
        @tap="onLoadMoreTap"
      >
        <view v-if="loading" class="spinner spinner--sm" />
        <UiIcon v-else name="arrow-up" :size="16" />
      </view>

      <view v-if="messages.length === 0 && !loading" class="msg-empty">
        <EmptyState icon="message" :title="uiLabel('还没有消息', 'No messages yet')" />
      </view>

      <template v-for="item in renderItems" :key="item.key">
        <view v-if="item.type === 'divider'" class="msg-time-divider">
          <text class="msg-time-divider__label">{{ item.label }}</text>
        </view>
        <MessageBubble
          v-else-if="item.message"
          :message="item.message"
          :transfer="transferOf(item.message)"
          :quote="quoteOf(item.message)"
          :conversation="conversation"
          :highlighted="!!highlightId && item.message.id === highlightId"
          :members="members"
          @menu="emit('menu', $event)"
          @retry="emit('retry', $event)"
          @file-preview="emit('filePreview', $event)"
          @file-forward="emit('fileForward', $event)"
          @file-save-personal="emit('fileSavePersonal', $event)"
          @file-save-as="emit('fileSaveAs', $event)"
          @file-accept="emit('fileAccept', $event)"
          @file-reject="emit('fileReject', $event)"
          @file-cancel="emit('fileCancel', $event)"
          @file-retry="emit('fileRetry', $event)"
        />
      </template>
    </view>
  </scroll-view>
</template>

<style scoped>
.msg-load-more {
  min-height: 44px;
}
</style>
