<script setup lang="ts">
/** 输入区：附件 + 文本 + 发送；断线禁用并提供重连（docs/06 §7.2）。 */
import { CornerUpLeft, Paperclip, RefreshCw, Send, WifiOff, X } from 'lucide-vue-next';
import { computed, nextTick, ref, watch } from 'vue';

import type { Message } from '@/bridge/types';

import IconButton from './IconButton.vue';

const props = withDefaults(
  defineProps<{
    disabled?: boolean;
    offline?: boolean;
    replyTo?: Message | null;
    placeholder?: string;
  }>(),
  { disabled: false, offline: false, replyTo: null, placeholder: '输入消息…' },
);

const emit = defineEmits<{
  send: [text: string];
  cancelReply: [];
  attach: [];
  reconnect: [];
}>();

const draft = ref('');
const field = ref<HTMLTextAreaElement | null>(null);

const canSend = computed(() => !props.disabled && draft.value.trim() !== '');

function resize(): void {
  const element = field.value;
  if (!element) return;
  element.style.height = 'auto';
  element.style.height = `${Math.min(160, Math.max(40, element.scrollHeight))}px`;
}

watch(draft, () => {
  void nextTick(resize);
});

function submit(): void {
  if (!canSend.value) return;
  const text = draft.value.trim();
  draft.value = '';
  void nextTick(resize);
  emit('send', text);
}

function onKeydown(event: KeyboardEvent): void {
  if (event.key !== 'Enter') return;
  if (event.isComposing) return;
  if (event.shiftKey) return;
  event.preventDefault();
  submit();
}

function focusField(): void {
  field.value?.focus();
}

defineExpose({ focusField });
</script>

<template>
  <div class="composer">
    <div v-if="replyTo" class="reply">
      <CornerUpLeft class="glyph" aria-hidden="true" />
      <span class="reply-text">{{ replyTo.text ?? '[文件]' }}</span>
      <IconButton label="取消引用" tip="取消" @click="emit('cancelReply')">
        <X />
      </IconButton>
    </div>

    <div v-if="offline" class="offline">
      <WifiOff class="glyph danger" aria-hidden="true" />
      <span>已断开</span>
      <IconButton label="重新连接中继" tip="重连" @click="emit('reconnect')">
        <RefreshCw />
      </IconButton>
    </div>

    <div class="bar" :class="{ disabled }">
      <IconButton label="添加附件" tip="附件" :disabled="disabled" @click="emit('attach')">
        <Paperclip />
      </IconButton>

      <textarea
        ref="field"
        v-model="draft"
        class="input"
        :placeholder="disabled ? '已断开，暂不可发送' : placeholder"
        :disabled="disabled"
        rows="1"
        spellcheck="false"
        aria-label="消息输入框"
        @keydown="onKeydown"
      />

      <IconButton
        label="发送消息"
        tip="发送 Ctrl+Enter"
        tone="accent"
        :disabled="!canSend"
        @click="submit"
      >
        <Send />
      </IconButton>
    </div>
  </div>
</template>

<style scoped>
.composer {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
  padding: var(--space-2) var(--space-3) var(--space-3);
  border-top: 1px solid var(--border-subtle);
  background: var(--bg-base);
  --wails-draggable: no-drag;
}

.reply,
.offline {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  padding: 2px var(--space-2) 2px var(--space-3);
  border-radius: var(--radius-control);
  background: var(--bg-panel);
  border: 1px solid var(--border-subtle);
  color: var(--text-secondary);
  font-size: var(--fs-compact);
}

.reply-text {
  flex: 1;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.offline {
  color: var(--danger);
}

.glyph {
  width: 14px;
  height: 14px;
  stroke-width: var(--icon-stroke);
}

.glyph.danger {
  color: var(--danger);
}

.bar {
  display: flex;
  align-items: flex-end;
  gap: var(--space-1);
  padding: var(--space-1);
  border-radius: var(--radius-card);
  background: var(--bg-panel);
  border: 1px solid var(--border-subtle);
}

.bar.disabled {
  opacity: 0.7;
}

.input {
  flex: 1;
  min-height: 40px;
  max-height: 160px;
  padding: 9px var(--space-2);
  resize: none;
  overflow-y: auto;
  color: var(--text-primary);
  font-size: var(--fs-body);
  line-height: 1.45;
}

.input::placeholder {
  color: var(--text-muted);
}
</style>
