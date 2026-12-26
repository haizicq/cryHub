<script setup lang="ts">
import { computed, ref } from 'vue';
import { onLoad, onShow } from '@dcloudio/uni-app';
import '@/styles/index.css';
import type { GlobalAttachment, PersonalDir, PersonalFile } from '@/api';
import { t } from '@/i18n';
import { usePersonalStore, useToastStore, useVaultStore } from '@/stores';
import { classifyPreview } from '@/utils/preview';
import ActionSheet from '@/components/ui/ActionSheet.vue';
import AppModal from '@/components/ui/AppModal.vue';
import AppNav from '@/components/ui/AppNav.vue';
import ConfirmDialog from '@/components/ui/ConfirmDialog.vue';
import EmptyState from '@/components/ui/EmptyState.vue';
import TabBar from '@/components/ui/TabBar.vue';
import ToastHost from '@/components/ui/ToastHost.vue';
import UiIcon from '@/components/ui/UiIcon.vue';
import FailedBell from '@/components/FailedBell.vue';
import { navigateBackOr, useBackPress } from '@/components/ui/useBackPress';
import { useVaultGuard } from '@/components/ui/useVaultGuard';
import {
  fileKindIcon,
  formatBytes,
  formatDateTime,
  previewBlockedReason,
  uiLabel,
} from '@/components/ui/labels';
import AttachmentPickerSheet from '@/components/AttachmentPickerSheet.vue';
import FolderPickerSheet from '@/components/FolderPickerSheet.vue';

useVaultGuard();

const vault = useVaultStore();
const personal = usePersonalStore();
const toast = useToastStore();

const loaded = ref(false);
const refreshing = ref(false);
const scrollAnchor = ref('');
const newFolderVisible = ref(false);
const newFolderName = ref('');
const newFolderError = ref('');
const creatingFolder = ref(false);
const actionSheetVisible = ref(false);
const actionKind = ref<'dir' | 'file'>('file');
const actionTargetId = ref('');
const actionTargetName = ref('');
const actionPreviewable = ref(false);
const actionSize = ref(0);
const renameVisible = ref(false);
const renameKind = ref<'dir' | 'file'>('file');
const renameTargetId = ref('');
const renameValue = ref('');
const renameError = ref('');
const renaming = ref(false);
const moveVisible = ref(false);
const moveKind = ref<'dir' | 'file'>('file');
const moveTargetId = ref('');
const moveExcludeId = ref<string | null>(null);
const confirmVisible = ref(false);
const confirmKind = ref<'dir' | 'file'>('dir');
const confirmTarget = ref<PersonalDir | PersonalFile | null>(null);
const confirmBusy = ref(false);
const importSheetVisible = ref(false);

const currentDirId = computed(() => personal.currentDirId);
const currentDir = computed(
  () => personal.dirs.find((d) => d.id === currentDirId.value) ?? null,
);
const isRoot = computed(() => currentDirId.value === null);
const titleSub = computed(() => {
  const parts: string[] = [];
  if (currentDir.value) parts.push(currentDir.value.name);
  else parts.push(t('personal.root'));
  parts.push(`${personal.currentDirs.length} ${uiLabel('个文件夹', 'folders')}`);
  parts.push(`${personal.currentFiles.length} ${uiLabel('个文件', 'files')}`);
  return parts.join(' · ');
});

const actionItems = computed(() => {
  if (actionKind.value === 'dir') {
    return [
      { key: 'rename', label: t('personal.rename'), icon: 'edit' },
      { key: 'move', label: t('personal.move'), icon: 'folder' },
      { key: 'delete', label: t('personal.delete'), icon: 'trash', danger: true },
    ];
  }
  const items: Array<{ key: string; label: string; icon?: string; danger?: boolean; disabled?: boolean }> = [];
  items.push({
    key: 'preview',
    label: t('personal.preview'),
    icon: 'eye',
    disabled: !actionPreviewable.value,
  });
  items.push({ key: 'rename', label: t('personal.rename'), icon: 'edit' });
  items.push({ key: 'move', label: t('personal.move'), icon: 'folder' });
  items.push({ key: 'delete', label: t('personal.delete'), icon: 'trash', danger: true });
  return items;
});

