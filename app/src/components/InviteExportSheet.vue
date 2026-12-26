<script setup lang="ts">
import { computed, ref, watch } from 'vue';
import type { InviteExport } from '@/api';
import { t } from '@/i18n';
import { useChannelStore, useToastStore } from '@/stores';
import AppModal from './ui/AppModal.vue';
import UiIcon from './ui/UiIcon.vue';
import EmptyState from './ui/EmptyState.vue';
import { copyText } from './ui/clipboard';
import { eventChecked } from './ui/events';
import { formatDateTime, sanitizeFileNamePart, shortId, uiLabel } from './ui/labels';

const props = withDefaults(
  defineProps<{
    visible: boolean;
    channelId?: string;
    channelName?: string;
  }>(),
  { channelId: '', channelName: '' },
);

const emit = defineEmits<{ (e: 'close'): void }>();

const channels = useChannelStore();
const toast = useToastStore();

const invite = ref<InviteExport | null>(null);
const busy = ref(false);
const saving = ref(false);
const error = ref('');

const channel = computed(
  () =>
    channels.channels.find((c) => c.id.toUpperCase() === (props.channelId || '').toUpperCase()) ?? null,
);
/** 水印开关：以本地信道记录为准（缺省 true）；切换中乐观显示，失败回滚。 */
const wmDisplay = ref(true);
const wmBusy = ref(false);
const wmCode = computed(() => channel.value?.watermarkCode ?? '');
let wmPending: Promise<void> | null = null;

watch(
  () => channel.value?.watermarkEnabled,
  (value) => {
    if (!wmBusy.value) wmDisplay.value = value !== false;
  },
  { immediate: true },
);

async function waitWatermark(): Promise<void> {
  if (!wmPending) return;
  try {
    await wmPending;
  } catch {
    // 已在切换流程内提示
  }
}

const relayText = computed(() => {
  const exp = invite.value;
  if (!exp) return '';
  const host = exp.network?.host || exp.relayAddr || '';
  const port = exp.network?.port ? `:${exp.network.port}` : '';
  return host ? `${host}${port}` : exp.relayAddr;
});

const fileName = computed(
  () => `cryhub-invite-${sanitizeFileNamePart(props.channelName || props.channelId || 'channel', 'channel')}.cryhub`,
);

watch(
  () => props.visible,
  (open) => {
    if (!open) return;
    wmDisplay.value = channel.value ? channel.value.watermarkEnabled !== false : true;
    if (props.channelId) void load();
  },
);

async function load(): Promise<void> {
  if (!props.channelId) return;
  busy.value = true;
  error.value = '';
  invite.value = null;
  try {
    invite.value = await channels.exportInvite(props.channelId);
  } catch (err) {
    const e = err as { code?: string; message?: string };
    error.value = e.message ?? t('error.INTERNAL');
    toast.pushError({ code: e.code ?? 'INTERNAL', message: error.value });
  } finally {
    busy.value = false;
  }
}

async function onWatermarkChange(e: Event): Promise<void> {
  const next = eventChecked(e);
  const id = props.channelId;
  if (!id || wmBusy.value) return;
  const prev = wmDisplay.value;
  wmDisplay.value = next;
  wmBusy.value = true;
  const run = (async () => {
    try {
      const updated = await channels.setWatermark(id, next);
      channels.upsertChannel(updated);
      wmDisplay.value = updated.watermarkEnabled !== false;
      // 重新生成邀请，确保导出串携带最新 watermark.enabled
      if (props.visible) invite.value = await channels.exportInvite(id);
      toast.success(next ? uiLabel('已开启消息水印', 'Watermark enabled') : uiLabel('已关闭消息水印', 'Watermark disabled'));
    } catch (err) {
      wmDisplay.value = prev;
      const e2 = err as { code?: string; message?: string };
      toast.pushError({ code: e2.code ?? 'INTERNAL', message: e2.message ?? t('error.INTERNAL') });
    } finally {
      wmBusy.value = false;
    }
  })();
  wmPending = run;
  await run;
  if (wmPending === run) wmPending = null;
}

