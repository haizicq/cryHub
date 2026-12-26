<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue';
import { t } from '@/i18n';
import { sanitizePastedHtml, sanitizePastedText } from '@/utils/richtext';
import ComposerToolbar from './ComposerToolbar.vue';
import UiIcon from './ui/UiIcon.vue';
import { eventValue } from './ui/events';
import { uiLabel } from './ui/labels';

const props = withDefaults(
  defineProps<{
    modelValue: string;
    placeholder?: string;
    disabled?: boolean;
    sending?: boolean;
    uploading?: boolean;
    pendingCount?: number;
    replyLabel?: string | null;
    /** 阅后即焚秒数：0=关闭；开启默认 5，范围 1..30。 */
    ephemeralSec?: number;
    allowAttach?: boolean;
  }>(),
  {
    placeholder: '',
    disabled: false,
    sending: false,
    uploading: false,
    pendingCount: 0,
    replyLabel: null,
    ephemeralSec: 0,
    allowAttach: true,
  },
);

const emit = defineEmits<{
  (e: 'update:modelValue', value: string): void;
  (e: 'send', text: string): void;
  (e: 'pickFiles'): void;
  (e: 'pickImages'): void;
  (e: 'sendAttachments'): void;
  (e: 'cancelReply'): void;
  (e: 'toggleEphemeral', on: boolean): void;
  (e: 'setEphemeralSec', sec: number): void;
  (e: 'pasteImage', file: { name: string; mime: string | null; bytes: Uint8Array }): void;
}>();

const canSend = computed(() => !props.disabled && !props.sending && props.modelValue.trim().length > 0);

/* ---- 光标位置与插入（H5 通过 DOM；App 端退化到尾部插入） ---- */
const inputRef = ref<unknown>(null);
let selStart = 0;
let selEnd = 0;
let hasSelection = false;

function textareaEl(): HTMLTextAreaElement | null {
  const raw = inputRef.value as unknown;
  if (!raw) return null;
  const candidate = (raw as { $el?: unknown }).$el ?? raw;
  if (typeof HTMLElement !== 'undefined' && candidate instanceof HTMLElement) {
    if (candidate.tagName === 'TEXTAREA') return candidate as HTMLTextAreaElement;
    const inner = candidate.querySelector('textarea');
    if (inner) return inner as HTMLTextAreaElement;
  }
  const queryable = candidate as { querySelector?: (sel: string) => HTMLTextAreaElement | null };
  return queryable && typeof queryable.querySelector === 'function' ? queryable.querySelector('textarea') : null;
}

function captureSelection(e?: Event): void {
  const target = e?.target as HTMLTextAreaElement | null;
  const el =
    target && typeof target.selectionStart === 'number' && typeof target.selectionEnd === 'number'
      ? target
      : textareaEl();
  if (el && typeof el.selectionStart === 'number' && typeof el.selectionEnd === 'number') {
    selStart = el.selectionStart;
    selEnd = el.selectionEnd;
    hasSelection = true;
  }
}

function insertAtCursor(text: string): void {
  if (!text) return;
  const current = props.modelValue ?? '';
  const start = hasSelection ? Math.min(Math.max(0, selStart), current.length) : current.length;
  const end = hasSelection ? Math.min(Math.max(start, selEnd), current.length) : current.length;
  const next = current.slice(0, start) + text + current.slice(end);
  emit('update:modelValue', next);
  const pos = start + text.length;
  selStart = pos;
  selEnd = pos;
  hasSelection = true;
  void nextTick(() => {
    const el = textareaEl();
    if (!el) return;
    try {
      el.focus();
      el.setSelectionRange(pos, pos);
    } catch {
      // uni textarea 在部分平台不暴露原生 DOM，忽略焦点/光标恢复
    }
  });
}

function onPickEmoji(emoji: string): void {
  insertAtCursor(emoji);
}

function onInput(e: Event): void {
  captureSelection(e);
  emit('update:modelValue', eventValue(e));
}

function onSend(): void {
  if (!canSend.value) return;
  emit('send', props.modelValue.trim());
}

/* ---- 粘贴：图片文件 → 待发附件；HTML → 安全源；纯文本 → 清理控制符 ---- */
let pastedEl: HTMLTextAreaElement | null = null;

