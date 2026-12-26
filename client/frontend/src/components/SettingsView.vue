<script setup lang="ts">
/**
 * 设置页（docs/06 §7.5）：安全 / 昵称 / 外观 / 关于。
 * 网络与信道配置已迁移到「连接」页（ConnectView）；本页仅保留个人设置。
 * 开关与分段控件统一图标 + 状态点；危险项（改密）输入密码确认。
 */
import {
  Bell,
  Bug,
  Check,
  ClipboardX,
  Download,
  Eye,
  EyeOff,
  FolderOpen,
  HardDrive,
  Info,
  KeyRound,
  LoaderCircle,
  Monitor,
  Moon,
  Palette,
  RefreshCw,
  RotateCcw,
  ShieldCheck,
  Sparkles,
  Sun,
  Timer,
  TriangleAlert,
  UserRound,
  Volume2,
  Zap,
  ZapOff,
} from 'lucide-vue-next';
import { computed, nextTick, onMounted, ref, watch } from 'vue';
import type { Component } from 'vue';

import type {
  AppError,
  AppInfo,
  AutoLockMinutes,
  Channel,
  Language,
  NetworkProfile,
  ProfileSettings,
  RelayState,
  ScreenshotProtectionState,
  StorageMigrationResult,
  VaultState,
} from '@/bridge/types';
import { bridge } from '@/bridge';
import { language, t } from '@/i18n';
import { useDialogFocus } from '@/utils/dialog';
import { formatBytes } from '@/utils/format';
import {
  changeLanguage,
  changePassword,
  checkForUpdate,
  chooseDirectory,
  exportBackup,
  loadStorageSettings,
  migrateStorage,
  saveNickname,
  setAutoLock,
  setDebugCiphertextEnabled,
  setNotificationsEnabled,
  setScreenshotProtectionEnabled,
  startUpdateDownload,
  state,
  updatePreferences,
} from '@/state/session';
import type { FontScale, ThemeMode, UiPreferences } from '@/state/session';

import NicknameSettings from './NicknameSettings.vue';
import { NOTIFICATION_SOUND_IDS, playNotificationSound, type NotificationSoundId } from '@/utils/sound';

const props = defineProps<{
  vault: VaultState;
  /** 保留 App 现有传参以兼容；网络配置 UI 已迁至连接页。 */
  relay: RelayState;
  appInfo: AppInfo | null;
  preferences: UiPreferences;
  /** 保留 App 现有传参以兼容；网络配置 UI 已迁至连接页。 */
  networks: NetworkProfile[];
  activeNetworkId: string;
  channels: Channel[];
  screenshot: ScreenshotProtectionState;
  /** 2.2：个人昵称配置（全局 + 按信道覆盖）。 */
  profile: ProfileSettings;
}>();

type Section = 'security' | 'profile' | 'storage' | 'appearance' | 'about';

interface NavItem {
  id: Section;
  label: string;
  icon: Component;
}

const nav = computed<NavItem[]>(() => [
  { id: 'security', label: t('安全'), icon: ShieldCheck },
  { id: 'profile', label: t('昵称'), icon: UserRound },
  { id: 'storage', label: t('存储与迁移'), icon: HardDrive },
  { id: 'appearance', label: t('外观'), icon: Palette },
  { id: 'about', label: t('关于'), icon: Info },
]);

const section = ref<Section>('security');

const autoLockOptions: AutoLockMinutes[] = [1, 5, 10, 30];
const autoReceiveMb = ref(10);
const autoReceiveSaving = ref(false);
const autoReceiveError = ref('');

async function loadAutoReceiveLimit(): Promise<void> {
  try {
    const res = await bridge.system.autoReceiveLimit();
    autoReceiveMb.value = Math.max(1, Math.round(res.maxBytes / (1024 * 1024)));
  } catch {
    autoReceiveMb.value = 10;
  }
}

async function saveAutoReceiveLimit(): Promise<void> {
  if (autoReceiveSaving.value) return;
  autoReceiveError.value = '';
  const mb = Math.round(Number(autoReceiveMb.value));
  if (!Number.isFinite(mb) || mb < 1 || mb > 1024) {
    autoReceiveError.value = t('请输入 1～1024 的 MB 数值');
    return;
  }
  autoReceiveSaving.value = true;
  try {
    const res = await bridge.system.setAutoReceiveLimit(mb * 1024 * 1024);
    autoReceiveMb.value = Math.max(1, Math.round(res.maxBytes / (1024 * 1024)));
  } catch {
    autoReceiveError.value = t('保存自动接收大小限制失败');
  } finally {
    autoReceiveSaving.value = false;
  }
}

onMounted(() => {
  void loadAutoReceiveLimit();
});

const themeOptions = computed<Array<{ id: ThemeMode; label: string; icon: Component }>>(() => [
  { id: 'system', label: t('跟随系统'), icon: Monitor },
  { id: 'dark', label: t('暗色'), icon: Moon },
  { id: 'light', label: t('亮色'), icon: Sun },
  { id: 'guixu', label: t('归墟秘境'), icon: Sparkles },
]);

const fontOptions = computed<Array<{ id: FontScale; label: string }>>(() => [
  { id: 'small', label: t('小') },
  { id: 'normal', label: t('标准') },
  { id: 'large', label: t('大') },
]);

const languageOptions: Array<{ id: Language; label: string }> = [
  { id: 'zh-CN', label: '中文' },
  { id: 'en', label: 'English' },
];

const soundOptions = computed<Array<{ id: NotificationSoundId; label: string }>>(() => {
  const labels: Record<NotificationSoundId, string> = {
    chime: t('清脆'),
    ding: t('叮咚'),
    pop: t('气泡'),
    soft: t('柔和'),
    marimba: t('木琴'),
    ascend: t('上行四音'),
    bell: t('铃音四音'),
    spark: t('星光四音'),
  };
  return NOTIFICATION_SOUND_IDS.map((id) => ({ id, label: labels[id] }));
});

function chooseSound(soundId: NotificationSoundId): void {
  updatePreferences({ soundId });
  playNotificationSound(soundId);
}

/* ---------------------------- 改密弹层 ---------------------------- */

const passwordOpen = ref(false);
const oldPassword = ref('');
const newPassword = ref('');
const confirmation = ref('');
const reveal = ref(false);
const busy = ref(false);
const error = ref<AppError | null>(null);
const oldField = ref<HTMLInputElement | null>(null);
const passwordDialog = ref<HTMLElement | null>(null);
const passwordFocus = useDialogFocus(() => passwordOpen.value, passwordDialog, oldField);

const canSubmit = computed(
  () =>
    !busy.value &&
    oldPassword.value !== '' &&
    newPassword.value.length >= 8 &&
    confirmation.value === newPassword.value,
);

const mismatch = computed(
  () => confirmation.value !== '' && confirmation.value !== newPassword.value,
);

watch(passwordOpen, async (open) => {
  if (!open) return;
  oldPassword.value = '';
  newPassword.value = '';
  confirmation.value = '';
  error.value = null;
  reveal.value = false;
  await nextTick();
  oldField.value?.focus();
});

async function submitPassword(): Promise<void> {
  if (!canSubmit.value) return;
  busy.value = true;
  error.value = null;
  const failure = await changePassword(oldPassword.value, newPassword.value);
  busy.value = false;
  if (failure !== null) {
    error.value = failure;
    return;
  }
  passwordOpen.value = false;
}

