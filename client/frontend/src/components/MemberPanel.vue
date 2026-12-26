<script setup lang="ts">
/**
 * 成员面板 260px（docs/06 §2、§7.4）：
 * 在线/离线分组 + 状态点 + 指纹缩写 + 公钥冲突展开 + 移除成员。
 */
import {
  ArrowDownToLine,
  ArrowUpFromLine,
  Check,
  Copy,
  Crown,
  Download,
  ExternalLink,
  Eye,
  FileArchive,
  FileImage,
  FileText,
  FolderDown,
  FolderInput,
  Forward,
  Lock,
  MessageSquare,
  PanelRightClose,
  ShieldAlert,
  ShieldCheck,
  UserMinus,
  X,
} from 'lucide-vue-next';
import { computed, ref } from 'vue';
import type { Component } from 'vue';

import type { Attachment, Member } from '@/bridge/types';
import { t } from '@/i18n';
import { canPreview, encryptionSummary } from '@/utils/files';
import { formatBytes, formatUnread, shortFingerprint } from '@/utils/format';

import IconButton from './IconButton.vue';
import TerminalBadge from './TerminalBadge.vue';

const props = withDefaults(
  defineProps<{
    online: Member[];
    offline: Member[];
    isOwner: boolean;
    /** 2.1：完整 16 字符信道标识（核心面板必须展示且可复制）。 */
    channelId: string;
    /** 2.3：当前会话附件（右栏下 1/3 可滚动；无附件时隐藏附件区）。 */
    attachments?: Attachment[];
    /** 2.3：单聊不提供转发入口。 */
    isDirect?: boolean;
  }>(),
  { attachments: () => [], isDirect: false },
);

const emit = defineEmits<{
  close: [];
  remove: [memberId: string];
  /** 2.1：从成员面板打开与该成员的 1:1 单聊。 */
  direct: [memberId: string];
  copyChannelId: [channelId: string];
  /** 2.3：右栏附件动作（参数均为 transferId）。 */
  attachmentAccept: [transferId: string];
  attachmentReject: [transferId: string];
  attachmentCancel: [transferId: string];
  attachmentPreview: [transferId: string];
  attachmentOpenLocal: [transferId: string];
  attachmentSave: [transferId: string];
  /** 2.5：把已完成附件转存到个人文件（payload 为附件项，App 取 id 作为 transferId）。 */
  attachmentSavePersonal: [attachment: Attachment];
  attachmentForward: [transferId: string];
}>();

const statusText = computed<Record<Member['status'], string>>(() => ({
  online: t('在线'),
  away: t('离开'),
  offline: t('离线'),
}));

const expanded = ref<string | null>(null);

function toggle(memberId: string): void {
  expanded.value = expanded.value === memberId ? null : memberId;
}

/* ------------------------------------------------------------------ */
/* 2.3 右栏附件                                                         */
/* ------------------------------------------------------------------ */

const attachmentActiveStates = new Set(['queued', 'offering', 'transferring', 'paused', 'verifying']);

function isAttachmentActive(item: Attachment): boolean {
  return attachmentActiveStates.has(item.state);
}

function attachmentStateLabel(item: Attachment): string {
  switch (item.state) {
    case 'queued':
      return t('排队中');
    case 'offering':
      return item.direction === 'in' ? t('待接收') : t('等待对方接收');
    case 'transferring':
      return t('传输中');
    case 'paused':
      return t('已暂停');
    case 'verifying':
      return t('校验中');
    case 'done':
      return t('已完成');
    case 'failed':
      return t('传输失败');
    case 'canceled':
      return t('已取消');
  }
}

function attachmentIcon(item: Attachment): Component {
  if (item.previewKind === 'image') return FileImage;
  if (/\.(zip|7z|rar|tar|gz)$/i.test(item.file.name)) return FileArchive;
  return FileText;
}

function attachmentEncryptionNote(item: Attachment): string {
  return encryptionSummary(item.encryption);
}

/** 2.3：内联预览只放行 图片(png/jpg/jpeg/gif/bmp)/txt/csv/markdown（与后端能力取交集）。 */
function isAttachmentPreviewable(item: Attachment): boolean {
  return item.previewable && canPreview(item.file.name, item.file.mime, item.file.size);
}
</script>

