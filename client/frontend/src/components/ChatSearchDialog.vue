<script setup lang="ts">
/**
 * 会话内聊天记录搜索弹层（需求 2）：
 * 仅搜索当前会话（群聊或指定单聊对端）；输入防抖 220ms 后 emit search；
 * 点击结果 emit select，由状态层关闭并高亮定位 1.6s。Esc / 遮罩点击关闭。
 */
import { LoaderCircle, Search, SearchX, X } from 'lucide-vue-next';
import { computed, nextTick, onBeforeUnmount, ref, watch } from 'vue';

import type { MessageHit } from '@/bridge/types';
import { t } from '@/i18n';
import { useDialogFocus } from '@/utils/dialog';
import { formatListTime } from '@/utils/format';

import IconButton from './IconButton.vue';

const props = defineProps<{
  open: boolean;
  channelName: string;
  direct: boolean;
  peerName: string | null;
  query: string;
  hits: MessageHit[];
  busy: boolean;
  ran: boolean;
}>();

const emit = defineEmits<{
  close: [];
  search: [query: string];
  select: [hit: MessageHit];
}>();

const local = ref(props.query);
const field = ref<HTMLInputElement | null>(null);
const dialog = ref<HTMLElement | null>(null);
let timer: number | null = null;

const { onTab } = useDialogFocus(() => props.open, dialog, field);

const keyword = computed<string>(() => local.value.trim());
const scopeBadge = computed<string>(() => (props.direct ? t('单聊') : t('群聊')));
const scopeName = computed<string>(() => {
  if (props.direct) {
    const name = (props.peerName ?? '').trim();
    return name !== '' ? name : t('未知成员');
  }
  const name = props.channelName.trim();
  return name !== '' ? name : t('未选择信道');
});
const showLoading = computed<boolean>(() => props.busy && props.hits.length === 0);
const showEmpty = computed<boolean>(
  () => keyword.value !== '' && !props.busy && props.ran && props.hits.length === 0,
);
const showInitial = computed<boolean>(() => keyword.value === '' && !props.busy);
const showResults = computed<boolean>(() => keyword.value !== '' && props.hits.length > 0);

function clearTimer(): void {
  if (timer !== null) {
    window.clearTimeout(timer);
    timer = null;
  }
}

watch(
  () => props.query,
  (value) => {
    if (value !== local.value) local.value = value;
  },
);

watch(
  () => props.open,
  (open) => {
    clearTimer();
    if (open) {
      local.value = props.query;
      void nextTick(() => field.value?.focus());
    }
  },
);

watch(local, (value) => {
  if (!props.open) return;
  clearTimer();
  timer = window.setTimeout(() => {
    timer = null;
    if (props.open) emit('search', value);
  }, 220);
});

onBeforeUnmount(clearTimer);

function close(): void {
  clearTimer();
  emit('close');
}

function clearQuery(): void {
  clearTimer();
  local.value = '';
  emit('search', '');
  field.value?.focus();
}

function select(hit: MessageHit): void {
  clearTimer();
  emit('select', hit);
}

interface TextPart {
  text: string;
  match: boolean;
}

/** 把关键词命中的片段标记出来（纯文本拼接，不使用 v-html）。 */
function highlightParts(text: string, term: string): TextPart[] {
  const needle = term.trim().toLowerCase();
  if (needle === '' || text === '') return [{ text, match: false }];
  const haystack = text.toLowerCase();
  const parts: TextPart[] = [];
  let start = 0;
  let index = haystack.indexOf(needle);
  while (index !== -1) {
    if (index > start) parts.push({ text: text.slice(start, index), match: false });
    parts.push({ text: text.slice(index, index + needle.length), match: true });
    start = index + needle.length;
    index = haystack.indexOf(needle, start);
  }
  if (start < text.length) parts.push({ text: text.slice(start), match: false });
  return parts.length > 0 ? parts : [{ text, match: false }];
}
</script>

