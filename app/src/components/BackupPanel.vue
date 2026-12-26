<script setup lang="ts">
import { computed, ref, watch } from 'vue';
import { getBridge } from '@/api';
import { t } from '@/i18n';
import { useToastStore, useVaultStore } from '@/stores';
import AppModal from './ui/AppModal.vue';
import UiIcon from './ui/UiIcon.vue';
import SegmentedTabs from './ui/SegmentedTabs.vue';
import { copyText } from './ui/clipboard';
import { formatBytes, uiLabel } from './ui/labels';

const props = withDefaults(
  defineProps<{
    visible: boolean;
    tab?: 'export' | 'import';
  }>(),
  { tab: 'export' },
);

const emit = defineEmits<{ (e: 'close'): void; (e: 'imported'): void }>();

const vault = useVaultStore();
const toast = useToastStore();

const activeTab = ref<'export' | 'import'>('export');
const exportBusy = ref(false);
const importBusy = ref(false);
const pickedName = ref('');
const password = ref('');
const backupText = ref('');
const error = ref('');
const info = ref('');
const lastPath = ref('');

const tabs = computed(() => [
  { key: 'export', label: t('launch.exportBackup') },
  { key: 'import', label: t('launch.importBackup') },
]);

const exportFileName = computed(() => {
  const d = new Date();
  const pad = (n: number): string => (n < 10 ? `0${n}` : String(n));
  return `cryhub-backup-${vault.spaceId}-${d.getFullYear()}${pad(d.getMonth() + 1)}${pad(d.getDate())}-${pad(d.getHours())}${pad(d.getMinutes())}.crybak`;
});

watch(
  () => props.visible,
  (open) => {
    if (!open) return;
    activeTab.value = props.tab;
    error.value = '';
    info.value = '';
    lastPath.value = '';
    password.value = '';
    backupText.value = '';
    pickedName.value = '';
  },
);

async function exportFile(): Promise<void> {
  if (exportBusy.value) return;
  exportBusy.value = true;
  error.value = '';
  try {
    const res = await vault.exportBackup(exportFileName.value);
    lastPath.value = res.path;
    info.value = uiLabel(
      `已导出备份（${formatBytes(res.sizeBytes)}）`,
      `Backup exported (${formatBytes(res.sizeBytes)})`,
    );
    toast.success(info.value);
  } catch (err) {
    const e = err as { code?: string; message?: string };
    error.value = e.message ?? t('error.INTERNAL');
    toast.pushError({ code: e.code ?? 'INTERNAL', message: error.value });
  } finally {
    exportBusy.value = false;
  }
}

async function copyBackupText(): Promise<void> {
  if (exportBusy.value) return;
  exportBusy.value = true;
  error.value = '';
  try {
    const text = await vault.exportBackupText();
    await copyText(text, true, uiLabel('备份文本已复制，请妥善保管', 'Backup text copied'));
  } catch (err) {
    const e = err as { code?: string; message?: string };
    error.value = e.message ?? t('error.INTERNAL');
    toast.pushError({ code: e.code ?? 'INTERNAL', message: error.value });
  } finally {
    exportBusy.value = false;
  }
}

async function pickBackupFile(): Promise<void> {
  try {
    const files = await getBridge().system.pickFiles();
    const file = files.find((f) => f.bytes && f.bytes.length > 0);
    if (!file || !file.bytes) return;
    const text = new TextDecoder('utf-8', { fatal: false }).decode(file.bytes).trim();
    if (!text) {
      error.value = uiLabel('所选文件不是有效的备份文本', 'Selected file is not a valid backup');
      return;
    }
    backupText.value = text;
    pickedName.value = file.name;
    error.value = '';
  } catch (err) {
    const e = err as { code?: string; message?: string };
    error.value = e.message ?? t('error.INTERNAL');
    toast.pushError({ code: e.code ?? 'INTERNAL', message: error.value });
  }
}

async function lockForImport(): Promise<void> {
  try {
    await vault.lock();
    error.value = '';
  } catch (err) {
    const e = err as { code?: string; message?: string };
    toast.pushError({ code: e.code ?? 'INTERNAL', message: e.message ?? t('error.INTERNAL') });
  }
}

async function doImport(): Promise<void> {
  if (importBusy.value) return;
  if (!password.value) {
    error.value = t('launch.importPassword');
    return;
  }
  const text = backupText.value.trim();
  if (!text) {
    error.value = uiLabel('请粘贴备份文本或选择备份文件', 'Paste backup text or choose a backup file');
    return;
  }
  if (vault.unlocked) {
    error.value = uiLabel('导入备份前请先锁定保险库', 'Lock the vault before importing');
    return;
  }
  importBusy.value = true;
  error.value = '';
  try {
    await vault.importBackupText(password.value, text);
    toast.success(t('launch.importSuccess'));
    password.value = '';
    backupText.value = '';
    pickedName.value = '';
    emit('imported');
    emit('close');
  } catch (err) {
    const e = err as { code?: string; message?: string };
    error.value = e.message ?? t('error.INTERNAL');
    toast.pushError({ code: e.code ?? 'INTERNAL', message: error.value });
  } finally {
    importBusy.value = false;
  }
}
</script>

