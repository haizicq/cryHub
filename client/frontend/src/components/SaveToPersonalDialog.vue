<script setup lang="ts">
/**
 * 「转存到个人文件」目录选择弹窗（2.5 / 需求 1）：
 * 展示来源附件名 + 个人文件目录树（含根目录），选择目标目录后 emit pick(dirId | null)，
 * 由 App 调用 session.confirmSaveToPersonal 完成加密转存。
 */
import {
  Check,
  Folder,
  FolderInput,
  FolderOpen,
  LoaderCircle,
  X,
} from 'lucide-vue-next';
import { computed, ref, watch } from 'vue';

import type { PersonalDir } from '@/bridge/types';
import { t } from '@/i18n';
import { useDialogFocus } from '@/utils/dialog';

import IconButton from './IconButton.vue';

const props = defineProps<{
  open: boolean;
  dirs: PersonalDir[];
  sourceLabel: string;
  busy: boolean;
  error: string;
}>();

const emit = defineEmits<{
  close: [];
  pick: [dirId: string | null];
}>();

interface SelectNode {
  dir: PersonalDir;
  depth: number;
}

const selected = ref<string | null>(null);
const dialogEl = ref<HTMLElement | null>(null);
const confirmButton = ref<HTMLButtonElement | null>(null);
const { onTab } = useDialogFocus(() => props.open, dialogEl, confirmButton);

watch(
  () => props.open,
  (open) => {
    if (open) selected.value = null;
  },
);

watch(
  () => props.dirs,
  (dirs) => {
    if (selected.value !== null && !dirs.some((dir) => dir.id === selected.value)) {
      selected.value = null;
    }
  },
);

const orderedDirs = computed<SelectNode[]>(() => {
  const byParent = new Map<string | null, PersonalDir[]>();
  const ids = new Set(props.dirs.map((dir) => dir.id));
  for (const dir of props.dirs) {
    const parent = dir.parentId !== null && ids.has(dir.parentId) ? dir.parentId : null;
    const list = byParent.get(parent) ?? [];
    list.push(dir);
    byParent.set(parent, list);
  }
  for (const list of byParent.values()) {
    list.sort((a, b) => a.name.localeCompare(b.name, 'zh-Hans-CN'));
  }
  const out: SelectNode[] = [];
  const walk = (parent: string | null, depth: number): void => {
    for (const dir of byParent.get(parent) ?? []) {
      out.push({ dir, depth });
      walk(dir.id, depth + 1);
    }
  };
  walk(null, 0);
  return out;
});

const sourceText = computed<string>(() =>
  t('来源：{name}', { name: props.sourceLabel || t('附件') }),
);

function requestClose(): void {
  if (props.busy) return;
  emit('close');
}

function confirm(): void {
  if (props.busy) return;
  emit('pick', selected.value);
}
</script>