<template>
  <div v-if="open" class="overlay" @click.self="close">
    <div
      ref="dialog"
      class="dialog"
      role="dialog"
      aria-modal="true"
      :aria-label="t('会话内搜索')"
      @keydown.tab="onTab"
      @keydown.esc.prevent="close"
    >
      <header class="head">
        <span class="head-icon" aria-hidden="true">
          <Search />
        </span>
        <div class="head-text">
          <h2 class="title">{{ t('会话内搜索') }}</h2>
          <p class="scope">
            <span class="scope-badge" :class="direct ? 'direct' : 'group'">{{ scopeBadge }}</span>
            <span class="scope-name" :title="scopeName">{{ scopeName }}</span>
          </p>
        </div>
        <IconButton :label="t('关闭')" :tip="t('关闭')" @click="close">
          <X />
        </IconButton>
      </header>

      <div class="field">
        <Search class="glyph" aria-hidden="true" />
        <input
          ref="field"
          v-model="local"
          class="input"
          type="search"
          :placeholder="t('搜索当前会话…')"
          :aria-label="t('搜索当前会话')"
          autocomplete="off"
          spellcheck="false"
        />
        <LoaderCircle v-if="busy" class="glyph spin" aria-hidden="true" />
        <IconButton
          v-else-if="local !== ''"
          :label="t('清除搜索')"
          :tip="t('清除')"
          @click="clearQuery"
        >
          <X />
        </IconButton>
      </div>

      <div class="body" :aria-busy="busy">
        <div v-if="showLoading" class="state-box">
          <LoaderCircle class="state-glyph spin" aria-hidden="true" />
          <p class="state-text">{{ t('搜索中…') }}</p>
        </div>

        <div v-else-if="showEmpty" class="state-box">
          <SearchX class="state-glyph" aria-hidden="true" />
          <p class="state-text">{{ t('没有匹配的结果') }}</p>
          <p class="state-hint">{{ t('换个关键词试试') }}</p>
        </div>

        <div v-else-if="showInitial" class="state-box">
          <Search class="state-glyph" aria-hidden="true" />
          <p class="state-text">{{ t('输入关键词搜索当前会话') }}</p>
        </div>

        <template v-else-if="showResults">
          <p class="summary" role="status">
            <span>{{ t('结果') }}</span>
            <span class="summary-count">{{ hits.length }}</span>
          </p>
          <ul class="hits" :class="{ stale: busy }" role="list">
            <li v-for="hit in hits" :key="hit.message.id">
              <button type="button" class="hit" @click="select(hit)">
                <span class="hit-meta">
                  <span class="sender">{{ hit.message.senderName }}</span>
                  <span class="time">{{ formatListTime(hit.message.ts) }}</span>
                </span>
                <span class="snippet">
                  <template
                    v-for="(part, index) in highlightParts(hit.snippet, keyword)"
                    :key="index"
                  >
                    <mark v-if="part.match" class="mark">{{ part.text }}</mark>
                    <span v-else>{{ part.text }}</span>
                  </template>
                </span>
              </button>
            </li>
          </ul>
        </template>
      </div>
    </div>
  </div>
</template>

<style scoped>
.overlay {
  position: fixed;
  inset: 0;
  display: flex;
  align-items: flex-start;
  justify-content: center;
  padding-top: 12vh;
  background: var(--overlay);
  animation: fade-in var(--dur-fast) var(--ease-out);
  z-index: var(--z-overlay);
}

.dialog {
  display: flex;
  flex-direction: column;
  width: min(640px, 92vw);
  max-height: min(70vh, 620px);
  border-radius: var(--radius-card);
  background: var(--bg-elevated);
  border: 1px solid var(--border-subtle);
  box-shadow: var(--shadow-panel);
  overflow: hidden;
  animation: fade-up var(--dur-fast) var(--ease-out);
}

.head {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  padding: 14px 12px 12px 16px;
  border-bottom: 1px solid var(--border-subtle);
}

.head-icon {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 32px;
  height: 32px;
  flex: 0 0 auto;
  border-radius: var(--radius-control);
  background: var(--accent-soft);
  color: var(--accent);
}

.head-icon :deep(svg) {
  width: 17px;
  height: 17px;
  stroke-width: var(--icon-stroke);
}

.head-text {
  flex: 1;
  min-width: 0;
}