function chooseAutoLock(minutes: AutoLockMinutes): void {
  if (minutes === props.vault.autoLockMinutes) return;
  void setAutoLock(minutes);
}

function chooseTheme(theme: ThemeMode): void {
  updatePreferences({ theme });
}

function chooseFont(fontScale: FontScale): void {
  updatePreferences({ fontScale });
}

function chooseLanguage(next: Language): void {
  if (next === language.value) return;
  void changeLanguage(next);
}

function toggleMotion(): void {
  updatePreferences({ motion: !props.preferences.motion });
}

function toggleClipboard(): void {
  updatePreferences({ clipboardClear: !props.preferences.clipboardClear });
}

function toggleNotifications(): void {
  void setNotificationsEnabled(!state.notificationsEnabled);
}

function toggleSound(): void {
  updatePreferences({ soundEnabled: !props.preferences.soundEnabled });
}

/* ---------------------------- 存储与迁移 ---------------------------- */

const storageSettings = computed(() => state.storage);
const storageLoading = ref(false);
const storageLoadError = ref<string | null>(null);
const draftsReady = ref(false);
const chatDirDraft = ref('');
const filesDirDraft = ref('');
const filesDirTouched = ref(false);
const picking = ref<'chat' | 'files' | null>(null);
const migrating = ref(false);
const migrationError = ref<string | null>(null);
const migrationResult = ref<StorageMigrationResult | null>(null);

function normalizeDir(value: string): string {
  return value.trim().replace(/[\\/]+$/, '').toLowerCase();
}

function sameDirText(a: string, b: string): boolean {
  return normalizeDir(a) !== '' && normalizeDir(a) === normalizeDir(b);
}

function validateDir(value: string): string {
  const p = value.trim();
  if (p === '') return t('请输入目录路径');
  const isAbs = /^[A-Za-z]:[\\/]/.test(p) || /^\\\\[^\\]/.test(p) || p.startsWith('/');
  if (!isAbs) return t('目录必须为绝对路径');
  const clean = p.replace(/[\\/]+$/, '');
  if (clean === '' || /^[A-Za-z]:$/.test(clean) || clean === '.') return t('不能选择磁盘根目录');
  return '';
}

const chatDirError = computed(() => validateDir(chatDirDraft.value));
const filesDirError = computed(() => validateDir(filesDirDraft.value));
const sameDirError = computed(() => {
  if (chatDirError.value !== '' || filesDirError.value !== '') return '';
  return sameDirText(chatDirDraft.value, filesDirDraft.value) ? t('文件目录不能与聊天目录相同') : '';
});
const dirsValid = computed(
  () => chatDirError.value === '' && filesDirError.value === '' && sameDirError.value === '',
);
const dirsDirty = computed(() => {
  const current = storageSettings.value;
  if (current === null) return false;
  return (
    normalizeDir(chatDirDraft.value) !== normalizeDir(current.chatDir) ||
    normalizeDir(filesDirDraft.value) !== normalizeDir(current.filesDir)
  );
});
const canMigrate = computed(
  () => !migrating.value && storageSettings.value !== null && dirsValid.value && dirsDirty.value,
);

function syncDraftsFromStorage(force = false): void {
  const current = storageSettings.value;
  if (current === null) return;
  if (!force && dirsDirty.value) return;
  chatDirDraft.value = current.chatDir;
  filesDirDraft.value = current.filesDir;
  filesDirTouched.value = false;
  draftsReady.value = true;
}

let storageLoadSeq = 0;

async function ensureStorageLoaded(force = false): Promise<void> {
  if (state.vault.state !== 'unlocked') return;
  if (!force && storageSettings.value !== null) {
    if (!draftsReady.value) syncDraftsFromStorage(true);
    return;
  }
  const seq = ++storageLoadSeq;
  storageLoading.value = true;
  storageLoadError.value = null;
  await loadStorageSettings();
  if (seq !== storageLoadSeq) return;
  storageLoading.value = false;
  if (storageSettings.value === null) {
    storageLoadError.value = t('目录设置读取失败，请锁定后重新解锁');
    return;
  }
  if (!draftsReady.value) syncDraftsFromStorage(true);
}

watch(section, (value) => {
  if (value === 'storage') void ensureStorageLoaded();
});

watch(storageSettings, (next) => {
  if (next === null) {
    draftsReady.value = false;
    return;
  }
  if (migrating.value) return;
  if (!draftsReady.value || !dirsDirty.value) syncDraftsFromStorage(true);
});

function joinFilesPath(chat: string): string {
  const trimmed = chat.trim().replace(/[\\/]+$/, '');
  if (trimmed === '') return '';
  const sep = trimmed.includes('\\') ? '\\' : '/';
  return `${trimmed}${sep}files`;
}

function clearMigrationFeedback(): void {
  migrationError.value = null;
  migrationResult.value = null;
}

function onChatDirInput(event: Event): void {
  const value = (event.target as HTMLInputElement).value;
  chatDirDraft.value = value;
  if (!filesDirTouched.value) filesDirDraft.value = joinFilesPath(value);
  clearMigrationFeedback();
}

function onFilesDirInput(event: Event): void {
  filesDirTouched.value = true;
  filesDirDraft.value = (event.target as HTMLInputElement).value;
  clearMigrationFeedback();
}

async function browseStorageDir(kind: 'chat' | 'files'): Promise<void> {
  if (migrating.value || picking.value !== null) return;
  picking.value = kind;
  const initial = kind === 'chat' ? chatDirDraft.value : filesDirDraft.value;
  const picked = await chooseDirectory(initial);
  picking.value = null;
  if (picked === null) return;
  if (kind === 'chat') {
    chatDirDraft.value = picked;
    if (!filesDirTouched.value) filesDirDraft.value = joinFilesPath(picked);
  } else {
    filesDirTouched.value = true;
    filesDirDraft.value = picked;
  }
  clearMigrationFeedback();
}

function restoreDefaultDirs(): void {
  const current = storageSettings.value;
  if (current === null || migrating.value) return;
  chatDirDraft.value = current.defaultChatDir;
  filesDirDraft.value = current.defaultFilesDir;
  filesDirTouched.value = false;
  clearMigrationFeedback();
}

async function submitMigration(): Promise<void> {
  if (!canMigrate.value) return;
  migrating.value = true;
  migrationError.value = null;
  migrationResult.value = null;
  const outcome = await migrateStorage({
    chatDir: chatDirDraft.value.trim(),
    filesDir: filesDirDraft.value.trim(),
  });
  migrating.value = false;
  if (outcome.error !== null) {
    migrationError.value = outcome.error.message;
    return;
  }
  if (outcome.result !== null) {
    migrationResult.value = outcome.result;
    chatDirDraft.value = outcome.result.chatDir;
    filesDirDraft.value = outcome.result.filesDir;
    filesDirTouched.value = false;
    draftsReady.value = true;
  }
}

/* ---------------------------- 存储：昵称 ---------------------------- */

const nicknameDraft = ref(props.profile.nickname);
const nicknameBusy = ref(false);
const nicknameError = ref<string | null>(null);
const nicknameMessage = ref('');

watch(
  () => props.profile.nickname,
  (value) => {
    if (!nicknameBusy.value) nicknameDraft.value = value;
  },
);

