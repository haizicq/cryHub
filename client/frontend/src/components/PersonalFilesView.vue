<script setup lang="ts">
/**
 * 个人文件加密管理视图（2.5 / 需求 1）：
 * 左侧多级目录树（新建/重命名/移动/删除）+ 右侧当前目录文件列表（上传/预览/重命名/移动/删除）。
 * 组件只发契约事件（由 App 直连 session action），不直接调用 bridge、不改共享状态。
 * 目录/文件内容在本地密文存储，预览仅内存读取，不写临时文件。
 */
import {
  ChevronDown,
  ChevronRight,
  CircleAlert,
  Eye,
  FileArchive,
  FileImage,
  FileText,
  Folder,
  FolderInput,
  FolderLock,
  FolderOpen,
  FolderPlus,
  LoaderCircle,
  Lock,
  Pencil,
  Trash2,
  Upload,
  X,
} from 'lucide-vue-next';
import { computed, ref, watch } from 'vue';
import type { Component } from 'vue';

import type { AppError, PersonalDir, PersonalFile } from '@/bridge/types';
import { t } from '@/i18n';
import { askConfirm } from '@/state/session';
import { useDialogFocus } from '@/utils/dialog';
import { formatBytes, formatListTime } from '@/utils/format';

import EmptyState from './EmptyState.vue';
import IconButton from './IconButton.vue';

const props = defineProps<{
  dirs: PersonalDir[];
  files: PersonalFile[];
  currentDirId: string | null;
  loading: boolean;
  busy: boolean;
  error: AppError | null;
}>();

const emit = defineEmits<{
  selectDir: [dirId: string | null];
  createDir: [name: string];
  renameDir: [dirId: string, name: string];
  moveDir: [dirId: string, parentId: string | null];
  deleteDir: [dirId: string, recursive: boolean];
  upload: [dirId: string | null];
  renameFile: [fileId: string, name: string];
  moveFile: [fileId: string, dirId: string | null];
  deleteFile: [fileId: string];
  previewFile: [fileId: string];
  cleanupCache: [];
}>();

/* ------------------------------------------------------------------ */
/* 目录树                                                              */
/* ------------------------------------------------------------------ */

interface TreeNode {
  dir: PersonalDir;
  depth: number;
  hasChildren: boolean;
}

const childrenMap = computed<Map<string | null, PersonalDir[]>>(() => {
  const map = new Map<string | null, PersonalDir[]>();
  const ids = new Set(props.dirs.map((dir) => dir.id));
  for (const dir of props.dirs) {
    const parent = dir.parentId !== null && ids.has(dir.parentId) ? dir.parentId : null;
    const list = map.get(parent) ?? [];
    list.push(dir);
    map.set(parent, list);
  }
  for (const list of map.values()) {
    list.sort((a, b) => a.name.localeCompare(b.name, 'zh-Hans-CN'));
  }
  return map;
});

/** 折叠态（默认全部展开，首次进入即可看到完整多级目录）。 */
const collapsed = ref<Set<string>>(new Set());

function isExpanded(dirId: string): boolean {
  return !collapsed.value.has(dirId);
}

function toggleCollapse(dirId: string): void {
  const next = new Set(collapsed.value);
  if (next.has(dirId)) next.delete(dirId);
  else next.add(dirId);
  collapsed.value = next;
}

const treeNodes = computed<TreeNode[]>(() => {
  const out: TreeNode[] = [];
  const walk = (parent: string | null, depth: number): void => {
    for (const dir of childrenMap.value.get(parent) ?? []) {
      const children = childrenMap.value.get(dir.id) ?? [];
      out.push({ dir, depth, hasChildren: children.length > 0 });
      if (children.length > 0 && isExpanded(dir.id)) walk(dir.id, depth + 1);
    }
  };
  walk(null, 0);
  return out;
});

const currentDir = computed<PersonalDir | null>(
  () => props.dirs.find((dir) => dir.id === props.currentDirId) ?? null,
);

const breadcrumb = computed<PersonalDir[]>(() => {
  const path: PersonalDir[] = [];
  let cursor: string | null = props.currentDirId;
  let guard = 0;
  while (cursor !== null && guard < 1000) {
    const dir = props.dirs.find((item) => item.id === cursor);
    if (!dir) break;
    path.unshift(dir);
    cursor = dir.parentId;
    guard += 1;
  }
  return path;
});

