<script setup lang="ts">
/**
 * 全局搜索（需求 3；docs/00 §6 本地全文搜索、docs/07 §M4）：
 * 命中全部信道群聊与单聊；按「信道 + 会话类型 + 单聊对端」分组，展示归属会话、发送者与片段；
 * 点击结果 emit open，由 App/状态层打开对应会话并定位高亮。支持清空与 Esc 清除。
 */
import { CornerDownRight, Hash, LoaderCircle, MessageSquare, Search, SearchX, X } from 'lucide-vue-next';
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue';

import type { Channel, ConversationKind, MessageHit } from '@/bridge/types';
import { t } from '@/i18n';
import { formatListTime } from '@/utils/format';

import IconButton from './IconButton.vue';

const props = defineProps<{
  query: string;
  hits: MessageHit[];
  busy: boolean;
  ran: boolean;
  channels: Channel[];
}>();

const emit = defineEmits<{
  search: [query: string];
  open: [hit: MessageHit];
  clear: [];
}>();

const local = ref(props.query);
const field = ref<HTMLInputElement | null>(null);
let timer: number | null = null;

watch(
  () => props.query,
  (value) => {
    if (value !== local.value) local.value = value;
  },
);

watch(local, (value) => {
  if (timer !== null) window.clearTimeout(timer);
  timer = window.setTimeout(() => emit('search', value), 260);
});

interface HitGroup {
  key: string;
  channelId: string;
  channelName: string;
  conversation: ConversationKind;
  peerId: string | null;
  peerName: string;
  hits: MessageHit[];
}

function conversationOf(hit: MessageHit): ConversationKind {
  if (hit.conversation === 'direct' || hit.conversation === 'group') return hit.conversation;
  if ((hit.peerId ?? '') !== '') return 'direct';
  if ((hit.message.targetId ?? '') !== '') return 'direct';
  return hit.message.kind === 12 ? 'direct' : 'group';
}

function peerOf(hit: MessageHit): string | null {
  const peer = hit.peerId ?? '';
  if (peer !== '') return peer;
  if (conversationOf(hit) !== 'direct') return null;
  const target = hit.message.targetId ?? '';
  return target !== '' ? target : null;
}

function shortPeerId(peerId: string): string {
  if (peerId.length <= 8) return peerId;
  return `${peerId.slice(0, 4)}…${peerId.slice(-4)}`;
}

const groups = computed<HitGroup[]>(() => {
  const map = new Map<string, HitGroup>();
  for (const hit of props.hits) {
    const channelId = hit.message.channelId;
    const conversation = conversationOf(hit);
    const peerId = peerOf(hit);
    const key = `${channelId}::${conversation}::${peerId ?? ''}`;
    const channel = props.channels.find((item) => item.id === channelId) ?? null;
    let group = map.get(key);
    if (group === undefined) {
      const peerName = hit.peerName?.trim() ?? '';
      group = {
        key,
        channelId,
        channelName: hit.channelName?.trim() || channel?.name || t('未知信道'),
        conversation,
        peerId,
        peerName:
          conversation === 'direct'
            ? peerName !== ''
              ? peerName
              : peerId !== null
                ? shortPeerId(peerId)
                : t('未知成员')
            : '',
        hits: [],
      };
      map.set(key, group);
    } else if (group.conversation === 'direct') {
      const peerName = hit.peerName?.trim() ?? '';
      if (peerName !== '' && group.peerName !== peerName) {
        // 首个命中缺显示名时，用后续命中的对端名补全（仅当当前为占位时）。
        const currentIsPlaceholder =
          group.peerId !== null && group.peerName === shortPeerId(group.peerId);
        if (currentIsPlaceholder || group.peerName === t('未知成员')) group.peerName = peerName;
      }
    }
    group.hits.push(hit);
  }
  return Array.from(map.values());
});

const keyword = computed<string>(() => local.value.trim());
const activeQuery = computed<string>(() => props.query.trim() || keyword.value);
const showLoading = computed<boolean>(() => props.busy && props.hits.length === 0);
const showEmpty = computed<boolean>(() => !props.busy && props.hits.length === 0);
const emptyText = computed<string>(() =>
  props.ran ? t('没有匹配的结果') : t('输入关键词开始搜索'),
);

function clear(): void {
  if (timer !== null) {
    window.clearTimeout(timer);
    timer = null;
  }
  local.value = '';
  emit('clear');
  field.value?.focus();
}

interface TextPart {
  text: string;
  match: boolean;
}

/** 把命中关键词的片段包成 mark（纯文本拼接，不使用 v-html）。 */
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

onMounted(() => {
  field.value?.focus();
  if (local.value.trim() !== '') emit('search', local.value);
});

onBeforeUnmount(() => {
  if (timer !== null) window.clearTimeout(timer);
});
</script>