const nicknameValid = computed(() => {
  const value = nicknameDraft.value.trim();
  if ([...value].length > 32) return false;
  if (/[\u0000-\u001f\u007f]/.test(value)) return false;
  return true;
});
const nicknameDirty = computed(
  () => nicknameDraft.value.trim() !== props.profile.nickname.trim(),
);

async function submitNickname(): Promise<void> {
  if (nicknameBusy.value || !nicknameValid.value) return;
  nicknameBusy.value = true;
  nicknameError.value = null;
  nicknameMessage.value = '';
  const failure = await saveNickname(nicknameDraft.value);
  nicknameBusy.value = false;
  if (failure !== null) {
    nicknameError.value = failure.message;
    return;
  }
  nicknameDraft.value = props.profile.nickname;
  nicknameMessage.value = t('昵称已保存');
}

/* ---------------------------- 版本更新 ---------------------------- */

const updating = computed(() => state.update);
const updateBusy = computed(
  () => state.update.checking || state.update.downloading,
);

function onCheckUpdate(): void {
  void checkForUpdate(true);
}

function onDownloadUpdate(): void {
  void startUpdateDownload();
}

/* ---------------------------- 密文调试 ---------------------------- */

function toggleDebugCiphertext(): void {
  void setDebugCiphertextEnabled(!state.debugCiphertext);
}
</script>