/** 进入某目录时自动展开其全部祖先，避免选中项藏在折叠节点里。 */
watch(
  () => props.currentDirId,
  (id) => {
    if (id === null) return;
    const next = new Set(collapsed.value);
    let changed = false;
    let cursor: string | null = id;
    let guard = 0;
    while (cursor !== null && guard < 1000) {
      if (next.delete(cursor)) changed = true;
      cursor = props.dirs.find((dir) => dir.id === cursor)?.parentId ?? null;
      guard += 1;
    }
    if (changed) collapsed.value = next;
  },
);

function dirCountText(dir: PersonalDir): string {
  const total = dir.fileCount + dir.dirCount;
  return total > 0 ? String(total) : '';
}

function collectSubtree(rootId: string): Set<string> {
  const set = new Set<string>([rootId]);
  const queue: string[] = [rootId];
  while (queue.length > 0) {
    const current = queue.shift() as string;
    for (const dir of props.dirs) {
      if (dir.parentId === current && !set.has(dir.id)) {
        set.add(dir.id);
        queue.push(dir.id);
      }
    }
  }
  return set;
}

/* ------------------------------------------------------------------ */
/* 文件列表展示                                                        */
/* ------------------------------------------------------------------ */

function fileIcon(file: PersonalFile): Component {
  if (file.previewKind === 'image' || /\.(png|jpe?g|gif|bmp|webp|svg)$/i.test(file.name)) {
    return FileImage;
  }
  if (/\.(zip|7z|rar|tar|gz)$/i.test(file.name)) return FileArchive;
  return FileText;
}

function sourceLabel(file: PersonalFile): string {
  return file.sourceKind === 'attachment' ? t('转存') : t('上传');
}

function canPreviewFile(file: PersonalFile): boolean {
  return file.previewable && file.previewKind !== 'unsupported';
}

function previewBlockedNote(file: PersonalFile): string {
  return canPreviewFile(file)
    ? t('预览文件')
    : t('该文件类型不支持内联预览，请用本地软件打开');
}

function countText(count: number): string {
  return t('{count} 个文件', { count });
}

/* ------------------------------------------------------------------ */
/* 新建 / 重命名 / 移动 弹窗                                            */
/* ------------------------------------------------------------------ */

type DialogKind = 'createDir' | 'renameDir' | 'renameFile' | 'moveDir' | 'moveFile';

interface EditorDialog {
  kind: DialogKind;
  id: string;
  title: string;
  label: string;
  parentLabel: string;
}

const dialog = ref<EditorDialog | null>(null);
const nameInput = ref('');
const nameError = ref('');
const moveTarget = ref<string | null>(null);
const dialogEl = ref<HTMLElement | null>(null);
const nameField = ref<HTMLInputElement | null>(null);
const { onTab } = useDialogFocus(() => dialog.value !== null, dialogEl, nameField);

const isMoveDialog = computed<boolean>(
  () => dialog.value?.kind === 'moveDir' || dialog.value?.kind === 'moveFile',
);

const moveTargets = computed<TreeNode[]>(() => {
  const current = dialog.value;
  if (!current || !isMoveDialog.value) return [];
  const excluded = current.kind === 'moveDir' ? collectSubtree(current.id) : new Set<string>();
  const out: TreeNode[] = [];
  const walk = (parent: string | null, depth: number): void => {
    for (const dir of childrenMap.value.get(parent) ?? []) {
      if (excluded.has(dir.id)) continue;
      const children = (childrenMap.value.get(dir.id) ?? []).filter((item) => !excluded.has(item.id));
      out.push({ dir, depth, hasChildren: children.length > 0 });
      walk(dir.id, depth + 1);
    }
  };
  walk(null, 0);
  return out;
});

function parentName(parentId: string | null): string {
  if (parentId === null) return t('根目录');
  return props.dirs.find((dir) => dir.id === parentId)?.name ?? t('根目录');
}

function resetDialogFields(): void {
  nameError.value = '';
  moveTarget.value = null;
}

function openCreateDir(): void {
  if (props.busy) return;
  resetDialogFields();
  nameInput.value = '';
  dialog.value = {
    kind: 'createDir',
    id: '',
    title: t('新建目录'),
    label: t('目录名称'),
    parentLabel: currentDir.value?.name ?? t('根目录'),
  };
}

function openRenameDir(dir: PersonalDir): void {
  if (props.busy) return;
  resetDialogFields();
  nameInput.value = dir.name;
  dialog.value = {
    kind: 'renameDir',
    id: dir.id,
    title: t('重命名目录'),
    label: t('目录名称'),
    parentLabel: parentName(dir.parentId),
  };
}