const confirmMessage = computed(() => {
  const target = confirmTarget.value;
  if (!target) return '';
  if (confirmKind.value === 'dir') {
    const dir = target as PersonalDir;
    const hasChildren = dir.dirCount > 0 || dir.fileCount > 0;
    return (
      uiLabel(
        `确认删除文件夹「${dir.name}」？`,
        `Delete folder 「${dir.name}」?`,
      ) + (hasChildren ? ` ${t('personal.deleteRecursiveTip')}` : '')
    );
  }
  const file = target as PersonalFile;
  return uiLabel(`确认删除文件「${file.name}」？删除后无法恢复。`, `Delete file 「${file.name}」? This cannot be undone.`);
});

useBackPress(() => {
  if (importSheetVisible.value) {
    importSheetVisible.value = false;
    return true;
  }
  if (moveVisible.value) {
    moveVisible.value = false;
    return true;
  }
  if (renameVisible.value) {
    renameVisible.value = false;
    return true;
  }
  if (newFolderVisible.value) {
    newFolderVisible.value = false;
    return true;
  }
  if (confirmVisible.value) {
    confirmVisible.value = false;
    return true;
  }
  if (actionSheetVisible.value) {
    actionSheetVisible.value = false;
    return true;
  }
  navigateBackOr('/pages/chat/index');
  return true;
});

onLoad(async () => {
  const st = await vault.init().catch(() => null);
  if (!st || st.state !== 'unlocked') return;
  await reload(null);
  loaded.value = true;
});

onShow(() => {
  if (loaded.value && vault.state === 'unlocked') void reloadQuiet();
});

async function reload(dirId: string | null = personal.currentDirId): Promise<void> {
  try {
    personal.setCurrentDir(dirId);
    await personal.refresh(dirId);
  } catch (err) {
    const e = err as { code?: string; message?: string };
    toast.pushError({ code: e.code ?? 'INTERNAL', message: e.message ?? t('error.INTERNAL') });
  }
}

async function reloadQuiet(): Promise<void> {
  try {
    await personal.refresh(personal.currentDirId);
  } catch {
    // ignore
  }
}

async function onRefresherRefresh(): Promise<void> {
  if (refreshing.value) return;
  refreshing.value = true;
  try {
    await personal.refresh(personal.currentDirId);
  } catch (err) {
    const e = err as { code?: string; message?: string };
    toast.pushError({ code: e.code ?? 'INTERNAL', message: e.message ?? t('error.INTERNAL') });
  } finally {
    refreshing.value = false;
  }
}

function scrollTop(): void {
  scrollAnchor.value = '';
  setTimeout(() => {
    scrollAnchor.value = 'personal-top';
  }, 30);
}

async function enterDir(dir: PersonalDir): Promise<void> {
  personal.setCurrentDir(dir.id);
  scrollTop();
  try {
    await personal.loadFiles(dir.id);
  } catch (err) {
    const e = err as { code?: string; message?: string };
    toast.pushError({ code: e.code ?? 'INTERNAL', message: e.message ?? t('error.INTERNAL') });
  }
}

async function goDir(dirId: string | null): Promise<void> {
  personal.setCurrentDir(dirId);
  scrollTop();
  try {
    await personal.loadFiles(dirId);
  } catch (err) {
    const e = err as { code?: string; message?: string };
    toast.pushError({ code: e.code ?? 'INTERNAL', message: e.message ?? t('error.INTERNAL') });
  }
}

function openNewFolder(): void {
  newFolderName.value = '';
  newFolderError.value = '';
  newFolderVisible.value = true;
}