<template>
  <aside class="panel" :aria-label="t('成员面板')">
    <header class="head">
      <span class="title">{{ t('成员') }}</span>
      <IconButton :label="t('收起成员面板')" :tip="t('收起')" @click="emit('close')">
        <PanelRightClose />
      </IconButton>
    </header>

    <div class="body">
      <section class="channel-id-card" :aria-label="t('信道标识')">
        <div class="ci-text">
          <span class="ci-label">{{ t('信道标识') }}</span>
          <code class="ci-full mono">{{ channelId }}</code>
        </div>
        <button
          type="button"
          class="ci-copy"
          :aria-label="t('复制信道 ID')"
          :title="t('复制信道 ID')"
          @click="emit('copyChannelId', channelId)"
        >
          <Copy class="ci-glyph" aria-hidden="true" />
          {{ t('复制') }}
        </button>
      </section>

      <section class="group">
        <h2 class="group-title">{{ t('在线 {count}', { count: online.length }) }}</h2>
        <ul>
          <li v-for="member in online" :key="member.id">
            <div class="member" :class="{ conflict: member.trust === 'conflict' }">
              <span
                class="dot"
                :class="member.status"
                role="img"
                :aria-label="statusText[member.status]"
              />
              <span class="fp mono">{{ shortFingerprint(member.fingerprint) }}</span>
              <span class="name">{{ member.displayName }}</span>
              <TerminalBadge :type="member.terminalType" />
              <Crown
                v-if="member.isSelf && isOwner"
                class="crown"
                :aria-label="t('所有者')"
              />
              <span v-if="member.isSelf" class="self">{{ t('(我)') }}</span>
              <span
                v-if="(member.unread ?? 0) > 0"
                class="unread-badge"
                :aria-label="t('{count} 条单聊未读', { count: member.unread ?? 0 })"
              >
                {{ formatUnread(member.unread ?? 0) }}
              </span>
              <button
                v-if="!member.isSelf"
                type="button"
                class="direct-btn tip"
                :aria-label="t('与 {name} 单聊', { name: member.displayName })"
                :data-tip="t('单聊')"
                @click="emit('direct', member.id)"
              >
                <MessageSquare class="inline-glyph" aria-hidden="true" />
              </button>
              <button
                v-if="member.trust === 'conflict'"
                type="button"
                class="alert tip"
                :aria-label="t('公钥冲突，查看指纹')"
                :data-tip="t('查看指纹')"
                @click="toggle(member.id)"
              >
                <ShieldAlert class="alert-glyph" aria-hidden="true" />
              </button>
              <IconButton
                v-if="isOwner && !member.isSelf"
                class="remove"
                :label="t('移除成员')"
                :tip="t('移除')"
                tone="danger"
                @click="emit('remove', member.id)"
              >
                <UserMinus />
              </IconButton>
            </div>
            <div v-if="expanded === member.id" class="fingerprint">
              <span class="mono">{{ member.fingerprint }}</span>
              <span class="fp-note">{{ t('公钥已变更，请带外核对') }}</span>
            </div>
          </li>
        </ul>
      </section>

      <section class="group">
        <h2 class="group-title">{{ t('离线 {count}', { count: offline.length }) }}</h2>
        <ul>
          <li v-for="member in offline" :key="member.id">
            <div class="member" :class="{ conflict: member.trust === 'conflict' }">
              <span
                class="dot"
                :class="member.status"
                role="img"
                :aria-label="statusText[member.status]"
              />
              <span class="fp mono">{{ shortFingerprint(member.fingerprint) }}</span>
              <span class="name">{{ member.displayName }}</span>
              <TerminalBadge :type="member.terminalType" />
              <Crown
                v-if="member.isSelf && isOwner"
                class="crown"
                :aria-label="t('所有者')"
              />
              <span
                v-if="(member.unread ?? 0) > 0"
                class="unread-badge"
                :aria-label="t('{count} 条单聊未读', { count: member.unread ?? 0 })"
              >
                {{ formatUnread(member.unread ?? 0) }}
              </span>
              <button
                v-if="!member.isSelf"
                type="button"
                class="direct-btn tip"
                :aria-label="t('与 {name} 单聊', { name: member.displayName })"
                :data-tip="t('单聊')"
                @click="emit('direct', member.id)"
              >
                <MessageSquare class="inline-glyph" aria-hidden="true" />
              </button>
              <button
                v-if="member.trust === 'conflict'"
                type="button"
                class="alert tip"
                :aria-label="t('公钥冲突，查看指纹')"
                :data-tip="t('查看指纹')"
                @click="toggle(member.id)"
              >
                <ShieldAlert class="alert-glyph" aria-hidden="true" />
              </button>
              <IconButton
                v-if="isOwner && !member.isSelf"
                class="remove"
                :label="t('移除成员')"
                :tip="t('移除')"
                tone="danger"
                @click="emit('remove', member.id)"
              >
                <UserMinus />
              </IconButton>
            </div>
            <div v-if="expanded === member.id" class="fingerprint">
              <span class="mono">{{ member.fingerprint }}</span>
              <span class="fp-note">{{ t('公钥已变更，请带外核对') }}</span>
            </div>
          </li>
        </ul>
      </section>
    </div>

    <section v-if="attachments.length > 0" class="attachments" :aria-label="t('会话附件')">
      <header class="att-head">
        <span class="att-title">
          <FolderDown class="att-title-glyph" aria-hidden="true" />
          {{ t('附件') }}
          <span class="att-count" :aria-label="t('{count} 个附件', { count: attachments.length })">
            {{ attachments.length }}
          </span>
        </span>
      </header>

      <ul class="att-list">
        <li v-for="item in attachments" :key="item.id" class="att-row">
          <div class="att-top">
            <span class="att-icon" aria-hidden="true">
              <component :is="attachmentIcon(item)" class="att-glyph" />
            </span>
            <span class="att-main">
              <span class="att-name-line">
                <span
                  class="att-enc"
                  :aria-label="t('加密状态') + '：' + attachmentEncryptionNote(item)"
                  :title="attachmentEncryptionNote(item)"
                >
                  <Lock
                    v-if="item.encryption.atRest === 'encrypted'"
                    class="att-enc-glyph encrypted"
                    aria-hidden="true"
                  />
                  <ShieldCheck v-else class="att-enc-glyph source" aria-hidden="true" />
                </span>
                <span class="att-name" :title="item.file.name">{{ item.file.name }}</span>
              </span>
              <span class="att-meta">
                <span>{{ formatBytes(item.file.size) }}</span>
                <span aria-hidden="true">·</span>
                <span>{{ attachmentStateLabel(item) }}</span>
                <span
                  class="att-dir"
                  :aria-label="item.direction === 'in' ? t('接收') : t('发送')"
                  :title="item.direction === 'in' ? t('接收') : t('发送')"
                >
                  <ArrowDownToLine v-if="item.direction === 'in'" class="att-dir-glyph" aria-hidden="true" />
                  <ArrowUpFromLine v-else class="att-dir-glyph" aria-hidden="true" />
                </span>
              </span>
            </span>
          </div>

          <div class="att-actions">
            <template v-if="item.state === 'offering'">
              <IconButton
                :label="t('接收文件')"
                :tip="t('接收')"
                tone="accent"
                @click="emit('attachmentAccept', item.id)"
              >
                <Check />
              </IconButton>
              <IconButton
                :label="t('拒绝文件')"
                :tip="t('拒绝')"
                @click="emit('attachmentReject', item.id)"
              >
                <X />
              </IconButton>
            </template>
            <IconButton
              v-else-if="isAttachmentActive(item)"
              :label="t('取消传输')"
              :tip="t('取消')"
              @click="emit('attachmentCancel', item.id)"
            >
              <X />
            </IconButton>
            <template v-else-if="item.state === 'done'">
              <IconButton
                v-if="isAttachmentPreviewable(item)"
                :label="t('预览文件')"
                :tip="t('预览')"
                @click="emit('attachmentPreview', item.id)"
              >
                <Eye />
              </IconButton>
              <IconButton
                v-if="item.openable"
                :label="t('用本地软件打开')"
                :tip="t('本地打开')"
                @click="emit('attachmentOpenLocal', item.id)"
              >
                <ExternalLink />
              </IconButton>
              <IconButton
                :label="t('下载或另存为')"
                :tip="t('另存为')"
                @click="emit('attachmentSave', item.id)"
              >
                <Download />
              </IconButton>
              <IconButton
                :label="t('转存到个人文件')"
                :tip="t('转存到个人文件')"
                @click="emit('attachmentSavePersonal', item)"
              >
                <FolderInput />
              </IconButton>
              <IconButton
                v-if="!isDirect"
                :label="t('转发到其他信道')"
                :tip="t('转发')"
                @click="emit('attachmentForward', item.id)"
              >
                <Forward />
              </IconButton>
            </template>
          </div>
        </li>
      </ul>
    </section>
  </aside>
