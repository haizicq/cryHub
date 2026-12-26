<script setup lang="ts">
import { computed, ref, watch } from 'vue';
import { getBridge, type PickedFile } from '@/api';
import AppModal from './ui/AppModal.vue';
import UiIcon from './ui/UiIcon.vue';
import { formatBytes, uiLabel } from './ui/labels';

const props = withDefaults(defineProps<{ visible: boolean }>(), { visible: false });
const emit = defineEmits<{
  (e: 'close'): void;
  (e: 'send', files: PickedFile[]): void;
}>();

type TabKey = 'recent' | 'phone';
const tab = ref<TabKey>('recent');
const recent = ref<PickedFile[]>([]);
const phone = ref<PickedFile[]>([]);
const selectedKeys = ref<string[]>([]);
const loading = ref(false);

function isImageFile(file: Pick<PickedFile, 'name' | 'mime'>): boolean {
  const mime = (file.mime ?? '').toLowerCase();
  return mime.startsWith('image/') || /\.(png|jpe?g|gif|webp|bmp|heic|heif)$/i.test(file.name);
}

const items = computed<PickedFile[]>(() => (tab.value === 'recent' ? recent.value : phone.value));
const selectedCount = computed(() => selectedKeys.value.length);

function isSelected(file: PickedFile): boolean {
  return selectedKeys.value.includes(file.path);
}

function toggle(file: PickedFile): void {
  if (isSelected(file)) selectedKeys.value = selectedKeys.value.filter((key) => key !== file.path);
  else selectedKeys.value = [...selectedKeys.value, file.path];
}

async function loadRecent(): Promise<void> {
  loading.value = true;
  try {
    const list = await getBridge().system.recentFiles();
    recent.value = list.filter((file) => !isImageFile(file));
  } catch {
    recent.value = [];
  } finally {
    loading.value = false;
  }
}

async function choosePhoneFiles(): Promise<void> {
  try {
    const picked = await getBridge().system.pickFiles();
    const files = picked.filter((file) => !isImageFile(file));
    if (files.length === 0) return;
    const known = new Set(phone.value.map((file) => file.path));
    phone.value = [...files.filter((file) => !known.has(file.path)), ...phone.value];
    const keys = new Set(selectedKeys.value);
    for (const file of files) keys.add(file.path);
    selectedKeys.value = Array.from(keys);
  } catch {
    // 用户取消或平台不支持时保持当前列表
  }
}

async function switchTab(next: TabKey): Promise<void> {
  tab.value = next;
  if (next === 'recent') {
    await loadRecent();
    return;
  }
  await choosePhoneFiles();
}

function onSend(): void {
  const map = new Map<string, PickedFile>();
  for (const file of [...recent.value, ...phone.value]) map.set(file.path, file);
  const files = selectedKeys.value.map((key) => map.get(key)).filter((file): file is PickedFile => !!file);
  if (files.length === 0) return;
  emit('send', files);
  emit('close');
}

watch(
  () => props.visible,
  (open) => {
    if (!open) return;
    tab.value = 'recent';
    phone.value = [];
    selectedKeys.value = [];
    void loadRecent();
  },
);
</script>

