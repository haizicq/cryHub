<script setup lang="ts">
/**
 * 消息气泡：自己的靠右，他人靠左；悬停只露 2 个动作（docs/06 §7.2）。
 * 更多动作（复制/转发/撤回）进自绘菜单；右键菜单同源（docs/06 §13）。
 */
import {
  Check,
  CheckCheck,
  CircleAlert,
  Clock,
  Copy,
  CornerUpLeft,
  Ellipsis,
  Forward,
  Timer,
  Undo2,
} from 'lucide-vue-next';
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue';

import type { Member, Message, Transfer } from '@/bridge/types';
import { t } from '@/i18n';
import { formatClock } from '@/utils/format';
import { renderSafeRichText } from '@/utils/richtext';

import FileCard from './FileCard.vue';
import IconButton from './IconButton.vue';

const props = withDefaults(
  defineProps<{
    message: Message;
    transfer?: Transfer | null;
    highlight?: boolean;
    /** 2.1：单聊会话中隐藏转发等群聊专用动作。 */
    direct?: boolean;
    directPeerName?: string | null;
    /** 2.2：当前信道有效个人昵称（单聊自己行显示「昵称 → 对方」）。 */
    selfName?: string | null;
    /** 信道成员列表（群聊发送回执展示接收成员名与未接收人数）。 */
    members?: Member[];
  }>(),
  { transfer: null, highlight: false, direct: false, directPeerName: null, selfName: null, members: () => [] },
);

const emit = defineEmits<{
  reply: [messageId: string];
  retry: [messageId: string];
  copy: [text: string];
  forward: [message: Message];
  recall: [message: Message];
  fileDownload: [message: Message];
  fileForward: [message: Message];
  filePreview: [message: Message];
  fileOpenLocal: [message: Message];
  fileAccept: [message: Message];
  fileReject: [message: Message];
  fileCancel: [message: Message];
}>();

const stateLabel = computed<string>(() => {
  switch (props.message.state) {
    case 'sending':
      return t('发送中');
    case 'pending':
      return t('待发送');
    case 'sent':
      return t('已发送');
    case 'delivered':
      return t('已送达');
    case 'failed':
      return t('未送达');
    case 'recalled':
      return t('已撤回');
    case 'undecryptable':
      return t('无法解密');
    default:
      return t('已接收');
  }
});

const isFailed = computed(() => props.message.state === 'failed');

/** 上方发送者名称（每条消息都显示）。 */
const senderDisplayName = computed<string>(() => {
  if (props.message.mine) return props.selfName || props.message.senderName || t('我');
  return props.message.senderName || props.message.senderId.slice(0, 8);
});
/** 底部本机时间：自己发送为本地发送时间，收到为本地接收时间。 */
const localTime = computed<string>(() => {
  const value = props.message.localTs && props.message.localTs > 0 ? props.message.localTs : props.message.ts;
  return formatClock(value);
});

/** 群聊发送回执：仅在已收到服务端 Ack 的本人文本消息上展示。 */
const receiptVisible = computed<boolean>(
  () =>
    !props.direct &&
    props.message.mine &&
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
  const others = props.members.filter((m) => !m.isSelf);
  return others.filter((m) => !delivered.has(m.id.toLowerCase())).length;
});

/** 2.3：纯文件消息（时间线合成的文件卡）：只提供文件动作，不提供回复/转发/撤回菜单与重发。 */
const isFileOnly = computed(() => props.message.file !== null && props.message.text === null);

/* 阅后即焚：只由 burnState / burnAt 判定（不修改既有 state 标签）。 */
const burnState = computed(() => props.message.burnState ?? 'none');
const isBurned = computed(() => burnState.value === 'burned');
const isCounting = computed(
  () => burnState.value === 'counting' && typeof props.message.burnAt === 'number',
);
const nowTick = ref(Date.now());
let burnTimer: number | null = null;

function stopBurnTimer(): void {
  if (burnTimer !== null) {
    window.clearInterval(burnTimer);
    burnTimer = null;
  }
}

watch(
  isCounting,
  (counting) => {
    stopBurnTimer();
    if (!counting) return;
    nowTick.value = Date.now();
    burnTimer = window.setInterval(() => {
      nowTick.value = Date.now();
    }, 250);
  },
  { immediate: true },
);