</template>

<style scoped>
.panel {
  display: flex;
  flex-direction: column;
  width: var(--member-panel-width);
  flex: 0 0 var(--member-panel-width);
  background: transparent;
  border: 0;
}

.head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  height: 64px;
  padding: 0 10px 0 18px;
  border-bottom: 1px solid var(--surface-border);
  background: var(--titlebar-bg);
  backdrop-filter: blur(18px) saturate(120%);
}

.title {
  font-size: var(--fs-compact);
  font-weight: 600;
  color: var(--text-secondary);
}

.body {
  flex: 1 1 auto;
  overflow-y: auto;
  padding: 10px;
  min-height: 0;
}

.attachments {
  display: flex;
  flex-direction: column;
  flex: 0 0 33.333%;
  max-height: 33.333%;
  min-height: 0;
  border-top: 1px solid var(--surface-border);
  background: color-mix(in srgb, var(--bg-base) 24%, transparent);
}

.att-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  flex: 0 0 auto;
  padding: 8px 12px 6px;
}

.att-title {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  color: var(--text-secondary);
  font-size: var(--fs-badge);
  font-weight: 600;
}

.att-title-glyph {
  width: 13px;
  height: 13px;
  stroke-width: var(--icon-stroke);
}

.att-count {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  min-width: 18px;
  height: 18px;
  padding: 0 5px;
  border-radius: 999px;
  background: var(--accent-soft);
  color: var(--accent);
  font-size: var(--fs-numeric);
}

