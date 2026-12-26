<script setup lang="ts">
/**
 * 全量聊天附件总览（需求 4）：
 * 首屏即展示全部信道的群聊与单聊附件（由 App 进入视图时调用 loadAllAttachments）；
 * 每条展示所属信道/会话类型与单聊对象、发送者、方向、状态、时间与加密状态；
 * 支持关键词 / 会话类型 / 信道 / 状态筛选；点击「定位」emit locate 跳转会话并定位消息；
 * 「转存到个人文件」emit saveToPersonal（仅已完成传输可用）；刷新 emit refresh。
 */
import {
  ArrowDownToLine,
  ArrowUpFromLine,
  Clock,
  Download,
  ExternalLink,
  Eye,
  File,
  FileArchive,
  FileImage,
  FileStack,
  FileText,
  FolderDown,
  FolderOpen,
  Hash,
  ListFilter,
  LoaderCircle,
  LocateFixed,
  Lock,
  MessageSquare,
  RefreshCw,
  RotateCcw,
  Search,
  SearchX,
  ShieldCheck,
  TriangleAlert,
  UserRound,
  X,
} from 'lucide-vue-next';
import { computed, ref } from 'vue';
import type { Component } from 'vue';

import type { AppError, Channel, GlobalAttachment, TransferState } from '@/bridge/types';
import { t } from '@/i18n';
import { encryptionSummary } from '@/utils/files';
import { formatBytes, formatListTime } from '@/utils/format';

import IconButton from './IconButton.vue';

const props = defineProps<{
  items: GlobalAttachment[];
  channels: Channel[];
  loading: boolean;
  error: AppError | null;
}>();

const emit = defineEmits<{
  locate: [item: GlobalAttachment];
  preview: [item: GlobalAttachment];
  openLocal: [item: GlobalAttachment];
  download: [item: GlobalAttachment];
  activate: [item: GlobalAttachment];
  saveToPersonal: [item: GlobalAttachment];
  refresh: [];
}>();

const ACTIVE_STATES: TransferState[] = ['queued', 'offering', 'transferring', 'paused', 'verifying'];
const FAILED_STATES: TransferState[] = ['failed', 'canceled'];

const keyword = ref('');
const conversationFilter = ref('all');
const channelFilter = ref('all');
const stateFilter = ref('all');

interface ChannelOption {
  id: string;
  name: string;
}

const channelOptions = computed<ChannelOption[]>(() => {
  const map = new Map<string, string>();
  for (const channel of props.channels) {
    if (channel.id !== '') map.set(channel.id, channel.name);
  }
  for (const item of props.items) {
    if (!map.has(item.channelId)) {
      map.set(item.channelId, channelNameOf(item));
    }
  }
  return Array.from(map.entries()).map(([id, name]) => ({ id, name }));
});

const filtersActive = computed<boolean>(
  () =>
    keyword.value.trim() !== '' ||
    conversationFilter.value !== 'all' ||
    channelFilter.value !== 'all' ||
    stateFilter.value !== 'all',
);

const totalCount = computed<number>(() => props.items.length);
const shownCount = computed<number>(() => filtered.value.length);

const filtered = computed<GlobalAttachment[]>(() => {
  const term = keyword.value.trim().toLowerCase();
  return props.items.filter((item) => {
    if (conversationFilter.value !== 'all' && item.conversation !== conversationFilter.value) {
      return false;
    }
    if (channelFilter.value !== 'all' && item.channelId !== channelFilter.value) return false;
    if (stateFilter.value === 'done' && item.state !== 'done') return false;
    if (stateFilter.value === 'active' && !ACTIVE_STATES.includes(item.state)) return false;
    if (stateFilter.value === 'failed' && !FAILED_STATES.includes(item.state)) return false;
    if (term !== '') {
      const haystack = [
        item.file.name,
        senderNameOf(item),
        channelNameOf(item),
        item.peerName ?? '',
      ]
        .join('\n')
        .toLowerCase();
      if (!haystack.includes(term)) return false;
    }
    return true;
  });
});

function resetFilters(): void {
  keyword.value = '';
  conversationFilter.value = 'all';
  channelFilter.value = 'all';
  stateFilter.value = 'all';
}