const remainingSec = computed<number>(() => {
  const burnAt = typeof props.message.burnAt === 'number' ? props.message.burnAt : 0;
  return Math.max(0, Math.ceil((burnAt - nowTick.value) / 1000));
});
const countdownText = computed<string>(() =>
  remainingSec.value > 0 ? t('{n} 秒后销毁', { n: remainingSec.value }) : t('销毁中…'),
);
/** 倒计时归零（等待后端销毁事件）或已销毁：禁止复制/转发/回复/撤回/保存。 */
const actionsLocked = computed(
  () => isBurned.value || (isCounting.value && remainingSec.value <= 0),
);
const renderedHtml = computed<string>(() =>
  isBurned.value ? '' : renderSafeRichText(props.message.text ?? ''),
);

const transferActiveStates = new Set(['queued', 'offering', 'transferring', 'paused', 'verifying']);
const transferInProgress = computed(
  () => props.transfer !== null && transferActiveStates.has(props.transfer.state),
);

const transferProgress = computed<number | null>(() => {
  const transfer = props.transfer;
  if (!transfer || !transferInProgress.value || transfer.bytesTotal <= 0) return null;
  return transfer.bytesDone / transfer.bytesTotal;
});

const menuOpen = ref(false);

function toggleMenu(event: MouseEvent): void {
  event.stopPropagation();
  if (actionsLocked.value) return;
  menuOpen.value = !menuOpen.value;
}

function closeMenu(): void {
  menuOpen.value = false;
}

function onContextMenu(event: MouseEvent): void {
  if (props.message.recalled || actionsLocked.value) return;
  event.preventDefault();
  if (isFileOnly.value) return;
  menuOpen.value = true;
}

function onDocumentPointer(event: MouseEvent): void {
  if (!menuOpen.value) return;
  const target = event.target as HTMLElement | null;
  if (target?.closest('.bubble-menu, .hover-tools') !== null) return;
  closeMenu();
}

function onDocumentKey(event: KeyboardEvent): void {
  if (event.key === 'Escape') closeMenu();
}

onMounted(() => {
  document.addEventListener('pointerdown', onDocumentPointer);
  document.addEventListener('keydown', onDocumentKey);
});

onBeforeUnmount(() => {
  stopBurnTimer();
  document.removeEventListener('pointerdown', onDocumentPointer);
  document.removeEventListener('keydown', onDocumentKey);
});

function copy(): void {
  closeMenu();
  if (actionsLocked.value) return;
  if (props.message.text !== null) emit('copy', props.message.text);
}

function forward(): void {
  closeMenu();
  if (actionsLocked.value) return;
  emit('forward', props.message);
}

function recall(): void {
  closeMenu();
  if (actionsLocked.value) return;
  emit('recall', props.message);
}

function reply(): void {
  if (actionsLocked.value) return;
  emit('reply', props.message.id);
}

function fileAction(
  kind: 'download' | 'forward' | 'preview' | 'openLocal' | 'accept' | 'reject' | 'cancel',
): void {
  const message = props.message;
  if (kind === 'download') emit('fileDownload', message);
  else if (kind === 'forward') emit('fileForward', message);
  else if (kind === 'preview') emit('filePreview', message);
  else if (kind === 'openLocal') emit('fileOpenLocal', message);
  else if (kind === 'accept') emit('fileAccept', message);
  else if (kind === 'reject') emit('fileReject', message);
  else emit('fileCancel', message);
}
</script>

