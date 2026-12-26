<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue';
import type { Member, Message, Transfer } from '@/api';
import { t } from '@/i18n';
import { useFailedStore } from '@/stores';
import { classifyPreview } from '@/utils/preview';
import { renderSafeRichText } from '@/utils/richtext';
import FileCard from './FileCard.vue';
import UiIcon from './ui/UiIcon.vue';
import {
  avatarGradient,
  formatTime,
  initialOf,
  msgStateKey,
  uiLabel,
} from './ui/labels';

const props = withDefaults(
  defineProps<{
    message: Message;
    transfer?: Transfer | null;
    quote?: Message | null;
    conversation?: 'group' | 'direct';
    highlighted?: boolean;
    /** 信道成员列表（群聊发送回执展示已接收成员名与未接收人数）。 */
    members?: Member[];
  }>(),
  { transfer: null, quote: null, conversation: 'group', highlighted: false, members: () => [] },
);

const emit = defineEmits<{
  (e: 'menu', message: Message): void;
  (e: 'retry', message: Message): void;
  (e: 'filePreview', message: Message): void;
  (e: 'fileForward', message: Message): void;
  (e: 'fileSavePersonal', message: Message): void;
  (e: 'fileSaveAs', message: Message): void;
  (e: 'fileAccept', transferId: string): void;
  (e: 'fileReject', transferId: string): void;
  (e: 'fileCancel', transferId: string): void;
  (e: 'fileRetry', transferId: string): void;
}>();

const own = computed(() => props.message.mine);
const failedStore = useFailedStore();
/** 发送失败：消息本身状态或失败列表命中任一即视为失败（避免缓存旧状态显示已发送）。 */
const isMessageFailed = computed(
  () => props.message.state === 'failed' || failedStore.items.some((item) => item.id === props.message.id),
);
const showRetry = computed(
  () => own.value && isMessageFailed.value && props.message.text !== null && !props.message.recalled,
);
const recalled = computed(() => props.message.recalled || props.message.state === 'recalled');
const burnState = computed(() => props.message.burnState ?? 'none');
const isBurned = computed(() => burnState.value === 'burned');
const isCounting = computed(
  () => burnState.value === 'counting' && typeof props.message.burnAt === 'number' && props.message.burnAt > 0,
);
const hasFile = computed(() => !!props.message.file);
const fileClass = computed(() => {
  const f = props.message.file;
  if (!f) return { previewable: false, previewKind: 'unsupported' };
  const cls = classifyPreview(f.name, f.size);
  return { previewable: cls.previewable, previewKind: cls.kind as string };
});
const transferState = computed(() => props.transfer?.state ?? null);
const transferDirection = computed<'in' | 'out'>(() => props.transfer?.direction ?? (own.value ? 'out' : 'in'));
const transferDone = computed(() => props.transfer?.bytesDone ?? 0);
const transferTotal = computed(() => props.transfer?.bytesTotal ?? props.message.file?.size ?? 0);
const errorText = computed(() => {
  if (props.transfer?.error?.message) return props.transfer.error.message;
  if (isMessageFailed.value) return t('chat.msgState.failed');
  return null;
});
const stateLabel = computed(() =>
  isMessageFailed.value ? t('chat.msgState.failed') : t(msgStateKey(props.message.state)),
);
/** 底部本机时间：自己发送为本地发送时间，收到为本地接收时间。 */
const localTime = computed(() => {
  const value = props.message.localTs && props.message.localTs > 0 ? props.message.localTs : props.message.ts;
  return formatTime(value);
});
const stateClass = computed(() => {
  if (isMessageFailed.value) return 'msg-state msg-state--failed';
  if (props.message.state === 'sending') return 'msg-state msg-state--sending';
  return 'msg-state';
});
const quoteText = computed(() => {
  const q = props.quote;
  if (!q) return uiLabel('原消息不在当前记录中', 'Quoted message is not loaded');
  if (q.recalled || q.state === 'recalled') return t('chat.recalled');
  if (q.burnState === 'burned' || (q.text === null && (q.ttlSec ?? 0) > 0)) return uiLabel('已销毁', 'Burned');
  if (q.file) return `[${uiLabel('文件', 'File')}] ${q.file.name}`;
  return q.text ?? '';
});
const quoteName = computed(() => props.quote?.senderName ?? uiLabel('引用', 'Quote'));
const displayText = computed(() => {
  if (props.message.text) return props.message.text;
  if (props.message.state === 'undecryptable') return t('chat.msgState.undecryptable');
  return uiLabel('（空消息）', '(empty message)');
});

