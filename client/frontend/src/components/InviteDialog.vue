<script setup lang="ts">
/**
 * 同信道邀请流程弹层（2.1）：
 *  - export：A 创建信道后导出/分享邀请，突出「另一台设备导入同一邀请 → 加入同一信道 → 再核对 SAS」；
 *  - import：B 粘贴同一邀请链接（或 .cryhub 内容）加入同一信道。
 * SAS 只用于同信道内核对，不再作为加入/配对入口。
 */
import { Check, Copy, Download, Link2, LoaderCircle, ShieldCheck, Upload, X } from 'lucide-vue-next';
import { computed, nextTick, ref, watch } from 'vue';

import { t } from '@/i18n';
import { useDialogFocus } from '@/utils/dialog';

const props = withDefaults(
  defineProps<{
    open: boolean;
    mode: 'export' | 'import';
    channelId: string;
    channelName?: string;
    networkName?: string;
    networkAddr?: string;
    invite?: string;
    inviteFile?: string;
    watermarkEnabled?: boolean;
    watermarkBusy?: boolean;
    busy?: boolean;
    error?: string;
  }>(),
  { channelName: '', networkName: '', networkAddr: '', invite: '', inviteFile: '', watermarkEnabled: true, watermarkBusy: false, busy: false, error: '' },
);

const emit = defineEmits<{
  close: [];
  copy: [text: string];
  copyChannelId: [channelId: string];
  exportFile: [];
  switchMode: [mode: 'export' | 'import'];
  submit: [invite: string];
  setWatermark: [enabled: boolean];
}>();

const dialog = ref<HTMLElement | null>(null);
const textarea = ref<HTMLTextAreaElement | null>(null);
const fileInput = ref<HTMLInputElement | null>(null);
const draft = ref('');
const fileError = ref('');
const { onTab } = useDialogFocus(() => props.open, dialog, textarea);

const shortChannelId = computed(() => {
  const id = props.channelId;
  if (id.length <= 8) return id;
  return `${id.slice(0, 4)}…${id.slice(-4)}`;
});

const canSubmit = computed(() => draft.value.trim() !== '' && !props.busy);

watch(
  () => [props.open, props.mode] as const,
  async ([open]) => {
    if (!open) return;
    draft.value = '';
    fileError.value = '';
    await nextTick();
    if (props.mode === 'import') textarea.value?.focus();
  },
);

function submit(): void {
  if (!canSubmit.value) return;
  emit('submit', draft.value.trim());
}

function chooseImportFile(): void {
  if (props.busy) return;
  fileError.value = '';
  fileInput.value?.click();
}

async function onFilePicked(event: Event): Promise<void> {
  const input = event.target as HTMLInputElement;
  const file = input.files?.[0];
  input.value = '';
  if (!file) return;
  fileError.value = '';
  if (file.size > 2 * 1024 * 1024) {
    fileError.value = t('邀请文件过大');
    return;
  }
  try {
    const text = (await file.text()).trim();
    if (text === '') {
      fileError.value = t('邀请文件为空');
      return;
    }
    draft.value = text;
    await nextTick();
    textarea.value?.focus();
  } catch {
    fileError.value = t('读取邀请文件失败');
  }
}
</script>