<template>
  <section class="settings" :aria-label="t('设置')">
    <nav class="side" :aria-label="t('设置分栏')">
      <button
        v-for="item in nav"
        :key="item.id"
        type="button"
        class="nav-item"
        :class="{ on: section === item.id }"
        :aria-current="section === item.id ? 'page' : undefined"
        @click="section = item.id"
      >
        <component :is="item.icon" class="nav-glyph" aria-hidden="true" />
        <span>{{ item.label }}</span>
      </button>
    </nav>

    <div class="pane">
      <template v-if="section === 'security'">
        <h2 class="pane-title">{{ t('安全') }}</h2>

        <div class="row">
          <span class="row-icon"><Timer class="glyph" aria-hidden="true" /></span>
          <span class="row-main">
            <span class="row-label">{{ t('自动锁定') }}</span>
            <span class="row-hint">{{ t('无操作超时后锁定本地库') }}</span>
          </span>
          <span class="seg" role="group" :aria-label="t('自动锁定时间')">
            <button
              v-for="minutes in autoLockOptions"
              :key="minutes"
              type="button"
              class="seg-btn"
              :class="{ on: vault.autoLockMinutes === minutes }"
              :aria-pressed="vault.autoLockMinutes === minutes"
              @click="chooseAutoLock(minutes)"
            >
              {{ t('{minutes} 分', { minutes }) }}
            </button>
          </span>
        </div>

        <div class="row">
          <span class="row-icon"><HardDrive class="glyph" aria-hidden="true" /></span>
          <span class="row-main">
            <span class="row-label">{{ t('自动接收图片/文件大小上限') }}</span>
            <span class="row-hint">{{ t('不超过上限自动下载；超出时需手动点击接收（本机设置）') }}</span>
            <span v-if="autoReceiveError" class="row-hint" style="color: var(--danger)">{{ autoReceiveError }}</span>
          </span>
          <span style="display: inline-flex; align-items: center; gap: 6px; flex: 0 0 auto">
            <input
              v-model.number="autoReceiveMb"
              class="input"
              type="number"
              min="1"
              max="1024"
              step="1"
              style="width: 88px; text-align: right"
              :disabled="autoReceiveSaving"
              :aria-label="t('自动接收图片/文件大小上限') + ' (MB)'"
              @change="saveAutoReceiveLimit"
            />
            <span class="row-hint">MB</span>
          </span>
        </div>

        <div class="row">
          <span class="row-icon"><ClipboardX class="glyph" aria-hidden="true" /></span>
          <span class="row-main">
            <span class="row-label">{{ t('剪贴板清除') }}</span>
            <span class="row-hint">{{ t('普通 30s，敏感项 60s') }}</span>
          </span>
          <button
            type="button"
            class="switch"
            role="switch"
            :aria-checked="preferences.clipboardClear"
            :aria-label="t('剪贴板自动清除')"
            @click="toggleClipboard"
          >
            <span class="switch-dot" :class="{ on: preferences.clipboardClear }" />
          </button>
        </div>

        <div class="row">
          <span class="row-icon"><Bell class="glyph" aria-hidden="true" /></span>
          <span class="row-main">
            <span class="row-label">{{ t('新消息通知') }}</span>
            <span class="row-hint">{{ t('系统通知与任务栏高亮；静音信道仍只累计未读') }}</span>
          </span>
          <button
            type="button"
            class="switch"
            role="switch"
            :aria-checked="state.notificationsEnabled"
            :aria-label="t('新消息通知')"
            @click="toggleNotifications"
          >
            <span class="switch-dot" :class="{ on: state.notificationsEnabled }" />
          </button>
        </div>

        <div class="row">
          <span class="row-icon"><Volume2 class="glyph" aria-hidden="true" /></span>
          <span class="row-main">
            <span class="row-label">{{ t('新消息提示音') }}</span>
            <span class="row-hint">{{ t('当前会话不可见且非静音时播放提示音') }}</span>
          </span>
          <button
            type="button"
            class="switch"
            role="switch"
            :aria-checked="preferences.soundEnabled"
            :aria-label="t('新消息提示音')"
            @click="toggleSound"
          >
            <span class="switch-dot" :class="{ on: preferences.soundEnabled }" />
          </button>
        </div>

        <div class="row">
          <span class="row-icon"><Volume2 class="glyph" aria-hidden="true" /></span>
          <span class="row-main">
            <span class="row-label">{{ t('提示音样式') }}</span>
            <span class="row-hint">{{ t('点击选择并试听内置提示音') }}</span>
          </span>
          <span class="seg" style="flex-wrap: wrap; justify-content: flex-end; max-width: 55%" role="group" :aria-label="t('提示音样式')">
            <button
              v-for="option in soundOptions"
              :key="option.id"
              type="button"
              class="seg-btn"
              :class="{ on: preferences.soundId === option.id }"
              :aria-pressed="preferences.soundId === option.id"
              @click="chooseSound(option.id)"
            >
              {{ option.label }}
            </button>
          </span>
        </div>

        <div class="row">
          <span class="row-icon"><ShieldCheck class="glyph" aria-hidden="true" /></span>
          <span class="row-main">
            <span class="row-label">{{ t('截屏防护') }}</span>
            <span class="row-hint">{{ screenshot.supported ? t('尽力而为') : t('当前平台不支持') }}</span>
          </span>
          <button
            v-if="screenshot.supported"
            type="button"
            class="switch"
            role="switch"
            :aria-checked="screenshot.enabled"
            :aria-label="t('截屏防护')"
            @click="setScreenshotProtectionEnabled(!screenshot.enabled)"
          >
            <span class="switch-dot" :class="{ on: screenshot.enabled }" />
          </button>
          <span v-else class="badge muted">{{ t('不可用') }}</span>
        </div>

        <div class="row">
          <span class="row-icon"><Bug class="glyph" aria-hidden="true" /></span>
          <span class="row-main">
            <span class="row-label">{{ t('调试模式') }}</span>
            <span class="row-hint">{{ t('开启后发送/接收消息时显示对应密文') }}</span>
          </span>
          <button
            type="button"
            class="switch"
            role="switch"
            :aria-checked="state.debugCiphertext"
            :aria-label="t('密文调试开关')"
            @click="toggleDebugCiphertext"
          >
            <span class="switch-dot" :class="{ on: state.debugCiphertext }" />
          </button>
        </div>

        <div class="row">
          <span class="row-icon"><KeyRound class="glyph" aria-hidden="true" /></span>
          <span class="row-main">
            <span class="row-label">{{ t('修改密码') }}</span>
            <span class="row-hint">{{ t('重新包裹主密钥，不重加密数据') }}</span>
          </span>
          <button type="button" class="btn" @click="passwordOpen = true">{{ t('修改密码') }}</button>
        </div>

        <div class="row">
          <span class="row-icon"><Download class="glyph" aria-hidden="true" /></span>
          <span class="row-main">
            <span class="row-label">{{ t('导出备份') }}</span>
            <span class="row-hint">{{ t('仍为密文，需原密码恢复') }}</span>
          </span>
          <button type="button" class="btn" @click="exportBackup">{{ t('导出') }}</button>
        </div>
      </template>

      <template v-else-if="section === 'profile'">
        <h2 class="pane-title">{{ t('昵称') }}</h2>
        <NicknameSettings :profile="profile" :channels="channels" />
      </template>

      <template v-else-if="section === 'storage'">
        <h2 class="pane-title">{{ t('存储与迁移') }}</h2>

        <div class="card">
          <div class="card-head">
            <span class="row-icon"><UserRound class="glyph" aria-hidden="true" /></span>
            <span class="row-main">
              <span class="row-label">{{ t('个人昵称') }}</span>
              <span class="row-hint">{{ t('全局昵称，仅本机显示；留空回退默认') }}</span>
            </span>
          </div>
          <div class="card-body inline">
            <div class="dir-field grow" :class="{ invalid: !nicknameValid }">
              <input
                v-model="nicknameDraft"
                class="input"
                type="text"
                maxlength="32"
                autocomplete="off"
                spellcheck="false"
                :placeholder="t('例如：小明')"
                :aria-label="t('个人昵称')"
                :disabled="nicknameBusy"
                @keydown.enter.prevent="submitNickname"
              />
            </div>
            <button
              type="button"
              class="btn primary"
              :disabled="nicknameBusy || !nicknameDirty || !nicknameValid"
              :aria-label="t('保存昵称')"
              @click="submitNickname"
            >
              <LoaderCircle v-if="nicknameBusy" class="glyph spin" aria-hidden="true" />
              {{ t('保存昵称') }}
            </button>
          </div>
          <p v-if="!nicknameValid" class="error">
            <TriangleAlert class="glyph" aria-hidden="true" />
            {{ t('昵称最多 32 个字符') }}
          </p>
          <p v-else-if="nicknameError" class="error" role="alert">
            <TriangleAlert class="glyph" aria-hidden="true" />
            {{ t(nicknameError) }}
          </p>
          <p v-else-if="nicknameMessage" class="success-line">
            <Check class="glyph" aria-hidden="true" />
            {{ nicknameMessage }}
          </p>
        </div>

        <div class="card">
          <div class="card-head">
            <span class="row-icon"><HardDrive class="glyph" aria-hidden="true" /></span>
            <span class="row-main">
              <span class="row-label">{{ t('数据目录') }}</span>
              <span class="row-hint long">
                {{ t('修改聊天/文件数据目录后点击「一键迁移历史记录」，将历史数据复制到新目录并保留原目录数据。') }}
              </span>
            </span>
          </div>

          <p v-if="storageLoading" class="status-line" role="status">
            <LoaderCircle class="glyph spin" aria-hidden="true" />
            {{ t('正在读取目录设置…') }}
          </p>
          <p v-else-if="storageLoadError" class="error" role="alert">
            <TriangleAlert class="glyph" aria-hidden="true" />
            {{ storageLoadError }}
          </p>

          <template v-else-if="storageSettings !== null">
            <div class="dir-block">
              <div class="dir-label-row">
                <label class="field-label" for="settings-chat-dir">{{ t('聊天数据目录') }}</label>
                <span class="dir-current" :title="storageSettings.chatDir">
                  {{ t('当前：{path}', { path: storageSettings.chatDir }) }}
                </span>
              </div>
              <div
                class="dir-field"
                :class="{ invalid: chatDirError !== '' || sameDirError !== '' }"
              >
                <input
                  id="settings-chat-dir"
                  :value="chatDirDraft"
                  class="input dir-input"
                  type="text"
                  autocomplete="off"
                  spellcheck="false"
                  :placeholder="storageSettings.defaultChatDir"
                  :aria-label="t('聊天数据目录')"
                  :disabled="migrating"
                  @input="onChatDirInput"
                />
                <button
                  type="button"
                  class="icon-btn"
                  :aria-label="t('选择聊天数据目录')"
                  :title="t('选择目录')"
                  :disabled="migrating || picking !== null"
                  @click="browseStorageDir('chat')"
                >
                  <LoaderCircle v-if="picking === 'chat'" class="glyph spin" aria-hidden="true" />
                  <FolderOpen v-else class="glyph" aria-hidden="true" />
                </button>
              </div>
              <p class="field-hint">
                {{ t('默认：{path}', { path: storageSettings.defaultChatDir }) }}
              </p>
              <p v-if="chatDirError" class="error">
                <TriangleAlert class="glyph" aria-hidden="true" />
                {{ chatDirError }}
              </p>
            </div>

            <div class="dir-block">
              <div class="dir-label-row">
                <label class="field-label" for="settings-files-dir">{{ t('文件数据目录') }}</label>
                <span class="dir-current" :title="storageSettings.filesDir">
                  {{ t('当前：{path}', { path: storageSettings.filesDir }) }}
                </span>
              </div>
              <div
                class="dir-field"
                :class="{ invalid: filesDirError !== '' || sameDirError !== '' }"
              >
                <input
                  id="settings-files-dir"
                  :value="filesDirDraft"
                  class="input dir-input"
                  type="text"
                  autocomplete="off"
                  spellcheck="false"
                  :placeholder="storageSettings.defaultFilesDir"
                  :aria-label="t('文件数据目录')"
                  :disabled="migrating"
                  @input="onFilesDirInput"
                />
                <button
                  type="button"
                  class="icon-btn"
                  :aria-label="t('选择文件数据目录')"
                  :title="t('选择目录')"
                  :disabled="migrating || picking !== null"
                  @click="browseStorageDir('files')"
                >
                  <LoaderCircle v-if="picking === 'files'" class="glyph spin" aria-hidden="true" />
                  <FolderOpen v-else class="glyph" aria-hidden="true" />
                </button>
              </div>
              <p class="field-hint">
                {{ t('默认：{path}', { path: storageSettings.defaultFilesDir }) }}
              </p>
              <p v-if="filesDirError || sameDirError" class="error">
                <TriangleAlert class="glyph" aria-hidden="true" />
                {{ filesDirError || sameDirError }}
              </p>
            </div>

            <div class="migration-actions">
              <button
                type="button"
                class="btn"
                :disabled="migrating"
                @click="restoreDefaultDirs"
              >
                <RotateCcw class="glyph" aria-hidden="true" />
                {{ t('恢复默认') }}
              </button>
              <button
                type="button"
                class="btn primary"
                :disabled="!canMigrate"
                :aria-label="t('一键迁移历史记录')"
                @click="submitMigration"
              >
                <LoaderCircle v-if="migrating" class="glyph spin" aria-hidden="true" />
                <RefreshCw v-else class="glyph" aria-hidden="true" />
                {{ migrating ? t('正在迁移历史记录…') : t('一键迁移历史记录') }}
              </button>
            </div>
            <p class="field-hint">
              {{
                migrating
                  ? t('正在复制并校验数据，请勿关闭应用；原目录数据会保留。')
                  : dirsDirty
                    ? t('迁移只复制数据，不删除原目录。')
                    : t('目录未变化，无需迁移')
              }}
            </p>

            <div v-if="migrating" class="progress-card" role="status" aria-live="polite">
              <div class="progress-head">
                <LoaderCircle class="glyph spin" aria-hidden="true" />
                <span>{{ t('正在迁移历史记录…') }}</span>
              </div>
              <div
                class="progress-track"
                role="progressbar"
                :aria-label="t('正在迁移历史记录…')"
              >
                <span class="progress-bar" />
              </div>
            </div>

            <div v-if="migrationError" class="feedback error-card" role="alert">
              <div class="feedback-head">
                <TriangleAlert class="glyph" aria-hidden="true" />
                <strong>{{ t('迁移失败') }}</strong>
              </div>
              <p class="feedback-text">{{ t(migrationError) }}</p>
            </div>

            <div v-if="migrationResult" class="feedback success-card" role="status">
              <div class="feedback-head">
                <Check class="glyph" aria-hidden="true" />
                <strong>{{ t('迁移完成') }}</strong>
              </div>
              <ul class="result-list">
                <li>
                  {{ migrationResult.chatMigrated ? t('聊天数据目录已迁移') : t('聊天目录未变更') }}
                </li>
                <li>
                  {{ migrationResult.filesMigrated ? t('文件数据目录已迁移') : t('文件目录未变更') }}
                </li>
                <li v-if="migrationResult.filesMigrated || migrationResult.migratedBlobs > 0">
                  {{
                    t('已复制附件 {count} 个（{size}）', {
                      count: migrationResult.migratedBlobs,
                      size: formatBytes(migrationResult.migratedBytes),
                    })
                  }}
                </li>
                <li>{{ t('原目录数据已完整保留（未删除、未改名）：') }}</li>
              </ul>
              <ul v-if="migrationResult.retained.length > 0" class="retained-list">
                <li v-for="item in migrationResult.retained" :key="item.kind + ':' + item.path">
                  <span class="retained-kind">
                    {{ item.kind === 'chat' ? t('聊天') : t('文件') }}
                  </span>
                  <span class="path-text">{{ item.path }}</span>
                </li>
              </ul>
              <ul v-if="migrationResult.warnings.length > 0" class="warning-list">
                <li v-for="(warn, index) in migrationResult.warnings" :key="index">
                  {{ t('迁移警告') }}：{{ warn }}
                </li>
              </ul>
            </div>

            <div
              v-if="storageSettings.retained.length > 0 && migrationResult === null"
              class="retained-block"
            >
              <h3 class="sub-title">{{ t('保留的旧目录') }}</h3>
              <p class="field-hint">{{ t('原目录数据已完整保留（未删除、未改名）：') }}</p>
              <ul class="retained-list">
                <li
                  v-for="item in storageSettings.retained"
                  :key="'saved-' + item.kind + ':' + item.path"
                >
                  <span class="retained-kind">
                    {{ item.kind === 'chat' ? t('聊天') : t('文件') }}
                  </span>
                  <span class="path-text">{{ item.path }}</span>
                </li>
              </ul>
            </div>
          </template>

          <p v-else class="status-line muted">
            {{ t('目录设置读取失败，请锁定后重新解锁') }}
          </p>
        </div>
      </template>

      <template v-else-if="section === 'appearance'">
        <h2 class="pane-title">{{ t('外观') }}</h2>

        <div class="row">
          <span class="row-icon"><Info class="glyph" aria-hidden="true" /></span>
          <span class="row-main">
            <span class="row-label">{{ t('界面语言') }}</span>
            <span class="row-hint">{{ t('立即生效') }}</span>
          </span>
          <span class="seg" role="group" :aria-label="t('语言')">
            <button
              v-for="option in languageOptions"
              :key="option.id"
              type="button"
              class="seg-btn"
              :class="{ on: language === option.id }"
              :aria-pressed="language === option.id"
              @click="chooseLanguage(option.id)"
            >
              {{ option.label }}
            </button>
          </span>
        </div>

        <div class="row">
          <span class="row-icon"><Palette class="glyph" aria-hidden="true" /></span>
          <span class="row-main">
            <span class="row-label">{{ t('主题') }}</span>
            <span class="row-hint">{{
              preferences.theme === 'guixu' ? t('青金 · 墨蓝 · 鎏金') : t('默认跟随系统')
            }}</span>
          </span>
          <span class="seg theme-seg" role="group" :aria-label="t('主题')">
            <button
              v-for="option in themeOptions"
              :key="option.id"
              type="button"
              class="seg-btn"
              :class="{ on: preferences.theme === option.id }"
              :aria-pressed="preferences.theme === option.id"
              @click="chooseTheme(option.id)"
            >
              <component :is="option.icon" class="seg-glyph" aria-hidden="true" />
              {{ option.label }}
            </button>
          </span>
        </div>

        <div class="row">
          <span class="row-icon"><Info class="glyph" aria-hidden="true" /></span>
          <span class="row-main">
            <span class="row-label">{{ t('字号') }}</span>
            <span class="row-hint">{{ t('中文次级信息不小于 13px') }}</span>
          </span>
          <span class="seg" role="group" :aria-label="t('字号')">
            <button
              v-for="option in fontOptions"
              :key="option.id"
              type="button"
              class="seg-btn"
              :class="{ on: preferences.fontScale === option.id }"
              :aria-pressed="preferences.fontScale === option.id"
              @click="chooseFont(option.id)"
            >
              {{ option.label }}
            </button>
          </span>
        </div>

        <div class="row">
          <span class="row-icon">
            <Zap v-if="preferences.motion" class="glyph" aria-hidden="true" />
            <ZapOff v-else class="glyph" aria-hidden="true" />
          </span>
          <span class="row-main">
            <span class="row-label">{{ t('动效') }}</span>
            <span class="row-hint">{{ t('关闭后仅保留淡入淡出') }}</span>
          </span>
          <button
            type="button"
            class="switch"
            role="switch"
            :aria-checked="preferences.motion"
            :aria-label="t('动效')"
            @click="toggleMotion"
          >
            <span class="switch-dot" :class="{ on: preferences.motion }" />
          </button>
        </div>
      </template>

      <template v-else>
        <h2 class="pane-title">{{ t('关于') }}</h2>

        <dl class="about">
          <div class="about-row">
            <dt>{{ t('版本') }}</dt>
            <dd class="about-version">
              <span class="mono">{{ appInfo?.version ?? t('未知') }}</span>
              <button
                type="button"
                class="btn update-check-btn"
                :disabled="updateBusy"
                @click="onCheckUpdate"
              >
                <LoaderCircle v-if="updating.checking" class="glyph spin" aria-hidden="true" />
                <RefreshCw v-else class="glyph" aria-hidden="true" />
                {{ updating.checking ? t('检查中…') : t('检查更新') }}
              </button>
            </dd>
          </div>
          <div class="about-row">
            <dt>{{ t('契约版本') }}</dt>
            <dd class="mono">{{ appInfo?.contractVersion ?? t('未知') }}</dd>
          </div>
          <div class="about-row">
            <dt>{{ t('平台') }}</dt>
            <dd class="mono">{{ appInfo?.platform ?? t('未知') }}</dd>
          </div>
          <div class="about-row">
            <dt>Wails</dt>
            <dd class="mono">{{ appInfo?.wailsVersion ?? t('未知') }}</dd>
          </div>
          <div class="about-row">
            <dt>{{ t('日志目录') }}</dt>
            <dd class="mono muted">{{ t('未提供') }}</dd>
          </div>
        </dl>

        <div v-if="updating.error" class="update-status error" role="alert">
          <TriangleAlert class="glyph" aria-hidden="true" />
          <span>{{ t(updating.error.message) }}</span>
        </div>

        <div v-else-if="updating.info?.hasUpdate" class="update-card">
          <div class="update-head">
            <Download class="glyph update-card-icon" aria-hidden="true" />
            <div class="update-head-text">
              <div class="update-title">
                {{ t('发现新版本 {version}', { version: updating.info.latestVersion }) }}
              </div>
              <div class="update-sub">
                {{ t('当前版本 {version}', { version: updating.info.currentVersion }) }}
                <template v-if="updating.info.assetName"> · {{ updating.info.assetName }}</template>
              </div>
            </div>
          </div>
          <pre v-if="updating.info.notes" class="update-notes">{{ updating.info.notes }}</pre>
          <div v-if="updating.downloading || updating.progress?.phase === 'installing'" class="update-progress" role="status">
            <div class="update-progress-track" aria-hidden="true">
              <span :style="{ width: `${updating.progress?.percent ?? 0}%` }" />
            </div>
            <span class="update-progress-text">
              {{
                updating.progress?.phase === 'installing'
                  ? t('更新已下载，正在启动安装程序…')
                  : t('正在下载更新 {percent}%', { percent: updating.progress?.percent ?? 0 })
              }}
            </span>
          </div>
          <div class="update-actions">
            <span v-if="!updating.info.canInstall" class="muted">
              {{ t('该版本暂未提供 Windows 安装包') }}
            </span>
            <button
              v-else
              type="button"
              class="btn primary"
              :disabled="updating.downloading || updating.progress?.phase === 'installing'"
              @click="onDownloadUpdate"
            >
              <LoaderCircle
                v-if="updating.downloading || updating.progress?.phase === 'installing'"
                class="glyph spin"
                aria-hidden="true"
              />
              <Download v-else class="glyph" aria-hidden="true" />
              {{
                updating.progress?.phase === 'installing'
                  ? t('正在安装更新…')
                  : updating.downloading
                    ? t('正在下载更新…')
                    : t('下载并安装更新')
              }}
            </button>
          </div>
        </div>

        <div v-else-if="updating.checked" class="update-status ok" role="status">
          <Check class="glyph" aria-hidden="true" />
          <span>{{ t('已是最新版本 {version}', { version: updating.info?.currentVersion ?? '' }) }}</span>
        </div>
      </template>
    </div>

    <div v-if="passwordOpen" class="overlay" @click.self="passwordOpen = false">
      <form
        ref="passwordDialog"
        class="dialog"
        role="dialog"
        aria-modal="true"
        :aria-label="t('修改密码')"
        @submit.prevent="submitPassword"
        @keydown.esc.prevent="passwordOpen = false"
        @keydown.tab="passwordFocus.onTab"
      >
        <header class="dialog-head">
          <KeyRound class="glyph" aria-hidden="true" />
          <span>{{ t('修改密码') }}</span>
        </header>

        <label class="field-label" for="old-password">{{ t('当前密码') }}</label>
        <div class="field">
          <input
            id="old-password"
            ref="oldField"
            v-model="oldPassword"
            class="input"
            :type="reveal ? 'text' : 'password'"
            :aria-label="t('当前密码')"
            autocomplete="off"
            :disabled="busy"
          />
          <button
            type="button"
            class="eye tip"
            :aria-label="reveal ? t('隐藏密码') : t('显示密码')"
            :data-tip="reveal ? t('隐藏密码') : t('显示密码')"
            @click="reveal = !reveal"
          >
            <EyeOff v-if="reveal" class="glyph" aria-hidden="true" />
            <Eye v-else class="glyph" aria-hidden="true" />
          </button>
        </div>

        <label class="field-label" for="new-password">{{ t('新密码（至少 8 位）') }}</label>
        <div class="field">
          <input
            id="new-password"
            v-model="newPassword"
            class="input"
            :type="reveal ? 'text' : 'password'"
            :aria-label="t('新密码（至少 8 位）')"
            autocomplete="new-password"
            :disabled="busy"
          />
        </div>

        <label class="field-label" for="confirm-password">{{ t('再次输入') }}</label>
        <div class="field">
          <input
            id="confirm-password"
            v-model="confirmation"
            class="input"
            :type="reveal ? 'text' : 'password'"
            :aria-label="t('确认新密码')"
            autocomplete="new-password"
            :disabled="busy"
          />
        </div>

        <p v-if="mismatch" class="error">
          <TriangleAlert class="glyph" aria-hidden="true" />
          {{ t('两次输入不一致') }}
        </p>
        <p v-else-if="error" class="error">
          <TriangleAlert class="glyph" aria-hidden="true" />
          {{ t(error.message) }}
        </p>

        <div class="dialog-actions">
          <button type="button" class="btn" @click="passwordOpen = false">{{ t('取消') }}</button>
          <button type="submit" class="btn primary" :disabled="!canSubmit">
            <LoaderCircle v-if="busy" class="glyph spin" aria-hidden="true" />
            {{ t('保存') }}
          </button>
        </div>
      </form>
    </div>
  </section>
