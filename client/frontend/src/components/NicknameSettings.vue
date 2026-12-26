<script setup lang="ts">
/**
 * 个人昵称设置（D 契约）：
 *  - 全局昵称：用于自己消息与成员列表中的显示，留空回退默认；
 *  - 按信道覆盖：默认跟随全局昵称，可按信道单独覆盖或清除（仅本机生效）。
 */
import { Check, Hash, LoaderCircle, TriangleAlert, UserRound, X } from 'lucide-vue-next';
import { computed, reactive, ref, watch } from 'vue';

import type { AppError, Channel, ProfileSettings } from '@/bridge/types';
import { t } from '@/i18n';
import { saveChannelNickname, saveNickname } from '@/state/session';

import IconButton from './IconButton.vue';

const props = defineProps<{
  profile: ProfileSettings;
  channels: Channel[];
}>();

/* ---------------------------- 全局昵称 ---------------------------- */

const globalDraft = ref(props.profile.nickname);
const globalBusy = ref(false);
const globalError = ref<AppError | null>(null);

watch(
  () => props.profile.nickname,
  (value) => {
    globalDraft.value = value;
  },
);

const globalCanSave = computed(
  () => !globalBusy.value && globalDraft.value.trim() !== props.profile.nickname.trim(),
);

async function submitGlobal(): Promise<void> {
  if (globalBusy.value) return;
  globalBusy.value = true;
  globalError.value = null;
  const failure = await saveNickname(globalDraft.value);
  globalBusy.value = false;
  if (failure !== null) {
    globalError.value = failure;
    return;
  }
  globalDraft.value = props.profile.nickname;
}

/* ---------------------------- 按信道覆盖 ---------------------------- */

interface ChannelRow {
  draft: string;
  busy: boolean;
  error: AppError | null;
}

const rows = reactive<Record<string, ChannelRow>>({});

function savedOverride(channelId: string): string {
  return props.profile.channelNicknames[channelId.toUpperCase()] ?? '';
}

function ensureRow(channelId: string): ChannelRow {
  if (rows[channelId] === undefined) {
    rows[channelId] = { draft: savedOverride(channelId), busy: false, error: null };
  }
  return rows[channelId];
}

function draftOf(channelId: string): string {
  return rows[channelId]?.draft ?? savedOverride(channelId);
}

function setDraft(channelId: string, value: string): void {
  const row = ensureRow(channelId);
  row.draft = value;
  row.error = null;
}

function hasOverride(channelId: string): boolean {
  return savedOverride(channelId) !== '';
}

function rowCanSave(channelId: string): boolean {
  const row = rows[channelId];
  if (row?.busy === true) return false;
  return draftOf(channelId).trim() !== savedOverride(channelId).trim();
}

function rowCanClear(channelId: string): boolean {
  const row = rows[channelId];
  if (row?.busy === true) return false;
  return hasOverride(channelId) || draftOf(channelId) !== '';
}

const followPlaceholder = computed(() => {
  const global = props.profile.nickname.trim();
  return global === '' ? t('跟随全局') : t('跟随全局：{name}', { name: global });
});

watch(
  () => props.profile.channelNicknames,
  (next, previous) => {
    for (const channel of props.channels) {
      const row = rows[channel.id];
      if (row === undefined || row.busy) continue;
      const key = channel.id.toUpperCase();
      const saved = next[key] ?? '';
      const old = previous?.[key] ?? '';
      // 仅当输入框未被单独改动时跟随服务端结果，避免覆盖其他行的未保存草稿。
      if (row.draft === old) row.draft = saved;
    }
  },
  { deep: true },
);

async function submitOverride(channelId: string): Promise<void> {
  const row = ensureRow(channelId);
  if (row.busy) return;
  row.busy = true;
  row.error = null;
  const failure = await saveChannelNickname(channelId, row.draft);
  row.busy = false;
  if (failure !== null) {
    row.error = failure;
    return;
  }
  row.draft = savedOverride(channelId);
}