<template>
  <AppModal
    :visible="visible"
    :title="uiLabel('选择文件', 'Pick files')"
    @close="emit('close')"
  >
    <view class="fp">
      <view class="fp-tabs" role="tablist">
        <view
          class="fp-tab"
          :class="{ 'fp-tab--active': tab === 'recent' }"
          role="tab"
          :aria-selected="tab === 'recent'"
          @tap="switchTab('recent')"
        >
          <UiIcon name="clock" :size="15" />
          <text>{{ uiLabel('最近', 'Recent') }}</text>
        </view>
        <view
          class="fp-tab"
          :class="{ 'fp-tab--active': tab === 'phone' }"
          role="tab"
          :aria-selected="tab === 'phone'"
          @tap="switchTab('phone')"
        >
          <UiIcon name="folder" :size="15" />
          <text>{{ uiLabel('手机文件', 'Phone files') }}</text>
        </view>
      </view>

      <view v-if="loading" class="fp-empty">
        <view class="spinner spinner--sm" />
        <text>{{ uiLabel('加载中…', 'Loading…') }}</text>
      </view>
      <scroll-view v-else scroll-y class="fp-list">
        <view v-if="items.length === 0" class="fp-empty">
          <UiIcon name="file" :size="22" />
          <text>{{ tab === 'recent' ? uiLabel('暂无最近文件', 'No recent files') : uiLabel('点击上方「手机文件」选择文件', 'Tap Phone files to choose files') }}</text>
        </view>
        <view
          v-for="file in items"
          :key="file.path"
          class="fp-item"
          :class="{ 'fp-item--selected': isSelected(file) }"
          role="checkbox"
          :aria-checked="isSelected(file)"
          @tap="toggle(file)"
        >
          <view class="fp-item__icon">
            <UiIcon name="file" :size="18" />
          </view>
          <view class="fp-item__main">
            <text class="fp-item__name">{{ file.name }}</text>
            <text class="fp-item__size">{{ formatBytes(file.size) }}</text>
          </view>
          <view class="fp-item__check" :class="{ 'fp-item__check--on': isSelected(file) }">
            <UiIcon v-if="isSelected(file)" name="check" :size="14" />
          </view>
        </view>
      </scroll-view>

      <view class="fp-foot">
        <text v-if="tab === 'phone'" class="fp-add" role="button" @tap="choosePhoneFiles">
          + {{ uiLabel('继续选择', 'Choose more') }}
        </text>
        <text v-else class="fp-tip">{{ uiLabel('仅展示最近文件，不含图片', 'Recent files only, images excluded') }}</text>
        <view
          class="btn btn--primary btn--sm"
          :class="{ 'btn--disabled': selectedCount === 0 }"
          role="button"
          :aria-label="uiLabel('发送', 'Send')"
          @tap="onSend"
        >
          <UiIcon name="send" :size="14" />
          <text>{{ uiLabel('发送', 'Send') }}{{ selectedCount > 0 ? ` (${selectedCount})` : '' }}</text>
        </view>
      </view>
    </view>
  </AppModal>
</template>

<style scoped>
.fp {
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.fp-tabs {
  display: grid;
  grid-template-columns: 1fr 1fr;
  gap: 6px;
}

.fp-tab {
  display: flex;
  align-items: center;
  justify-content: center;
  gap: 5px;
  height: 34px;
  border-radius: 10px;
  border: 1px solid var(--border-subtle);
  background: var(--bg-input);
  color: var(--text-secondary);
  font-size: 13px;
  font-weight: 600;
}

.fp-tab--active {
  border-color: var(--accent-text);
  background: var(--accent-soft);
  color: var(--accent-text);
}

.fp-list {
  height: 280px;
  max-height: 42vh;
}

.fp-empty {
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: 6px;
  height: 120px;
  color: var(--text-muted);
  font-size: 12px;
}

.fp-item {
  display: flex;
  align-items: center;
  gap: 9px;
  padding: 8px 4px;
  border-bottom: 1px solid var(--border-subtle);
}

.fp-item__icon {
  width: 30px;
  height: 30px;
  display: flex;
  align-items: center;
  justify-content: center;
  border-radius: 8px;
  background: var(--accent-soft);
  color: var(--accent-text);
  flex-shrink: 0;
}

.fp-item__main {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 1px;
}

.fp-item__name {
  font-size: 13px;
  color: var(--text-primary);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.fp-item__size {
  font-size: 11px;
  color: var(--text-muted);
}

.fp-item__check {
  width: 20px;
  height: 20px;
  border-radius: 999px;
  border: 1px solid var(--border-strong);
  display: flex;
  align-items: center;
  justify-content: center;
  color: var(--on-accent);
  flex-shrink: 0;
}

.fp-item__check--on {
  background: var(--accent);
  border-color: var(--accent);
}

.fp-foot {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  padding-top: 4px;
}

.fp-tip,
.fp-add {
  font-size: 11px;
  color: var(--text-muted);
}

.fp-add {
  color: var(--accent-text);
  font-weight: 600;
}
</style>
