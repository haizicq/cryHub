<script setup lang="ts">
/**
 * 消息流：按天分隔 + 新消息自动贴底 + 搜索结果定位（docs/06 §7.2、§8）。
 * 2.3：把当前会话的传输记录合成为时间线「文件消息」（与文本消息统一按时间排序），
 * 文件消息只提供文件动作（接收/拒绝/取消/预览/本地打开/另存为/群聊转发）。
 */
import { ArrowDown, MessageSquare } from 'lucide-vue-next';
import { computed, nextTick, ref, watch } from 'vue';

import type { Member, Message, MessageDebug, MessageState, Transfer } from '@/bridge/types';
import { t } from '@/i18n';
import { formatDay } from '@/utils/format';

import EmptyState from './EmptyState.vue';
import IconButton from './IconButton.vue';
import MessageBubble from './MessageBubble.vue';
import MessageDebugBubble from './MessageDebugBubble.vue';

const props = withDefaults(
  defineProps<{
    messages: Message[];
    transfers?: Transfer[];
    /** 2.3：群聊文件消息按 senderId 查发送者昵称。 */
    members?: Member[];
    highlightId?: string | null;
    direct?: boolean;
    directPeerName?: string | null;
    selfName?: string | null;
    emptyText?: string;
    /** 2.7：密文调试开关与实时密文记录。 */
    debugCiphertext?: boolean;
    debugMessages?: Record<string, MessageDebug>;
  }>(),
  {
    transfers: () => [],
    members: () => [],
    highlightId: null,
    direct: false,
    directPeerName: null,
    selfName: null,
    emptyText: '',
    debugCiphertext: false,
    debugMessages: () => ({}),
  },
);

const emit = defineEmits<{
  reply: [messageId: string];
  retry: [messageId: string];
  copy: [text: string];
  forward: [message: Message];
  recall: [message: Message];
  fileDownload: [message: Message];
  fileForward: [message: Message];
  filePreview: [message: Message];
  fileOpenLocal: [message: Message];
  fileAccept: [message: Message];
  fileReject: [message: Message];
  fileCancel: [message: Message];
}>();

interface TimelineItem {
  key: string;
  ts: number;
  message: Message;
  transfer: Transfer | null;
  fileOnly: boolean;
}

interface DayGroup {
  key: string;
  label: string;
  items: TimelineItem[];
}

const scroller = ref<HTMLElement | null>(null);
const atBottom = ref(true);

function onScroll(): void {
  const element = scroller.value;
  if (!element) return;
  atBottom.value = element.scrollHeight - element.scrollTop - element.clientHeight < 120;
}

function scrollToBottom(): void {
  const element = scroller.value;
  if (!element) return;
  const reduce = window.matchMedia('(prefers-reduced-motion: reduce)').matches;
  element.scrollTo({ top: element.scrollHeight, behavior: reduce ? 'auto' : 'smooth' });
}

function transferFor(messageId: string): Transfer | null {
  return props.transfers.find((transfer) => transfer.messageId === messageId) ?? null;
}

function senderNameOf(transfer: Transfer): string {
  if (props.direct) {
    if (transfer.direction === 'out') return props.selfName?.trim() || t('我');
    return props.directPeerName?.trim() || t('单聊');
  }
  const senderId = transfer.senderId ?? '';
  const found = props.members.find((member) => member.id === senderId);
  if (found) return found.displayName;
  return senderId.slice(0, 8) || t('成员');
}

function debugFor(message: Message): MessageDebug | null {
  if (!props.debugCiphertext) return null;
  const entry = props.debugMessages[message.id];
  if (!entry) return null;
  if (props.direct) {
    const peer = message.mine ? (message.targetId ?? null) : message.senderId;
    if ((entry.peerId ?? null) !== peer) return null;
  } else if (entry.peerId !== null && entry.peerId !== '') {
    return null;
  }
  return entry;
}

function incomingCipher(message: Message): string | null {
  const entry = debugFor(message);
  return entry && entry.direction === 'in' ? entry.ciphertext : null;
}

function outgoingCipher(message: Message): string | null {
  const entry = debugFor(message);
  return entry && entry.direction === 'out' ? entry.ciphertext : null;
}

function stateOf(transfer: Transfer): MessageState {
  if (transfer.direction === 'in') return 'received';
  switch (transfer.state) {
    case 'done':
      return 'sent';
    case 'failed':
      return 'failed';
    case 'queued':
    case 'offering':
    case 'transferring':
    case 'paused':
    case 'verifying':
      return 'sending';
    default:
      return 'sent';
  }
}

/** 消息本地时间：优先本机收发时间，旧数据/合成消息回退发送时间。 */
function localTsOf(message: Message): number {
  return message.localTs && message.localTs > 0 ? message.localTs : message.ts;
}

/** 合成文件消息：id 使用 transfer.id，App 侧可按 findTransfer 直接解析传输记录。 */
function fileMessageOf(transfer: Transfer): Message {
  return {
    id: transfer.id,
    channelId: transfer.channelId,
    senderId: transfer.senderId ?? '',
    senderName: senderNameOf(transfer),
    kind: 11,
    ts: transfer.createdAt ?? 0,
    localTs: transfer.createdAt ?? 0,
    state: stateOf(transfer),
    mine: transfer.direction === 'out',
    text: null,
    file: transfer.file,
    replyTo: null,
    recalled: false,
    targetId: props.direct ? (transfer.peerId ?? null) : null,
  };
}