<template>
  <div
    :id="`msg-${message.id}`"
    class="row"
    :class="{ mine: message.mine, highlight }"
    @contextmenu="onContextMenu"
  >
    <div class="stack">
      <div class="sender-row" :class="{ own: message.mine }">
        <span class="sender">{{ senderDisplayName }}</span>
        <span class="sender-time">{{ formatClock(message.ts) }}</span>
      </div>

      <div class="bubble-line">
        <div class="bubble" :class="{ own: message.mine, failed: isFailed, 'bubble--file': !!message.file }">
        <p v-if="message.recalled" class="recalled">{{ t('已撤回') }}</p>
        <p v-else-if="message.state === 'undecryptable'" class="recalled">{{ t('无法解密') }}</p>
        <p v-else-if="isBurned" class="burn-placeholder">
          <Timer class="glyph" aria-hidden="true" />
          {{ t('已销毁') }}
        </p>
        <FileCard
          v-else-if="message.file"
          :file="message.file"
          :transfer-id="transfer?.id ?? null"
          stacked
          :state="transfer?.state ?? null"
          :direction="transfer?.direction ?? null"
          :progress="transferProgress"
          :done="transfer?.state === 'done'"
          :thumbnail="transfer?.thumbnail ?? null"
          :allow-forward="!direct"
          @download="fileAction('download')"
          @forward="fileAction('forward')"
          @preview="fileAction('preview')"
          @open-local="fileAction('openLocal')"
          @accept="fileAction('accept')"
          @reject="fileAction('reject')"
          @cancel="fileAction('cancel')"
        />
        <div v-else class="bubble-text" v-html="renderedHtml"></div>

        <span class="meta">
          <span
            v-if="isCounting && !isBurned"
            class="burn-countdown"
            :data-burn-at="message.burnAt"
            :title="countdownText"
          >
            <Timer class="glyph" aria-hidden="true" />
            {{ countdownText }}
          </span>
          <span class="time">{{ localTime }}</span>
          <span v-if="!isFileOnly" class="state" :aria-label="stateLabel" :title="stateLabel">
            <Clock v-if="message.state === 'sending' || message.state === 'pending'" class="glyph" aria-hidden="true" />
            <Check v-else-if="message.state === 'sent'" class="glyph" aria-hidden="true" />
            <CheckCheck v-else-if="message.state === 'delivered'" class="glyph" aria-hidden="true" />
            <button
              v-else-if="isFailed"
              type="button"
              class="retry tip"
              :aria-label="t('重发消息')"
              :data-tip="t('重发消息')"
              @click="emit('retry', message.id)"
            >
              <CircleAlert class="glyph danger" aria-hidden="true" />
            </button>
          </span>
        </span>

        <div v-if="receiptVisible" class="receipt" :class="{ warn: missingReceivers > 0 }">
          <span class="receipt-list">
            {{ t('已接收') }}：{{ deliveredNames.length > 0 ? deliveredNames.join('、') : t('无') }}
          </span>
          <span v-if="missingReceivers > 0" class="receipt-warn">
            {{ t('还有 {count} 人未接收（不在线）', { count: missingReceivers }) }}
          </span>
        </div>

        <div v-if="menuOpen && !isFileOnly && !actionsLocked" class="bubble-menu" role="menu" :aria-label="t('消息操作')">
          <button
            v-if="!message.recalled && message.text !== null"
            type="button"
            class="menu-item"
            role="menuitem"
            @click="copy"
          >
            <Copy class="menu-glyph" aria-hidden="true" />
            {{ t('复制') }}
          </button>
          <button
            v-if="!message.recalled && !isBurned && !direct"
            type="button"
            class="menu-item"
            role="menuitem"
            @click="forward"
          >
            <Forward class="menu-glyph" aria-hidden="true" />
            {{ t('转发') }}
          </button>
          <button
            v-if="message.mine && !message.recalled && !isBurned"
            type="button"
            class="menu-item danger"
            role="menuitem"
            @click="recall"
          >
            <Undo2 class="menu-glyph" aria-hidden="true" />
            {{ t('撤回') }}
          </button>
        </div>
      </div>

      <!-- 回复 / 更多操作：移动到消息条（气泡）后面 -->
      <div v-if="!isFileOnly && !isBurned" class="hover-tools">
          <IconButton
            :label="t('引用回复')"
            :tip="t('回复')"
            :disabled="actionsLocked"
            @click="reply"
          >
            <CornerUpLeft />
          </IconButton>
          <IconButton
            :label="t('更多操作')"
            :tip="t('更多')"
            :pressed="menuOpen"
            :disabled="actionsLocked"
            @click="toggleMenu"
          >
            <Ellipsis />
          </IconButton>
        </div>
      </div>
    </div>
  </div>
</template>

<style scoped>
.row {
  position: relative;
  display: flex;
  align-items: flex-end;
  gap: var(--space-2);
  padding: 3px var(--space-4);
  border-radius: var(--radius-control);
  animation: bubble-in var(--dur-fast) var(--ease-out);
}

.row.mine {
  flex-direction: row;
}

.row.highlight {
  background: var(--accent-soft);
  transition: background 300ms var(--ease-out);
}