.title {
  font-size: var(--fs-title);
  font-weight: 600;
  line-height: 1.35;
}

.scope {
  display: flex;
  align-items: center;
  gap: 6px;
  margin-top: 2px;
  min-width: 0;
  color: var(--text-muted);
  font-size: var(--fs-badge);
}

.scope-badge {
  display: inline-flex;
  align-items: center;
  height: 20px;
  padding: 0 7px;
  flex: 0 0 auto;
  border-radius: 999px;
  background: var(--accent-soft);
  color: var(--accent);
  font-size: var(--fs-badge);
  font-weight: 600;
}

.scope-badge.direct {
  background: color-mix(in srgb, var(--accent-2) 18%, transparent);
  color: var(--accent-2);
}

.scope-name {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  color: var(--text-secondary);
}

.field {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  height: var(--input-height);
  margin: var(--space-3) var(--space-4) var(--space-2);
  padding: 0 4px 0 var(--space-3);
  border-radius: var(--radius-control);
  background: var(--bg-panel);
  border: 1px solid var(--border-subtle);
  transition: border-color var(--dur-fast) var(--ease-out);
}

.field:focus-within {
  border-color: color-mix(in srgb, var(--accent) 50%, var(--border-subtle));
}

.input {
  flex: 1;
  min-width: 0;
  font-size: var(--fs-body);
  color: var(--text-primary);
}

.input::placeholder {
  color: var(--text-muted);
}

.input::-webkit-search-cancel-button {
  -webkit-appearance: none;
  appearance: none;
}

.glyph {
  width: 16px;
  height: 16px;
  stroke-width: var(--icon-stroke);
  color: var(--text-muted);
  flex: 0 0 auto;
}

.body {
  flex: 1;
  min-height: 0;
  overflow-y: auto;
  padding: var(--space-2) var(--space-3) var(--space-4);
}

.state-box {
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: var(--space-2);
  min-height: 190px;
  padding: var(--space-6) var(--space-4);
  color: var(--text-muted);
  text-align: center;
}

.state-glyph {
  width: 34px;
  height: 34px;
  stroke-width: 1.35;
  opacity: 0.55;
}

.state-text {
  font-size: var(--fs-compact);
  color: var(--text-secondary);
}

.state-hint {
  font-size: var(--fs-badge);
  color: var(--text-muted);
}

.summary {
  display: flex;
  align-items: center;
  gap: 6px;
  padding: var(--space-1) var(--space-2) var(--space-2);
  color: var(--text-muted);
  font-size: var(--fs-badge);
}

.summary-count {
  display: inline-flex;
  align-items: center;
  height: 20px;
  padding: 0 7px;
  border-radius: 999px;
  background: var(--accent-soft);
  color: var(--accent);
  font-weight: 600;
  font-variant-numeric: tabular-nums;
}

.hits {
  display: flex;
  flex-direction: column;
  gap: 2px;
  transition: opacity var(--dur-fast) var(--ease-out);
}

.hits.stale {
  opacity: 0.6;
}

.hit {
  display: flex;
  flex-direction: column;
  gap: 3px;
  width: 100%;
  padding: 9px var(--space-3);
  border-radius: var(--radius-control);
  text-align: left;
  transition: background var(--dur-fast) var(--ease-out);
}

.hit:hover {
  background: var(--hover);
}

.hit-meta {
  display: flex;
  align-items: baseline;
  gap: var(--space-2);
  font-size: var(--fs-badge);
}

.sender {
  color: var(--text-secondary);
  font-weight: 500;
}

.time {
  margin-left: auto;
  color: var(--text-muted);
  font-variant-numeric: tabular-nums;
}

.snippet {
  color: var(--text-primary);
  font-size: var(--fs-compact);
  line-height: var(--lh-body);
  overflow: hidden;
  display: -webkit-box;
  -webkit-line-clamp: 2;
  -webkit-box-orient: vertical;
  word-break: break-word;
}

.mark {
  padding: 0 1px;
  border-radius: 3px;
  background: color-mix(in srgb, var(--accent) 32%, transparent);
  color: inherit;
}
</style>