function openMoveDir(dir: PersonalDir): void {
  if (props.busy) return;
  resetDialogFields();
  nameInput.value = '';
  moveTarget.value = dir.parentId;
  dialog.value = {
    kind: 'moveDir',
    id: dir.id,
    title: t('移动到'),
    label: t('父目录'),
    parentLabel: dir.name,
  };
}

function openRenameFile(file: PersonalFile): void {
  if (props.busy) return;
  resetDialogFields();
  nameInput.value = file.name;
  dialog.value = {
    kind: 'renameFile',
    id: file.id,
    title: t('重命名文件'),
    label: t('文件名称'),
    parentLabel: currentDir.value?.name ?? t('根目录'),
  };
}

function openMoveFile(file: PersonalFile): void {
  if (props.busy) return;
  resetDialogFields();
  nameInput.value = '';
  moveTarget.value = props.currentDirId;
  dialog.value = {
    kind: 'moveFile',
    id: file.id,
    title: t('移动到'),
    label: t('目录'),
    parentLabel: file.name,
  };
}

function closeDialog(): void {
  if (props.busy) return;
  dialog.value = null;
  resetDialogFields();
}

/** 与后端校验对齐：trim 后 1..120 字符，禁 / \ . .. 与控制字符。 */
function validateName(raw: string): string {
  const name = raw.trim();
  if (name === '') return t('名称不能为空');
  if (name.length > 120) return t('名称过长（最多 120 个字符）');
  if (name === '.' || name === '..' || /[\\/]/.test(name)) {
    return t('名称不能包含 / \\ 或为 . / ..');
  }
  if (/[\u0000-\u001f\u007f]/.test(name)) return t('名称不能包含控制字符');
  return '';
}

function duplicateNameError(name: string): string {
  const current = dialog.value;
  if (!current) return '';
  const lower = name.toLowerCase();
  if (current.kind === 'createDir') {
    const exists = props.dirs.some(
      (dir) => dir.parentId === props.currentDirId && dir.name.toLowerCase() === lower,
    );
    return exists ? t('同级目录名称已存在') : '';
  }
  if (current.kind === 'renameDir') {
    const dir = props.dirs.find((item) => item.id === current.id);
    if (!dir) return '';
    const exists = props.dirs.some(
      (item) =>
        item.id !== dir.id &&
        item.parentId === dir.parentId &&
        item.name.toLowerCase() === lower,
    );
    return exists ? t('同级目录名称已存在') : '';
  }
  if (current.kind === 'renameFile') {
    const exists = props.files.some(
      (item) => item.id !== current.id && item.name.toLowerCase() === lower,
    );
    return exists ? t('名称已存在') : '';
  }
  return '';
}

function submitName(): void {
  const current = dialog.value;
  if (!current || props.busy || isMoveDialog.value) return;
  const name = nameInput.value.trim();
  const invalid = validateName(name) || duplicateNameError(name);
  if (invalid !== '') {
    nameError.value = invalid;
    return;
  }
  if (current.kind === 'createDir') emit('createDir', name);
  else if (current.kind === 'renameDir') emit('renameDir', current.id, name);
  else emit('renameFile', current.id, name);
  dialog.value = null;
  resetDialogFields();
}

function submitMove(): void {
  const current = dialog.value;
  if (!current || props.busy || !isMoveDialog.value) return;
  const target = moveTarget.value;
  if (current.kind === 'moveDir') emit('moveDir', current.id, target);
  else emit('moveFile', current.id, target);
  dialog.value = null;
  resetDialogFields();
}

/* ------------------------------------------------------------------ */
/* 删除 / 上传 / 预览                                                   */
/* ------------------------------------------------------------------ */

function requestDeleteDir(dir: PersonalDir): void {
  if (props.busy) return;
  const nonEmpty =
    dir.dirCount > 0 || dir.fileCount > 0 || props.dirs.some((item) => item.parentId === dir.id);
  if (nonEmpty) {
    askConfirm({
      title: t('删除目录'),
      body: t('目录非空，是否递归删除？'),
      confirmLabel: t('删除'),
      danger: true,
      run: () => {
        emit('deleteDir', dir.id, true);
      },
    });
    return;
  }
  askConfirm({
    title: t('删除目录'),
    body: t('确定删除「{name}」？', { name: dir.name }),
    confirmLabel: t('删除'),
    danger: true,
    run: () => {
      emit('deleteDir', dir.id, false);
    },
  });
}

function requestDeleteFile(file: PersonalFile): void {
  if (props.busy) return;
  askConfirm({
    title: t('删除文件'),
    body: t('确定删除「{name}」？', { name: file.name }),
    confirmLabel: t('删除'),
    danger: true,
    run: () => {
      emit('deleteFile', file.id);
    },
  });
}

