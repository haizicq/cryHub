<script setup lang="ts">
/** 消息流：按天分隔 + 新消息自动贴底（docs/06 §7.2）。 */
import { MessageSquare } from 'lucide-vue-next';
import { computed, nextTick, ref, watch } from 'vue';

import type { Message } from '@/bridge/types';
import { formatDay } from '@/utils/format';

import EmptyState from './EmptyState.vue';
import MessageBubble from './MessageBubble.vue';

const props = defineProps<{ messages: Message[] }>();

const emit = defineEmits<{
  reply: [messageId: string];
  more: [messageId: string];
  retry: [messageId: string];
}>();

interface DayGroup {
  key: string;
  label: string;
  items: Message[];
}

const scroller = ref<HTMLElement | null>(null);

const groups = computed<DayGroup[]>(() => {
  const result: DayGroup[] = [];
  for (const message of props.messages) {
    const key = new Date(message.ts).toDateString();
    const last = result[result.length - 1];
    if (last && last.key === key) last.items.push(message);
    else result.push({ key, label: formatDay(message.ts), items: [message] });
  }
  return result;
});

async function stickToBottom(): Promise<void> {
  await nextTick();
  const element = scroller.value;
  if (element) element.scrollTop = element.scrollHeight;
}

watch(
  () => props.messages.length,
  () => {
    void stickToBottom();
  },
  { immediate: true },
);
</script>

<template>
  <div ref="scroller" class="scroller" role="log" aria-label="消息流">
    <EmptyState v-if="messages.length === 0" text="发条消息开始" :icon="MessageSquare" />

    <template v-else>
      <div v-for="group in groups" :key="group.key" class="group">
        <div class="divider" role="separator">
          <span>{{ group.label }}</span>
        </div>
        <MessageBubble
          v-for="message in group.items"
          :key="message.id"
          :message="message"
          @reply="emit('reply', $event)"
          @more="emit('more', $event)"
          @retry="emit('retry', $event)"
        />
      </div>
    </template>
  </div>
</template>

<style scoped>
.scroller {
  flex: 1;
  min-height: 0;
  overflow-y: auto;
  padding: var(--space-3) 0 var(--space-2);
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
  padding: var(--space-3) var(--space-4) var(--space-2);
  color: var(--text-muted);
  font-size: var(--fs-badge);
}

.divider::before,
.divider::after {
  content: '';
  flex: 1;
  height: 1px;
  background: var(--border-subtle);
}

@media (prefers-reduced-motion: reduce) {
  .scroller {
    scroll-behavior: auto;
  }
}
</style>