async function onPaste(ev: Event): Promise<void> {
  if (props.disabled) return;
  const e = ev as ClipboardEvent;
  const cd = e.clipboardData;
  if (!cd) return;

  const images: File[] = [];
  if (cd.files && cd.files.length > 0) {
    for (let i = 0; i < cd.files.length; i += 1) {
      const f = cd.files[i];
      if (f && f.type.startsWith('image/')) images.push(f);
    }
  }
  if (images.length === 0 && cd.items && cd.items.length > 0) {
    for (let i = 0; i < cd.items.length; i += 1) {
      const item = cd.items[i];
      if (item && item.kind === 'file' && item.type.startsWith('image/')) {
        const f = item.getAsFile();
        if (f) images.push(f);
      }
    }
  }
  if (images.length > 0) {
    e.preventDefault();
    for (const file of images) {
      try {
        const buf = await file.arrayBuffer();
        emit('pasteImage', {
          name: file.name || `image-${Date.now()}.png`,
          mime: file.type || null,
          bytes: new Uint8Array(buf),
        });
      } catch {
        // 读取失败忽略，不阻塞输入
      }
    }
    return;
  }

  const html = typeof cd.getData === 'function' ? cd.getData('text/html') : '';
  if (html && html.trim()) {
    e.preventDefault();
    const safe = sanitizePastedHtml(html);
    if (safe) insertAtCursor(safe);
    return;
  }

  const plain = typeof cd.getData === 'function' ? cd.getData('text/plain') : '';
  if (plain) {
    e.preventDefault();
    const safeText = sanitizePastedText(plain);
    if (safeText) insertAtCursor(safeText);
  }
}

function detachPaste(): void {
  if (pastedEl) {
    pastedEl.removeEventListener('paste', onPaste as EventListener);
    pastedEl = null;
  }
}

function attachPaste(): void {
  // H5 将原生 paste 监听挂到 uni textarea 内部的 <textarea>；App 端不支持自定义 paste 事件时退化为默认纯文本粘贴。
  const el = textareaEl();
  if (!el || el === pastedEl) return;
  detachPaste();
  el.addEventListener('paste', onPaste as EventListener);
  pastedEl = el;
}

onMounted(() => {
  void nextTick(attachPaste);
});

watch(
  () => props.disabled,
  (disabled) => {
    if (disabled) detachPaste();
    else void nextTick(attachPaste);
  },
);

onBeforeUnmount(detachPaste);
</script>

<template>
  <view class="chat-bottom">
    <view v-if="replyLabel" class="reply-bar">
      <view class="reply-bar__bar" />
      <UiIcon name="message" :size="14" class="reply-bar__icon" />
      <text class="reply-bar__text">{{ replyLabel }}</text>
      <view
        class="icon-btn icon-btn--plain"
        role="button"
        :aria-label="uiLabel('取消引用', 'Cancel reply')"
        :title="uiLabel('取消引用', 'Cancel reply')"
        @tap="emit('cancelReply')"
      >
        <UiIcon name="close" :size="16" />
      </view>
    </view>

    <view v-if="ephemeralSec > 0 && pendingCount > 0" class="composer-hint">
      <UiIcon name="timer" :size="12" />
      <text>{{ uiLabel('仅作用于文字消息', 'Text messages only') }}</text>
    </view>

    <ComposerToolbar
      :disabled="disabled"
      :allow-attach="allowAttach"
      :ephemeral-sec="ephemeralSec"
      :uploading="uploading"
      @attach="emit('pickFiles')"
      @pick-images="emit('pickImages')"
      @select-emoji="onPickEmoji"
      @toggle-ephemeral="emit('toggleEphemeral', $event)"
      @set-ephemeral-sec="emit('setEphemeralSec', $event)"
    />

    <view v-if="pendingCount > 0" class="pending-head">
      <view class="pending-head__count">
        <UiIcon name="attach" :size="14" />
        <text>{{ pendingCount }}</text>
      </view>
      <view
        class="icon-btn icon-btn--plain"
        :class="{ 'icon-btn--disabled': uploading || disabled }"
        role="button"
        :aria-label="t('chat.sendAttachments')"
        :title="t('chat.sendAttachments')"
        @tap="!uploading && !disabled && emit('sendAttachments')"
      >
        <view v-if="uploading" class="spinner spinner--sm" />
        <UiIcon v-else name="upload" :size="18" />
      </view>
    </view>

    <slot name="pending" />

    <view class="composer">
      <view v-if="disabled" class="composer__disabled">
        <text>{{ placeholder || t('chat.placeholder') }}</text>
      </view>
      <template v-else>
        <view class="composer__field">
          <textarea
            ref="inputRef"
            class="composer__input"
            :value="modelValue"
            :placeholder="placeholder || t('chat.placeholder')"
            :maxlength="-1"
            :auto-height="true"
            confirm-type="send"
            @focus="captureSelection"
            @blur="captureSelection"
            @input="onInput"
            @confirm="onSend"
          />
        </view>
        <view
          class="composer__send"
          :class="{ 'composer__send--disabled': !canSend }"
          role="button"
          :aria-label="t('chat.send')"
          :title="t('chat.send')"
          @tap="onSend"
        >
          <view v-if="sending" class="spinner spinner--sm spinner--light" />
          <UiIcon v-else name="send" :size="20" />
        </view>
      </template>
    </view>
  </view>
</template>

<style scoped>
.reply-bar__icon {
  color: var(--text-muted);
  flex-shrink: 0;
}

.pending-head {
  padding: 8px 12px 2px;
}

.pending-head__count {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  font-size: 12px;
  font-weight: 600;
  color: var(--text-secondary);
}

.composer-hint {
  display: flex;
  align-items: center;
  gap: 4px;
  padding: 4px 12px 0;
  font-size: 11px;
  color: var(--text-muted);
}
</style>