</template>

<style scoped>
.settings {
  display: flex;
  flex: 1;
  min-height: 0;
  background: transparent;
}

.side {
  display: flex;
  flex-direction: column;
  gap: 4px;
  width: 184px;
  flex: 0 0 184px;
  padding: 16px 12px;
  background: var(--surface-2);
  border-right: 1px solid var(--surface-border);
}

.nav-item {
  display: flex;
  align-items: center;
  gap: 10px;
  height: 40px;
  padding: 0 12px;
  border-radius: var(--radius-control);
  border: 1px solid transparent;
  color: var(--text-secondary);
  font-size: var(--fs-compact);
  text-align: left;
  transition: background var(--dur-fast) var(--ease-out), border-color var(--dur-fast) var(--ease-out),
    color var(--dur-fast) var(--ease-out);
}

.nav-item:hover {
  background: var(--hover);
  color: var(--text-primary);
}

.nav-item.on {
  background: linear-gradient(135deg, var(--accent-soft), transparent 75%);
  border-color: var(--surface-border);
  color: var(--accent);
  box-shadow: 0 1px 0 var(--surface-highlight) inset;
}

.nav-glyph {
  width: 16px;
  height: 16px;
  stroke-width: var(--icon-stroke);
}

.pane {
  flex: 1;
  min-width: 0;
  overflow-y: auto;
  padding: 26px clamp(20px, 4vw, 44px) 44px;
}