function channelNameOf(item: GlobalAttachment): string {
  const name = item.channelName.trim();
  return name !== '' ? name : t('未知信道');
}

function senderNameOf(item: GlobalAttachment): string {
  const name = item.senderName.trim();
  return name !== '' ? name : t('未知成员');
}

function conversationLabel(item: GlobalAttachment): string {
  if (item.conversation === 'direct') {
    const peer = (item.peerName ?? '').trim();
    return `${t('单聊')} · ${peer !== '' ? peer : t('未知成员')}`;
  }
  return t('群聊');
}

function directionLabel(item: GlobalAttachment): string {
  return item.direction === 'in' ? t('入站') : t('出站');
}

function stateLabel(item: GlobalAttachment): string {
  switch (item.state) {
    case 'queued':
      return t('排队中');
    case 'offering':
      return item.direction === 'in' ? t('待接收') : t('等待对方接收');
    case 'transferring':
      return t('传输中');
    case 'paused':
      return t('已暂停');
    case 'verifying':
      return t('校验中');
    case 'done':
      return t('已完成');
    case 'failed':
      return t('传输失败');
    case 'canceled':
      return t('已取消');
    default:
      return item.state;
  }
}

function stateTone(state: TransferState): string {
  if (state === 'done') return 'done';
  if (state === 'failed' || state === 'canceled') return 'failed';
  return 'active';
}

function fileIcon(item: GlobalAttachment): Component {
  if (item.previewKind === 'image') return FileImage;
  if (
    item.previewKind === 'text' ||
    item.previewKind === 'csv' ||
    item.previewKind === 'markdown'
  ) {
    return FileText;
  }
  if (/\.(zip|7z|rar|tar|gz)$/i.test(item.file.name)) return FileArchive;
  return File;
}

function encryptionLabel(item: GlobalAttachment): string {
  return item.encryption.atRest === 'encrypted' ? t('已加密') : t('本机原始文件');
}

function canPreviewItem(item: GlobalAttachment): boolean {
  return item.state === 'done' && item.previewable;
}

function onCardDoubleClick(item: GlobalAttachment): void {
  if (item.state !== 'done') return;
  emit('activate', item);
}
</script>