async function clearOverride(channelId: string): Promise<void> {
  const row = ensureRow(channelId);
  if (row.busy) return;
  row.busy = true;
  row.error = null;
  const failure = await saveChannelNickname(channelId, '');
  row.busy = false;
  if (failure !== null) {
    row.error = failure;
    return;
  }
  row.draft = '';
}
</script>

<template>
  <div class="nickname">
    <div class="row">
      <span class="row-icon"><UserRound class="glyph" aria-hidden="true" /></span>
      <span class="row-main">
        <span class="row-label">{{ t('全局昵称') }}</span>
        <span class="row-hint">{{ t('仅本机显示，不会同步给其他设备；留空回退默认') }}</span>
      </span>
      <div class="nick-field">
        <input
          v-model="globalDraft"
          class="input"
          type="text"
          maxlength="32"
          autocomplete="off"
          :placeholder="t('例如：小明')"
          :aria-label="t('全局昵称')"
          :disabled="globalBusy"
          @keydown.enter.prevent="submitGlobal"
        />
      </div>
      <button
        type="button"
        class="btn primary"
        :disabled="!globalCanSave"
        :aria-label="t('保存昵称')"
        @click="submitGlobal"
      >
        <LoaderCircle v-if="globalBusy" class="glyph spin" aria-hidden="true" />
        {{ t('保存') }}
      </button>
    </div>
    <p v-if="globalError" class="error" role="alert">
      <TriangleAlert class="glyph" aria-hidden="true" />
      {{ t(globalError.message) }}
    </p>

    <h3 class="sub-title">{{ t('按信道覆盖') }}</h3>
    <p class="sub-hint">{{ t('默认跟随全局昵称；可为单个信道单独设置或清除覆盖。') }}</p>

    <p v-if="channels.length === 0" class="empty">{{ t('还没有信道') }}</p>
    <ul v-else class="channel-list" :aria-label="t('按信道覆盖')">
      <li v-for="channel in channels" :key="channel.id" class="channel-row">
        <span class="channel-icon"><Hash class="glyph" aria-hidden="true" /></span>
        <span class="channel-main">
          <span class="channel-name">{{ channel.name }}</span>
          <span class="channel-id mono" :title="channel.id">
            {{ channel.id.slice(0, 4) }}…{{ channel.id.slice(-4) }}
          </span>
        </span>
        <div class="nick-field">
          <input
            class="input"
            type="text"
            maxlength="32"
            autocomplete="off"
            :value="draftOf(channel.id)"
            :placeholder="followPlaceholder"
            :aria-label="t('{name} 的覆盖昵称', { name: channel.name })"
            :disabled="rows[channel.id]?.busy === true"
            @input="setDraft(channel.id, ($event.target as HTMLInputElement).value)"
            @keydown.enter.prevent="submitOverride(channel.id)"
          />
        </div>
        <IconButton
          :label="t('保存昵称')"
          :tip="t('保存')"
          :disabled="!rowCanSave(channel.id)"
          @click="submitOverride(channel.id)"
        >
          <LoaderCircle v-if="rows[channel.id]?.busy" class="glyph spin" aria-hidden="true" />
          <Check v-else />
        </IconButton>
        <IconButton
          :label="t('清除覆盖')"
          :tip="t('清除覆盖')"
          :disabled="!rowCanClear(channel.id)"
          @click="clearOverride(channel.id)"
        >
          <X />
        </IconButton>
        <p v-if="rows[channel.id]?.error" class="row-error" role="alert">
          <TriangleAlert class="glyph" aria-hidden="true" />
          {{ t(rows[channel.id]?.error?.message ?? '') }}
        </p>
      </li>
    </ul>
  </div>
</template>