.pane-title {
  margin-bottom: var(--space-3);
  font-size: 20px;
  font-weight: 650;
  letter-spacing: -0.2px;
}

.row {
  display: flex;
  align-items: center;
  gap: 12px;
  min-height: 62px;
  margin-bottom: 8px;
  padding: 12px 14px;
  border: 1px solid var(--surface-border);
  border-radius: var(--radius-card);
  background: var(--surface-2);
  box-shadow: 0 1px 0 var(--surface-highlight) inset;
  transition: background var(--dur-fast) var(--ease-out), border-color var(--dur-fast) var(--ease-out),
    transform var(--dur-fast) var(--ease-out);
}

.row:hover {
  background: var(--surface-3);
  border-color: var(--border-strong);
  transform: translateY(-1px);
}

.row-icon {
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

.glyph {
  width: 16px;
  height: 16px;
  stroke-width: var(--icon-stroke);
}

.row-main {
  display: flex;
  flex-direction: column;
  gap: 2px;
  flex: 1;
  min-width: 0;
}

.row-label {
  font-size: var(--fs-compact);
  color: var(--text-primary);
}

.row-hint {
  color: var(--text-muted);
  font-size: var(--fs-badge);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.badge {
  padding: 2px 8px;
  border-radius: 10px;
  background: var(--hover);
  color: var(--text-muted);
  font-size: var(--fs-badge);
}

.badge.muted {
  color: var(--text-muted);
}

.seg {
  display: inline-flex;
  gap: 3px;
  padding: 3px;
  border-radius: 12px;
  background: var(--surface-2);
  border: 1px solid var(--surface-border);
  flex: 0 0 auto;
}

/* 主题选项增至 4 项（含归墟秘境）：窄窗口下允许换行，不挤压标题与提示 */
.theme-seg {
  flex-wrap: wrap;
  justify-content: flex-end;
  max-width: 62%;
}

.seg-btn {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  height: 28px;
  padding: 0 10px;
  border-radius: 9px;
  color: var(--text-muted);
  font-size: var(--fs-badge);
  white-space: nowrap;
  transition: background var(--dur-fast) var(--ease-out), color var(--dur-fast) var(--ease-out);
}

.seg-btn:hover {
  color: var(--text-primary);
}

.seg-btn.on {
  background: var(--accent-soft-strong);
  color: var(--accent);
  box-shadow: 0 1px 0 var(--surface-highlight) inset;
}

.seg-glyph {
  width: 13px;
  height: 13px;
  stroke-width: var(--icon-stroke);
}

.switch {
  display: inline-flex;
  align-items: center;
  width: 40px;
  height: 22px;
  padding: 2px;
  border-radius: 999px;
  background: var(--surface-2);
  border: 1px solid var(--surface-border);
  flex: 0 0 auto;
}

.switch-dot {
  width: 16px;
  height: 16px;
  border-radius: 50%;
  background: var(--text-muted);
  box-shadow: 0 1px 4px rgba(0, 0, 0, 0.25);
  transition: transform var(--dur-fast) var(--ease-out), background var(--dur-fast) var(--ease-out);
}

.switch-dot.on {
  transform: translateX(18px);
  background: var(--accent);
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
  transition: background var(--dur-fast) var(--ease-out), border-color var(--dur-fast) var(--ease-out),
    transform var(--dur-fast) var(--ease-out);
}

.btn:hover:not(:disabled) {
  background: var(--surface-3);
  border-color: var(--border-strong);
  transform: translateY(-1px);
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
  box-shadow: 0 8px 20px rgba(79, 140, 255, 0.18);
}

.about {
  display: flex;
  flex-direction: column;
}

.about-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--space-3);
  min-height: 40px;
  border-bottom: 1px solid var(--border-subtle);
  font-size: var(--fs-compact);
}