/** 阅后即焚倒计时：仅 counting 且 burnAt 有效时每 250ms tick，到 0 显示「销毁中…」。 */
const burnRemaining = ref(0);
let burnTimer: ReturnType<typeof setInterval> | null = null;
function stopBurnTick(): void {
  if (burnTimer !== null) {
    clearInterval(burnTimer);
    burnTimer = null;
  }
}
function updateBurnRemaining(): void {
  const at = typeof props.message.burnAt === 'number' ? props.message.burnAt : 0;
  burnRemaining.value = at > 0 ? Math.max(0, Math.ceil((at - Date.now()) / 1000)) : 0;
}
watch(
  isCounting,
  (on) => {
    stopBurnTick();
    if (on) {
      updateBurnRemaining();
      burnTimer = setInterval(updateBurnRemaining, 250);
    }
  },
  { immediate: true },
);
watch(
  () => props.message.burnAt,
  () => {
    if (isCounting.value) updateBurnRemaining();
  },
);
onBeforeUnmount(stopBurnTick);
const burnLabel = computed(() =>
  burnRemaining.value > 0
    ? uiLabel(`${burnRemaining.value} 秒后销毁`, `Burns in ${burnRemaining.value}s`)
    : uiLabel('销毁中…', 'Burning…'),
);
/** 安全富文本：仅来自 renderSafeRichText；已销毁不渲染原文。 */
const renderedHtml = computed(() => (isBurned.value ? '' : renderSafeRichText(props.message.text ?? '')));
const hasRichText = computed(
  () => !isBurned.value && typeof props.message.text === 'string' && props.message.text.length > 0,
);

/** 群聊发送回执：仅在已收到服务端 Ack 的本人文本消息上展示。 */
const receiptVisible = computed<boolean>(
  () =>
    props.conversation === 'group' &&
    own.value &&
    !isBurned.value &&
    props.message.kind === 1 &&
    Array.isArray(props.message.deliveredTo),
);
const deliveredNames = computed<string[]>(() => {
  const ids = props.message.deliveredTo ?? [];
  return ids.map((id) => {
    const lower = id.toLowerCase();
    const member = props.members.find((m) => m.id.toLowerCase() === lower);
    return member?.displayName || lower.slice(0, 8);
  });
});
const missingReceivers = computed<number>(() => {
  if (!receiptVisible.value) return 0;
  const delivered = new Set((props.message.deliveredTo ?? []).map((id) => id.toLowerCase()));
  return props.members.filter((m) => !m.isSelf).filter((m) => !delivered.has(m.id.toLowerCase())).length;
});

function openMenu(): void {
  if (isBurned.value) return;
  emit('menu', props.message);
}

function fileId(): string {
  return props.message.file?.id ?? props.transfer?.id ?? '';
}
function onAccept(): void {
  const id = fileId();
  if (id) emit('fileAccept', id);
}
function onReject(): void {
  const id = fileId();
  if (id) emit('fileReject', id);
}
function onCancel(): void {
  const id = fileId();
  if (id) emit('fileCancel', id);
}
function onRetry(): void {
  const id = fileId();
  if (id) emit('fileRetry', id);
}
</script>