async function createFolder(): Promise<void> {
  if (creatingFolder.value) return;
  const name = newFolderName.value.trim();
  if (!name) {
    newFolderError.value = uiLabel('请输入文件夹名称', 'Enter a folder name');
    return;
  }
  creatingFolder.value = true;
  try {
    await personal.createDir(name, personal.currentDirId);
    toast.success(uiLabel('文件夹已创建', 'Folder created'));
    newFolderVisible.value = false;
  } catch (err) {
    const e = err as { code?: string; message?: string };
    newFolderError.value = e.message ?? t('error.INTERNAL');
    toast.pushError({ code: e.code ?? 'INTERNAL', message: newFolderError.value });
  } finally {
    creatingFolder.value = false;
  }
}

async function uploadFiles(): Promise<void> {
  try {
    const files = await personal.pickAndUpload(personal.currentDirId);
    if (files.length > 0) toast.success(`${t('personal.uploaded')} · ${files.length}`);
  } catch (err) {
    const e = err as { code?: string; message?: string };
    toast.pushError({ code: e.code ?? 'INTERNAL', message: e.message ?? t('error.INTERNAL') });
  }
}

async function onImportAttachment(att: GlobalAttachment): Promise<void> {
  try {
    await personal.importAttachment(att.id, personal.currentDirId);
    toast.success(uiLabel(`已转存「${att.file.name}」`, `Saved 「${att.file.name}」`));
  } catch (err) {
    const e = err as { code?: string; message?: string };
    toast.pushError({ code: e.code ?? 'INTERNAL', message: e.message ?? t('error.INTERNAL') });
  }
}

function openDirMenu(dir: PersonalDir): void {
  actionKind.value = 'dir';
  actionTargetId.value = dir.id;
  actionTargetName.value = dir.name;
  actionPreviewable.value = false;
  actionSheetVisible.value = true;
}

function openFileMenu(file: PersonalFile): void {
  actionKind.value = 'file';
  actionTargetId.value = file.id;
  actionTargetName.value = file.name;
  actionPreviewable.value = file.previewable;
  actionSize.value = file.size;
  actionSheetVisible.value = true;
}

function onActionSelect(key: string): void {
  const id = actionTargetId.value;
  const name = actionTargetName.value;
  if (!id) return;
  if (key === 'rename') {
    renameKind.value = actionKind.value;
    renameTargetId.value = id;
    renameValue.value = name;
    renameError.value = '';
    renameVisible.value = true;
  } else if (key === 'move') {
    moveKind.value = actionKind.value;
    moveTargetId.value = id;
    moveExcludeId.value = actionKind.value === 'dir' ? id : null;
    moveVisible.value = true;
  } else if (key === 'delete') {
    const item = actionKind.value === 'dir'
      ? personal.dirs.find((d) => d.id === id) ?? null
      : personal.currentFiles.find((f) => f.id === id) ?? null;
    if (!item) return;
    confirmKind.value = actionKind.value;
    confirmTarget.value = item;
    confirmVisible.value = true;
  } else if (key === 'preview') {
    const file = personal.currentFiles.find((f) => f.id === id);
    if (file) onPreviewFile(file);
  }
}

async function submitRename(): Promise<void> {
  if (renaming.value) return;
  const name = renameValue.value.trim();
  if (!name) {
    renameError.value = uiLabel('请输入名称', 'Enter a name');
    return;
  }
  renaming.value = true;
  try {
    if (renameKind.value === 'dir') await personal.renameDir(renameTargetId.value, name);
    else await personal.renameFile(renameTargetId.value, name);
    toast.success(uiLabel('已重命名', 'Renamed'));
    renameVisible.value = false;
  } catch (err) {
    const e = err as { code?: string; message?: string };
    renameError.value = e.message ?? t('error.INTERNAL');
    toast.pushError({ code: e.code ?? 'INTERNAL', message: renameError.value });
  } finally {
    renaming.value = false;
  }
}

