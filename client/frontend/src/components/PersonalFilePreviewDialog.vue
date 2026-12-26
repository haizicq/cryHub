<script setup lang="ts">
/**
 * 个人文件内联预览弹窗（2.5 / 需求 1）：
 * 图片 / 文本 / CSV / Markdown 仅在内存中渲染（不写临时文件），失败可重试。
 * `file` 可能为 null（预览目标不在当前目录列表时），标题与大小以 `preview.fileName` 兜底。
 */
import {
  FileDown,
  LoaderCircle,
  Lock,
  RefreshCw,
  X,
} from 'lucide-vue-next';
import { computed, ref } from 'vue';

import type { AppError, PersonalEncryptionState, PersonalFile, PersonalPreview } from '@/bridge/types';
import { t } from '@/i18n';
import { useDialogFocus } from '@/utils/dialog';
import { formatBytes } from '@/utils/format';
import { CSV_MAX_COLS, CSV_MAX_ROWS, parseCsv, renderMarkdownSafe } from '@/utils/preview';

import IconButton from './IconButton.vue';

const props = defineProps<{
  open: boolean;
  file: PersonalFile | null;
  preview: PersonalPreview | null;
  loading: boolean;
  error: AppError | null;
}>();

const emit = defineEmits<{
  close: [];
  retry: [];
}>();

const dialog = ref<HTMLElement | null>(null);
const { onTab } = useDialogFocus(() => props.open, dialog, dialog);

const displayName = computed<string>(() => props.preview?.fileName ?? props.file?.name ?? '');
const displaySize = computed<number>(() => props.preview?.size ?? props.file?.size ?? 0);
const displayMime = computed<string | null>(
  () => props.preview?.mime ?? props.file?.mime ?? null,
);
const encryption = computed<PersonalEncryptionState | null>(
  () => props.preview?.encryption ?? props.file?.encryption ?? null,
);
const encryptionNote = computed<string>(() => t('仅内存预览，不写临时文件'));
const encryptionShort = computed<string>(() =>
  encryption.value?.atRest === 'encrypted' ? t('加密存储') : t('个人文件'),
);

const csv = computed(() => {
  if (props.preview?.kind !== 'csv' || props.preview.text === null) return null;
  return parseCsv(props.preview.text);
});

const csvHeader = computed<string[]>(() => csv.value?.rows[0] ?? []);
const csvBody = computed<string[][]>(() => csv.value?.rows.slice(1) ?? []);
const csvLimited = computed<boolean>(
  () => csv.value !== null && (csv.value.rowTruncated || csv.value.colTruncated),
);

const markdownHtml = computed<string>(() => {
  if (props.preview?.kind !== 'markdown' || props.preview.text === null) return '';
  return renderMarkdownSafe(props.preview.text);
});

const imageSrc = computed<string | null>(() =>
  props.preview?.kind === 'image' ? props.preview.dataUrl : null,
);

const truncated = computed<boolean>(() => props.preview?.truncated === true);

const hasInlineBody = computed<boolean>(() => {
  const preview = props.preview;
  if (preview === null) return false;
  if (preview.kind === 'image') return preview.dataUrl !== null;
  return preview.text !== null;
});
</script>