<template>
  <div v-if="open" class="overlay" @click.self="emit('close')">
    <div
      ref="dialog"
      class="dialog"
      role="dialog"
      aria-modal="true"
      :aria-label="mode === 'export' ? t('导出邀请') : t('导入邀请')"
      @keydown.esc.prevent="emit('close')"
      @keydown.tab="onTab"
    >
      <header class="head">
        <span class="head-icon" :class="mode">
          <Link2 v-if="mode === 'export'" class="glyph" aria-hidden="true" />
          <ShieldCheck v-else class="glyph" aria-hidden="true" />
        </span>
        <div class="head-text">
          <h2 class="title">{{ mode === 'export' ? t('导出/分享邀请') : t('导入邀请加入同一信道') }}</h2>
          <p v-if="channelName" class="subtitle">{{ channelName }} · <span class="mono">{{ shortChannelId }}</span></p>
        </div>
        <button type="button" class="close" :aria-label="t('关闭')" @click="emit('close')">
          <X class="glyph" aria-hidden="true" />
        </button>
      </header>

      <div class="body">
        <section v-if="channelId" class="channel-id">
          <div class="channel-id-text">
            <span class="label">{{ t('信道标识（双方必须完全一致）') }}</span>
            <code class="mono full">{{ channelId }}</code>
          </div>
          <button
            type="button"
            class="mini-btn"
            :aria-label="t('复制信道 ID')"
            @click="emit('copyChannelId', channelId)"
          >
            <Copy class="mini-glyph" aria-hidden="true" />
            {{ t('复制') }}
          </button>
        </section>

        <template v-if="mode === 'export'">
          <p v-if="networkName" class="network-line">
            {{ t('绑定网络：{name}（{addr}）', { name: networkName, addr: networkAddr }) }}
          </p>
          <ol class="steps">
            <li>{{ t('1. 在另一台设备打开 CryHub，选择「导入邀请」。') }}</li>
            <li>{{ t('2. 粘贴下面这同一份邀请链接（或导入 .cryhub 文件）。') }}</li>
            <li>{{ t('3. 加入同一信道后，等两端成员列表同步完成再核对 SAS。') }}</li>
          </ol>

          <div class="invite-box" :class="{ loading: busy, failed: error !== '' }">
            <LoaderCircle v-if="busy" class="spin glyph" aria-hidden="true" />
            <Check v-else-if="invite && !error" class="glyph ok" aria-hidden="true" />
            <Link2 v-else class="glyph" aria-hidden="true" />
            <span v-if="busy" class="invite-text">{{ t('正在生成邀请…') }}</span>
            <span v-else-if="error" class="invite-text error">{{ error }}</span>
            <code v-else class="invite-text mono">{{ invite || t('暂不可用') }}</code>
          </div>

          <div class="actions">
            <button
              type="button"
              class="btn primary"
              :disabled="busy || watermarkBusy || !invite"
              @click="emit('copy', invite)"
            >
              <Copy class="btn-glyph" aria-hidden="true" />
              {{ t('复制邀请链接') }}
            </button>
            <button
              v-if="inviteFile"
              type="button"
              class="btn"
              :disabled="busy || watermarkBusy"
              @click="emit('copy', inviteFile)"
            >
              {{ t('复制 .cryhub 内容') }}
            </button>
            <button
              type="button"
              class="btn"
              :disabled="busy || watermarkBusy || !inviteFile"
              @click="emit('exportFile')"
            >
              <Download class="btn-glyph" aria-hidden="true" />
              {{ t('导出为文件') }}
            </button>
            <button type="button" class="btn" @click="emit('switchMode', 'import')">
              {{ t('我有邀请，去导入') }}
            </button>
          </div>
        </template>

        <template v-else>
          <ol class="steps">
            <li>{{ t('1. 由信道创建者（A 设备）创建信道并导出/分享邀请。') }}</li>
            <li>{{ t('2. 粘贴同一份邀请链接或 .cryhub 内容，加入同一 channelId / 密钥。') }}</li>
            <li>{{ t('3. 加入后再核对 SAS：不同信道无法靠 SAS 配对。') }}</li>
          </ol>

          <div class="import-tools">
            <button type="button" class="btn" :disabled="busy" @click="chooseImportFile">
              <Upload class="btn-glyph" aria-hidden="true" />
              {{ t('从文件导入') }}
            </button>
            <span class="file-tip">{{ t('支持 .cryhub 或邀请文本文件') }}</span>
            <input
              ref="fileInput"
              class="sr-only"
              type="file"
              accept=".cryhub,.txt,.invite,text/plain,application/json"
              tabindex="-1"
              aria-hidden="true"
              @change="onFilePicked"
            />
          </div>

          <textarea
            ref="textarea"
            v-model="draft"
            class="input mono"
            rows="4"
            spellcheck="false"
            autocomplete="off"
            :placeholder="t('粘贴邀请链接或 .cryhub 内容')"
            :aria-label="t('粘贴邀请链接或 .cryhub 内容')"
            :disabled="busy"
            @keydown.ctrl.enter.prevent="submit"
          />
          <p v-if="fileError" class="error-line" role="alert">{{ fileError }}</p>
          <p v-if="error" class="error-line" role="alert">{{ error }}</p>

          <div class="actions">
            <button type="button" class="btn primary" :disabled="!canSubmit" @click="submit">
              <LoaderCircle v-if="busy" class="btn-glyph spin" aria-hidden="true" />
              {{ busy ? t('正在加入…') : t('导入并加入') }}
            </button>
            <button type="button" class="btn" :disabled="busy" @click="emit('switchMode', 'export')">
              {{ t('改为导出邀请') }}
            </button>
          </div>
        </template>

        <p class="note">{{ t('SAS 只用于同一信道内核对，不是加入/配对入口。') }}</p>
      </div>
    </div>
  </div>