function requestUpload(): void {
  if (props.busy) return;
  emit('upload', props.currentDirId);
}

function requestPreview(file: PersonalFile): void {
  if (props.busy || !canPreviewFile(file)) return;
  emit('previewFile', file.id);
}
</script>

<template>
  <section class="personal" :aria-label="t('个人文件')">
    <header class="head">
      <div class="head-text">
        <h1 class="title">
          <FolderLock class="title-glyph" aria-hidden="true" />
          {{ t('个人文件') }}
        </h1>
        <p class="subtitle">
          <span class="enc-badge">
            <Lock class="enc-glyph" aria-hidden="true" />
            {{ t('文件已加密存储') }}
          </span>
          <span class="hint-note">{{ t('仅内存预览，不写临时文件') }}</span>
        </p>
      </div>
      <div class="head-actions">
        <button type="button" class="btn" :disabled="busy" @click="emit('cleanupCache')">
          <Trash2 class="btn-glyph" aria-hidden="true" />
          {{ t('清理缓存') }}
        </button>
        <button type="button" class="btn" :disabled="busy" @click="openCreateDir">
          <FolderPlus class="btn-glyph" aria-hidden="true" />
          {{ t('新建目录') }}
        </button>
        <button type="button" class="btn accent" :disabled="busy" @click="requestUpload">
          <LoaderCircle v-if="busy" class="btn-glyph spin" aria-hidden="true" />
          <Upload v-else class="btn-glyph" aria-hidden="true" />
          {{ t('上传文件') }}
        </button>
      </div>
    </header>

    <p v-if="error" class="error-banner" role="alert">
      <CircleAlert class="error-glyph" aria-hidden="true" />
      <span>{{ error.message }}</span>
    </p>

    <div class="layout">
      <!-- 目录树 -->
      <aside class="tree-pane" :aria-label="t('目录')">
        <div class="pane-head">
          <span class="pane-title">{{ t('目录') }}</span>
          <LoaderCircle v-if="loading || busy" class="pane-spin spin" :aria-label="t('加载中')" />
        </div>

        <nav class="tree-scroll" :aria-label="t('目录树')">
          <ul class="tree">
            <li>
              <button
                type="button"
                class="node-main root"
                :class="{ on: currentDirId === null }"
                :aria-current="currentDirId === null ? 'true' : undefined"
                @click="emit('selectDir', null)"
              >
                <FolderOpen class="node-glyph" aria-hidden="true" />
                <span class="node-name">{{ t('根目录') }}</span>
              </button>
            </li>
            <li v-for="node in treeNodes" :key="node.dir.id">
              <div class="node-row" :class="{ on: currentDirId === node.dir.id }">
                <button
                  v-if="node.hasChildren"
                  type="button"
                  class="chev"
                  :aria-label="isExpanded(node.dir.id) ? t('收起') : t('展开')"
                  :aria-expanded="isExpanded(node.dir.id)"
                  @click="toggleCollapse(node.dir.id)"
                >
                  <ChevronDown v-if="isExpanded(node.dir.id)" class="chev-glyph" aria-hidden="true" />
                  <ChevronRight v-else class="chev-glyph" aria-hidden="true" />
                </button>
                <span v-else class="chev-spacer" aria-hidden="true" />

                <button
                  type="button"
                  class="node-main"
                  :style="{ paddingLeft: `${node.depth * 16}px` }"
                  :aria-current="currentDirId === node.dir.id ? 'true' : undefined"
                  @click="emit('selectDir', node.dir.id)"
                >
                  <Folder
                    v-if="currentDirId !== node.dir.id"
                    class="node-glyph"
                    aria-hidden="true"
                  />
                  <FolderOpen v-else class="node-glyph" aria-hidden="true" />
                  <span class="node-name" :title="node.dir.name">{{ node.dir.name }}</span>
                  <span v-if="dirCountText(node.dir) !== ''" class="node-count">
                    {{ dirCountText(node.dir) }}
                  </span>
                </button>

                <span class="node-actions">
                  <IconButton
                    :label="t('重命名目录')"
                    :tip="t('重命名')"
                    :disabled="busy"
                    @click="openRenameDir(node.dir)"
                  >
                    <Pencil />
                  </IconButton>
                  <IconButton
                    :label="t('移动到')"
                    :tip="t('移动到')"
                    :disabled="busy"
                    @click="openMoveDir(node.dir)"
                  >
                    <FolderInput />
                  </IconButton>
                  <IconButton
                    :label="t('删除目录')"
                    :tip="t('删除')"
                    tone="danger"
                    :disabled="busy"
                    @click="requestDeleteDir(node.dir)"
                  >
                    <Trash2 />
                  </IconButton>
                </span>
              </div>
            </li>
          </ul>

          <p v-if="dirs.length === 0 && !loading" class="tree-empty">{{ t('个人文件为空') }}</p>
        </nav>
      </aside>

      <!-- 文件列表 -->
      <section class="files-pane" :aria-label="t('文件')">
        <div class="files-head">
          <nav class="crumbs" :aria-label="t('当前目录')">
            <button
              type="button"
              class="crumb"
              :class="{ on: currentDirId === null }"
              @click="emit('selectDir', null)"
            >
              {{ t('根目录') }}
            </button>
            <template v-for="dir in breadcrumb" :key="dir.id">
              <ChevronRight class="crumb-sep" aria-hidden="true" />
              <button
                type="button"
                class="crumb"
                :class="{ on: dir.id === currentDirId }"
                @click="emit('selectDir', dir.id)"
              >
                {{ dir.name }}
              </button>
            </template>
          </nav>
          <span class="file-count">{{ countText(files.length) }}</span>
        </div>

        <div class="files-body">
          <div v-if="loading && files.length === 0" class="state">
            <LoaderCircle class="state-glyph spin" :aria-label="t('加载中')" />
            <p class="state-text">{{ t('正在加载…') }}</p>
          </div>

          <EmptyState v-else-if="files.length === 0" :text="t('个人文件为空')" :icon="FolderOpen" />

          <ul v-else class="file-list">
            <li v-for="file in files" :key="file.id" class="file-row">
              <span class="file-icon" aria-hidden="true">
                <component :is="fileIcon(file)" class="file-glyph" />
              </span>

              <button
                type="button"
                class="file-main"
                :disabled="!canPreviewFile(file) || busy"
                :aria-label="previewBlockedNote(file)"
                :title="previewBlockedNote(file)"
                @click="requestPreview(file)"
              >
                <span class="file-name-line">
                  <Lock class="enc-glyph encrypted" aria-hidden="true" />
                  <span class="file-name" :title="file.name">{{ file.name }}</span>
                </span>
                <span class="file-meta">
                  <span>{{ formatBytes(file.size) }}</span>
                  <span aria-hidden="true">·</span>
                  <span>{{ sourceLabel(file) }}</span>
                  <span aria-hidden="true">·</span>
                  <span>{{ formatListTime(file.updatedAt) }}</span>
                </span>
              </button>

              <span class="file-actions">
                <IconButton
                  :label="previewBlockedNote(file)"
                  :tip="t('预览')"
                  :disabled="busy || !canPreviewFile(file)"
                  @click="requestPreview(file)"
                >
                  <Eye />
                </IconButton>
                <IconButton
                  :label="t('重命名文件')"
                  :tip="t('重命名')"
                  :disabled="busy"
                  @click="openRenameFile(file)"
                >
                  <Pencil />
                </IconButton>
                <IconButton
                  :label="t('移动到')"
                  :tip="t('移动到')"
                  :disabled="busy"
                  @click="openMoveFile(file)"
                >
                  <FolderInput />
                </IconButton>
                <IconButton
                  :label="t('删除文件')"
                  :tip="t('删除')"
                  tone="danger"
                  :disabled="busy"
                  @click="requestDeleteFile(file)"
                >
                  <Trash2 />
                </IconButton>
              </span>
            </li>
          </ul>
        </div>
      </section>
    </div>

    <!-- 新建 / 重命名 / 移动 弹窗 -->
    <div v-if="dialog" class="overlay" @click.self="closeDialog">
      <div
        ref="dialogEl"
        class="dialog"
        role="dialog"
        aria-modal="true"
        :aria-label="dialog.title"
        tabindex="-1"
        @keydown.esc.prevent="closeDialog"
        @keydown.tab="onTab"
      >
        <header class="dialog-head">
          <h2 class="dialog-title">{{ dialog.title }}</h2>
          <IconButton
            :label="t('关闭')"
            :tip="t('关闭')"
            :disabled="busy"
            @click="closeDialog"
          >
            <X />
          </IconButton>
        </header>

        <form v-if="!isMoveDialog" class="dialog-body" @submit.prevent="submitName">
          <p class="dialog-context">{{ dialog.label }} · {{ dialog.parentLabel }}</p>
          <label class="field">
            <span class="field-label">{{ dialog.label }}</span>
            <input
              ref="nameField"
              v-model="nameInput"
              class="input"
              type="text"
              maxlength="120"
              autocomplete="off"
              spellcheck="false"
              :aria-invalid="nameError !== ''"
              :placeholder="dialog.label"
            />
          </label>
          <p v-if="nameError" class="form-error" role="alert">{{ nameError }}</p>
          <div class="dialog-actions">
            <button type="button" class="btn" :disabled="busy" @click="closeDialog">
              {{ t('取消') }}
            </button>
            <button type="submit" class="btn accent" :disabled="busy">
              <LoaderCircle v-if="busy" class="btn-glyph spin" aria-hidden="true" />
              {{ t('确定') }}
            </button>
          </div>
        </form>

        <form v-else class="dialog-body" @submit.prevent="submitMove">
          <p class="dialog-context">{{ t('移动到') }} · {{ dialog.parentLabel }}</p>
          <ul class="target-list" role="listbox" :aria-label="t('移动到')">
            <li>
              <button
                type="button"
                class="target"
                :class="{ on: moveTarget === null }"
                role="option"
                :aria-selected="moveTarget === null"
                @click="moveTarget = null"
              >
                <FolderOpen class="target-glyph" aria-hidden="true" />
                <span class="target-name">{{ t('根目录') }}</span>
              </button>
            </li>
            <li v-for="node in moveTargets" :key="node.dir.id">
              <button
                type="button"
                class="target"
                :class="{ on: moveTarget === node.dir.id }"
                :style="{ paddingLeft: `${10 + node.depth * 16}px` }"
                role="option"
                :aria-selected="moveTarget === node.dir.id"
                @click="moveTarget = node.dir.id"
              >
                <Folder class="target-glyph" aria-hidden="true" />
                <span class="target-name">{{ node.dir.name }}</span>
              </button>
            </li>
          </ul>
          <div class="dialog-actions">
            <button type="button" class="btn" :disabled="busy" @click="closeDialog">
              {{ t('取消') }}
            </button>
            <button type="submit" class="btn accent" :disabled="busy">
              <LoaderCircle v-if="busy" class="btn-glyph spin" aria-hidden="true" />
              {{ t('确定') }}
            </button>
          </div>
        </form>
      </div>
    </div>
  </section>