<template>
  <section class="search-view" :aria-label="t('全局搜索')">
    <header class="head">
      <div class="field">
        <Search class="glyph" aria-hidden="true" />
        <input
          ref="field"
          v-model="local"
          class="input"
          type="search"
          :placeholder="t('搜索全部信道…')"
          :aria-label="t('全局搜索')"
          autocomplete="off"
          spellcheck="false"
          @keydown.esc.prevent="clear"
        />
        <LoaderCircle v-if="busy" class="glyph spin" aria-hidden="true" />
        <IconButton v-else-if="local !== ''" :label="t('清除搜索')" :tip="t('清除')" @click="clear">
          <X />
        </IconButton>
      </div>
      <p class="scope-hint">
        {{ t('全局搜索') }} · {{ t('群聊') }} / {{ t('单聊') }} · {{ t('全部信道') }}
      </p>
    </header>

    <div class="body" :aria-busy="busy">
      <div v-if="showLoading" class="state-box">
        <LoaderCircle class="state-glyph spin" aria-hidden="true" />
        <p class="state-text">{{ t('搜索中…') }}</p>
      </div>

      <div v-else-if="showEmpty" class="state-box">
        <component
          :is="ran ? SearchX : Search"
          class="state-glyph"
          aria-hidden="true"
        />
        <p class="state-text">{{ emptyText }}</p>
        <p v-if="ran && activeQuery !== ''" class="state-hint">
          {{ t('搜索') }}：“{{ activeQuery }}”
        </p>
        <p v-else class="state-hint">{{ t('搜索全部信道…') }}</p>
      </div>

      <div v-else class="results">
        <p class="summary" role="status">
          <span>{{ t('结果') }}</span>
          <span class="summary-count">{{ hits.length }}</span>
          <span class="summary-hint">{{ t('按会话分组') }}</span>
        </p>

        <section v-for="group in groups" :key="group.key" class="group">
          <h2 class="group-title">
            <component
              :is="group.conversation === 'direct' ? MessageSquare : Hash"
              class="group-glyph"
              aria-hidden="true"
            />
            <span class="group-channel" :title="group.channelName">{{ group.channelName }}</span>
            <span class="scope-badge" :class="group.conversation">
              {{ group.conversation === 'direct' ? t('单聊') : t('群聊') }}
            </span>
            <span v-if="group.conversation === 'direct'" class="group-peer">
              {{ group.peerName }}
            </span>
            <span class="group-count">{{ group.hits.length }}</span>
          </h2>
          <ul>
            <li v-for="hit in group.hits" :key="hit.message.id">
              <button type="button" class="hit" @click="emit('open', hit)">
                <span class="meta">
                  <span class="sender">{{ hit.message.senderName }}</span>
                  <span class="time">{{ formatListTime(hit.message.ts) }}</span>
                  <span class="locate-hint" aria-hidden="true">
                    {{ t('定位') }}
                    <CornerDownRight class="locate-glyph" />
                  </span>
                </span>
                <span class="snippet">
                  <template
                    v-for="(part, index) in highlightParts(hit.snippet, activeQuery)"
                    :key="index"
                  >
                    <mark v-if="part.match" class="mark">{{ part.text }}</mark>
                    <span v-else>{{ part.text }}</span>
                  </template>
                </span>
              </button>
            </li>
          </ul>
        </section>
      </div>
    </div>
  </section>
</template>

<style scoped>
.search-view {
  display: flex;
  flex-direction: column;
  flex: 1;
  min-height: 0;
}

.head {
  padding: var(--space-3) var(--space-4);
  border-bottom: 1px solid var(--border-subtle);
}

.field {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  height: var(--input-height);
  padding: 0 var(--space-2) 0 var(--space-3);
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

.scope-hint {
  margin-top: var(--space-2);
  padding: 0 var(--space-1);
  color: var(--text-muted);
  font-size: var(--fs-badge);
}

.body {
  flex: 1;
  min-height: 0;
  overflow-y: auto;
  padding: var(--space-3) var(--space-4) var(--space-6);
}

.state-box {
  display: flex;
  flex: 1;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: var(--space-2);
  min-height: 240px;
  padding: var(--space-8) var(--space-4);
  color: var(--text-muted);
  text-align: center;
}

.state-glyph {
  width: 42px;
  height: 42px;
  stroke-width: 1.3;
  opacity: 0.5;
}

.state-text {
  font-size: var(--fs-compact);
  color: var(--text-secondary);
}

.state-hint {
  font-size: var(--fs-badge);
  color: var(--text-muted);
  word-break: break-word;
}

.results {
  width: min(760px, 100%);
}

.summary {
  display: flex;
  align-items: center;
  gap: 6px;
  padding: var(--space-1) var(--space-2) var(--space-3);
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

.summary-hint {
  color: var(--text-muted);
}

.group + .group {
  margin-top: var(--space-4);
}

.group-title {
  display: flex;
  align-items: center;
  gap: 6px;
  padding: var(--space-2);
  color: var(--text-muted);
  font-size: var(--fs-badge);
  font-weight: 600;
  min-width: 0;
}

.group-glyph {
  width: 14px;
  height: 14px;
  stroke-width: var(--icon-stroke);
  color: var(--text-muted);
  flex: 0 0 auto;
}

.group-channel {
  color: var(--text-secondary);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  max-width: 260px;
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

.group-peer {
  color: var(--text-primary);
  font-weight: 500;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  max-width: 220px;
}

.group-count {
  display: inline-flex;
  align-items: center;
  height: 20px;
  padding: 0 6px;
  border-radius: 999px;
  background: var(--hover);
  color: var(--text-muted);
  font-size: var(--fs-numeric);
  font-variant-numeric: tabular-nums;
}

.hit {
  display: flex;
  flex-direction: column;
  gap: 3px;
  width: 100%;
  padding: var(--space-2) var(--space-3);
  border-radius: var(--radius-control);
  text-align: left;
  transition: background var(--dur-fast) var(--ease-out);
}

.hit:hover {
  background: var(--hover);
}

.meta {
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
  color: var(--text-muted);
  font-variant-numeric: tabular-nums;
}

.locate-hint {
  display: inline-flex;
  align-items: center;
  gap: 2px;
  margin-left: auto;
  color: var(--accent);
  opacity: 0;
  transition: opacity var(--dur-fast) var(--ease-out);
}

.hit:hover .locate-hint,
.hit:focus-visible .locate-hint {
  opacity: 1;
}

.locate-glyph {
  width: 13px;
  height: 13px;
  stroke-width: var(--icon-stroke);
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