<style scoped>
.nickname {
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.row {
  display: flex;
  align-items: center;
  gap: 12px;
  min-height: 62px;
  padding: 12px 14px;
  border: 1px solid var(--surface-border);
  border-radius: var(--radius-card);
  background: var(--surface-2);
  box-shadow: 0 1px 0 var(--surface-highlight) inset;
  transition: background var(--dur-fast) var(--ease-out), border-color var(--dur-fast) var(--ease-out);
}

.row:hover {
  background: var(--surface-3);
  border-color: var(--border-strong);
}

.row-icon,
.channel-icon {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 34px;
  height: 34px;
  border-radius: var(--radius-control);
  background: var(--accent-soft);
  border: 1px solid var(--surface-border);
  color: var(--accent);
  flex: 0 0 auto;
}

.channel-icon {
  width: 28px;
  height: 28px;
}

.glyph {
  width: 16px;
  height: 16px;
  stroke-width: var(--icon-stroke);
  flex: 0 0 auto;
}

.row-main,
.channel-main {
  display: flex;
  flex-direction: column;
  gap: 2px;
  flex: 1;
  min-width: 0;
}

.row-label,
.channel-name {
  font-size: var(--fs-compact);
  color: var(--text-primary);
}

.channel-name {
  overflow: hidden;
  font-weight: 600;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.row-hint,
.channel-id {
  color: var(--text-muted);
  font-size: var(--fs-badge);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.nick-field {
  display: flex;
  align-items: center;
  width: 200px;
  height: 36px;
  flex: 0 0 auto;
  padding-right: var(--space-1);
  border-radius: var(--radius-control);
  background: var(--bg-base);
  border: 1px solid var(--border-subtle);
}

.input {
  flex: 1;
  min-width: 0;
  height: 100%;
  padding: 0 var(--space-3);
  font-size: var(--fs-compact);
}

.btn {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  height: 32px;
  padding: 0 13px;
  border-radius: var(--radius-control);
  border: 1px solid var(--surface-border);
  background: var(--surface-2);
  color: var(--text-primary);
  font-size: var(--fs-compact);
  white-space: nowrap;
  flex: 0 0 auto;
  transition: background var(--dur-fast) var(--ease-out), border-color var(--dur-fast) var(--ease-out);
}

.btn:hover:not(:disabled) {
  background: var(--surface-3);
  border-color: var(--border-strong);
}

.btn:disabled {
  opacity: 0.5;
  cursor: not-allowed;
}

.btn.primary {
  background: linear-gradient(135deg, var(--accent), var(--accent-strong));
  border-color: transparent;
  color: var(--on-accent);
  font-weight: 600;
}

.sub-title {
  margin: 10px 0 0;
  color: var(--text-primary);
  font-size: var(--fs-compact);
  font-weight: 650;
}

.sub-hint {
  margin: 0 0 2px;
  color: var(--text-muted);
  font-size: var(--fs-badge);
  line-height: 1.55;
}

.empty {
  padding: 14px;
  border: 1px dashed var(--border-subtle);
  border-radius: var(--radius-card);
  color: var(--text-muted);
  font-size: var(--fs-compact);
}

.channel-list {
  display: flex;
  flex-direction: column;
  gap: 8px;
  margin: 0;
  padding: 0;
  list-style: none;
}

.channel-row {
  position: relative;
  display: flex;
  align-items: center;
  gap: 10px;
  min-height: 56px;
  padding: 10px 12px;
  border: 1px solid var(--surface-border);
  border-radius: var(--radius-card);
  background: var(--surface-2);
  box-shadow: 0 1px 0 var(--surface-highlight) inset;
}

.channel-row .nick-field {
  width: 180px;
}

.error,
.row-error {
  display: flex;
  align-items: center;
  gap: 6px;
  margin: 0 2px 4px;
  color: var(--danger);
  font-size: var(--fs-badge);
}

.row-error {
  position: absolute;
  right: 12px;
  bottom: -18px;
  margin: 0;
  z-index: var(--z-panel);
}

@media (max-width: 1099px) {
  .row,
  .channel-row {
    flex-wrap: wrap;
  }

  .nick-field,
  .channel-row .nick-field {
    width: 100%;
    flex: 1 1 100%;
  }
}
</style>
