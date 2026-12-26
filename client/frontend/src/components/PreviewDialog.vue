<script setup lang="ts">
/**
 * 文件预览（2.3）：图片/文本/CSV/Markdown 内联渲染，其余类型或 >20 MiB 转本地软件打开。
 * 内容来自 `transfers.previewContent`（入站解密到内存，不落盘）；关闭/置空即释放。
 * 头部/页脚展示加密状态说明；另存为/本地打开均走红色确认与后端解密流程。
 */
import {
  Download,
  ExternalLink,
  FileDown,
  LoaderCircle,
  Lock,
  RefreshCw,
  ShieldCheck,
  X,
} from 'lucide-vue-next';
import { computed, ref } from 'vue';

import type { AppError, EncryptionState, PreviewContent, Transfer } from '@/bridge/types';
import { t } from '@/i18n';
import { useDialogFocus } from '@/utils/dialog';
import { encryptionOfDirection, encryptionSummary } from '@/utils/files';
import { formatBytes, formatClock } from '@/utils/format';
import { CSV_MAX_COLS, CSV_MAX_ROWS, parseCsv, renderMarkdownSafe } from '@/utils/preview';

import IconButton from './IconButton.vue';

const props = defineProps<{
  open: boolean;
  transfer: Transfer | null;
  content: PreviewContent | null;
  loading: boolean;
  error: AppError | null;
}>();

const emit = defineEmits<{
  close: [];
  save: [transferId: string];
  openLocal: [transferId: string];
  retry: [];
}>();

const dialog = ref<HTMLElement | null>(null);
const { onTab } = useDialogFocus(() => props.open && props.transfer !== null, dialog, dialog);

const encryption = computed<EncryptionState | null>(() => {
  if (props.content !== null) return props.content.encryption;
  if (props.transfer !== null) return encryptionOfDirection(props.transfer.direction);
  return null;
});

const encryptionNote = computed<string>(() =>
  encryption.value === null ? '' : encryptionSummary(encryption.value),
);

const encryptionShort = computed<string>(() => {
  if (encryption.value === null) return '';
  return encryption.value.atRest === 'encrypted' ? t('密文存储') : t('本机原始文件');
});

const csv = computed(() => {
  if (props.content?.kind !== 'csv' || props.content.text === null) return null;
  return parseCsv(props.content.text);
});

const csvHeader = computed<string[]>(() => csv.value?.rows[0] ?? []);
const csvBody = computed<string[][]>(() => csv.value?.rows.slice(1) ?? []);

const markdownHtml = computed<string>(() => {
  if (props.content?.kind !== 'markdown' || props.content.text === null) return '';
  return renderMarkdownSafe(props.content.text);
});

const imageSrc = computed<string | null>(() =>
  props.content?.kind === 'image' ? props.content.dataUrl : null,
);
const isImagePreview = computed<boolean>(() => {
  if (props.content?.kind === 'image') return true;
  const name = props.transfer?.file.name ?? '';
  return /\.(png|jpe?g|gif|bmp|webp|svg|fig)$/i.test(name);
});

const expiresNote = computed<string>(() => {
  const expiresAt = props.content?.cacheExpiresAt;
  if (expiresAt === null || expiresAt === undefined) return '';
  return t('临时副本将于 {time} 自动清理', { time: formatClock(expiresAt) });
});

const truncated = computed<boolean>(() => props.content?.truncated === true);
const csvLimited = computed<boolean>(
  () => csv.value !== null && (csv.value.rowTruncated || csv.value.colTruncated),
);

const hasInlineBody = computed<boolean>(() => {
  const content = props.content;
  if (content === null) return false;
  if (content.kind === 'image') return content.dataUrl !== null;
  return content.text !== null;
});
</script>

<template>
  <div v-if="open && transfer" class="overlay" @click.self="emit('close')">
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
        <span v-if="!isImagePreview" class="name" :title="transfer.file.name">{{ transfer.file.name }}</span>
        <span class="size muted">{{ formatBytes(transfer.file.size) }}</span>
        <span
          v-if="encryption !== null"
          class="enc-badge"
          :class="encryption.atRest"
          :aria-label="t('加密状态') + '：' + encryptionNote"
          :title="encryptionNote"
        >
          <Lock v-if="encryption.atRest === 'encrypted'" class="enc-glyph" aria-hidden="true" />
          <ShieldCheck v-else class="enc-glyph" aria-hidden="true" />
          {{ encryptionShort }}
        </span>
        <span class="spacer" />
        <IconButton
          :label="t('用本地软件打开')"
          :tip="t('本地打开')"
          @click="emit('openLocal', transfer.id)"
        >
          <ExternalLink />
        </IconButton>
        <IconButton :label="t('另存为')" :tip="t('另存为')" @click="emit('save', transfer.id)">
          <Download />
        </IconButton>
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
            <button type="button" class="btn ghost" @click="emit('retry')">
              <RefreshCw class="btn-glyph" aria-hidden="true" />
              {{ t('重新加载预览') }}
            </button>
            <button type="button" class="btn" @click="emit('openLocal', transfer.id)">
              <ExternalLink class="btn-glyph" aria-hidden="true" />
              {{ t('用本地软件打开') }}
            </button>
            <button type="button" class="btn" @click="emit('save', transfer.id)">
              <Download class="btn-glyph" aria-hidden="true" />
              {{ t('另存为') }}
            </button>
          </div>
        </div>

        <template v-else-if="content !== null && hasInlineBody">
          <div v-if="content.kind === 'image' && imageSrc !== null" class="image-wrap">
            <img class="image" :src="imageSrc" :alt="content.fileName" />
          </div>

          <pre v-else-if="content.kind === 'text'" class="text mono">{{ content.text }}</pre>

          <div
            v-else-if="content.kind === 'csv'"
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

          <div v-else-if="content.kind === 'markdown'" class="md-wrap">
            <!-- renderMarkdownSafe 先整体转义 HTML，再生成受限标签，安全用于 v-html -->
            <div class="markdown" v-html="markdownHtml" />
          </div>

          <p v-if="truncated && content.kind !== 'csv'" class="limit-note floating">
            {{ t('内容较长，已截断显示') }}
          </p>
        </template>

        <div v-else class="empty">
          <FileDown class="empty-glyph" aria-hidden="true" />
          <p class="empty-text">
            {{ t('不支持内联预览，请用本地软件打开') }}
          </p>
          <div class="empty-actions">
            <button type="button" class="btn" @click="emit('openLocal', transfer.id)">
              <ExternalLink class="btn-glyph" aria-hidden="true" />
              {{ t('用本地软件打开') }}
            </button>
            <button type="button" class="btn ghost" @click="emit('save', transfer.id)">
              <Download class="btn-glyph" aria-hidden="true" />
              {{ t('另存为') }}
            </button>
          </div>
        </div>
      </div>

      <footer class="foot">
        <span class="mime mono">{{ content?.mime ?? transfer.file.mime ?? t('未知类型') }}</span>
        <span v-if="expiresNote" class="expires">{{ expiresNote }}</span>
        <span v-if="encryptionNote" class="enc-note">{{ encryptionNote }}</span>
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
  color: var(--text-secondary);
  font-size: var(--fs-badge);
  white-space: nowrap;
}

.enc-badge.encrypted {
  color: var(--success);
}

.enc-badge.plaintext-source {
  color: var(--warning);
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

.expires {
  color: var(--warning);
}

.enc-note {
  flex: 1 1 100%;
  line-height: var(--lh-body);
}
</style>