.att-list {
  flex: 1 1 auto;
  min-height: 0;
  overflow-y: auto;
  margin: 0;
  padding: 0 8px 8px;
  list-style: none;
  display: flex;
  flex-direction: column;
  gap: 4px;
}

.att-row {
  display: flex;
  flex-direction: column;
  gap: 4px;
  padding: 6px;
  border-radius: var(--radius-control);
  background: var(--surface-2);
  border: 1px solid var(--surface-border);
}

.att-row:hover {
  border-color: var(--border-strong);
}

.att-top {
  display: flex;
  align-items: flex-start;
  gap: 6px;
  min-width: 0;
}

.att-icon {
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

.att-glyph {
  width: 14px;
  height: 14px;
  stroke-width: var(--icon-stroke);
}

.att-main {
  display: flex;
  flex-direction: column;
  gap: 2px;
  flex: 1 1 auto;
  min-width: 0;
}

.att-name-line {
  display: flex;
  align-items: center;
  gap: 4px;
  min-width: 0;
}

.att-enc {
  display: inline-flex;
  align-items: center;
  flex: 0 0 auto;
}

.att-enc-glyph {
  width: 11px;
  height: 11px;
  stroke-width: 2;
}

.att-enc-glyph.encrypted {
  color: var(--success);
}

.att-enc-glyph.source {
  color: var(--warning);
}

.att-name {
  flex: 1 1 auto;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  color: var(--text-primary);
  font-size: var(--fs-badge);
}

.att-meta {
  display: flex;
  align-items: center;
  gap: 4px;
  color: var(--text-muted);
  font-size: var(--fs-badge);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.att-dir {
  display: inline-flex;
  align-items: center;
}

.att-dir-glyph {
  width: 11px;
  height: 11px;
  stroke-width: 2;
}

.att-actions {
  display: flex;
  align-items: center;
  justify-content: flex-end;
  gap: 0;
}

.att-actions :deep(button) {
  width: 24px;
  height: 24px;
}

.group + .group {
  margin-top: var(--space-4);
}

.group-title {
  padding: var(--space-1) var(--space-2);
  color: var(--text-muted);
  font-size: var(--fs-badge);
  letter-spacing: 0.3px;
}

.member {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  height: 36px;
  padding: 0 var(--space-2);
  border-radius: var(--radius-control);
}

.member:hover {
  background: var(--hover);
}

.member.conflict {
  background: var(--danger-soft);
}

.dot {
  width: 8px;
  height: 8px;
  border-radius: 50%;
  flex: 0 0 auto;
  background: var(--text-muted);
}

.dot.online {
  background: var(--success);
}

.dot.away {
  background: var(--warning);
}

.dot.offline {
  background: var(--text-muted);
}

.dot.verified {
  background: var(--success);
}

.dot.unverified {
  background: var(--warning);
}

.dot.conflict {
  background: var(--danger);
}

.dot.waiting {
  background: var(--warning);
}

.channel-id-card {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--space-2);
  margin-bottom: var(--space-3);
  padding: var(--space-2);
  border-radius: var(--radius-control);
  background: var(--bg-base);
  border: 1px solid var(--border-subtle);
}

.ci-text {
  display: flex;
  flex-direction: column;
  gap: 2px;
  min-width: 0;
}

.ci-label {
  color: var(--text-muted);
  font-size: var(--fs-badge);
}

.ci-full {
  font-size: var(--fs-compact);
  letter-spacing: 0.5px;
  word-break: break-all;
}

.ci-copy {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  height: 26px;
  padding: 0 8px;
  border-radius: 6px;
  color: var(--text-secondary);
  font-size: var(--fs-badge);
  flex: 0 0 auto;
}

.ci-copy:hover {
  background: var(--hover);
  color: var(--text-primary);
}

.ci-glyph,
.inline-glyph {
  width: 13px;
  height: 13px;
  stroke-width: var(--icon-stroke);
}

.direct-btn {
  position: relative;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 24px;
  height: 24px;
  border-radius: 6px;
  color: var(--text-muted);
  opacity: 0.7;
  transition: opacity var(--dur-fast) var(--ease-out), background var(--dur-fast) var(--ease-out);
}

.member:hover .direct-btn,
.member:focus-within .direct-btn {
  opacity: 1;
}

.direct-btn:hover {
  background: var(--accent-soft);
  color: var(--accent);
}

.unread-badge {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  min-width: 18px;
  height: 18px;
  padding: 0 5px;
  border-radius: 999px;
  background: linear-gradient(135deg, var(--badge-unread-bg), var(--badge-unread-bg-strong));
  color: var(--badge-unread-fg);
  font-size: var(--fs-numeric);
  font-weight: 650;
  font-variant-numeric: tabular-nums;
  flex: 0 0 auto;
  box-shadow: 0 2px 8px var(--badge-unread-shadow);
}

.sas-waiting {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  margin-top: var(--space-2);
  padding: var(--space-2);
  border-radius: var(--radius-control);
  background: var(--surface-2);
  border: 1px dashed var(--border-strong);
  color: var(--text-secondary);
  font-size: var(--fs-badge);
  line-height: var(--lh-body);
}

.sas-wait-glyph {
  width: 14px;
  height: 14px;
  stroke-width: var(--icon-stroke);
  color: var(--warning);
  flex: 0 0 auto;
}

.sas-alert {
  display: flex;
  align-items: flex-start;
  gap: var(--space-2);
  margin-top: var(--space-2);
  padding: var(--space-2);
  border-radius: var(--radius-control);
  background: var(--danger-soft);
  color: var(--text-primary);
  font-size: var(--fs-badge);
  line-height: var(--lh-body);
}

.sas-alert-glyph {
  width: 15px;
  height: 15px;
  margin-top: 2px;
  stroke-width: var(--icon-stroke);
  color: var(--danger);
  flex: 0 0 auto;
}

.sas-alert-text {
  display: flex;
  flex-direction: column;
  gap: 4px;
  min-width: 0;
}

.sas-alert-strong {
  color: var(--warning);
  font-weight: 600;
}

.sas-alert-line {
  margin-top: 6px;
  padding: 6px var(--space-2);
  border-radius: 6px;
  background: var(--danger-soft);
  color: var(--danger);
  font-size: var(--fs-badge);
  line-height: var(--lh-body);
}

.sas-note {
  margin-top: var(--space-2);
  color: var(--text-muted);
  font-size: var(--fs-badge);
  line-height: var(--lh-body);
}

.sas-links {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
  margin-top: 6px;
}

.link-btn {
  height: 26px;
  padding: 0 8px;
  border-radius: 6px;
  background: var(--hover);
  color: var(--text-secondary);
  font-size: var(--fs-badge);
}

.link-btn:hover {
  background: var(--accent-soft);
  color: var(--accent);
}

.fp {
  color: var(--text-muted);
}

.name {
  flex: 1;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-size: var(--fs-compact);
}

.self {
  color: var(--text-muted);
  font-size: var(--fs-badge);
}

.alert {
  position: relative;
  display: inline-flex;
  align-items: center;
  color: var(--danger);
}

.crown {
  width: 14px;
  height: 14px;
  flex: 0 0 auto;
  color: var(--warning);
  stroke-width: var(--icon-stroke);
}

.alert-glyph {
  width: 14px;
  height: 14px;
  stroke-width: var(--icon-stroke);
}

.remove {
  opacity: 0;
  width: 26px;
  height: 26px;
}

.member:hover .remove,
.member:focus-within .remove {
  opacity: 1;
}

.fingerprint {
  display: flex;
  flex-direction: column;
  gap: 2px;
  margin: 2px var(--space-2) var(--space-2);
  padding: var(--space-2);
  border-radius: var(--radius-control);
  background: var(--danger-soft);
  color: var(--text-primary);
  word-break: break-all;
}

.fp-note {
  color: var(--danger);
  font-size: var(--fs-badge);
}

.sas {
  padding: var(--space-2) var(--space-3) var(--space-3);
  border-top: 1px solid var(--border-subtle);
}

.sas-head {
  display: flex;
  align-items: center;
  gap: var(--space-2);
}

.sas-title {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  color: var(--text-secondary);
  font-size: var(--fs-badge);
  font-weight: 600;
}

.sas-glyph {
  width: 14px;
  height: 14px;
  stroke-width: var(--icon-stroke);
}

.sas-state {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  flex: 1;
  color: var(--text-muted);
  font-size: var(--fs-badge);
}

.code {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--space-2);
  width: 100%;
  margin-top: var(--space-2);
  padding: var(--space-2);
  border-radius: var(--radius-control);
  background: var(--bg-base);
  border: 1px solid var(--border-subtle);
  color: var(--text-primary);
  font-size: var(--fs-compact);
  text-align: left;
}

