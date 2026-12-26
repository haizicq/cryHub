<script setup lang="ts">
import { computed, onMounted, ref } from 'vue';
import { getBridge, type AppInfo } from '@/api';
import { t } from '@/i18n';
import { useToastStore, useUpdateStore } from '@/stores';
import UiIcon from './ui/UiIcon.vue';
import { openExternalUrl } from './ui/openUrl';
import { formatBytes, formatDateTime, uiLabel } from './ui/labels';

const update = useUpdateStore();
const toast = useToastStore();

const appInfo = ref<AppInfo | null>(null);
const hint = ref('');
const localError = ref('');

const currentVersion = computed(
  () => update.info?.currentVersion || appInfo.value?.version || '0.1.0',
);
const releaseUrl = computed(() => update.releaseUrl || update.info?.releaseUrl || '');
const isAndroid = computed(() => (appInfo.value?.platform ?? '').toLowerCase() === 'android');
const percent = computed(() => Math.max(0, Math.min(100, update.progress?.percent ?? update.percent)));
const progressLabel = computed(() => {
  const p = update.progress;
  if (!p) return '';
  if (p.phase === 'installing') return t('update.installing');
  return t('update.downloading', { percent: Math.round(p.percent) });
});
const publishedText = computed(() => {
  const raw = update.info?.publishedAt ?? '';
  if (!raw) return '';
  const ts = Date.parse(raw);
  return Number.isFinite(ts) ? formatDateTime(ts) : raw;
});

onMounted(async () => {
  try {
    appInfo.value = await getBridge().app.info();
  } catch {
    // 忽略：接口不可用时使用默认版本号
  }
});

async function check(): Promise<void> {
  localError.value = '';
  hint.value = '';
  const info = await update.check();
  if (!info) {
    localError.value = update.error ?? t('error.INTERNAL');
    return;
  }
  if (!info.hasUpdate) toast.success(t('settings.upToDate'));
}

async function download(): Promise<void> {
  localError.value = '';
  hint.value = '';
  const ok = await update.download();
  if (!ok) {
    localError.value = update.error ?? t('error.INTERNAL');
    return;
  }
  hint.value = isAndroid.value
    ? uiLabel('已下载更新并拉起安装，请按系统提示允许安装应用。', 'Update downloaded and installer launched; confirm the system prompt.')
    : uiLabel('已打开发行页，请下载最新版本后按提示安装。', 'Releases page opened; download and install the latest version.');
}

function openRelease(): void {
  localError.value = '';
  if (!releaseUrl.value) {
    localError.value = uiLabel('当前版本信息没有可用的发行页地址。', 'No release page URL is available.');
    return;
  }
  if (!openExternalUrl(releaseUrl.value)) {
    localError.value = uiLabel('无法打开发行页，请手动复制链接访问。', 'Unable to open the releases page.');
    return;
  }
  hint.value = uiLabel('已打开发行页。', 'Releases page opened.');
}

async function copyRelease(): Promise<void> {
  if (!releaseUrl.value) return;
  try {
    await getBridge().system.clipboardCopy(releaseUrl.value, false);
    toast.success(uiLabel('发行页链接已复制', 'Release URL copied'));
  } catch {
    // 忽略
  }
}
</script>

