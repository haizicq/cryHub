<script setup lang="ts">
/** 消息气泡：自己的靠右，他人靠左；悬停只露 2 个动作（docs/06 §7.2）。 */
import {
  Check,
  CheckCheck,
  CircleAlert,
  Clock,
  CornerUpLeft,
  Ellipsis,
} from 'lucide-vue-next';
import { computed } from 'vue';

import type { Message } from '@/bridge/types';
import { formatClock } from '@/utils/format';

import FileCard from './FileCard.vue';
import IconButton from './IconButton.vue';

const props = defineProps<{ message: Message }>();

const emit = defineEmits<{
  reply: [messageId: string];
  more: [messageId: string];
  retry: [messageId: string];
}>();

const stateLabel = computed<string>(() => {
  switch (props.message.state) {
    case 'sending':
      return '发送中';
    case 'sent':
      return '已发送';
    case 'delivered':
      return '已送达';
    case 'failed':
      return '未送达';
    case 'recalled':
      return '已撤回';
    case 'undecryptable':
      return '无法解密';
    default:
      return '已接收';
  }
});

const isFailed = computed(() => props.message.state === 'failed');
</script>

<template>
  <div class="row" :class="{ mine: message.mine }">
    <div class="hover-tools">
      <IconButton label="引用回复" tip="回复" @click="emit('reply', message.id)">
        <CornerUpLeft />
      </IconButton>
      <IconButton label="更多操作" tip="更多" @click="emit('more', message.id)">
        <Ellipsis />
      </IconButton>
    </div>

    <div class="stack">
      <span v-if="!message.mine" class="sender">{{ message.senderName }}</span>

      <div class="bubble" :class="{ own: message.mine, failed: isFailed }">
        <p v-if="message.recalled" class="recalled">已撤回</p>
        <p v-else-if="message.state === 'undecryptable'" class="recalled">无法解密</p>
        <FileCard
          v-else-if="message.file"
          :file="message.file"
          :progress="null"
          :done="true"
        />
        <p v-else class="text">{{ message.text }}</p>

        <span class="meta">
          <span class="time">{{ formatClock(message.ts) }}</span>
          <span class="state" :aria-label="stateLabel" :title="stateLabel">
            <Clock v-if="message.state === 'sending'" class="glyph" aria-hidden="true" />
            <Check v-else-if="message.state === 'sent'" class="glyph" aria-hidden="true" />
            <CheckCheck v-else-if="message.state === 'delivered'" class="glyph" aria-hidden="true" />
            <button
              v-else-if="isFailed"
              type="button"
              class="retry"
              aria-label="重发消息"
              @click="emit('retry', message.id)"
            >
              <CircleAlert class="glyph danger" aria-hidden="true" />
            </button>
          </span>
        </span>
      </div>
    </div>
  </div>
</template>

<style scoped>
.row {
  position: relative;
  display: flex;
  align-items: flex-end;
  gap: var(--space-2);
  padding: 3px var(--space-4);
  animation: bubble-in var(--dur-fast) var(--ease-out);
}

.row.mine {
  flex-direction: row-reverse;
}

.stack {
  display: flex;
  flex-direction: column;
  gap: 2px;
  max-width: var(--bubble-max);
  min-width: 0;
}

.sender {
  padding-left: 2px;
  color: var(--text-muted);
  font-size: var(--fs-badge);
}

.bubble {
  position: relative;
  padding: var(--space-2) var(--space-3) 6px;
  border-radius: var(--radius-bubble);
  background: var(--bg-elevated);
  border: 1px solid var(--border-subtle);
  color: var(--text-primary);
}

.bubble.own {
  background: var(--bg-own);
  border-color: transparent;
}

.bubble.failed {
  border-color: var(--danger);
}

.text {
  font-size: var(--fs-body);
  line-height: var(--lh-body);
  white-space: pre-wrap;
  word-break: break-word;
}

.recalled {
  color: var(--text-muted);
  font-size: var(--fs-compact);
  font-style: italic;
}

.meta {
  display: flex;
  align-items: center;
  justify-content: flex-end;
  gap: 4px;
  margin-top: 2px;
}

.time {
  color: var(--text-muted);
  font-size: var(--fs-badge);
  font-variant-numeric: tabular-nums;
}

.glyph {
  width: 13px;
  height: 13px;
  stroke-width: 2;
  color: var(--text-muted);
}

.glyph.danger {
  color: var(--danger);
}

.retry {
  display: inline-flex;
  align-items: center;
}

.hover-tools {
  display: flex;
  gap: 2px;
  align-self: center;
  opacity: 0;
  transition: opacity var(--dur-fast) var(--ease-out);
}

.row:hover .hover-tools,
.row:focus-within .hover-tools {
  opacity: 1;
}

@media (prefers-reduced-motion: reduce) {
  .row {
    animation: none;
  }
}
</style>