.stack {
  display: flex;
  flex: 1 1 auto;
  width: 100%;
  flex-direction: column;
  align-items: flex-start;
  gap: 2px;
  max-width: none;
  min-width: 0;
}

.row.mine .stack {
  align-items: flex-end;
  width: 100%;
}

.bubble-line {
  display: flex;
  align-items: flex-end;
  gap: 6px;
  width: 100%;
  max-width: 100%;
  min-width: 0;
}

.row.mine .bubble-line {
  justify-content: flex-end;
}

/* 自己发出的消息：图标在消息条左侧，气泡仍贴右边缘 */
.row.mine .bubble {
  order: 2;
}

.row.mine .hover-tools {
  order: 1;
}

.sender {
  padding-left: 2px;
  color: var(--text-muted);
  font-size: var(--fs-badge);
}

.sender-row {
  display: flex;
  align-items: baseline;
  gap: 6px;
  width: 100%;
  min-width: 0;
}

.sender-row.own {
  justify-content: flex-end;
}

.sender-time {
  color: var(--text-muted);
  font-size: var(--fs-numeric);
  font-variant-numeric: tabular-nums;
  flex-shrink: 0;
}

.bubble {
  position: relative;
  max-width: var(--bubble-max);
  min-width: 0;
  padding: 10px 14px 7px;
  border-radius: var(--radius-bubble) var(--radius-bubble) var(--radius-bubble) 4px;
  background: var(--surface-3);
  border: 1px solid var(--surface-border);
  color: var(--text-primary);
  box-shadow: 0 8px 22px rgba(0, 0, 0, 0.12);
}

.bubble.own {
  border-radius: var(--radius-bubble) var(--radius-bubble) 4px var(--radius-bubble);
  background: linear-gradient(135deg, var(--bg-own), color-mix(in srgb, var(--bg-own) 70%, var(--accent-2) 30%));
  border-color: rgba(79, 140, 255, 0.2);
  box-shadow: 0 10px 26px rgba(27, 42, 68, 0.28);
}

.bubble.failed {
  border-color: var(--danger);
}

/* 文件消息条：宽度随文件名长度自适应，最大为聊天区域宽度的 80%，超出后省略号截断。 */
.bubble--file {
  width: fit-content;
  max-width: 80%;
}

.bubble--file .file-card {
  width: fit-content;
  max-width: 100%;
  min-width: 0;
}

.text {
  font-size: var(--fs-body);
  line-height: var(--lh-body);
  white-space: pre-wrap;
  word-break: break-word;
}