</template>

<style scoped>
.personal {
  display: flex;
  flex-direction: column;
  flex: 1;
  min-width: 0;
  min-height: 0;
}

.head {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  flex-wrap: wrap;
  gap: var(--space-3);
  padding: 18px 24px 10px;
}

.title {
  display: flex;
  align-items: center;
  gap: 8px;
  font-size: var(--fs-title);
  font-weight: 650;
}

.title-glyph {
  width: 18px;
  height: 18px;
  stroke-width: var(--icon-stroke);
  color: var(--accent);
}

.subtitle {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: var(--space-2);
  margin-top: 6px;
  color: var(--text-muted);
  font-size: var(--fs-compact);
}

.enc-badge {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  height: 22px;
  padding: 0 8px;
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
  flex: 0 0 auto;
}

.enc-glyph.encrypted {
  color: var(--success);
}

.hint-note {
  font-size: var(--fs-badge);
}

.head-actions {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  flex-wrap: wrap;
}

.btn {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  height: 32px;
  padding: 0 12px;
  border-radius: var(--radius-control);
  border: 1px solid var(--surface-border);
  background: var(--surface-3);
  color: var(--text-primary);
  font-size: var(--fs-compact);
  white-space: nowrap;
  transition: border-color var(--dur-fast) var(--ease-out), background var(--dur-fast) var(--ease-out);
}