async function onMoveSelect(dirId: string | null): Promise<void> {
  moveVisible.value = false;
  const id = moveTargetId.value;
  if (!id) return;
  try {
    if (moveKind.value === 'dir') await personal.moveDir(id, dirId);
    else await personal.moveFile(id, dirId);
    toast.success(uiLabel('已移动', 'Moved'));
    await reload(personal.currentDirId);
  } catch (err) {
    const e = err as { code?: string; message?: string };
    toast.pushError({ code: e.code ?? 'INTERNAL', message: e.message ?? t('error.INTERNAL') });
  }
}

async function confirmDelete(): Promise<void> {
  if (confirmBusy.value) return;
  const target = confirmTarget.value;
  if (!target) return;
  confirmBusy.value = true;
  try {
    if (confirmKind.value === 'dir') {
      const dir = target as PersonalDir;
      const recursive = dir.dirCount > 0 || dir.fileCount > 0;
      await personal.deleteDir(dir.id, recursive);
      toast.success(uiLabel('文件夹已删除', 'Folder deleted'));
    } else {
      await personal.deleteFile(target.id);
      toast.success(uiLabel('文件已删除', 'File deleted'));
    }
    confirmVisible.value = false;
    await reload(personal.currentDirId);
  } catch (err) {
    const e = err as { code?: string; message?: string };
    toast.pushError({ code: e.code ?? 'INTERNAL', message: e.message ?? t('error.INTERNAL') });
  } finally {
    confirmBusy.value = false;
  }
}

function dirSub(dir: PersonalDir): string {
  return `${dir.dirCount} ${uiLabel('个文件夹', 'folders')} · ${dir.fileCount} ${uiLabel('个文件', 'files')}`;
}

function fileKind(file: PersonalFile): string {
  return file.previewKind || classifyPreview(file.name, file.size).kind;
}

function fileBlocked(file: PersonalFile): string | null {
  return previewBlockedReason(file.previewable, fileKind(file), file.size);
}

function onPreviewFile(file: PersonalFile): void {
  if (!file.previewable) {
    toast.info(fileBlocked(file) ?? uiLabel('该格式暂不支持在线查看', 'Online preview is not supported for this format'));
    return;
  }
  uni.navigateTo({ url: `/pages/preview/index?source=personal&id=${file.id}` });
}

function onFileRowTap(file: PersonalFile): void {
  onPreviewFile(file);
}
</script>