.bubble-text {
  font-size: 14px;
  line-height: 1.55;
  word-break: break-word;
}
.bubble-text :deep(p) {
  margin: 0;
}
.bubble-text :deep(p + p),
.bubble-text :deep(p + ul),
.bubble-text :deep(p + ol),
.bubble-text :deep(p + blockquote),
.bubble-text :deep(p + pre),
.bubble-text :deep(ul + p),
.bubble-text :deep(ol + p),
.bubble-text :deep(blockquote + p),
.bubble-text :deep(pre + p) {
  margin-top: 8px;
}
.bubble-text :deep(h1),
.bubble-text :deep(h2),
.bubble-text :deep(h3),
.bubble-text :deep(h4) {
  margin: 8px 0 4px;
  line-height: 1.35;
  font-weight: 700;
}
.bubble-text :deep(h1) {
  font-size: 18px;
}
.bubble-text :deep(h2) {
  font-size: 16px;
}
.bubble-text :deep(h3),
.bubble-text :deep(h4) {
  font-size: 14px;
}
.bubble-text :deep(ul),
.bubble-text :deep(ol) {
  margin: 4px 0;
  padding-left: 20px;
}
.bubble-text :deep(blockquote) {
  margin: 6px 0;
  padding: 2px 10px;
  border-left: 3px solid var(--border-strong, var(--surface-border));
  color: var(--text-secondary);
}
.bubble-text :deep(code) {
  padding: 1px 5px;
  border-radius: 4px;
  background: rgba(255, 255, 255, 0.08);
  font-family: 'JetBrains Mono', ui-monospace, SFMono-Regular, Menlo, monospace;
  font-size: 12px;
}
.bubble-text :deep(pre) {
  margin: 6px 0;
  padding: 8px 10px;
  border-radius: 8px;
  background: rgba(0, 0, 0, 0.24);
  overflow-x: auto;
  max-width: 100%;
}
.bubble-text :deep(pre code) {
  padding: 0;
  background: transparent;
  font-size: 13px;
  white-space: pre;
}
.bubble-text :deep(a) {
  color: var(--accent);
  text-decoration: underline;
  word-break: break-all;
}
.bubble-text :deep(hr) {
  margin: 8px 0;
  border: 0;
  border-top: 1px solid var(--surface-border);
}
.bubble-text :deep(span[style]) {
  white-space: pre-wrap;
}
.bubble-text :deep(table) {
  width: 100%;
  max-width: 100%;
  margin: 8px 0;
  border-collapse: collapse;
  table-layout: auto;
  display: block;
  overflow-x: auto;
  font-size: 13px;
  line-height: 1.45;
}
.bubble-text :deep(thead),
.bubble-text :deep(tbody) {
  display: table;
  width: 100%;
  border-collapse: collapse;
}
.bubble-text :deep(tr) {
  border-bottom: 1px solid var(--surface-border);
}
.bubble-text :deep(th),
.bubble-text :deep(td) {
  padding: 6px 10px;
  border: 1px solid var(--surface-border);
  text-align: left;
  vertical-align: top;
  word-break: break-word;
}
.bubble-text :deep(th) {
  background: rgba(255, 255, 255, 0.06);
  font-weight: 600;
}
.burn-countdown {
  display: inline-flex;
  align-items: center;
  gap: 3px;
  margin-right: 2px;
  color: var(--accent);
  font-size: var(--fs-numeric);
  font-variant-numeric: tabular-nums;
}
.burn-countdown .glyph {
  color: var(--accent);
}
.burn-placeholder {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  margin: 0;
  color: var(--text-muted);
  font-size: var(--fs-compact);
  font-style: italic;
}
.burn-placeholder .glyph {
  width: 14px;
  height: 14px;
  stroke-width: 2;
}

.recalled {
  color: var(--text-muted);
  font-size: var(--fs-compact);
  font-style: italic;
}

.meta {
  display: flex;
  align-items: center;
  justify-content: flex-end;
  gap: 4px;
  margin-top: 2px;
}

.time {
  color: var(--text-muted);
  font-size: var(--fs-numeric);
  font-variant-numeric: tabular-nums;
}

.glyph {
  width: 13px;
  height: 13px;
  stroke-width: 2;
  color: var(--text-muted);
}

.glyph.danger {
  color: var(--danger);
}

.retry {
  position: relative;
  display: inline-flex;
  align-items: center;
}

.hover-tools {
  display: flex;
  flex-shrink: 0;
  gap: 2px;
  align-self: flex-end;
  margin-bottom: 4px;
  opacity: 0;
  pointer-events: none;
  transition: opacity var(--dur-fast) var(--ease-out);
}

.row:hover .hover-tools,
.row:focus-within .hover-tools {
  opacity: 1;
  pointer-events: auto;
}

.bubble-menu {
  position: absolute;
  top: calc(100% + 4px);
  right: var(--space-2);
  min-width: 132px;
  padding: var(--space-1);
  border-radius: var(--radius-control);
  background: var(--bg-elevated);
  border: 1px solid var(--border-subtle);
  box-shadow: var(--shadow-panel);
  z-index: var(--z-panel);
  animation: fade-up var(--dur-fast) var(--ease-out);
}

.row.mine .bubble-menu {
  right: auto;
  left: var(--space-2);
}

.menu-item {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  width: 100%;
  height: 30px;
  padding: 0 var(--space-2);
  border-radius: 6px;
  color: var(--text-primary);
  font-size: var(--fs-compact);
  text-align: left;
}

.menu-item:hover {
  background: var(--hover);
}

.menu-item.danger {
  color: var(--danger);
}

.menu-glyph {
  width: 15px;
  height: 15px;
  stroke-width: var(--icon-stroke);
}

@media (prefers-reduced-motion: reduce) {
  .row {
    animation: none;
  }
}

.receipt {
  display: flex;
  flex-wrap: wrap;
  gap: 4px 8px;
  margin-top: 4px;
  font-size: 11px;
  line-height: 1.4;
  color: var(--text-muted);
}

.receipt.warn .receipt-list {
  color: var(--text-secondary);
}

.receipt-warn {
  color: var(--warning, #f2b84b);
}
</style>