.btn:hover:not(:disabled) {
  border-color: var(--border-strong);
  background: var(--hover);
}

.btn:disabled {
  opacity: 0.5;
  cursor: not-allowed;
}

.btn.accent {
  border-color: transparent;
  background: var(--accent);
  color: var(--on-accent);
  font-weight: 600;
}

.btn.accent:hover:not(:disabled) {
  background: var(--accent-strong);
  border-color: transparent;
}

.btn-glyph {
  width: 13px;
  height: 13px;
  stroke-width: 2;
}

.error-banner {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  margin: 0 24px 8px;
  padding: 8px 12px;
  border-radius: var(--radius-control);
  background: var(--danger-soft);
  border: 1px solid var(--danger);
  color: var(--danger);
  font-size: var(--fs-compact);
  word-break: break-word;
}

.error-glyph {
  width: 15px;
  height: 15px;
  stroke-width: 2;
  flex: 0 0 auto;
}

.layout {
  display: flex;
  flex: 1;
  min-height: 0;
  gap: var(--space-4);
  padding: 0 24px 24px;
}

/* ---------------------------- 目录树 ---------------------------- */

.tree-pane {
  display: flex;
  flex-direction: column;
  width: 280px;
  flex: 0 0 280px;
  min-height: 0;
  border-radius: var(--radius-card);
  background: var(--surface-2);
  border: 1px solid var(--surface-border);
  box-shadow: 0 1px 0 var(--surface-highlight) inset;
}