<template>
  <div v-if="open" class="overlay" @click.self="emit('close')">
    <div
      ref="dialog"
      class="dialog"
      tabindex="-1"
      role="dialog"
      aria-modal="true"
      :aria-label="t('文件预览')"
      @keydown.esc.prevent="emit('close')"
      @keydown.tab="onTab"
    >
      <header class="head">
        <span class="name" :title="displayName">{{ displayName }}</span>
        <span class="size muted">{{ formatBytes(displaySize) }}</span>
        <span
          v-if="encryption !== null"
          class="enc-badge"
          :aria-label="t('加密状态') + '：' + encryptionNote"
          :title="encryptionNote"
        >
          <Lock class="enc-glyph" aria-hidden="true" />
          {{ encryptionShort }}
        </span>
        <span class="spacer" />
        <IconButton :label="t('关闭预览')" :tip="t('关闭')" @click="emit('close')">
          <X />
        </IconButton>
      </header>

      <div class="body">
        <div v-if="loading" class="empty">
          <LoaderCircle class="empty-glyph spin" :aria-label="t('加载中')" />
          <p class="empty-text">{{ t('加载中') }}</p>
        </div>

        <div v-else-if="error !== null" class="empty">
          <FileDown class="empty-glyph" aria-hidden="true" />
          <p class="empty-text">{{ t('预览失败') }}</p>
          <p v-if="error.message" class="empty-detail">{{ error.message }}</p>
          <div class="empty-actions">
            <button type="button" class="btn" @click="emit('retry')">
              <RefreshCw class="btn-glyph" aria-hidden="true" />
              {{ t('重新加载预览') }}
            </button>
          </div>
        </div>

        <template v-else-if="preview !== null && hasInlineBody">
          <div v-if="preview.kind === 'image' && imageSrc !== null" class="image-wrap">
            <img class="image" :src="imageSrc" :alt="displayName" />
          </div>

          <pre v-else-if="preview.kind === 'text'" class="text mono">{{ preview.text }}</pre>

          <div
            v-else-if="preview.kind === 'csv'"
            class="csv-wrap"
            role="region"
            :aria-label="t('CSV 表格预览')"
          >
            <table v-if="csv !== null && csv.rows.length > 0" class="csv-table">
              <thead>
                <tr>
                  <th v-for="(cell, index) in csvHeader" :key="`h-${index}`">{{ cell }}</th>
                </tr>
              </thead>
              <tbody>
                <tr v-for="(row, rowIndex) in csvBody" :key="`r-${rowIndex}`">
                  <td v-for="(cell, cellIndex) in row" :key="`c-${rowIndex}-${cellIndex}`">
                    {{ cell }}
                  </td>
                </tr>
              </tbody>
            </table>
            <p v-else class="empty-text csv-empty">{{ t('CSV 解析结果为空') }}</p>
            <p v-if="csvLimited" class="limit-note">
              {{ t('内容较长，已截断显示') }} (≤{{ CSV_MAX_ROWS }} × {{ CSV_MAX_COLS }})
            </p>
          </div>

          <div v-else-if="preview.kind === 'markdown'" class="md-wrap">
            <!-- renderMarkdownSafe 先整体转义 HTML，再生成受限标签，安全用于 v-html -->
            <div class="markdown" v-html="markdownHtml" />
          </div>

          <p v-if="truncated && preview.kind !== 'csv'" class="limit-note floating">
            {{ t('内容较长，已截断显示') }}
          </p>
        </template>

        <div v-else class="empty">
          <FileDown class="empty-glyph" aria-hidden="true" />
          <p class="empty-text">{{ t('该文件类型不支持内联预览，请用本地软件打开') }}</p>
          <div class="empty-actions">
            <button type="button" class="btn ghost" @click="emit('retry')">
              <RefreshCw class="btn-glyph" aria-hidden="true" />
              {{ t('重新加载预览') }}
            </button>
          </div>
        </div>
      </div>

      <footer class="foot">
        <span class="mime mono">{{ displayMime ?? t('未知类型') }}</span>
        <span v-if="truncated" class="truncated">{{ t('已截断') }}</span>
        <span class="enc-note">{{ t('文件已加密存储') }} · {{ encryptionNote }}</span>
      </footer>
    </div>
  </div>
</template>

<style scoped>
.overlay {
  position: fixed;
  inset: 0;
  display: flex;
  align-items: center;
  justify-content: center;
  padding: var(--space-6);
  background: var(--overlay);
  animation: fade-in var(--dur-fast) var(--ease-out);
  z-index: var(--z-overlay);
}

.dialog {
  display: flex;
  flex-direction: column;
  width: min(1200px, 86vw);
  height: min(800px, 82vh);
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
  gap: var(--space-2);
  min-height: 48px;
  padding: 0 var(--space-2) 0 var(--space-4);
  border-bottom: 1px solid var(--border-subtle);
  flex-wrap: wrap;
}

