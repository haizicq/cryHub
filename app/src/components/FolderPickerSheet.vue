<script setup lang="ts">
import { ref, watch } from 'vue';
import { t } from '@/i18n';
import { usePersonalStore } from '@/stores';
import AppModal from './ui/AppModal.vue';
import EmptyState from './ui/EmptyState.vue';
import UiIcon from './ui/UiIcon.vue';
import { uiLabel } from './ui/labels';

const props = withDefaults(
  defineProps<{
    visible: boolean;
    title?: string;
    excludeId?: string | null;
    selectedId?: string | null;
  }>(),
  { title: '', excludeId: null, selectedId: null },
);

const emit = defineEmits<{
  (e: 'select', dirId: string | null): void;
  (e: 'close'): void;
}>();

const personal = usePersonalStore();
const loading = ref(false);
const error = ref('');

interface FlatDir {
  id: string;
  name: string;
  depth: number;
}

const flatDirs = ref<FlatDir[]>([]);

watch(
  () => props.visible,
  async (open) => {
    if (!open) return;
    error.value = '';
    loading.value = true;
    try {
      await personal.loadDirs();
      flatDirs.value = buildFlat();
    } catch (err) {
      const e = err as { code?: string; message?: string };
      error.value = e.message ?? '';
    } finally {
      loading.value = false;
    }
  },
);

function buildFlat(): FlatDir[] {
  const dirs = personal.dirs;
  const excluded = new Set<string>();
  if (props.excludeId) {
    excluded.add(props.excludeId);
    let changed = true;
    while (changed) {
      changed = false;
      for (const d of dirs) {
        if (d.parentId && excluded.has(d.parentId) && !excluded.has(d.id)) {
          excluded.add(d.id);
          changed = true;
        }
      }
    }
  }
  const children = new Map<string | null, typeof dirs>();
  for (const d of dirs) {
    if (excluded.has(d.id)) continue;
    const key = d.parentId ?? null;
    const list = children.get(key) ?? [];
    list.push(d);
    children.set(key, list);
  }
  for (const list of children.values()) list.sort((a, b) => a.name.localeCompare(b.name));
  const out: FlatDir[] = [];
  const walk = (parentId: string | null, depth: number): void => {
    for (const d of children.get(parentId) ?? []) {
      out.push({ id: d.id, name: d.name, depth });
      walk(d.id, depth + 1);
    }
  };
  walk(null, 0);
  return out;
}

function pick(dirId: string | null): void {
  emit('select', dirId);
  emit('close');
}
</script>

<template>
  <AppModal :visible="visible" :title="title || uiLabel('选择文件夹', 'Choose folder')" @close="emit('close')">
    <view class="sheet-stack">
      <view v-if="loading" class="flex items-center justify-center gap-2 py-3">
        <view class="spinner" />
        <text class="muted fs-compact">{{ t('common.loading') }}</text>
      </view>
      <template v-else>
        <view class="option-list">
          <view
            class="option-item"
            :class="{ 'option-item--active': selectedId === null }"
            role="button"
            @tap="pick(null)"
          >
            <view class="list-row__icon folder-picker__icon"><UiIcon name="inbox" :size="18" /></view>
            <view class="option-item__main">
              <text class="option-item__title">{{ uiLabel('全部文件（根目录）', 'All files (root)') }}</text>
              <text class="option-item__desc">{{ uiLabel('个人文件根目录', 'Personal files root') }}</text>
            </view>
            <view v-if="selectedId === null" class="option-item__check"><UiIcon name="check" :size="20" /></view>
          </view>

          <view
            v-for="dir in flatDirs"
            :key="dir.id"
            class="option-item"
            :class="{ 'option-item--active': selectedId === dir.id }"
            :style="{ marginLeft: `${Math.min(dir.depth, 6) * 14}px` }"
            role="button"
            @tap="pick(dir.id)"
          >
            <view class="list-row__icon folder-picker__icon folder-picker__icon--folder">
              <UiIcon name="folder" :size="18" />
            </view>
            <view class="option-item__main">
              <text class="option-item__title">{{ dir.name }}</text>
            </view>
            <view v-if="selectedId === dir.id" class="option-item__check"><UiIcon name="check" :size="20" /></view>
          </view>
        </view>

        <EmptyState
          v-if="flatDirs.length === 0 && !loading"
          icon="folder"
          :title="uiLabel('还没有子文件夹', 'No subfolders yet')"
          :description="uiLabel('可选择根目录，或先到「个人文件」新建文件夹。', 'Choose root, or create a folder on the Personal files page first.')"
        />
        <text v-if="error" class="error-text">{{ error }}</text>
      </template>
    </view>
  </AppModal>
</template>

<style scoped>
.folder-picker__icon {
  width: 36px;
  height: 36px;
}

.folder-picker__icon--folder {
  background: var(--warning-soft);
  color: var(--warning);
}
</style>