<template>
  <section class="all-attachments" :aria-label="t('全部聊天附件')">
    <header class="head">
      <div class="head-main">
        <span class="head-icon" aria-hidden="true">
          <FileStack />
        </span>
        <div class="head-text">
          <h1 class="title">{{ t('全部聊天附件') }}</h1>
          <p class="sub">{{ t('跨全部信道的群聊与单聊附件') }}</p>
        </div>
        <span class="count" :aria-label="t('文件数')" :title="t('文件数')">
          <template v-if="filtersActive">{{ shownCount }} / {{ totalCount }}</template>
          <template v-else>{{ totalCount }}</template>
        </span>
        <span class="spacer" />
        <IconButton
          :label="t('刷新')"
          :tip="loading ? t('正在加载…') : t('刷新')"
          :disabled="loading"
          @click="emit('refresh')"
        >
          <RefreshCw :class="{ spin: loading }" />
        </IconButton>
      </div>

      <div class="filters" role="search" :aria-label="t('筛选')">
        <div class="field">
          <Search class="glyph" aria-hidden="true" />
          <input
            v-model="keyword"
            class="input"
            type="search"
            :placeholder="t('搜索文件名、发送者或会话…')"
            :aria-label="t('筛选')"
            autocomplete="off"
            spellcheck="false"
          />
          <IconButton v-if="keyword !== ''" :label="t('清除搜索')" :tip="t('清除')" @click="keyword = ''">
            <X />
          </IconButton>
        </div>

        <label class="select-wrap">
          <ListFilter class="glyph" aria-hidden="true" />
          <select v-model="conversationFilter" class="select" :aria-label="t('筛选会话')">
            <option value="all">{{ t('全部会话') }}</option>
            <option value="group">{{ t('群聊') }}</option>
            <option value="direct">{{ t('单聊') }}</option>
          </select>
        </label>

        <label class="select-wrap">
          <Hash class="glyph" aria-hidden="true" />
          <select v-model="channelFilter" class="select" :aria-label="t('按信道筛选')">
            <option value="all">{{ t('全部信道') }}</option>
            <option v-for="channel in channelOptions" :key="channel.id" :value="channel.id">
              {{ channel.name }}
            </option>
          </select>
        </label>

        <label class="select-wrap">
          <select v-model="stateFilter" class="select" :aria-label="t('全部状态')">
            <option value="all">{{ t('全部状态') }}</option>
            <option value="done">{{ t('已完成') }}</option>
            <option value="active">{{ t('进行中') }}</option>
            <option value="failed">{{ t('失败') }}</option>
          </select>
        </label>

        <button v-if="filtersActive" type="button" class="reset-btn" @click="resetFilters">
          <RotateCcw class="btn-glyph" aria-hidden="true" />
          {{ t('重置筛选') }}
        </button>
      </div>
    </header>

    <div class="body" :aria-busy="loading">
      <div v-if="error !== null && items.length > 0" class="banner" role="alert">
        <TriangleAlert class="banner-glyph" aria-hidden="true" />
        <span class="banner-text">{{ error.message || t('操作失败') }}</span>
        <button type="button" class="banner-btn" @click="emit('refresh')">
          <RefreshCw class="btn-glyph" aria-hidden="true" />
          {{ t('重试') }}
        </button>
      </div>

      <div v-if="loading && items.length === 0" class="state-box">
        <LoaderCircle class="state-glyph spin" aria-hidden="true" />
        <p class="state-text">{{ t('正在加载…') }}</p>
      </div>

      <div v-else-if="!loading && error !== null && items.length === 0" class="state-box">
        <TriangleAlert class="state-glyph danger" aria-hidden="true" />
        <p class="state-text">{{ error.message || t('操作失败') }}</p>
        <button type="button" class="primary-btn" @click="emit('refresh')">
          <RefreshCw class="btn-glyph" aria-hidden="true" />
          {{ t('刷新') }}
        </button>
      </div>

      <div v-else-if="!loading && items.length === 0" class="state-box">
        <FolderOpen class="state-glyph" aria-hidden="true" />
        <p class="state-text">{{ t('暂无聊天附件') }}</p>
        <p class="state-hint">{{ t('在群聊或单聊中发送附件后会显示在这里') }}</p>
      </div>

      <div v-else-if="filtered.length === 0" class="state-box">
        <SearchX class="state-glyph" aria-hidden="true" />
        <p class="state-text">{{ t('无匹配') }}</p>
        <p class="state-hint">{{ t('换个筛选条件试试') }}</p>
        <button type="button" class="reset-btn" @click="resetFilters">
          <RotateCcw class="btn-glyph" aria-hidden="true" />
          {{ t('重置筛选') }}
        </button>
      </div>

      <ul v-else class="list" :class="{ stale: loading }" role="list">
        <li v-for="item in filtered" :key="item.id" class="card" @dblclick="onCardDoubleClick(item)">
          <div class="card-icon" :class="item.previewKind" aria-hidden="true">
            <component :is="fileIcon(item)" class="file-glyph" />
          </div>

          <div class="card-main">
            <div class="name-line">
              <span class="file-name" :title="item.file.name">{{ item.file.name }}</span>
              <span class="file-size">{{ formatBytes(item.file.size) }}</span>
              <span
                class="enc-chip"
                :class="item.encryption.atRest"
                :aria-label="t('加密状态') + '：' + encryptionSummary(item.encryption)"
                :title="encryptionSummary(item.encryption)"
              >
                <Lock
                  v-if="item.encryption.atRest === 'encrypted'"
                  class="chip-glyph"
                  aria-hidden="true"
                />
                <ShieldCheck v-else class="chip-glyph" aria-hidden="true" />
                {{ encryptionLabel(item) }}
              </span>
            </div>

            <div class="meta">
              <span class="meta-item conversation" :title="t('所属会话')">
                <component
                  :is="item.conversation === 'direct' ? MessageSquare : Hash"
                  class="meta-glyph"
                  aria-hidden="true"
                />
                <span class="channel-name">{{ channelNameOf(item) }}</span>
                <span class="scope-badge" :class="item.conversation">
                  {{ conversationLabel(item) }}
                </span>
              </span>

              <span class="meta-item">
                <UserRound class="meta-glyph" aria-hidden="true" />
                <span class="meta-key">{{ t('发送者') }}</span>
                <span class="meta-val">{{ senderNameOf(item) }}</span>
              </span>

              <span class="meta-item" :aria-label="directionLabel(item)">
                <ArrowDownToLine
                  v-if="item.direction === 'in'"
                  class="meta-glyph"
                  aria-hidden="true"
                />
                <ArrowUpFromLine v-else class="meta-glyph" aria-hidden="true" />
                <span class="meta-val">{{ directionLabel(item) }}</span>
              </span>

              <span class="meta-item status" :class="stateTone(item.state)">
                <span class="status-dot" aria-hidden="true" />
                <span class="meta-val">{{ stateLabel(item) }}</span>
              </span>

              <span class="meta-item" :title="t('时间')">
                <Clock class="meta-glyph" aria-hidden="true" />
                <span class="meta-val">{{ formatListTime(item.createdAt) }}</span>
              </span>
            </div>
          </div>

          <div class="card-actions">
            <button
              type="button"
              class="action-btn icon-only primary"
              :aria-label="t('定位') + '：' + item.file.name"
              :title="t('定位')"
              @click="emit('locate', item)"
            >
              <LocateFixed class="btn-glyph" aria-hidden="true" />
            </button>
            <button
              v-if="canPreviewItem(item)"
              type="button"
              class="action-btn icon-only"
              :aria-label="t('预览文件') + '：' + item.file.name"
              :title="t('预览')"
              @click="emit('preview', item)"
            >
              <Eye class="btn-glyph" aria-hidden="true" />
            </button>
            <button
              type="button"
              class="action-btn icon-only"
              :disabled="item.state !== 'done'"
              :title="item.state === 'done' ? t('用本地软件打开') : t('传输尚未完成')"
              :aria-label="t('用本地软件打开') + '：' + item.file.name"
              @click="emit('openLocal', item)"
            >
              <ExternalLink class="btn-glyph" aria-hidden="true" />
            </button>
            <button
              type="button"
              class="action-btn icon-only"
              :disabled="item.state !== 'done'"
              :title="item.state === 'done' ? t('下载或另存为') : t('传输尚未完成')"
              :aria-label="t('下载或另存为') + '：' + item.file.name"
              @click="emit('download', item)"
            >
              <Download class="btn-glyph" aria-hidden="true" />
            </button>
            <button
              type="button"
              class="action-btn icon-only"
              :disabled="item.state !== 'done'"
              :title="item.state === 'done' ? t('转存到个人文件') : t('传输尚未完成')"
              :aria-label="t('转存到个人文件') + '：' + item.file.name"
              @click="emit('saveToPersonal', item)"
            >
              <FolderDown class="btn-glyph" aria-hidden="true" />
            </button>
          </div>
        </li>
      </ul>
    </div>
  </section>