</template>

<style scoped>
.wm-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  padding: 8px 10px;
  border-radius: var(--radius-control);
  background: var(--surface-2);
  border: 1px solid var(--surface-border);
}
.wm-text {
  display: flex;
  flex-direction: column;
  gap: 2px;
  min-width: 0;
}
.wm-title {
  font-size: var(--fs-compact);
  color: var(--text-primary);
}
.wm-note {
  font-size: var(--fs-badge);
  color: var(--text-muted);
}
.wm-switch {
  position: relative;
  width: 38px;
  height: 22px;
  flex: 0 0 auto;
  border-radius: 999px;
  border: 1px solid var(--surface-border);
  background: var(--surface-3);
  cursor: pointer;
  transition: background var(--dur-fast) var(--ease-out), border-color var(--dur-fast) var(--ease-out);
}
.wm-switch.on {
  background: var(--accent);
  border-color: var(--accent);
}
.wm-switch:disabled {
  opacity: 0.6;
  cursor: default;
}
.wm-switch:focus-visible {
  outline: 2px solid var(--focus, var(--accent));
  outline-offset: 2px;
}
.wm-knob {
  position: absolute;
  top: 2px;
  left: 2px;
  width: 16px;
  height: 16px;
  border-radius: 50%;
  background: var(--text-primary);
  transition: transform var(--dur-fast) var(--ease-out);
}
.wm-switch.on .wm-knob {
  transform: translateX(16px);
  background: var(--on-accent, #fff);
}
@media (prefers-reduced-motion: reduce) {
  .wm-switch,
  .wm-knob {
    transition: none;
  }
}

.overlay {
  position: fixed;
  inset: 0;
  display: flex;
  align-items: center;
  justify-content: center;
  padding: 5vh 16px;
  background: var(--overlay);
  animation: fade-in var(--dur-fast) var(--ease-out);
  z-index: var(--z-overlay);
}

.dialog {
  display: flex;
  flex-direction: column;
  width: min(540px, 92vw);
  max-height: min(88vh, 780px);
  border-radius: var(--radius-card);
  background: var(--bg-elevated);
  border: 1px solid var(--border-subtle);
  box-shadow: var(--shadow-panel);
  overflow: hidden;
  animation: fade-up var(--dur-fast) var(--ease-out);
}

.head {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  padding: var(--space-3) var(--space-4);
  border-bottom: 1px solid var(--border-subtle);
  flex: 0 0 auto;
}

.head-icon {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 34px;
  height: 34px;
  border-radius: var(--radius-control);
  background: var(--accent-soft);
  color: var(--accent);
  flex: 0 0 auto;
}

.head-icon.import {
  background: rgba(52, 211, 153, 0.14);
  color: var(--success);
}

.glyph {
  width: 16px;
  height: 16px;
  stroke-width: var(--icon-stroke);
  flex: 0 0 auto;
}

.head-text {
  flex: 1;
  min-width: 0;
}

.title {
  font-size: var(--fs-title);
  font-weight: 650;
}

.subtitle {
  margin-top: 2px;
  color: var(--text-muted);
  font-size: var(--fs-badge);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.close {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 30px;
  height: 30px;
  border-radius: var(--radius-control);
  color: var(--text-secondary);
}

.close:hover {
  background: var(--hover);
  color: var(--text-primary);
}

.body {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
  padding: var(--space-4);
  min-height: 0;
  overflow-y: auto;
  overscroll-behavior: contain;
}

.channel-id {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--space-2);
  padding: var(--space-2) var(--space-3);
  border-radius: var(--radius-control);
  background: var(--bg-base);
  border: 1px solid var(--border-subtle);
}

.channel-id-text {
  display: flex;
  flex-direction: column;
  gap: 2px;
  min-width: 0;
}

.label {
  color: var(--text-muted);
  font-size: var(--fs-badge);
}

.full {
  font-size: var(--fs-compact);
  letter-spacing: 0.6px;
  word-break: break-all;
}

.steps {
  display: flex;
  flex-direction: column;
  gap: 4px;
  margin: 0;
  padding-left: 18px;
  list-style: decimal;
  color: var(--text-secondary);
  font-size: var(--fs-compact);
  line-height: var(--lh-body);
}

.invite-box {
  display: flex;
  align-items: flex-start;
  gap: var(--space-2);
  min-height: 56px;
  padding: var(--space-2) var(--space-3);
  border-radius: var(--radius-control);
  background: var(--bg-base);
  border: 1px solid var(--border-subtle);
  color: var(--text-secondary);
}

.invite-box.failed {
  border-color: var(--danger);
}

.invite-box.loading {
  align-items: center;
}

.invite-box .glyph {
  margin-top: 2px;
}

.invite-box.loading .glyph {
  margin-top: 0;
}

.glyph.ok {
  color: var(--success);
}

.invite-text {
  display: block;
  flex: 1;
  min-width: 0;
  max-height: 104px;
  overflow-y: auto;
  overflow-wrap: anywhere;
  padding-right: 4px;
  font-size: var(--fs-compact);
  line-height: var(--lh-body);
  word-break: break-all;
  white-space: pre-wrap;
  user-select: all;
}

.invite-text.error {
  color: var(--danger);
  user-select: auto;
}

.input {
  width: 100%;
  resize: none;
  height: 110px;
  min-height: 110px;
  max-height: 110px;
  overflow-y: auto;
  padding: var(--space-2) var(--space-3);
  border-radius: var(--radius-control);
  background: var(--bg-base);
  border: 1px solid var(--border-subtle);
  color: var(--text-primary);
  font-size: var(--fs-compact);
  line-height: var(--lh-body);
}

.input::placeholder {
  color: var(--text-muted);
  font-family: var(--font-ui);
}

.input:focus {
  border-color: var(--accent);
  outline: none;
  box-shadow: 0 0 0 3px var(--accent-soft);
}

.error-line {
  color: var(--danger);
  font-size: var(--fs-badge);
}

.actions {
  display: flex;
  flex-wrap: wrap;
  justify-content: flex-end;
  gap: var(--space-2);
}

.import-tools {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--space-2);
}

