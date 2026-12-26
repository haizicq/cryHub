<script setup lang="ts">
import { computed } from 'vue';
import type { PersonalPreview, PreviewContent } from '@/api';
import { t } from '@/i18n';
import { parseCsv, renderMarkdownSafe } from '@/utils/preview';
import EmptyState from './ui/EmptyState.vue';
import UiIcon from './ui/UiIcon.vue';
import { copyText } from './ui/clipboard';
import { formatBytes, normalizePreviewError, uiLabel } from './ui/labels';

const props = withDefaults(
  defineProps<{
    content: PreviewContent | PersonalPreview | null;
    loading?: boolean;
    error?: string | null;
  }>(),
  { loading: false, error: null },
);

const kind = computed(() => props.content?.kind ?? null);
const errorText = computed(() => {
  if (props.error) return normalizePreviewError(props.error);
  if (!props.content && !props.loading) return uiLabel('该格式暂不支持在线查看', 'Online preview is not supported for this format');
  return '';
});
const csvResult = computed(() => {
  if (kind.value !== 'csv' || !props.content?.text) return { rows: [] as string[][], rowTruncated: false, colTruncated: false };
  return parseCsv(props.content.text);
});
const markdownHtml = computed(() => {
  if (kind.value !== 'markdown' || !props.content?.text) return '';
  return renderMarkdownSafe(props.content.text);
});
const kindLabel = computed(() => {
  switch (kind.value) {
    case 'image':
      return uiLabel('图片', 'Image');
    case 'text':
      return uiLabel('文本', 'Text');
    case 'csv':
      return uiLabel('CSV 表格', 'CSV table');
    case 'markdown':
      return uiLabel('Markdown', 'Markdown');
    default:
      return uiLabel('不支持', 'Unsupported');
  }
});

async function copyContent(): Promise<void> {
  if (!props.content?.text) return;
  await copyText(props.content.text, false, uiLabel('内容已复制', 'Content copied'));
}
</script>

<template>
  <view class="preview-inner">
    <view v-if="loading" class="flex flex-col items-center gap-3 py-3 preview-loading">
      <view class="spinner spinner--lg" />
      <text class="muted fs-compact">{{ t('common.loading') }}</text>
    </view>

    <template v-else-if="content && kind">
      <view class="preview-badge-row">
        <text class="tag tag--accent">{{ kindLabel }}</text>
        <text v-if="content.truncated" class="tag tag--warning">{{ t('preview.truncated') }}</text>
        <view
          v-if="content.text"
          class="icon-btn icon-btn--plain"
          role="button"
          :aria-label="t('common.copy')"
          :title="t('common.copy')"
          @tap="copyContent"
        >
          <UiIcon name="copy" :size="16" />
        </view>
      </view>

      <!-- 图片：仅白名单 png/jpg/jpeg/gif/bmp/webp -->
      <template v-if="kind === 'image'">
        <view v-if="content.dataUrl" class="preview-image-wrap">
          <image class="preview-image" :src="content.dataUrl" mode="widthFix" />
        </view>
        <EmptyState
          v-else
          icon="alert"
          tone="danger"
          :title="uiLabel('图片内容不可用', 'Image unavailable')"
          :description="uiLabel('仅支持常见图片格式，≤ 20 MiB', 'Common image formats up to 20 MiB')"
        />
      </template>

      <!-- 纯文本 -->
      <text v-else-if="kind === 'text'" class="preview-text" selectable>{{ content.text ?? '' }}</text>

      <!-- CSV 表格 -->
      <template v-else-if="kind === 'csv'">
        <text class="sheet-note">{{ t('preview.csv') }}</text>
        <view v-if="csvResult.rowTruncated || csvResult.colTruncated" class="notice notice--warning">
          <view class="notice__icon"><UiIcon name="alert" :size="16" /></view>
          <text class="flex-1 fs-compact">
            {{ csvResult.rowTruncated ? uiLabel('超过 2000 行，已截断', 'Rows > 2000, truncated') : '' }}
            {{ csvResult.colTruncated ? uiLabel('超过 50 列，已截断', 'Columns > 50, truncated') : '' }}
          </text>
        </view>
        <scroll-view v-if="csvResult.rows.length > 0" scroll-x class="preview-table-wrap">
          <view class="preview-table">
            <view
              v-for="(row, rowIndex) in csvResult.rows"
              :key="rowIndex"
              class="preview-row"
              :class="{ 'preview-row--head': rowIndex === 0 }"
            >
              <text v-for="(cell, colIndex) in row" :key="colIndex" class="preview-cell">{{ cell }}</text>
            </view>
          </view>
        </scroll-view>
        <EmptyState v-else icon="table" :title="uiLabel('表格为空', 'Empty table')" />
      </template>

      <!-- Markdown（先转义再渲染，安全输出） -->
      <template v-else-if="kind === 'markdown'">
        <text class="sheet-note">{{ t('preview.markdown') }}</text>
        <rich-text class="preview-md" :nodes="markdownHtml" />
        <text v-if="!content.text" class="sheet-note">{{ uiLabel('Markdown 内容为空', 'Empty Markdown') }}</text>
      </template>

      <view class="preview-foot">
        <view class="preview-meta-row">
          <text class="strong">{{ content.fileName }}</text>
          <text>{{ formatBytes(content.size) }}</text>
          <text v-if="content.mime">{{ content.mime }}</text>
        </view>
        <view class="preview-meta-row preview-meta-row--note">
          <UiIcon name="lock" :size="12" />
          <text>{{ uiLabel('仅内存解密，不落盘', 'In-memory decryption only') }}</text>
        </view>
      </view>
    </template>

    <EmptyState
      v-else
      icon="eye-off"
      tone="danger"
      :title="uiLabel('无法在线查看', 'Cannot preview online')"
      :description="errorText || uiLabel('该格式暂不支持在线查看', 'Online preview is not supported for this format')"
    >
      <text class="sheet-note">{{ uiLabel('不调用外部应用，不写入临时文件', 'No external apps or temp files') }}</text>
    </EmptyState>
  </view>
</template>

<style scoped>
.preview-loading {
  padding: 48px 0;
}

.preview-meta-row--note {
  align-items: center;
  gap: 4px;
}
</style>