<template>
  <view
    :id="`msg-${message.id}`"
    class="msg-row"
    :class="{ 'msg-row--own': own, 'msg-row--highlight': highlighted }"
    @longpress="openMenu"
    @contextmenu.prevent="openMenu"
  >
    <view
      v-if="!own && conversation === 'group'"
      class="msg-avatar"
      :style="{ background: avatarGradient(message.senderId) }"
    >
      <text>{{ initialOf(message.senderName) }}</text>
    </view>

    <view class="msg-main">
      <view class="msg-header" :class="{ 'msg-header--own': own }">
        <text class="msg-sender">{{ message.senderName }}</text>
        <text class="msg-send-time">{{ formatTime(message.ts) }}</text>
      </view>

      <view
        v-if="recalled"
        class="msg-bubble msg-bubble--recalled"
      >
        <text>{{ t('chat.recalled') }}</text>
      </view>

      <view
        v-else-if="message.file && hasFile"
        class="msg-bubble msg-bubble--file"
      >
        <FileCard
          :transfer-id="fileId()"
          :file-name="message.file.name"
          :file-size="message.file.size"
          :previewable="fileClass.previewable"
          :preview-kind="fileClass.previewKind"
          :state="transferState"
          :bytes-done="transferDone"
          :bytes-total="transferTotal"
          :direction="transferDirection"
          :error-text="errorText"
          :thumbnail="transfer?.thumbnail ?? null"
          compact
          @preview="emit('filePreview', message)"
          @forward="emit('fileForward', message)"
          @save-personal="emit('fileSavePersonal', message)"
          @save-as="emit('fileSaveAs', message)"
          @accept="onAccept"
          @reject="onReject"
          @cancel="onCancel"
          @retry="onRetry"
        />
      </view>

      <view v-else class="msg-bubble" :class="{ 'msg-bubble--own': own }">
        <view v-if="message.replyTo && !isBurned" class="msg-quote">
          <text class="msg-quote__name">{{ quoteName }}</text>
          <text class="msg-quote__text">{{ quoteText }}</text>
        </view>
        <view v-if="isBurned" class="burn-placeholder">
          <UiIcon name="timer" :size="14" />
          <text>{{ uiLabel('已销毁', 'Burned') }}</text>
        </view>
        <template v-else>
          <view v-if="isCounting" class="burn-countdown">
            <UiIcon name="timer" :size="12" />
            <text>{{ burnLabel }}</text>
          </view>
          <rich-text v-if="hasRichText" class="msg-rich" :nodes="renderedHtml" />
          <text v-else class="msg-text" selectable>{{ displayText }}</text>
        </template>
      </view>

      <view class="msg-meta">
        <text v-if="own && (message.state !== 'received' || isMessageFailed)" :class="stateClass">{{ stateLabel }}</text>
        <text>{{ localTime }}</text>
        <view
          v-if="!isBurned"
          class="msg-more"
          role="button"
          :aria-label="uiLabel('更多操作', 'More actions')"
          :title="uiLabel('更多操作', 'More actions')"
          @tap.stop="openMenu"
        >
          <UiIcon name="more" :size="16" />
        </view>
      </view>
      <view v-if="receiptVisible" class="msg-receipt" :class="{ 'msg-receipt--warn': missingReceivers > 0 }">
        <view class="msg-receipt__line msg-receipt__list">
          <UiIcon name="check" :size="12" />
          <text>{{ deliveredNames.length > 0 ? deliveredNames.join(uiLabel('、', ', ')) : uiLabel('无', 'None') }}</text>
        </view>
        <view v-if="missingReceivers > 0" class="msg-receipt__line msg-receipt__warn">
          <UiIcon name="clock" :size="12" />
          <text>{{ uiLabel(`未接收 ${missingReceivers}`, `${missingReceivers} pending`) }}</text>
        </view>
      </view>
    </view>
    <view
      v-if="showRetry"
      class="msg-retry"
      role="button"
      :aria-label="uiLabel('重发消息', 'Resend message')"
      :title="uiLabel('重发消息', 'Resend message')"
      @tap.stop="emit('retry', message)"
    >
      <UiIcon name="refresh" :size="17" />
    </view>
  </view>
</template>

<style scoped>
.msg-receipt__line {
  display: inline-flex;
  align-items: center;
  gap: 4px;
}

.msg-more {
  min-width: 32px;
  min-height: 32px;
  width: auto;
  height: auto;
  border-radius: var(--radius-sm);
}

.msg-retry {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 32px;
  height: 32px;
  margin-top: 20px;
  border-radius: 10px;
  color: var(--danger);
  background: var(--danger-soft);
  flex-shrink: 0;
}

.msg-retry:active {
  opacity: 0.72;
}
</style>