.file-tip {
  color: var(--text-muted);
  font-size: var(--fs-badge);
}

.btn {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  height: 32px;
  padding: 0 var(--space-3);
  border-radius: var(--radius-control);
  background: var(--hover);
  color: var(--text-primary);
  font-size: var(--fs-compact);
}

.btn:hover:not(:disabled) {
  background: var(--active);
}

.btn.primary {
  background: var(--accent);
  color: var(--on-accent);
  font-weight: 600;
}

.btn.primary:hover:not(:disabled) {
  background: var(--accent-strong);
}

.btn:disabled {
  opacity: 0.5;
  cursor: not-allowed;
}

.btn-glyph {
  width: 15px;
  height: 15px;
  stroke-width: var(--icon-stroke);
}

.mini-btn {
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

.mini-btn:hover {
  background: var(--hover);
  color: var(--text-primary);
}

.mini-glyph {
  width: 13px;
  height: 13px;
  stroke-width: var(--icon-stroke);
}

.network-line {
  padding: 8px 10px;
  border-radius: var(--radius-control);
  background: var(--accent-soft);
  color: var(--text-secondary);
  font-size: var(--fs-badge);
}

.note {
  color: var(--text-muted);
  font-size: var(--fs-badge);
  line-height: var(--lh-body);
}

.spin {
  animation: spin 1s linear infinite;
}
</style>