.code-groups {
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
  gap: 2px var(--space-2);
  min-width: 0;
}

.code-group {
  letter-spacing: 0.6px;
  font-variant-numeric: tabular-nums;
}

.code:hover {
  border-color: var(--border-strong);
}

.copy-glyph {
  width: 13px;
  height: 13px;
  stroke-width: var(--icon-stroke);
  color: var(--text-muted);
  flex: 0 0 auto;
}

.sas-empty {
  margin-top: var(--space-2);
  color: var(--text-muted);
  font-size: var(--fs-badge);
}

.sas.conflict .code {
  border-color: var(--danger);
}

.verify {
  display: flex;
  align-items: center;
  gap: var(--space-1);
  margin-top: var(--space-2);
}

.verify-input {
  flex: 1;
  min-width: 0;
  height: 32px;
  padding: 0 var(--space-2);
  border-radius: var(--radius-control);
  background: var(--bg-base);
  border: 1px solid var(--border-subtle);
  color: var(--text-primary);
  font-size: var(--fs-compact);
}

.verify-input::placeholder {
  color: var(--text-muted);
  font-family: var(--font-ui);
  letter-spacing: 0;
}

.foot {
  display: flex;
  align-items: center;
  padding: var(--space-2) var(--space-3);
  border-top: 1px solid var(--border-subtle);
}

.hint {
  color: var(--text-muted);
  font-size: var(--fs-badge);
}

@media (max-width: 1279px) {
  .panel {
    position: absolute;
    right: 0;
    top: 0;
    bottom: 0;
    z-index: var(--z-panel);
    box-shadow: var(--shadow-panel);
  }
}
</style>