<template>
  <AppModal :visible="visible" :title="t('launch.backup')" @close="emit('close')">
    <view class="sheet-stack">
      <SegmentedTabs v-model="activeTab" :items="tabs" small />

      <template v-if="activeTab === 'export'">
        <view v-if="!vault.unlocked" class="notice notice--warning">
          <view class="notice__icon"><UiIcon name="lock" :size="16" /></view>
          <text class="flex-1">{{ uiLabel('解锁后才能导出当前数据空间的加密备份。', 'Unlock the vault before exporting an encrypted backup.') }}</text>
        </view>
        <template v-else>
          <view class="muted-box">
            <text>{{ uiLabel('备份以主密钥加密，包含全部记录与文件块。', 'Encrypted with your master key; includes all records and file blobs.') }}</text>
          </view>
          <view class="sheet-actions">
            <view class="btn btn--primary" :class="{ 'btn--loading': exportBusy }" role="button" @tap="exportFile">
              <view v-if="exportBusy" class="spinner spinner--sm spinner--light" />
              <UiIcon v-else name="download" :size="18" />
              <text>{{ t('launch.exportBackup') }}</text>
            </view>
            <view class="btn btn--ghost" :class="{ 'btn--disabled': exportBusy }" role="button" @tap="copyBackupText">
              <UiIcon name="copy" :size="17" />
              <text>{{ uiLabel('复制备份文本', 'Copy backup text') }}</text>
            </view>
          </view>
          <view v-if="info" class="notice notice--success">
            <view class="notice__icon"><UiIcon name="check" :size="16" /></view>
            <text class="flex-1">{{ info }}</text>
          </view>
          <text v-if="lastPath" class="sheet-note mono selectable">{{ lastPath }}</text>
        </template>
      </template>

      <template v-else>
        <view v-if="vault.unlocked" class="notice notice--warning">
          <view class="notice__icon"><UiIcon name="lock" :size="16" /></view>
          <view class="flex-1">
            <text class="fs-compact">{{ uiLabel('导入会覆盖目标空间，请先锁定保险库。', 'Import overwrites the target space. Lock the vault first.') }}</text>
            <view class="mt-2">
              <view class="btn btn--sm btn--ghost" role="button" @tap="lockForImport">
                <UiIcon name="lock" :size="15" />
                <text>{{ uiLabel('锁定并继续', 'Lock & continue') }}</text>
              </view>
            </view>
          </view>
        </view>
        <template v-else>
          <view class="field">
            <text class="field-label">{{ t('launch.importPassword') }}</text>
            <view class="input-wrap">
              <input
                v-model="password"
                class="input-el"
                type="password"
                :placeholder="uiLabel('备份文件对应的密码', 'Password for the backup')"
              />
            </view>
          </view>
          <view class="field">
            <view class="flex items-center justify-between">
              <text class="field-label">{{ uiLabel('备份文本', 'Backup text') }}</text>
              <view class="icon-btn icon-btn--plain" role="button" :aria-label="uiLabel('选择备份文件', 'Choose backup file')" @tap="pickBackupFile">
                <UiIcon name="folder" :size="18" />
              </view>
            </view>
            <view class="field-input field-input--textarea">
              <textarea
                v-model="backupText"
                class="textarea-el"
                :maxlength="-1"
                :placeholder="uiLabel('粘贴备份文本，或选择 .crybak 文件', 'Paste backup text or choose a .crybak file')"
              />
            </view>
            <text v-if="pickedName" class="field-hint">{{ uiLabel('已选择文件：', 'Selected file: ') }}{{ pickedName }}</text>
          </view>
          <view class="sheet-actions">
            <view class="btn btn--primary btn--block" :class="{ 'btn--loading': importBusy }" role="button" @tap="doImport">
              <view v-if="importBusy" class="spinner spinner--sm spinner--light" />
              <UiIcon v-else name="upload" :size="18" />
              <text>{{ t('launch.importBackup') }}</text>
            </view>
          </view>
          <text class="sheet-note">
            {{ uiLabel('导入后空间保持锁定，请用备份密码解锁。', 'Space stays locked after import; unlock with the backup password.') }}
          </text>
        </template>
      </template>

      <text v-if="error" class="error-text">{{ error }}</text>
    </view>
  </AppModal>
</template>
