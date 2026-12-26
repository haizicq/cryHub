<script setup lang="ts">
import { ref, watch } from 'vue';
import { getBridge, type Channel } from '@/api';
import { t } from '@/i18n';
import { useChannelStore, useRelayStore, useToastStore } from '@/stores';
import AppModal from './ui/AppModal.vue';
import UiIcon from './ui/UiIcon.vue';
import { uiLabel } from './ui/labels';

const props = defineProps<{ visible: boolean }>();
const emit = defineEmits<{
  (e: 'close'): void;
  (e: 'imported', channel: Channel): void;
}>();

const channels = useChannelStore();
const relay = useRelayStore();
const toast = useToastStore();

const text = ref('');
const pickedName = ref('');
const busy = ref(false);
const error = ref('');

watch(
  () => props.visible,
  (open) => {
    if (!open) return;
    text.value = '';
    pickedName.value = '';
    error.value = '';
  },
);

async function pickFile(): Promise<void> {
  try {
    const files = await getBridge().system.pickFiles();
    const file = files.find((f) => f.bytes && f.bytes.length > 0);
    if (!file || !file.bytes) return;
    const decoded = new TextDecoder('utf-8', { fatal: false }).decode(file.bytes).trim();
    if (!decoded) {
      error.value = uiLabel('所选文件为空或不是有效的 .cryhub 邀请', 'File is empty or not a valid .cryhub invite');
      return;
    }
    text.value = decoded;
    pickedName.value = file.name;
    error.value = '';
  } catch (err) {
    const e = err as { code?: string; message?: string };
    error.value = e.message ?? t('error.INTERNAL');
    toast.pushError({ code: e.code ?? 'INTERNAL', message: error.value });
  }
}

async function submit(): Promise<void> {
  if (busy.value) return;
  const invite = text.value.trim();
  if (!invite) {
    error.value = uiLabel('请粘贴邀请链接或选择 .cryhub 文件', 'Paste an invite link or choose a .cryhub file');
    return;
  }
  busy.value = true;
  error.value = '';
  try {
    const ch = await channels.importInvite(invite);
    toast.success(uiLabel(`已加入信道「${ch.name}」`, `Joined channel "${ch.name}"`));
    await relay.load().catch(() => undefined);
    emit('imported', ch);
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
  <AppModal :visible="visible" :title="t('connect.joinInvite')" @close="emit('close')">
    <view class="sheet-stack">
      <view class="muted-box">
        <text>{{ uiLabel('粘贴邀请链接或 .cryhub 文件内容，也可直接选择 .cryhub 文件；导入后会加入该信道并绑定对应网络。', 'Paste an invite link or .cryhub content, or choose a .cryhub file. Joining binds the channel to its network.') }}</text>
      </view>
      <view class="field">
        <view class="flex items-center justify-between">
          <text class="field-label">{{ t('connect.invitePlaceholder') }}</text>
          <view class="icon-btn icon-btn--plain" role="button" :aria-label="uiLabel('选择 .cryhub 文件', 'Choose .cryhub file')" @tap="pickFile">
            <UiIcon name="folder" :size="18" />
          </view>
        </view>
        <view class="field-input field-input--textarea">
          <textarea
            v-model="text"
            class="textarea-el"
            :maxlength="-1"
            :placeholder="t('connect.invitePlaceholder')"
          />
        </view>
        <text v-if="pickedName" class="field-hint">{{ uiLabel('已选择文件：', 'Selected file: ') }}{{ pickedName }}</text>
      </view>
      <view class="notice notice--warning">
        <view class="notice__icon"><UiIcon name="shield" :size="16" /></view>
        <text class="flex-1 fs-compact">{{ uiLabel('邀请含信道密钥，请仅导入可信成员的邀请。', 'Invites contain channel keys. Import only from trusted members.') }}</text>
      </view>
      <text v-if="error" class="error-text">{{ error }}</text>
    </view>
    <template #footer>
      <view class="btn btn--ghost" role="button" @tap="emit('close')">{{ t('common.cancel') }}</view>
      <view class="btn btn--primary" :class="{ 'btn--loading': busy }" role="button" @tap="submit">
        <view v-if="busy" class="spinner spinner--sm spinner--light" />
        <UiIcon v-else name="link" :size="17" />
        <text>{{ uiLabel('加入信道', 'Join channel') }}</text>
      </view>
    </template>
  </AppModal>
</template>