.name {
  max-width: 42%;
  font-size: var(--fs-compact);
  font-weight: 600;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.size {
  font-size: var(--fs-badge);
}

.muted {
  color: var(--text-muted);
}

.enc-badge {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  height: 22px;
  padding: 0 7px;
  border-radius: 999px;
  background: var(--surface-2);
  border: 1px solid var(--surface-border);
  color: var(--success);
  font-size: var(--fs-badge);
  white-space: nowrap;
}

.enc-glyph {
  width: 12px;
  height: 12px;
  stroke-width: 2;
}

.spacer {
  flex: 1;
}

.body {
  position: relative;
  flex: 1;
  min-height: 0;
  display: flex;
  align-items: center;
  justify-content: center;
  padding: var(--space-3);
  background: var(--bg-base);
  overflow: hidden;
}

.image-wrap {
  display: flex;
  align-items: center;
  justify-content: center;
  width: 100%;
  height: 100%;
  overflow: auto;
}

.image {
  max-width: 100%;
  max-height: 100%;
  object-fit: contain;
  border-radius: 4px;
}

.text {
  align-self: stretch;
  width: 100%;
  height: 100%;
  margin: 0;
  padding: var(--space-3);
  overflow: auto;
  border-radius: var(--radius-control);
  background: var(--bg-panel);
  color: var(--text-primary);
  white-space: pre-wrap;
  word-break: break-word;
  font-size: var(--fs-compact);
}

.csv-wrap {
  align-self: stretch;
  width: 100%;
  height: 100%;
  overflow: auto;
  border-radius: var(--radius-control);
  background: var(--bg-panel);
}

.csv-table {
  border-collapse: collapse;
  min-width: 100%;
  font-size: var(--fs-badge);
  color: var(--text-primary);
}

.csv-table th,
.csv-table td {
  padding: 5px 10px;
  border: 1px solid var(--border-subtle);
  text-align: left;
  white-space: nowrap;
  max-width: 360px;
  overflow: hidden;
  text-overflow: ellipsis;
}

.csv-table th {
  position: sticky;
  top: 0;
  background: var(--surface-3);
  color: var(--text-secondary);
  font-weight: 600;
}

.csv-empty {
  padding: var(--space-3);
}

.md-wrap {
  align-self: stretch;
  width: 100%;
  height: 100%;
  overflow: auto;
  border-radius: var(--radius-control);
  background: var(--bg-panel);
  padding: var(--space-4);
}

.markdown {
  color: var(--text-primary);
  font-size: var(--fs-compact);
  line-height: var(--lh-body);
  word-break: break-word;
}

.markdown :deep(h1),
.markdown :deep(h2),
.markdown :deep(h3),
.markdown :deep(h4),
.markdown :deep(h5),
.markdown :deep(h6) {
  margin: 0.7em 0 0.35em;
  font-weight: 650;
  line-height: 1.3;
}

.markdown :deep(h1) {
  font-size: 1.5em;
}

.markdown :deep(h2) {
  font-size: 1.3em;
}

.markdown :deep(h3) {
  font-size: 1.15em;
}

.markdown :deep(p) {
  margin: 0.45em 0;
}

.markdown :deep(ul),
.markdown :deep(ol) {
  margin: 0.4em 0;
  padding-left: 1.4em;
}

.markdown :deep(blockquote) {
  margin: 0.5em 0;
  padding: 0.3em 0.7em;
  border-left: 3px solid var(--accent);
  color: var(--text-secondary);
  background: var(--surface-2);
  border-radius: 0 6px 6px 0;
}

.markdown :deep(pre) {
  margin: 0.6em 0;
  padding: var(--space-3);
  overflow: auto;
  border-radius: var(--radius-control);
  background: var(--bg-base);
  border: 1px solid var(--border-subtle);
}

.markdown :deep(code) {
  padding: 1px 4px;
  border-radius: 4px;
  background: var(--surface-2);
  font-family: var(--font-mono);
  font-size: 0.94em;
}

.markdown :deep(pre code) {
  padding: 0;
  background: transparent;
}

.markdown :deep(a) {
  color: var(--accent);
  text-decoration: underline;
}

.markdown :deep(hr) {
  margin: 0.8em 0;
  border: 0;
  border-top: 1px solid var(--border-subtle);
}
.markdown :deep(table) {
  width: 100%;
  margin: 0.6em 0;
  border-collapse: collapse;
  font-size: 13px;
}
.markdown :deep(th),
.markdown :deep(td) {
  padding: 5px 8px;
  border: 1px solid var(--border-subtle);
  text-align: left;
  vertical-align: top;
  word-break: break-word;
}
.markdown :deep(th) {
  background: var(--surface-2);
  font-weight: 600;
}

.limit-note {
  margin: 0;
  padding: 6px 10px;
  color: var(--warning);
  font-size: var(--fs-badge);
}

.limit-note.floating {
  position: absolute;
  left: 50%;
  bottom: 12px;
  transform: translateX(-50%);
  border-radius: 999px;
  background: var(--bg-elevated);
  border: 1px solid var(--border-subtle);
  box-shadow: var(--shadow-soft);
}

.empty {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: var(--space-3);
  color: var(--text-muted);
  text-align: center;
}

.empty-glyph {
  width: 44px;
  height: 44px;
  stroke-width: 1.25;
  opacity: 0.5;
}

.empty-text {
  font-size: var(--fs-compact);
}

.empty-detail {
  max-width: 520px;
  color: var(--text-secondary);
  font-size: var(--fs-badge);
  word-break: break-word;
}

.empty-actions {
  display: flex;
  flex-wrap: wrap;
  justify-content: center;
  gap: var(--space-2);
}

.btn {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  height: 32px;
  padding: 0 var(--space-3);
  border-radius: var(--radius-control);
  background: var(--accent);
  color: var(--on-accent);
  font-size: var(--fs-compact);
}

.btn.ghost {
  background: var(--hover);
  color: var(--text-primary);
}

.btn:hover {
  filter: brightness(1.05);
}

.btn-glyph {
  width: 13px;
  height: 13px;
  stroke-width: 2;
}

.foot {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 4px 10px;
  padding: var(--space-2) var(--space-4);
  border-top: 1px solid var(--border-subtle);
  color: var(--text-muted);
  font-size: var(--fs-badge);
}

.mime {
  color: var(--text-secondary);
}

.truncated {
  color: var(--warning);
}

.enc-note {
  flex: 1 1 100%;
  line-height: var(--lh-body);
}
</style>