</template>

<style scoped>
.all-attachments {
  display: flex;
  flex-direction: column;
  flex: 1;
  min-height: 0;
}

.head {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
  padding: 14px var(--space-4) var(--space-3);
  border-bottom: 1px solid var(--border-subtle);
}

.head-main {
  display: flex;
  align-items: center;
  gap: 10px;
  min-width: 0;
}

.head-icon {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 34px;
  height: 34px;
  flex: 0 0 auto;
  border-radius: var(--radius-control);
  background: var(--accent-soft);
  color: var(--accent);
}

.head-icon :deep(svg) {
  width: 18px;
  height: 18px;
  stroke-width: var(--icon-stroke);
}

.head-text {
  min-width: 0;
}

.title {
  font-size: var(--fs-title);
  font-weight: 600;
  line-height: 1.3;
}

.sub {
  color: var(--text-muted);
  font-size: var(--fs-badge);
}

.count {
  display: inline-flex;
  align-items: center;
  height: 22px;
  padding: 0 8px;
  flex: 0 0 auto;
  border-radius: 999px;
  background: var(--accent-soft);
  color: var(--accent);
  font-size: var(--fs-badge);
  font-weight: 600;
  font-variant-numeric: tabular-nums;
}

.spacer {
  flex: 1;
}

.filters {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--space-2);
}