<template>
  <div v-if="open" class="overlay" @click.self="requestClose">
    <div
      ref="dialogEl"
      class="dialog"
      tabindex="-1"
      role="dialog"
      aria-modal="true"
      :aria-label="t('转存到个人文件')"
      @keydown.esc.prevent="requestClose"
      @keydown.tab="onTab"
    >
      <header class="head">
        <h2 class="title">
          <FolderInput class="title-glyph" aria-hidden="true" />
          {{ t('转存到个人文件') }}
        </h2>
        <IconButton :label="t('关闭')" :tip="t('关闭')" :disabled="busy" @click="requestClose">
          <X />
        </IconButton>
      </header>

      <div class="body">
        <p class="source">
          <span class="source-icon" aria-hidden="true">
            <FolderInput class="source-glyph" />
          </span>
          <span class="source-name" :title="sourceLabel">{{ sourceText }}</span>
        </p>

        <div class="section-head">
          <span class="section-title">{{ t('目录') }}</span>
          <span class="section-hint">{{ t('选择') }}</span>
        </div>

        <ul class="dir-list" role="listbox" :aria-label="t('目录')">
          <li>
            <button
              type="button"
              class="dir-row"
              :class="{ on: selected === null }"
              role="option"
              :aria-selected="selected === null"
              @click="selected = null"
            >
              <FolderOpen class="dir-glyph" aria-hidden="true" />
              <span class="dir-name">{{ t('根目录') }}</span>
              <Check v-if="selected === null" class="check-glyph" aria-hidden="true" />
            </button>
          </li>
          <li v-for="node in orderedDirs" :key="node.dir.id">
            <button
              type="button"
              class="dir-row"
              :class="{ on: selected === node.dir.id }"
              :style="{ paddingLeft: `${10 + node.depth * 16}px` }"
              role="option"
              :aria-selected="selected === node.dir.id"
              @click="selected = node.dir.id"
            >
              <Folder class="dir-glyph" aria-hidden="true" />
              <span class="dir-name" :title="node.dir.name">{{ node.dir.name }}</span>
              <Check v-if="selected === node.dir.id" class="check-glyph" aria-hidden="true" />
            </button>
          </li>
        </ul>

        <p v-if="dirs.length === 0" class="empty-note">{{ t('正在加载…') }}</p>
        <p v-if="error" class="form-error" role="alert">{{ error }}</p>
      </div>

      <footer class="actions">
        <button type="button" class="btn" :disabled="busy" @click="requestClose">
          {{ t('取消') }}
        </button>
        <button
          ref="confirmButton"
          type="button"
          class="btn accent"
          :disabled="busy"
          @click="confirm"
        >
          <LoaderCircle v-if="busy" class="btn-glyph spin" aria-hidden="true" />
          {{ busy ? t('正在转存…') : t('确认转存') }}
        </button>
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
  width: min(460px, 90vw);
  max-height: 82vh;
  border-radius: var(--radius-card);
  background: var(--bg-elevated);
  border: 1px solid var(--border-subtle);
  box-shadow: var(--shadow-panel);
  animation: fade-up var(--dur-fast) var(--ease-out);
  overflow: hidden;
}

.head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--space-2);
  padding: 10px 10px 10px var(--space-4);
  border-bottom: 1px solid var(--border-subtle);
}

.title {
  display: flex;
  align-items: center;
  gap: 8px;
  font-size: var(--fs-title);
  font-weight: 600;
}

.title-glyph {
  width: 16px;
  height: 16px;
  stroke-width: var(--icon-stroke);
  color: var(--accent);
}

.body {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
  padding: var(--space-4);
  min-height: 0;
  overflow-y: auto;
}

.source {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  padding: 8px 10px;
  border-radius: var(--radius-control);
  background: var(--surface-2);
  border: 1px solid var(--surface-border);
  min-width: 0;
}

.source-icon {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 24px;
  height: 24px;
  flex: 0 0 auto;
  border-radius: 6px;
  background: var(--accent-soft);
  color: var(--accent);
}

.source-glyph {
  width: 14px;
  height: 14px;
  stroke-width: var(--icon-stroke);
}

.source-name {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  color: var(--text-primary);
  font-size: var(--fs-compact);
}

.section-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
}

.section-title {
  color: var(--text-secondary);
  font-size: var(--fs-badge);
  font-weight: 600;
}

.section-hint {
  color: var(--text-muted);
  font-size: var(--fs-badge);
}

.dir-list {
  display: flex;
  flex-direction: column;
  gap: 2px;
  max-height: 280px;
  overflow-y: auto;
  padding: 4px;
  border-radius: var(--radius-control);
  background: var(--bg-base);
  border: 1px solid var(--surface-border);
}

.dir-row {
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

.dir-row:hover {
  background: var(--hover);
}

.dir-row.on {
  background: var(--accent-soft);
  color: var(--accent);
  font-weight: 600;
}

.dir-glyph {
  width: 14px;
  height: 14px;
  stroke-width: var(--icon-stroke);
  flex: 0 0 auto;
  color: var(--text-secondary);
}

.dir-row.on .dir-glyph,
.check-glyph {
  color: var(--accent);
}

.dir-name {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.check-glyph {
  width: 14px;
  height: 14px;
  stroke-width: 2.2;
  flex: 0 0 auto;
}

.empty-note {
  color: var(--text-muted);
  font-size: var(--fs-badge);
  text-align: center;
}

.form-error {
  color: var(--danger);
  font-size: var(--fs-badge);
  word-break: break-word;
}

.actions {
  display: flex;
  justify-content: flex-end;
  gap: var(--space-2);
  padding: var(--space-3) var(--space-4);
  border-top: 1px solid var(--border-subtle);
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
}

.btn:hover:not(:disabled) {
  background: var(--hover);
  border-color: var(--border-strong);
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
</style>
