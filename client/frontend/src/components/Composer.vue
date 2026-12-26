<script setup lang="ts">
/** 输入区：附件 + 文本 + 发送；断线禁用并提供重连（docs/06 §7.2）。 */
import { CornerUpLeft, FileText, RefreshCw, Send, WifiOff, X } from 'lucide-vue-next';
import { computed, nextTick, ref, watch } from 'vue';

import type { Message } from '@/bridge/types';
import { t } from '@/i18n';
import type { PendingAttachment } from '@/state/session';
import { formatBytes } from '@/utils/format';
import { sanitizePastedHtml, sanitizePastedText } from '@/utils/richtext';

import ComposerToolbar from './ComposerToolbar.vue';
import IconButton from './IconButton.vue';

const props = withDefaults(
  defineProps<{
    disabled?: boolean;
    offline?: boolean;
    replyTo?: Message | null;
    placeholder?: string;
    offlineLabel?: string;
    disabledPlaceholder?: string;
    lastOwnText?: string | null;
    /** 群聊与单聊都允许挂载附件。 */
    allowAttach?: boolean;
    /** 2.2：待发送附件（选文件/拖入后挂载，点击发送才传输）。 */
    attachments?: PendingAttachment[];
    /** 阅后即焚时长（0=关；1..30 秒）。 */
    ephemeralSec?: number;
  }>(),
  {
    disabled: false,
    offline: false,
    replyTo: null,
    placeholder: '',
    offlineLabel: '',
    disabledPlaceholder: '',
    lastOwnText: null,
    allowAttach: true,
    attachments: () => [],
    ephemeralSec: 0,
  },
);

const emit = defineEmits<{
  send: [text: string];
  cancelReply: [];
  attach: [];
  reconnect: [];
  removeAttachment: [key: string];
  pasteImage: [file: File];
  toggleEphemeral: [on: boolean];
  setEphemeralSec: [sec: number];
  previewAttachment: [attachment: PendingAttachment];
}>();

const draft = ref('');
const field = ref<HTMLTextAreaElement | null>(null);

const canSend = computed(
  () => !props.disabled && (draft.value.trim() !== '' || props.attachments.length > 0),
);

function resize(): void {
  const element = field.value;
  if (!element) return;
  element.style.height = 'auto';
  element.style.height = `${Math.min(200, Math.max(72, element.scrollHeight))}px`;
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
  if (event.isComposing) return;
  if (event.key === 'ArrowUp' && draft.value === '' && props.lastOwnText) {
    event.preventDefault();
    draft.value = props.lastOwnText;
    void nextTick(() => {
      const element = field.value;
      if (element) element.setSelectionRange(element.value.length, element.value.length);
      resize();
    });
    return;
  }
  if (event.key !== 'Enter') return;
  if (event.shiftKey) return;
  event.preventDefault();
  submit();
}

function onPaste(event: ClipboardEvent): void {
  const data = event.clipboardData;
  if (!data) return;
  const images: File[] = [];
  for (const item of Array.from(data.items ?? [])) {
    if (item.kind !== 'file' || !item.type.startsWith('image/')) continue;
    const file = item.getAsFile();
    if (file) images.push(file);
  }
  if (images.length > 0) {
    event.preventDefault();
    for (const image of images) emit('pasteImage', image);
    return;
  }
  const html = data.getData('text/html');
  if (html && html.trim() !== '') {
    event.preventDefault();
    insertAtCursor(sanitizePastedHtml(html));
    return;
  }
  const plain = data.getData('text/plain');
  if (plain && plain !== '') {
    event.preventDefault();
    insertAtCursor(sanitizePastedText(plain));
  }
}

const MAX_DRAFT_BYTES = 64 * 1024;

function utf8Length(text: string): number {
  let total = 0;
  for (const ch of text) {
    const cp = ch.codePointAt(0) ?? 0;
    total += cp <= 0x7f ? 1 : cp <= 0x7ff ? 2 : cp <= 0xffff ? 3 : 4;
  }
  return total;
}

function fitInsertBudget(insert: string, current: string): string {
  const remaining = MAX_DRAFT_BYTES - utf8Length(current);
  if (remaining <= 0) return '';
  if (utf8Length(insert) <= remaining) return insert;
  let out = '';
  let bytes = 0;
  for (const ch of insert) {
    const cp = ch.codePointAt(0) ?? 0;
    const size = cp <= 0x7f ? 1 : cp <= 0x7ff ? 2 : cp <= 0xffff ? 3 : 4;
    if (bytes + size > remaining) break;
    out += ch;
    bytes += size;
  }
  return out;
}

/** 在光标/选区位置插入文本，并恢复焦点与光标。 */
function insertAtCursor(raw: string): void {
  if (raw === '') return;
  const element = field.value;
  const value = draft.value;
  const start = element ? (element.selectionStart ?? value.length) : value.length;
  const end = element ? (element.selectionEnd ?? start) : start;
  const before = value.slice(0, start);
  const after = value.slice(end);
  const insert = fitInsertBudget(raw, before + after);
  if (insert === '') return;
  draft.value = before + insert + after;
  const caret = start + insert.length;
  void nextTick(() => {
    const target = field.value;
    if (!target) return;
    target.focus();
    target.setSelectionRange(caret, caret);
    resize();
  });
}