.pane-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  padding: 10px 12px 8px;
  border-bottom: 1px solid var(--border-subtle);
}

.pane-title {
  color: var(--text-muted);
  font-size: var(--fs-badge);
  font-weight: 600;
  letter-spacing: 0.3px;
}

.pane-spin {
  width: 14px;
  height: 14px;
  stroke-width: 2;
  color: var(--accent);
}

.tree-scroll {
  flex: 1;
  min-height: 0;
  overflow-y: auto;
  padding: 8px;
}

.tree {
  display: flex;
  flex-direction: column;
  gap: 2px;
}

.node-row {
  display: flex;
  align-items: center;
  gap: 2px;
  border-radius: var(--radius-control);
}

.node-row:hover,
.node-row:focus-within {
  background: var(--hover);
}

.node-row.on {
  background: var(--accent-soft);
}

.chev,
.chev-spacer {
  width: 22px;
  height: 28px;
  flex: 0 0 22px;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  color: var(--text-muted);
  border-radius: 6px;
}

.chev:hover {
  background: var(--active);
  color: var(--text-primary);
}

.chev-glyph {
  width: 14px;
  height: 14px;
  stroke-width: 2;
}

.node-main {
  display: flex;
  align-items: center;
  gap: 6px;
  flex: 1;
  min-width: 0;
  height: 32px;
  padding: 0 6px;
  border-radius: var(--radius-control);
  color: var(--text-primary);
  font-size: var(--fs-compact);
  text-align: left;
}

.node-main.root {
  width: 100%;
}

.node-main:hover {
  background: var(--hover);
}

.node-main.on,
.node-row.on .node-main {
  color: var(--accent);
  font-weight: 600;
}

.node-glyph {
  width: 15px;
  height: 15px;
  stroke-width: var(--icon-stroke);
  flex: 0 0 auto;
  color: var(--text-secondary);
}

.node-main.on .node-glyph,
.node-row.on .node-glyph {
  color: var(--accent);
}

.node-name {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.node-count {
  flex: 0 0 auto;
  min-width: 18px;
  height: 18px;
  padding: 0 5px;
  border-radius: 9px;
  background: var(--surface-3);
  color: var(--text-muted);
  font-size: var(--fs-numeric);
  line-height: 18px;
  text-align: center;
}

.node-actions {
  display: inline-flex;
  align-items: center;
  gap: 0;
  flex: 0 0 auto;
  padding-right: 2px;
  opacity: 0.55;
  transition: opacity var(--dur-fast) var(--ease-out);
}

.node-row:hover .node-actions,
.node-row:focus-within .node-actions {
  opacity: 1;
}

.node-actions :deep(.icon-btn),
.file-actions :deep(.icon-btn) {
  width: 24px;
  height: 24px;
}

.tree-empty {
  padding: var(--space-4) var(--space-2);
  color: var(--text-muted);
  font-size: var(--fs-badge);
  text-align: center;
}

/* ---------------------------- 文件列表 ---------------------------- */

.files-pane {
  display: flex;
  flex-direction: column;
  flex: 1;
  min-width: 0;
  min-height: 0;
  border-radius: var(--radius-card);
  background: var(--surface-2);
  border: 1px solid var(--surface-border);
  box-shadow: 0 1px 0 var(--surface-highlight) inset;
}

.files-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--space-3);
  padding: 8px 12px;
  border-bottom: 1px solid var(--border-subtle);
}

.crumbs {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 2px;
  min-width: 0;
}