.field {
  display: flex;
  align-items: center;
  gap: 6px;
  flex: 1 1 220px;
  min-width: 180px;
  height: 36px;
  padding: 0 4px 0 10px;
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
  font-size: var(--fs-compact);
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

.select-wrap {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  height: 36px;
  padding: 0 8px 0 10px;
  border-radius: var(--radius-control);
  background: var(--bg-panel);
  border: 1px solid var(--border-subtle);
  color: var(--text-secondary);
}

.select {
  max-width: 180px;
  font-size: var(--fs-badge);
  color: var(--text-primary);
  cursor: pointer;
}

.select option {
  background: var(--bg-elevated);
  color: var(--text-primary);
}

.reset-btn,
.banner-btn,
.primary-btn,
.action-btn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  gap: 5px;
  border-radius: var(--radius-control);
  font-size: var(--fs-badge);
  white-space: nowrap;
  transition: background var(--dur-fast) var(--ease-out), color var(--dur-fast) var(--ease-out),
    border-color var(--dur-fast) var(--ease-out);
}

.reset-btn {
  height: 36px;
  padding: 0 10px;
  border: 1px solid var(--border-subtle);
  background: var(--bg-panel);
  color: var(--text-secondary);
}

.reset-btn:hover {
  background: var(--hover);
  color: var(--text-primary);
}

.btn-glyph {
  width: 14px;
  height: 14px;
  stroke-width: var(--icon-stroke);
  flex: 0 0 auto;
}

.body {
  flex: 1;
  min-height: 0;
  overflow-y: auto;
  padding: var(--space-3) var(--space-4) var(--space-6);
}

.banner {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  width: min(920px, 100%);
  margin: 0 auto var(--space-3);
  padding: var(--space-2) var(--space-3);
  border-radius: var(--radius-control);
  background: var(--danger-soft);
  border: 1px solid color-mix(in srgb, var(--danger) 32%, transparent);
  color: var(--text-primary);
  font-size: var(--fs-badge);
}

.banner-glyph {
  width: 16px;
  height: 16px;
  stroke-width: var(--icon-stroke);
  color: var(--danger);
  flex: 0 0 auto;
}

.banner-text {
  flex: 1;
  min-width: 0;
  word-break: break-word;
}

.banner-btn {
  height: 28px;
  padding: 0 10px;
  background: var(--bg-elevated);
  border: 1px solid var(--border-subtle);
  color: var(--text-primary);
}

.banner-btn:hover {
  background: var(--hover);
}

.state-box {
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: var(--space-2);
  min-height: 260px;
  padding: var(--space-8) var(--space-4);
  color: var(--text-muted);
  text-align: center;
}

.state-glyph {
  width: 40px;
  height: 40px;
  stroke-width: 1.3;
  opacity: 0.55;
}

.state-glyph.danger {
  color: var(--danger);
  opacity: 0.85;
}

.state-text {
  font-size: var(--fs-compact);
  color: var(--text-secondary);
  word-break: break-word;
}

.state-hint {
  font-size: var(--fs-badge);
  color: var(--text-muted);
}

.primary-btn {
  height: 32px;
  margin-top: var(--space-1);
  padding: 0 var(--space-3);
  background: var(--accent);
  color: var(--on-accent);
  font-weight: 600;
}

.primary-btn:hover {
  filter: brightness(1.06);
}

.list {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
  width: min(920px, 100%);
  margin: 0 auto;
  transition: opacity var(--dur-fast) var(--ease-out);
}

.list.stale {
  opacity: 0.65;
}

.card {
  display: flex;
  align-items: flex-start;
  gap: var(--space-3);
  padding: var(--space-3);
  border-radius: var(--radius-card);
  background: var(--bg-panel);
  border: 1px solid var(--border-subtle);
  transition: border-color var(--dur-fast) var(--ease-out),
    background var(--dur-fast) var(--ease-out);
}