async function copyLink(): Promise<void> {
  await waitWatermark();
  if (!invite.value) return;
  await copyText(invite.value.link, true, uiLabel('邀请链接已复制', 'Invite link copied'));
}

async function copyInviteText(): Promise<void> {
  await waitWatermark();
  if (!invite.value) return;
  await copyText(invite.value.file, true, uiLabel('邀请内容已复制', 'Invite content copied'));
}

async function saveFile(): Promise<void> {
  await waitWatermark();
  if (!invite.value || saving.value || !props.channelId) return;
  saving.value = true;
  try {
    await channels.exportInviteFile(props.channelId, fileName.value);
    toast.success(uiLabel(`已保存 ${fileName.value}`, `Saved ${fileName.value}`));
  } catch (err) {
    const e = err as { code?: string; message?: string };
    toast.pushError({ code: e.code ?? 'INTERNAL', message: e.message ?? t('error.INTERNAL') });
  } finally {
    saving.value = false;
  }
}
</script>

<template>
  <AppModal :visible="visible" :title="t('connect.exportInvite')" @close="emit('close')">
    <view class="sheet-stack">
      <view v-if="busy" class="flex items-center justify-center gap-3 py-3">
        <view class="spinner" />
        <text class="muted fs-compact">{{ t('common.loading') }}</text>
      </view>
      <EmptyState
        v-else-if="error"
        icon="alert"
        tone="danger"
        :title="uiLabel('导出邀请失败', 'Failed to export invite')"
        :description="error"
      >
        <view class="btn btn--soft btn--sm" role="button" @tap="load">
          <UiIcon name="refresh" :size="15" />
          <text>{{ t('common.retry') }}</text>
        </view>
      </EmptyState>
      <template v-else-if="invite">
        <view class="option-list">
          <view class="option-item">
            <view class="list-row__icon"><UiIcon name="shield" :size="18" /></view>
            <view class="option-item__main">
              <text class="option-item__title">{{ channelName || uiLabel('信道邀请', 'Channel invite') }}</text>
              <text class="option-item__desc mono">{{ invite.channelId }}</text>
            </view>
          </view>
        </view>
        <view class="card card-pad flex gap-3">
          <view class="flex-1">
            <text class="field-label">{{ uiLabel('中继地址', 'Relay') }}</text>
            <text class="block mono fs-compact mt-1">{{ relayText }}</text>
          </view>
          <view class="flex-1">
            <text class="field-label">{{ uiLabel('有效期至', 'Expires') }}</text>
            <text class="block fs-compact mt-1">{{ invite.expiresAt ? formatDateTime(invite.expiresAt) : uiLabel('不过期', 'Never') }}</text>
          </view>
        </view>
        <view class="sheet-note">
          {{ uiLabel('发起者指纹：', 'Owner fingerprint: ') }}<text class="mono">{{ shortId(invite.ownerFingerprint, 8) }}</text>
        </view>
        <view class="field">
          <text class="field-label">{{ uiLabel('邀请链接', 'Invite link') }}</text>
          <view class="copy-box">{{ invite.link }}</view>
        </view>
        <view class="notice notice--warning">
          <view class="notice__icon"><UiIcon name="alert" :size="16" /></view>
          <text class="flex-1 fs-compact">{{ uiLabel('邀请含信道密钥，仅通过可信渠道分享。', 'Invite contains channel keys; share only via trusted channels.') }}</text>
        </view>
        <view class="sheet-actions">
          <view class="btn btn--primary" role="button" @tap="copyLink">
            <UiIcon name="copy" :size="17" />
            <text>{{ t('connect.copyLink') }}</text>
          </view>
          <view class="btn btn--ghost" role="button" @tap="copyInviteText">
            <UiIcon name="copy" :size="17" />
            <text>{{ uiLabel('复制邀请文本', 'Copy invite text') }}</text>
          </view>
          <view class="btn btn--ghost" :class="{ 'btn--loading': saving }" role="button" @tap="saveFile">
            <view v-if="saving" class="spinner spinner--sm" />
            <UiIcon v-else name="download" :size="17" />
            <text>{{ t('connect.saveInviteFile') }}</text>
          </view>
        </view>
      </template>
    </view>
  </AppModal>
</template>