.crumb {
  height: 26px;
  padding: 0 8px;
  border-radius: 6px;
  color: var(--text-secondary);
  font-size: var(--fs-badge);
  max-width: 200px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.crumb:hover {
  background: var(--hover);
  color: var(--text-primary);
}

.crumb.on {
  color: var(--accent);
  background: var(--accent-soft);
  font-weight: 600;
}

.crumb-sep {
  width: 12px;
  height: 12px;
  stroke-width: 2;
  color: var(--text-muted);
  flex: 0 0 auto;
}

.file-count {
  flex: 0 0 auto;
  color: var(--text-muted);
  font-size: var(--fs-badge);
  white-space: nowrap;
}

.files-body {
  display: flex;
  flex-direction: column;
  flex: 1;
  min-height: 0;
  overflow-y: auto;
  padding: var(--space-3);
}

.state {
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: var(--space-3);
  flex: 1;
  padding: var(--space-8) var(--space-4);
  color: var(--text-muted);
}

.state-glyph {
  width: 32px;
  height: 32px;
  stroke-width: 1.5;
  color: var(--accent);
}

.state-text {
  font-size: var(--fs-compact);
}

.file-list {
  display: flex;
  flex-direction: column;
  gap: 4px;
}

.file-row {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  padding: 6px 8px;
  border-radius: var(--radius-control);
  border: 1px solid transparent;
}

.file-row:hover {
  background: var(--hover);
  border-color: var(--surface-border);
}

.file-icon {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 28px;
  height: 28px;
  flex: 0 0 auto;
  border-radius: 6px;
  background: var(--accent-soft);
  color: var(--accent);
}

.file-glyph {
  width: 15px;
  height: 15px;
  stroke-width: var(--icon-stroke);
}

.file-main {
  display: flex;
  flex-direction: column;
  gap: 2px;
  flex: 1;
  min-width: 0;
  text-align: left;
  border-radius: 6px;
}

.file-main:disabled {
  cursor: default;
}

.file-name-line {
  display: flex;
  align-items: center;
  gap: 4px;
  min-width: 0;
}

.file-name {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  color: var(--text-primary);
  font-size: var(--fs-compact);
}

.file-meta {
  display: flex;
  align-items: center;
  gap: 4px;
  color: var(--text-muted);
  font-size: var(--fs-badge);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.file-actions {
  display: inline-flex;
  align-items: center;
  gap: 0;
  flex: 0 0 auto;
  opacity: 0.65;
  transition: opacity var(--dur-fast) var(--ease-out);
}

.file-row:hover .file-actions,
.file-row:focus-within .file-actions {
  opacity: 1;
}

/* ---------------------------- 弹窗 ---------------------------- */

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
  width: min(440px, 90vw);
  max-height: 82vh;
  border-radius: var(--radius-card);
  background: var(--bg-elevated);
  border: 1px solid var(--border-subtle);
  box-shadow: var(--shadow-panel);
  animation: fade-up var(--dur-fast) var(--ease-out);
  overflow: hidden;
}

.dialog-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--space-2);
  padding: 10px 10px 10px var(--space-4);
  border-bottom: 1px solid var(--border-subtle);
}

.dialog-title {
  font-size: var(--fs-title);
  font-weight: 600;
}

.dialog-body {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
  padding: var(--space-4);
  min-height: 0;
  overflow-y: auto;
}

.dialog-context {
  color: var(--text-muted);
  font-size: var(--fs-badge);
  word-break: break-word;
}

.field {
  display: flex;
  flex-direction: column;
  gap: 6px;
}

.field-label {
  color: var(--text-secondary);
  font-size: var(--fs-badge);
}

.input {
  height: 36px;
  padding: 0 10px;
  border-radius: var(--radius-control);
  background: var(--bg-base);
  border: 1px solid var(--surface-border);
  color: var(--text-primary);
  font-size: var(--fs-compact);
}

.input:focus {
  border-color: var(--accent);
}

.form-error {
  color: var(--danger);
  font-size: var(--fs-badge);
}

.target-list {
  display: flex;
  flex-direction: column;
  gap: 2px;
  max-height: 260px;
  overflow-y: auto;
  padding: 4px;
  border-radius: var(--radius-control);
  background: var(--bg-base);
  border: 1px solid var(--surface-border);
}

.target {
  display: flex;
  align-items: center;
  gap: 6px;
  width: 100%;
  height: 32px;
  padding: 0 10px;
  border-radius: 6px;
  color: var(--text-primary);
  font-size: var(--fs-compact);
  text-align: left;
}

.target:hover {
  background: var(--hover);
}

.target.on {
  background: var(--accent-soft);
  color: var(--accent);
  font-weight: 600;
}

.target-glyph {
  width: 14px;
  height: 14px;
  stroke-width: var(--icon-stroke);
  flex: 0 0 auto;
  color: var(--text-secondary);
}

.target.on .target-glyph {
  color: var(--accent);
}

.target-name {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.dialog-actions {
  display: flex;
  justify-content: flex-end;
  gap: var(--space-2);
  margin-top: var(--space-1);
}
</style>