.about-row dt {
  color: var(--text-secondary);
}

.about-row dd {
  margin: 0;
}

.about-version {
  display: inline-flex;
  align-items: center;
  gap: 10px;
}

.update-check-btn {
  height: 28px;
  padding: 0 10px;
  gap: 5px;
  font-size: var(--fs-badge);
}

.update-check-btn .glyph,
.update-actions .glyph {
  width: 14px;
  height: 14px;
  stroke-width: var(--icon-stroke);
}

.update-status {
  display: flex;
  align-items: center;
  gap: 8px;
  margin-top: 14px;
  padding: 10px 12px;
  border-radius: var(--radius-card);
  border: 1px solid var(--border-subtle);
  background: var(--surface-2);
  font-size: var(--fs-compact);
  line-height: var(--lh-body);
}

.update-status .glyph {
  width: 15px;
  height: 15px;
  flex: 0 0 auto;
  stroke-width: var(--icon-stroke);
}

.update-status.error {
  border-color: rgba(248, 113, 113, 0.3);
  background: var(--danger-soft);
  color: var(--danger);
}

.update-status.ok {
  color: var(--success);
}

.update-card {
  margin-top: 14px;
  padding: 14px;
  border-radius: var(--radius-card);
  border: 1px solid var(--accent-soft-strong);
  background: linear-gradient(180deg, var(--accent-soft), var(--surface-2));
  box-shadow: var(--shadow-soft);
}

.update-head {
  display: flex;
  align-items: center;
  gap: 10px;
}

.update-card-icon {
  width: 20px;
  height: 20px;
  color: var(--accent);
  stroke-width: var(--icon-stroke);
  flex: 0 0 auto;
}

.update-title {
  font-size: var(--fs-compact);
  font-weight: 650;
  color: var(--text-primary);
}

.update-sub {
  margin-top: 2px;
  font-size: var(--fs-badge);
  color: var(--text-secondary);
}

.update-notes {
  margin: 12px 0 0;
  padding: 10px;
  max-height: 150px;
  overflow: auto;
  border-radius: var(--radius-control);
  border: 1px solid var(--border-subtle);
  background: var(--surface-1);
  color: var(--text-secondary);
  font-family: inherit;
  font-size: var(--fs-badge);
  line-height: 1.65;
  white-space: pre-wrap;
  word-break: break-word;
}

.update-progress {
  display: flex;
  flex-direction: column;
  gap: 6px;
  margin-top: 12px;
}

.update-progress-track {
  height: 6px;
  overflow: hidden;
  border-radius: 999px;
  background: var(--surface-3);
}

.update-progress-track span {
  display: block;
  height: 100%;
  border-radius: 999px;
  background: linear-gradient(90deg, var(--accent), var(--accent-2));
  transition: width var(--dur-fast) var(--ease-out);
}

.update-progress-text {
  font-size: var(--fs-badge);
  color: var(--text-secondary);
}

.update-actions {
  display: flex;
  align-items: center;
  justify-content: flex-end;
  gap: 8px;
  margin-top: 12px;
}

.update-actions .btn {
  gap: 6px;
}

.muted {
  color: var(--text-muted);
}

.overlay {
  position: fixed;
  inset: 0;
  display: flex;
  align-items: center;
  justify-content: center;
  background: var(--overlay);
  animation: fade-in var(--dur-fast) var(--ease-out);
  z-index: var(--z-overlay);
}

