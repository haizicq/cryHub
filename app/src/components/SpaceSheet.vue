<script setup lang="ts">
import { ref, watch } from 'vue';
import { t } from '@/i18n';
import { useToastStore, useVaultStore } from '@/stores';
import AppModal from './ui/AppModal.vue';
import UiIcon from './ui/UiIcon.vue';
import { uiLabel } from './ui/labels';

const props = defineProps<{ visible: boolean }>();
const emit = defineEmits<{ (e: 'close'): void; (e: 'changed'): void }>();

const vault = useVaultStore();
const toast = useToastStore();

const newName = ref('');
const busyId = ref('');
const creating = ref(false);
const error = ref('');

watch(
  () => props.visible,
  async (open) => {
    if (!open) return;
    error.value = '';
    newName.value = '';
    try {
      await vault.listSpaces();
    } catch (err) {
      const e = err as { message?: string };
      error.value = e.message ?? uiLabel('加载数据空间失败', 'Failed to load spaces');
    }
  },
);

async function switchTo(id: string): Promise<void> {
  if (busyId.value || creating.value) return;
  if (id === vault.spaceId) {
    emit('close');
    return;
  }
  if (vault.unlocked) {
    toast.info(t('launch.spaceLockedTip'));
    return;
  }
  busyId.value = id;
  error.value = '';
  try {
    await vault.switchSpace(id);
    emit('changed');
    emit('close');
  } catch (err) {
    const e = err as { code?: string; message?: string };
    toast.pushError({ code: e.code ?? 'INTERNAL', message: e.message ?? uiLabel('切换数据空间失败', 'Failed to switch space') });
    error.value = e.message ?? '';
  } finally {
    busyId.value = '';
  }
}

async function createSpace(): Promise<void> {
  const name = newName.value.trim();
  if (!name || creating.value) return;
  if (vault.unlocked) {
    toast.info(t('launch.spaceLockedTip'));
    return;
  }
  creating.value = true;
  error.value = '';
  try {
    await vault.createSpace(name);
    toast.success(uiLabel('已创建并切换到新空间', 'Space created and activated'));
    newName.value = '';
    emit('changed');
    emit('close');
  } catch (err) {
    const e = err as { code?: string; message?: string };
    toast.pushError({ code: e.code ?? 'INTERNAL', message: e.message ?? t('error.INTERNAL') });
    error.value = e.message ?? '';
  } finally {
    creating.value = false;
  }
}

async function lockForManage(): Promise<void> {
  try {
    await vault.lock();
    emit('changed');
  } catch (err) {
    const e = err as { code?: string; message?: string };
    toast.pushError({ code: e.code ?? 'INTERNAL', message: e.message ?? t('error.INTERNAL') });
  }
}
</script>

<template>
  <AppModal :visible="visible" :title="t('launch.spaces')" @close="emit('close')">
    <view class="sheet-stack">
      <view v-if="vault.unlocked" class="notice notice--warning">
        <view class="notice__icon"><UiIcon name="lock" :size="16" /></view>
        <view class="flex-1">
          <text class="fs-compact">{{ t('launch.spaceLockedTip') }}</text>
          <view class="mt-2">
            <view class="btn btn--sm btn--ghost" role="button" @tap="lockForManage">
              <UiIcon name="lock" :size="15" />
              <text>{{ uiLabel('锁定并管理', 'Lock & manage') }}</text>
            </view>
          </view>
        </view>
      </view>

      <view class="option-list">
        <view
          v-for="space in vault.spaces"
          :key="space.id"
          class="option-item"
          :class="{
            'option-item--active': space.active || space.id === vault.spaceId,
            'option-item--disabled': !!busyId || creating,
          }"
          role="button"
          @tap="switchTo(space.id)"
        >
          <view class="list-row__icon space-sheet__icon">
            <UiIcon :name="space.active || space.id === vault.spaceId ? 'shield' : 'folder'" :size="18" />
          </view>
          <view class="option-item__main">
            <text class="option-item__title">{{ space.name }}</text>
            <text class="option-item__desc">
              {{ space.id }} · {{ space.initialized ? uiLabel('已初始化', 'Initialized') : uiLabel('待设置密码', 'Password not set') }}
            </text>
          </view>
          <view v-if="busyId === space.id" class="spinner spinner--sm" />
          <view v-else-if="space.active || space.id === vault.spaceId" class="option-item__check">
            <UiIcon name="check" :size="20" />
          </view>
        </view>
      </view>

      <view class="sheet-section-title">{{ t('launch.newSpace') }}</view>
      <view class="sas-input-row">
        <view class="input-wrap">
          <input
            v-model="newName"
            class="input-el"
            type="text"
            :maxlength="32"
            :placeholder="uiLabel('输入新空间名称', 'New space name')"
            confirm-type="done"
            @confirm="createSpace"
          />
        </view>
        <view
          class="btn btn--primary btn--sm space-sheet__create"
          :class="{ 'btn--disabled': !newName.trim() || creating }"
          role="button"
          :aria-label="uiLabel('新建空间', 'Create space')"
          @tap="createSpace"
        >
          <view v-if="creating" class="spinner spinner--sm spinner--light" />
          <UiIcon v-else name="plus" :size="18" />
        </view>
      </view>
      <text class="sheet-note">
        {{ uiLabel('每个空间拥有独立的密码、提示词与加密存储。', 'Each space has its own password, hint and encrypted storage.') }}
      </text>
      <text v-if="error" class="error-text">{{ error }}</text>
    </view>
  </AppModal>
</template>

<style scoped>
.space-sheet__icon {
  width: 36px;
  height: 36px;
}

.space-sheet__create {
  min-width: 44px;
  padding: 0 10px;
}
</style>
