<script setup lang="ts">
import { ref, watch } from 'vue';
import { t } from '@/i18n';
import { useToastStore, useVaultStore } from '@/stores';
import AppModal from './ui/AppModal.vue';
import UiIcon from './ui/UiIcon.vue';
import { uiLabel } from './ui/labels';

const props = defineProps<{ visible: boolean }>();
const emit = defineEmits<{ (e: 'close'): void }>();

const vault = useVaultStore();
const toast = useToastStore();

const oldPassword = ref('');
const newPassword = ref('');
const confirmPassword = ref('');
const busy = ref(false);
const error = ref('');

watch(
  () => props.visible,
  (open) => {
    if (!open) return;
    oldPassword.value = '';
    newPassword.value = '';
    confirmPassword.value = '';
    error.value = '';
  },
);

async function submit(): Promise<void> {
  if (busy.value) return;
  error.value = '';
  if (!oldPassword.value) {
    error.value = uiLabel('请输入原密码', 'Enter the current password');
    return;
  }
  if (!newPassword.value) {
    error.value = uiLabel('请输入新密码', 'Enter a new password');
    return;
  }
  if (newPassword.value !== confirmPassword.value) {
    error.value = uiLabel('两次输入的新密码不一致', 'New passwords do not match');
    return;
  }
  busy.value = true;
  try {
    await vault.changePassword(oldPassword.value, newPassword.value);
    toast.success(uiLabel('密码已修改', 'Password updated'));
    emit('close');
  } catch (err) {
    const e = err as { code?: string; message?: string };
    error.value = e.message ?? t('error.INTERNAL');
    toast.pushError({ code: e.code ?? 'INTERNAL', message: error.value });
  } finally {
    busy.value = false;
  }
}
</script>

<template>
  <AppModal :visible="visible" :title="t('launch.changePassword')" @close="emit('close')">
    <view class="sheet-stack">
      <view class="field">
        <text class="field-label">{{ t('launch.oldPassword') }}</text>
        <view class="input-wrap">
          <input v-model="oldPassword" class="input-el" type="password" :placeholder="t('launch.oldPassword')" />
        </view>
      </view>
      <view class="field">
        <text class="field-label">{{ t('launch.newPassword') }}</text>
        <view class="input-wrap">
          <input v-model="newPassword" class="input-el" type="password" :placeholder="uiLabel('输入新密码', 'New password')" />
        </view>
      </view>
      <view class="field">
        <text class="field-label">{{ uiLabel('确认新密码', 'Confirm new password') }}</text>
        <view class="input-wrap">
          <input v-model="confirmPassword" class="input-el" type="password" :placeholder="uiLabel('再次输入新密码', 'Repeat new password')" @confirm="submit" />
        </view>
      </view>
      <text class="sheet-note">
        {{ uiLabel('仅重新包裹主密钥，不重加密历史消息。', 'Re-wraps the master key only; history is not re-encrypted.') }}
      </text>
      <view v-if="error" class="notice notice--danger">
        <view class="notice__icon"><UiIcon name="alert" :size="16" /></view>
        <text class="flex-1 fs-compact">{{ error }}</text>
      </view>
    </view>
    <template #footer>
      <view class="btn btn--ghost" role="button" @tap="emit('close')">{{ t('common.cancel') }}</view>
      <view class="btn btn--primary" :class="{ 'btn--loading': busy }" role="button" @tap="submit">
        <view v-if="busy" class="spinner spinner--sm spinner--light" />
        <UiIcon v-else name="check" :size="17" />
        <text>{{ t('common.save') }}</text>
      </view>
    </template>
  </AppModal>
</template>