.dialog {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
  width: min(400px, 90vw);
  padding: var(--space-4);
  border-radius: var(--radius-card);
  background: var(--bg-elevated);
  border: 1px solid var(--border-subtle);
  box-shadow: var(--shadow-panel);
  animation: fade-up var(--dur-fast) var(--ease-out);
}

.dialog-head {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  font-size: var(--fs-title);
  font-weight: 600;
}

.field-label {
  color: var(--text-muted);
  font-size: var(--fs-badge);
}

.field {
  display: flex;
  align-items: center;
  height: 36px;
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

.eye {
  position: relative;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 28px;
  height: 28px;
  border-radius: 6px;
  color: var(--text-muted);
}

.eye:hover {
  background: var(--hover);
}

.error {
  display: flex;
  align-items: center;
  gap: 6px;
  color: var(--danger);
  font-size: var(--fs-badge);
}

.dialog-actions {
  display: flex;
  align-items: center;
  justify-content: flex-start;
  gap: var(--space-2);
  margin-top: var(--space-2);
}

/* 2.4 存储与迁移 */
.card {
  display: flex;
  flex-direction: column;
  gap: 12px;
  margin-bottom: 12px;
  padding: 16px;
  border: 1px solid var(--surface-border);
  border-radius: var(--radius-card);
  background: var(--surface-2);
  box-shadow: 0 1px 0 var(--surface-highlight) inset;
}

.card-head {
  display: flex;
  align-items: center;
  gap: 12px;
}

.card-body.inline {
  display: flex;
  align-items: center;
  gap: 10px;
}

.row-hint.long {
  white-space: normal;
  line-height: 1.5;
}

.dir-field {
  display: flex;
  align-items: center;
  height: 38px;
  padding-right: 4px;
  border-radius: var(--radius-control);
  background: var(--bg-base);
  border: 1px solid var(--border-subtle);
  transition: border-color var(--dur-fast) var(--ease-out), box-shadow var(--dur-fast) var(--ease-out);
}

.dir-field:focus-within {
  border-color: var(--accent);
  box-shadow: 0 0 0 3px var(--accent-soft);
}

.dir-field.invalid {
  border-color: var(--danger);
}

.dir-field.grow {
  flex: 1;
  min-width: 0;
}

.dir-field .input {
  flex: 1;
  min-width: 0;
  height: 100%;
  padding: 0 12px;
  color: var(--text-primary);
  font-size: var(--fs-compact);
}

.dir-field .dir-input {
  font-size: 12.5px;
  font-family: var(--font-mono, ui-monospace, SFMono-Regular, Menlo, Consolas, monospace);
}

.icon-btn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  flex: 0 0 auto;
  width: 30px;
  height: 30px;
  border-radius: var(--radius-control);
  color: var(--text-muted);
}

.icon-btn:hover:not(:disabled) {
  background: var(--hover);
  color: var(--text-primary);
}

.icon-btn:disabled {
  opacity: 0.5;
  cursor: not-allowed;
}

.dir-block {
  display: flex;
  flex-direction: column;
  gap: 5px;
}

.dir-label-row {
  display: flex;
  align-items: baseline;
  justify-content: space-between;
  gap: 12px;
}

.dir-current {
  overflow: hidden;
  color: var(--text-muted);
  font-size: 11.5px;
  text-overflow: ellipsis;
  white-space: nowrap;
  direction: rtl;
  text-align: left;
}

.field-hint {
  margin: 0;
  color: var(--text-muted);
  font-size: 11.5px;
  line-height: 1.45;
  word-break: break-word;
}

.migration-actions {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 10px;
}

.error,
.success-line,
.status-line {
  display: flex;
  align-items: center;
  gap: 6px;
  font-size: var(--fs-badge);
  line-height: 1.45;
}

.error {
  color: var(--danger);
}

.success-line {
  color: var(--success);
}

.status-line {
  color: var(--text-secondary);
}

.status-line.muted {
  color: var(--text-muted);
}

.card .error {
  margin: 0;
}

.progress-card {
  display: flex;
  flex-direction: column;
  gap: 8px;
  padding: 12px;
  border-radius: var(--radius-control);
  background: var(--accent-soft);
  border: 1px solid var(--surface-border);
}

.progress-head {
  display: flex;
  align-items: center;
  gap: 8px;
  color: var(--text-primary);
  font-size: var(--fs-compact);
  font-weight: 600;
}

.progress-track {
  position: relative;
  height: 6px;
  overflow: hidden;
  border-radius: 999px;
  background: var(--border-strong);
}

.progress-bar {
  position: absolute;
  top: 0;
  bottom: 0;
  width: 38%;
  border-radius: 999px;
  background: linear-gradient(90deg, var(--accent), var(--accent-strong));
  animation: storage-progress 1.15s ease-in-out infinite;
}

@keyframes storage-progress {
  0% {
    left: -38%;
  }
  100% {
    left: 100%;
  }
}

.feedback {
  display: flex;
  flex-direction: column;
  gap: 6px;
  padding: 12px 14px;
  border-radius: var(--radius-control);
  border: 1px solid var(--surface-border);
  font-size: var(--fs-compact);
}

.feedback-head {
  display: flex;
  align-items: center;
  gap: 6px;
}

.feedback.error-card {
  background: var(--danger-soft);
  border-color: var(--danger);
  color: var(--danger);
}

.feedback.success-card {
  background: var(--surface-2);
  border-color: var(--success);
}

.feedback.success-card .feedback-head {
  color: var(--success);
}

.feedback-text {
  margin: 0;
  color: var(--text-primary);
  line-height: 1.5;
  word-break: break-word;
}

.result-list,
.retained-list,
.warning-list {
  display: flex;
  flex-direction: column;
  gap: 4px;
  margin: 0;
  padding: 0;
  list-style: none;
  font-size: var(--fs-badge);
  line-height: 1.5;
}

.result-list li {
  position: relative;
  padding-left: 12px;
  color: var(--text-secondary);
}

.result-list li::before {
  content: '';
  position: absolute;
  top: 8px;
  left: 0;
  width: 4px;
  height: 4px;
  border-radius: 50%;
  background: var(--success);
}

.retained-list li {
  display: flex;
  align-items: flex-start;
  gap: 8px;
  padding: 6px 8px;
  border-radius: 8px;
  background: var(--bg-base);
  border: 1px solid var(--border-subtle);
}

.retained-kind {
  flex: 0 0 auto;
  padding: 1px 6px;
  border-radius: 8px;
  background: var(--accent-soft);
  color: var(--accent);
  font-size: 11px;
  font-weight: 600;
}

.path-text {
  min-width: 0;
  color: var(--text-secondary);
  font-family: var(--font-mono, ui-monospace, SFMono-Regular, Menlo, Consolas, monospace);
  font-size: 11.5px;
  word-break: break-all;
}

.warning-list li {
  color: var(--warning);
  word-break: break-word;
}

.retained-block {
  display: flex;
  flex-direction: column;
  gap: 6px;
  padding-top: 10px;
  border-top: 1px solid var(--border-subtle);
}

.sub-title {
  margin: 0;
  color: var(--text-secondary);
  font-size: var(--fs-compact);
  font-weight: 650;
}

@media (max-width: 1099px) {
  .side {
    width: 56px;
    flex-basis: 56px;
    align-items: center;
  }

  .nav-item span {
    display: none;
  }
}
</style>