function insertEmoji(emoji: string): void {
  insertAtCursor(emoji);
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
      <span class="reply-text">{{
        replyTo.burnState === 'burned' ? t('已销毁') : replyTo.text ?? t('[文件]')
      }}</span>
      <IconButton :label="t('取消引用')" :tip="t('取消')" @click="emit('cancelReply')">
        <X />
      </IconButton>
    </div>

    <div v-if="offline" class="offline">
      <WifiOff class="glyph danger" aria-hidden="true" />
      <span>{{ offlineLabel || t('已断开') }}</span>
      <IconButton :label="t('重新连接中继')" :tip="t('重连')" @click="emit('reconnect')">
        <RefreshCw />
      </IconButton>
    </div>

    <ComposerToolbar
      :disabled="disabled"
      :allow-attach="allowAttach"
      :ephemeral-sec="ephemeralSec"
      @attach="emit('attach')"
      @select-emoji="insertEmoji"
      @toggle-ephemeral="emit('toggleEphemeral', $event)"
      @set-ephemeral-sec="emit('setEphemeralSec', $event)"
    />

    <div
      v-if="attachments.length > 0"
      class="attachments"
      role="list"
      :aria-label="t('待发送附件')"
    >
      <div
        v-for="attachment in attachments"
        :key="attachment.key"
        class="att-chip"
        :class="{ 'att-chip--image': !!attachment.previewUrl }"
        role="listitem"
        :title="attachment.name"
      >
        <button
          v-if="attachment.previewUrl"
          type="button"
          class="att-thumb"
          :title="`${t('放大查看')} ${attachment.name}`"
          :aria-label="`${t('放大查看')} ${attachment.name}`"
          @click="emit('previewAttachment', attachment)"
        >
          <img :src="attachment.previewUrl" :alt="attachment.name" draggable="false" />
        </button>
        <div class="att-row">
          <FileText v-if="!attachment.previewUrl" class="att-glyph" aria-hidden="true" />
          <span class="att-name">{{ attachment.name }}</span>
          <span class="att-size">{{ formatBytes(attachment.size) }}</span>
          <IconButton
            :label="t('移除附件')"
            :tip="t('移除')"
            @click="emit('removeAttachment', attachment.key)"
          >
            <X />
          </IconButton>
        </div>
      </div>
    </div>

    <p v-if="ephemeralSec > 0 && attachments.length > 0" class="ttl-hint">
      {{ t('仅作用于文字消息') }}
    </p>

    <div class="bar" :class="{ disabled }">
      <textarea
        ref="field"
        v-model="draft"
        class="input"
        :placeholder="disabled ? disabledPlaceholder || t('已断开，暂不可发送') : placeholder || t('输入消息…')"
        :disabled="disabled"
        rows="1"
        spellcheck="false"
        :aria-label="t('消息输入框')"
        @keydown="onKeydown"
        @paste="onPaste"
      />

      <IconButton
        :label="t('发送消息')"
        :tip="t('发送 Ctrl+Enter')"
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
  gap: 8px;
  padding: 10px 14px 14px;
  border-top: 0;
  background: transparent;
  --wails-draggable: no-drag;
}

.reply,
.offline {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  padding: 5px 8px 5px 12px;
  border-radius: var(--radius-control);
  background: var(--surface-2);
  border: 1px solid var(--surface-border);
  color: var(--text-secondary);
  font-size: var(--fs-compact);
}

.attachments {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
}

.att-chip {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  max-width: 260px;
  height: 30px;
  padding: 0 4px 0 9px;
  border-radius: var(--radius-control);
  background: var(--surface-2);
  border: 1px solid var(--surface-border);
  color: var(--text-secondary);
  font-size: var(--fs-badge);
}
.att-chip--image {
  flex-direction: column;
  align-items: stretch;
  gap: 4px;
  height: auto;
  max-width: 240px;
  padding: 6px 6px 4px;
}
.att-thumb {
  display: block;
  width: 100%;
  max-height: 96px;
  padding: 0;
  border: 0;
  border-radius: 6px;
  background: var(--surface-3);
  overflow: hidden;
  cursor: zoom-in;
}
.att-thumb img {
  display: block;
  width: 100%;
  max-height: 96px;
  object-fit: cover;
  user-select: none;
}
.att-thumb:focus-visible {
  outline: 2px solid var(--focus, var(--accent));
  outline-offset: 2px;
}
.att-row {
  display: flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
  height: 26px;
  padding: 0 2px;
}
.ttl-hint {
  margin: 0;
  padding: 0 2px;
  font-size: var(--fs-badge);
  color: var(--text-muted);
}

.att-glyph {
  width: 14px;
  height: 14px;
  flex: 0 0 auto;
  stroke-width: var(--icon-stroke);
  color: var(--accent);
}

.att-name {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  color: var(--text-primary);
}

.att-size {
  flex: 0 0 auto;
  color: var(--text-muted);
  font-variant-numeric: tabular-nums;
}

.att-chip :deep(.icon-btn) {
  width: 22px;
  height: 22px;
}

.att-chip :deep(svg) {
  width: 13px;
  height: 13px;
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
  gap: 4px;
  padding: 5px;
  border-radius: var(--radius-bubble);
  background: var(--surface-3);
  border: 1px solid var(--surface-border);
  box-shadow: 0 10px 30px rgba(0, 0, 0, 0.16), 0 1px 0 var(--surface-highlight) inset;
  transition: border-color var(--dur-fast) var(--ease-out), box-shadow var(--dur-fast) var(--ease-out);
}

.bar:focus-within {
  border-color: var(--accent);
  box-shadow: 0 0 0 3px var(--accent-soft), 0 10px 30px rgba(0, 0, 0, 0.16);
}

.bar.disabled {
  opacity: 0.7;
}

.input {
  flex: 1;
  min-height: 72px;
  max-height: 200px;
  padding: 12px 14px;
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