const timeline = computed<TimelineItem[]>(() => {
  const transfers = props.transfers;
  const byMessageId = new Map<string, Transfer>();
  for (const transfer of transfers) {
    if (transfer.messageId && !byMessageId.has(transfer.messageId)) {
      byMessageId.set(transfer.messageId, transfer);
    }
  }
  const matched = new Set<string>();
  const entries: Array<{ item: TimelineItem; index: number }> = [];
  let order = 0;

  for (const message of props.messages) {
    let transfer: Transfer | null = null;
    if (message.file !== null) {
      transfer = byMessageId.get(message.id) ?? transferFor(message.id);
      if (transfer !== null) matched.add(transfer.id);
    }
    entries.push({
      index: order,
      item: {
        key: `m-${message.id}`,
        ts: localTsOf(message),
        message,
        transfer: message.file !== null ? transfer : null,
        fileOnly: message.file !== null && message.text === null,
      },
    });
    order += 1;
  }

  for (const transfer of transfers) {
    if (matched.has(transfer.id)) continue;
    const item: TimelineItem = {
      key: `file-${transfer.messageId || transfer.id}`,
      ts: transfer.createdAt ?? 0,
      message: fileMessageOf(transfer),
      transfer,
      fileOnly: true,
    };
    entries.push({ index: order, item });
    order += 1;
  }

  entries.sort((a, b) => a.item.ts - b.item.ts || a.index - b.index);
  return entries.map((entry) => entry.item);
});

const groups = computed<DayGroup[]>(() => {
  const result: DayGroup[] = [];
  for (const item of timeline.value) {
    const key = new Date(item.ts).toDateString();
    const last = result[result.length - 1];
    if (last && last.key === key) last.items.push(item);
    else result.push({ key, label: formatDay(item.ts), items: [item] });
  }
  return result;
});

async function stickToBottom(): Promise<void> {
  await nextTick();
  const element = scroller.value;
  if (element) {
    element.scrollTop = element.scrollHeight;
    atBottom.value = true;
  }
}

watch(
  () => timeline.value.length,
  () => {
    void stickToBottom();
  },
  { immediate: true },
);

// 密文调试气泡是附加行，不改变 timeline 长度；出现新密文时同样贴底。
watch(
  () => Object.keys(props.debugMessages).length,
  () => {
    void stickToBottom();
  },
);

watch(
  () => props.highlightId,
  async (messageId) => {
    if (messageId === null) return;
    await nextTick();
    const element = scroller.value?.querySelector<HTMLElement>(`#msg-${CSS.escape(messageId)}`);
    const reduce = window.matchMedia('(prefers-reduced-motion: reduce)').matches;
    element?.scrollIntoView({ block: 'center', behavior: reduce ? 'auto' : 'smooth' });
  },
  { immediate: true },
);
</script>

<template>
  <div class="wrap">
    <div ref="scroller" class="scroller" role="region" :aria-label="t('消息流')" @scroll="onScroll">
      <EmptyState
        v-if="timeline.length === 0"
        :text="emptyText || t('发条消息开始')"
        :icon="MessageSquare"
      />

      <template v-else>
        <div v-for="group in groups" :key="group.key" class="group">
          <div class="divider" role="separator">
            <span>{{ group.label }}</span>
          </div>
          <template v-for="item in group.items" :key="item.key">
            <MessageDebugBubble
              v-if="incomingCipher(item.message) !== null"
              direction="in"
              :ciphertext="incomingCipher(item.message) ?? ''"
              :ts="item.message.ts"
            />
            <MessageBubble
              :message="item.message"
              :transfer="item.transfer"
              :highlight="item.message.id === highlightId"
              :direct="direct"
              :direct-peer-name="directPeerName"
              :self-name="selfName"
              :members="members"
              @reply="emit('reply', $event)"
              @retry="emit('retry', $event)"
              @copy="emit('copy', $event)"
              @forward="emit('forward', $event)"
              @recall="emit('recall', $event)"
              @file-download="emit('fileDownload', $event)"
              @file-forward="emit('fileForward', $event)"
              @file-preview="emit('filePreview', $event)"
              @file-open-local="emit('fileOpenLocal', $event)"
              @file-accept="emit('fileAccept', $event)"
              @file-reject="emit('fileReject', $event)"
              @file-cancel="emit('fileCancel', $event)"
            />
            <MessageDebugBubble
              v-if="outgoingCipher(item.message) !== null"
              direction="out"
              :ciphertext="outgoingCipher(item.message) ?? ''"
              :ts="item.message.ts"
            />
          </template>
        </div>
      </template>
    </div>

    <IconButton
      v-if="!atBottom"
      class="to-bottom"
      :label="t('回到底部')"
      :tip="t('回到底部')"
      @click="scrollToBottom"
    >
      <ArrowDown />
    </IconButton>
  </div>
</template>

<style scoped>
.wrap {
  position: relative;
  display: flex;
  flex: 1;
  flex-direction: column;
  min-height: 0;
}

.scroller {
  flex: 1;
  min-height: 0;
  overflow-y: auto;
  padding: 14px 0 8px;
  display: flex;
  flex-direction: column;
  scroll-behavior: smooth;
}

.group {
  display: flex;
  flex-direction: column;
  gap: 0;
}

.divider {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  padding: 14px 28px 10px;
  color: var(--text-muted);
  font-size: var(--fs-badge);
  letter-spacing: 0.3px;
}

.divider::before,
.divider::after {
  content: '';
  flex: 1;
  height: 1px;
  background: var(--border-subtle);
}

.to-bottom {
  position: absolute;
  right: 18px;
  bottom: 12px;
  background: var(--surface-3);
  border: 1px solid var(--surface-border);
  box-shadow: var(--shadow-soft);
  z-index: 3;
}

@media (prefers-reduced-motion: reduce) {
  .scroller {
    scroll-behavior: auto;
  }
}
</style>