<template>
  <view class="card update-card">
    <view class="update-head">
      <view class="settings-row__icon update-icon">
        <UiIcon name="download" :size="18" />
      </view>
      <view class="flex-1">
        <text class="update-title">{{ t('settings.update') }}</text>
        <view class="mt-1">
          <text class="version-pill">{{ uiLabel('当前版本', 'Current') }} v{{ currentVersion }}</text>
        </view>
      </view>
      <view
        class="icon-btn icon-btn--plain"
        :class="{ 'btn--loading': update.checking }"
        role="button"
        :aria-label="update.checking ? uiLabel('检查中', 'Checking') : t('settings.checkUpdate')"
        @tap="check"
      >
        <view v-if="update.checking" class="spinner spinner--sm" />
        <UiIcon v-else name="refresh" :size="19" />
      </view>
    </view>

    <view v-if="update.checking" class="flex items-center gap-2">
      <view class="spinner spinner--sm" />
      <text class="fs-compact muted">{{ t('update.checking') }}</text>
    </view>

    <template v-if="update.info && !update.checking">
      <view v-if="!update.hasUpdate" class="notice notice--success">
        <view class="notice__icon"><UiIcon name="check" :size="16" /></view>
        <text class="flex-1 fs-compact">{{ t('settings.upToDate') }}</text>
      </view>
      <template v-else>
        <view class="notice">
          <view class="notice__icon"><UiIcon name="info" :size="16" /></view>
          <view class="flex-1">
            <text class="strong">{{ t('settings.newVersion', { version: update.info.latestVersion }) }}</text>
            <text v-if="update.info.title" class="block fs-compact mt-1">{{ update.info.title }}</text>
          </view>
        </view>
        <view v-if="update.info.notes" class="update-notes selectable">{{ update.info.notes }}</view>
        <view class="file-card__meta">
          <text v-if="publishedText">{{ uiLabel('发布时间', 'Published') }} {{ publishedText }}</text>
          <text v-if="update.info.assetName">{{ update.info.assetName }}</text>
          <text v-if="update.info.assetSize > 0">{{ formatBytes(update.info.assetSize) }}</text>
        </view>

        <view class="sheet-actions">
          <view
            v-if="update.info.canInstall"
            class="btn btn--primary"
            :class="{ 'btn--loading': update.downloading }"
            role="button"
            @tap="download"
          >
            <view v-if="update.downloading" class="spinner spinner--sm spinner--light" />
            <UiIcon v-else name="download" :size="17" />
            <text>{{ t('settings.downloadUpdate') }}</text>
          </view>
          <view
            v-else
            class="btn btn--primary"
            :class="{ 'btn--loading': update.downloading }"
            role="button"
            @tap="download"
          >
            <view v-if="update.downloading" class="spinner spinner--sm spinner--light" />
            <UiIcon v-else name="arrow-right" :size="17" />
            <text>{{ t('settings.openRelease') }}</text>
          </view>
          <view v-if="update.info.canInstall && releaseUrl" class="btn btn--ghost" role="button" @tap="openRelease">
            <UiIcon name="link" :size="17" />
            <text>{{ t('settings.openRelease') }}</text>
          </view>
        </view>

        <view v-if="update.progress && (update.downloading || update.progress.phase === 'installing')" class="update-progress">
          <view class="update-progress__label">
            <text>{{ progressLabel }}</text>
            <text>{{ Math.round(percent) }}%</text>
          </view>
          <view class="progress">
            <view class="progress__bar" :style="{ width: `${percent}%` }" />
          </view>
          <text v-if="update.progress.total > 0" class="fs-compact faint">
            {{ formatBytes(update.progress.downloaded) }} / {{ formatBytes(update.progress.total) }}
          </text>
        </view>

        <text class="sheet-note">
          {{ isAndroid
            ? uiLabel('下载 APK 并拉起系统安装，请允许安装未知来源应用。', 'Downloads the APK and opens the installer; allow installing from this source.')
            : uiLabel('打开发行页，手动下载安装。', 'Opens the release page for manual download.') }}
        </text>
        <view v-if="!isAndroid && !releaseUrl" class="muted-box">
          <view class="flex items-center gap-2">
            <UiIcon name="link" :size="15" />
            <text class="flex-1">{{ uiLabel('未提供发行页链接', 'No release URL provided') }}</text>
            <view class="icon-btn icon-btn--plain" role="button" :aria-label="t('common.copy')" @tap="copyRelease">
              <UiIcon name="copy" :size="17" />
            </view>
          </view>
        </view>
      </template>
    </template>

    <view v-if="update.error || localError" class="notice notice--danger">
      <view class="notice__icon"><UiIcon name="alert" :size="16" /></view>
      <text class="flex-1 fs-compact">{{ localError || update.error }}</text>
    </view>
    <view v-if="hint" class="notice notice--success">
      <view class="notice__icon"><UiIcon name="info" :size="16" /></view>
      <text class="flex-1 fs-compact">{{ hint }}</text>
    </view>
  </view>
</template>

<style scoped>
.update-icon {
  background: var(--accent-soft);
  color: var(--accent);
}
</style>