<template>
  <view class="page">
    <AppNav :title="t('personal.title')" :show-back="false">
      <template #right>
        <FailedBell />
        <view class="icon-btn" role="button" :aria-label="t('common.refresh')" @tap="reload(personal.currentDirId)">
          <UiIcon name="refresh" :size="20" />
        </view>
      </template>
    </AppNav>

    <view class="personal-toolbar">
      <view class="toolbar-btn" role="button" :aria-label="t('personal.newFolder')" @tap="openNewFolder">
        <UiIcon name="folder-plus" :size="18" />
      </view>
      <view class="toolbar-btn" role="button" :aria-label="t('personal.upload')" @tap="uploadFiles">
        <UiIcon name="upload" :size="18" />
      </view>
      <view
        class="toolbar-btn toolbar-btn--ghost"
        role="button"
        :aria-label="uiLabel('从聊天附件转存', 'Save from chat attachments')"
        @tap="importSheetVisible = true"
      >
        <UiIcon name="inbox" :size="18" />
      </view>
    </view>

    <view class="crumbs">
      <view
        class="crumb"
        :class="{ 'crumb--current': isRoot }"
        role="button"
        @tap="goDir(null)"
      >
        <UiIcon name="inbox" :size="14" />
        <text>{{ t('personal.root') }}</text>
      </view>
      <template v-for="crumb in personal.breadcrumbs" :key="crumb.id">
        <text class="crumb-sep">/</text>
        <view
          class="crumb"
          :class="{ 'crumb--current': crumb.id === currentDirId }"
          role="button"
          @tap="goDir(crumb.id)"
        >
          <text>{{ crumb.name }}</text>
        </view>
      </template>
    </view>

    <scroll-view
      scroll-y
      class="page-body"
      :scroll-into-view="scrollAnchor"
      refresher-enabled
      :refresher-triggered="refreshing"
      @refresherrefresh="onRefresherRefresh"
    >
      <view class="page-content">
        <view id="personal-top" />
        <view class="flex items-center justify-between mb-3">
          <text class="fs-compact muted">{{ titleSub }}</text>
          <view v-if="!isRoot" class="icon-btn icon-btn--plain" role="button" :aria-label="uiLabel('上一级', 'Parent')" @tap="goDir(currentDir?.parentId ?? null)">
            <UiIcon name="back" :size="18" />
          </view>
        </view>

        <view v-if="personal.loading && personal.currentFiles.length === 0 && personal.currentDirs.length === 0" class="flex items-center justify-center gap-2 py-3" style="padding: 28px 0">
          <view class="spinner" />
          <text class="muted fs-compact">{{ t('common.loading') }}</text>
        </view>

        <template v-else>
          <view v-if="personal.currentDirs.length > 0" class="personal-section">
            <text class="section-title">{{ uiLabel('文件夹', 'Folders') }}</text>
            <view
              v-for="dir in personal.currentDirs"
              :key="dir.id"
              class="dir-row"
              @tap="enterDir(dir)"
            >
              <view class="dir-row__icon">
                <UiIcon name="folder" :size="20" />
              </view>
              <view class="dir-row__main">
                <text class="dir-row__name">{{ dir.name }}</text>
                <text class="dir-row__sub">{{ dirSub(dir) }}</text>
              </view>
              <view class="icon-btn icon-btn--plain" role="button" :aria-label="t('common.more')" @tap.stop="openDirMenu(dir)">
                <UiIcon name="more" :size="19" />
              </view>
            </view>
          </view>

          <view v-if="personal.currentFiles.length > 0" class="personal-section">
            <text class="section-title">{{ uiLabel('文件', 'Files') }}</text>
            <view
              v-for="file in personal.currentFiles"
              :key="file.id"
              class="file-row"
              @tap="onFileRowTap(file)"
            >
              <view class="file-icon" :class="`file-icon--${fileKind(file)}`">
                <UiIcon :name="fileKindIcon(fileKind(file))" :size="20" />
              </view>
              <view class="file-row__main">
                <text class="file-row__name">{{ file.name }}</text>
                <text class="file-row__sub">{{ formatBytes(file.size) }} · {{ formatDateTime(file.updatedAt || file.createdAt) }}</text>
              </view>
              <view
                class="file-row__flag"
                :class="{ 'file-row__flag--blocked': !file.previewable }"
                :aria-label="file.previewable ? uiLabel('可在线预览', 'Preview available') : (fileBlocked(file) ?? uiLabel('不支持在线预览', 'Preview unavailable'))"
              >
                <UiIcon :name="file.previewable ? 'eye' : 'eye-off'" :size="16" />
              </view>
              <view class="icon-btn icon-btn--plain" role="button" :aria-label="t('common.more')" @tap.stop="openFileMenu(file)">
                <UiIcon name="more" :size="19" />
              </view>
            </view>
          </view>

          <EmptyState
            v-if="personal.currentDirs.length === 0 && personal.currentFiles.length === 0"
            icon="folder"
            :title="t('personal.empty')"
            :description="uiLabel('上传或从聊天转存，仅本机可解密', 'Upload or save from chat; decryptable only on this device')"
          >
            <view class="flex gap-2">
              <view class="btn btn--primary btn--sm" role="button" @tap="uploadFiles">
                <UiIcon name="upload" :size="15" />
                <text>{{ t('personal.upload') }}</text>
              </view>
              <view class="btn btn--ghost btn--sm" role="button" @tap="importSheetVisible = true">
                <UiIcon name="message" :size="15" />
                <text>{{ uiLabel('从聊天转存', 'From chat') }}</text>
              </view>
            </view>
          </EmptyState>

          <view v-if="personal.uploading" class="notice mt-3">
            <view class="spinner spinner--sm" />
            <text class="flex-1 fs-compact">{{ uiLabel('正在加密上传…', 'Uploading…') }}</text>
          </view>
        </template>
      </view>
    </scroll-view>

    <TabBar active="personal" />

    <!-- 新建文件夹 -->
    <AppModal :visible="newFolderVisible" :title="t('personal.newFolder')" @close="newFolderVisible = false">
      <view class="sheet-stack">
        <view class="field">
          <text class="field-label">{{ t('personal.folderName') }}</text>
          <view class="input-wrap">
            <input
              v-model="newFolderName"
              class="input-el"
              type="text"
              :maxlength="64"
              :placeholder="uiLabel('例如：项目资料', 'e.g. Project files')"
              @confirm="createFolder"
            />
          </view>
          <text class="field-hint">{{ isRoot ? uiLabel('创建在根目录', 'Created in root') : uiLabel(`创建在「${currentDir?.name ?? ''}」`, `Created in 「${currentDir?.name ?? ''}」`) }}</text>
        </view>
        <text v-if="newFolderError" class="error-text">{{ newFolderError }}</text>
      </view>
      <template #footer>
        <view class="btn btn--ghost" role="button" @tap="newFolderVisible = false">{{ t('common.cancel') }}</view>
        <view class="btn btn--primary" :class="{ 'btn--loading': creatingFolder }" role="button" @tap="createFolder">
          <view v-if="creatingFolder" class="spinner spinner--sm spinner--light" />
          <UiIcon v-else name="plus" :size="17" />
          <text>{{ uiLabel('创建', 'Create') }}</text>
        </view>
      </template>
    </AppModal>

    <!-- 重命名 -->
    <AppModal :visible="renameVisible" :title="t('personal.rename')" @close="renameVisible = false">
      <view class="sheet-stack">
        <view class="field">
          <text class="field-label">{{ renameKind === 'dir' ? t('personal.folderName') : uiLabel('文件名', 'File name') }}</text>
          <view class="input-wrap">
            <input v-model="renameValue" class="input-el" type="text" :maxlength="80" @confirm="submitRename" />
          </view>
        </view>
        <text v-if="renameError" class="error-text">{{ renameError }}</text>
      </view>
      <template #footer>
        <view class="btn btn--ghost" role="button" @tap="renameVisible = false">{{ t('common.cancel') }}</view>
        <view class="btn btn--primary" :class="{ 'btn--loading': renaming }" role="button" @tap="submitRename">
          <view v-if="renaming" class="spinner spinner--sm spinner--light" />
          <UiIcon v-else name="check" :size="17" />
          <text>{{ t('common.save') }}</text>
        </view>
      </template>
    </AppModal>

    <ActionSheet
      :visible="actionSheetVisible"
      :title="actionTargetName"
      :actions="actionItems"
      @select="onActionSelect"
      @close="actionSheetVisible = false"
    />
    <FolderPickerSheet
      :visible="moveVisible"
      :title="t('personal.move')"
      :exclude-id="moveExcludeId"
      @select="onMoveSelect"
      @close="moveVisible = false"
    />
    <AttachmentPickerSheet
      :visible="importSheetVisible"
      @select="onImportAttachment"
      @close="importSheetVisible = false"
    />
    <ConfirmDialog
      :visible="confirmVisible"
      :title="t('personal.delete')"
      :message="confirmMessage"
      :confirm-text="t('personal.delete')"
      danger
      :busy="confirmBusy"
      @confirm="confirmDelete"
      @cancel="confirmVisible = false"
    />
    <ToastHost />
  </view>
</template>

<style scoped>
.personal-toolbar .toolbar-btn {
  flex: 1;
  min-width: 44px;
  justify-content: center;
}

.file-row__flag {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 28px;
  height: 28px;
  border-radius: 8px;
  background: var(--accent-soft);
  color: var(--accent);
  flex-shrink: 0;
}

.file-row__flag--blocked {
  background: var(--bg-input);
  color: var(--text-muted);
}
</style>