.card:hover {
  border-color: var(--border-strong);
  background: var(--bg-elevated);
}

.card-icon {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 38px;
  height: 38px;
  flex: 0 0 auto;
  border-radius: var(--radius-control);
  background: var(--accent-soft);
  color: var(--accent);
}

.card-icon.image {
  background: color-mix(in srgb, var(--success) 16%, transparent);
  color: var(--success);
}

.card-icon.unsupported {
  background: var(--hover);
  color: var(--text-secondary);
}

.file-glyph {
  width: 19px;
  height: 19px;
  stroke-width: var(--icon-stroke);
}

.card-main {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 6px;
}

.name-line {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 4px 8px;
  min-width: 0;
}

.file-name {
  max-width: 100%;
  color: var(--text-primary);
  font-size: var(--fs-body);
  font-weight: 600;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.file-size {
  color: var(--text-muted);
  font-size: var(--fs-badge);
  font-variant-numeric: tabular-nums;
}

.enc-chip {
  display: inline-flex;
  align-items: center;
  gap: 3px;
  height: 20px;
  padding: 0 6px;
  border-radius: 999px;
  background: var(--accent-soft);
  color: var(--accent);
  font-size: var(--fs-badge);
}

.enc-chip.plaintext-source {
  background: var(--hover);
  color: var(--text-secondary);
}

.chip-glyph {
  width: 12px;
  height: 12px;
  stroke-width: var(--icon-stroke);
}

.meta {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 4px 12px;
  color: var(--text-secondary);
  font-size: var(--fs-badge);
}

.meta-item {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  min-width: 0;
}

.meta-glyph {
  width: 13px;
  height: 13px;
  stroke-width: var(--icon-stroke);
  color: var(--text-muted);
  flex: 0 0 auto;
}

.channel-name {
  max-width: 200px;
  color: var(--text-primary);
  font-weight: 500;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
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
}

.scope-badge.direct {
  background: color-mix(in srgb, var(--accent-2) 18%, transparent);
  color: var(--accent-2);
}

.meta-key {
  color: var(--text-muted);
}

.meta-val {
  color: var(--text-secondary);
}

.meta-item.status .status-dot {
  width: 7px;
  height: 7px;
  flex: 0 0 auto;
  border-radius: 50%;
  background: var(--text-muted);
}

.meta-item.status.done {
  color: var(--success);
}

.meta-item.status.done .status-dot {
  background: var(--success);
}

.meta-item.status.active {
  color: var(--accent);
}

.meta-item.status.active .status-dot {
  background: var(--accent);
}

.meta-item.status.failed {
  color: var(--danger);
}

.meta-item.status.failed .status-dot {
  background: var(--danger);
}

.meta-item.status .meta-val {
  color: inherit;
}

.card-actions {
  display: flex;
  flex-direction: row;
  flex-wrap: nowrap;
  align-items: center;
  justify-content: flex-end;
  gap: 4px;
  flex: 0 0 auto;
}

.action-btn {
  height: 30px;
  padding: 0 10px;
  background: var(--bg-base);
  border: 1px solid var(--border-subtle);
  color: var(--text-secondary);
}

.action-btn.icon-only {
  width: 32px;
  padding: 0;
  justify-content: center;
}

.action-btn:hover:not(:disabled) {
  background: var(--hover);
  border-color: var(--border-strong);
  color: var(--text-primary);
}

.action-btn.primary {
  background: var(--accent-soft);
  border-color: color-mix(in srgb, var(--accent) 30%, transparent);
  color: var(--accent);
}

.action-btn.primary:hover:not(:disabled) {
  background: var(--accent-soft-strong);
  border-color: color-mix(in srgb, var(--accent) 45%, transparent);
  color: var(--accent);
}

.action-btn:disabled {
  opacity: 0.45;
  cursor: not-allowed;
}

@media (max-width: 860px) {
  .card {
    flex-wrap: wrap;
  }

  .card-actions {
    flex-direction: row;
    width: 100%;
    justify-content: flex-end;
  }
}
</style>
