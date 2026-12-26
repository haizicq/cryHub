<script setup lang="ts">
/**
 * 锁屏 / 建库（docs/06 §7.1）：归墟主题（新 logo + 主题名）、密码输入、图标化操作、
 * 主题/皮肤切换、右上角空间与语言选择；背景由 AmbientBackground 随机加载 /bg/pc1..5.webp。
 */
import {
  ArrowRight,
  Check,
  ChevronDown,
  CircleHelp,
  Eye,
  EyeOff,
  FolderOpen,
  Languages,
  Layers,
  LoaderCircle,
  Monitor,
  Moon,
  Palette,
  Plus,
  Sparkles,
  Sun,
  TriangleAlert,
  UserRound,
} from 'lucide-vue-next';
import type { Component } from 'vue';
import { computed, nextTick, onMounted, ref, watch } from 'vue';

import type { AppError, SpaceInfo, VaultCreateOptions, VaultState } from '@/bridge/types';
import { appName, language, t } from '@/i18n';
import type { Language } from '@/i18n';
import {
  changeLanguage,
  chooseDirectory,
  fetchSetupDefaults,
  state,
  updatePreferences,
} from '@/state/session';
import type { ThemeMode } from '@/state/session';

import AmbientBackground from './AmbientBackground.vue';
import BrandMark from './BrandMark.vue';
import UpdateIndicator from './UpdateIndicator.vue';
import WindowControls from './WindowControls.vue';

const props = withDefaults(
  defineProps<{
    vault: VaultState;
    spaces?: SpaceInfo[];
    busy?: boolean;
    error?: AppError | null;
    updateAvailable?: boolean;
    updateDownloading?: boolean;
    updateVersion?: string;
    updateProgress?: number;
  }>(),
  {
    busy: false,
    error: null,
    spaces: () => [],
    updateAvailable: false,
    updateDownloading: false,
    updateVersion: '',
    updateProgress: 0,
  },
);

const emit = defineEmits<{
  unlock: [password: string];
  create: [password: string, hint: string, options: VaultCreateOptions];
  switchSpace: [id: string];
  createSpace: [name: string];
  downloadUpdate: [];
}>();

const createMode = computed(() => props.vault.state === 'uninitialized');
const password = ref('');
const confirmation = ref('');
const hint = ref('');
const nickname = ref('');
const chatDir = ref('');
const filesDir = ref('');
const filesDirTouched = ref(false);
const defaultsLoading = ref(false);
const defaultsFailed = ref(false);
const picking = ref<'chat' | 'files' | null>(null);
const reveal = ref(false);
const shake = ref(false);
const hintOpen = ref(false);
const firstField = ref<HTMLInputElement | null>(null);

/* ------------------------- 右上角菜单：空间 / 语言 / 主题与皮肤 ------------------------- */

type MenuId = 'space' | 'theme' | 'lang';
/** 皮肤沿用 theme 偏好：'guixu' 即「归墟秘境」，由 session.ts / tokens.css 落地。 */
type LockThemeId = ThemeMode | 'guixu';

const menu = ref<MenuId | null>(null);
const spaceMenuOpen = computed(() => menu.value === 'space');
const themeMenuOpen = computed(() => menu.value === 'theme');
const langMenuOpen = computed(() => menu.value === 'lang');

function toggleMenu(id: MenuId): void {
  menu.value = menu.value === id ? null : id;
}

function closeMenus(): void {
  menu.value = null;
}

const themeOptions = computed<Array<{ id: LockThemeId; label: string; icon: Component }>>(() => [
  { id: 'system', label: t('跟随系统'), icon: Monitor },
  { id: 'dark', label: t('暗色'), icon: Moon },
  { id: 'light', label: t('亮色'), icon: Sun },
  { id: 'guixu', label: t('归墟秘境'), icon: Sparkles },
]);

const languageOptions: Array<{ id: Language; label: string }> = [
  { id: 'zh-CN', label: '中文' },
  { id: 'en', label: 'English' },
];

const activeTheme = computed(() => String(state.preferences.theme));

function chooseTheme(id: LockThemeId): void {
  closeMenus();
  updatePreferences({ theme: id as unknown as ThemeMode });
}

function chooseLanguage(next: Language): void {
  closeMenus();
  if (next === language.value) return;
  void changeLanguage(next);
}

/* ------------------------- 密码强度（对齐 Go CheckPassword） ------------------------- */

const COMMON_PASSWORDS = [
  'password',
  'password1',
  'password123',
  'passw0rd',
  '12345678',
  '123456789',
  '1234567890',
  'qwertyuiop',
  'qwerty123',
  'abc123456',
  'iloveyou',
  'admin123',
  'letmein123',
  'welcome123',
  'monkey123',
  'dragon123',
  'cryhub123',
  'cryhub2025',
  'changeme123',
  '1111111111',
];

function isRepeatedOrSequential(value: string): boolean {
  const runes = [...value];
  if (runes.length === 0) return true;
  const first = runes[0]!.codePointAt(0) ?? 0;
  let allSame = true;
  let ascending = true;
  let descending = true;
  for (let index = 1; index < runes.length; index += 1) {
    const previous = runes[index - 1]!.codePointAt(0) ?? 0;
    const current = runes[index]!.codePointAt(0) ?? 0;
    const delta = current - previous;
    if (current !== first) allSame = false;
    if (delta !== 1) ascending = false;
    if (delta !== -1) descending = false;
  }
  return allSame || ascending || descending;
}

function scorePassword(value: string): number {
  if (value === '') return 0;
  const lower = value.toLowerCase();
  if (COMMON_PASSWORDS.includes(lower)) return 0;
  for (const common of COMMON_PASSWORDS) {
    if (common.length >= 8 && lower.includes(common)) return 0;
  }
  const runes = [...value];
  let hasLower = false;
  let hasUpper = false;
  let hasDigit = false;
  let hasSymbol = false;
  for (const ch of runes) {
    const lowerCh = ch.toLowerCase();
    const upperCh = ch.toUpperCase();
    if (ch === lowerCh && ch !== upperCh) hasLower = true;
    else if (ch === upperCh && ch !== lowerCh) hasUpper = true;
    else if (/[0-9]/.test(ch)) hasDigit = true;
    else hasSymbol = true;
  }
  const classes = [hasLower, hasUpper, hasDigit, hasSymbol].filter(Boolean).length;
  let points = 0;
  if (runes.length >= 10) points += 1;
  if (runes.length >= 14) points += 1;
  if (classes >= 3) points += 2;
  else if (classes === 2) points += 1;
  else points -= 1;
  if (isRepeatedOrSequential(value)) points -= 2;
  return Math.max(0, Math.min(4, points));
}

const score = computed<number>(() => scorePassword(password.value));
const passwordValid = computed(() => [...password.value].length >= 10 && score.value >= 3);

const mismatch = computed(
  () => createMode.value && confirmation.value !== '' && confirmation.value !== password.value,
);

/* ------------------------- 首次建库：昵称与目录 ------------------------- */

function runeLength(value: string): number {
  return [...value].length;
}

const nicknameError = computed(() => {
  const value = nickname.value.trim();
  if (runeLength(value) > 32) return t('昵称最多 32 个字符');
  if (/[\u0000-\u001f\u007f]/.test(value)) return t('昵称不能包含控制字符');
  return '';
});

function validateDir(value: string): string {
  const p = value.trim();
  if (p === '') return ''; // 留空由内核使用默认目录
  const isAbs = /^[A-Za-z]:[\\/]/.test(p) || /^\\\\[^\\]/.test(p) || p.startsWith('/');
  if (!isAbs) return t('目录必须为绝对路径');
  const clean = p.replace(/[\\/]+$/, '');
  if (clean === '' || /^[A-Za-z]:$/.test(clean) || clean === '.') return t('不能选择磁盘根目录');
  return '';
}

function sameDir(a: string, b: string): boolean {
  return a.trim().replace(/[\\/]+$/, '').toLowerCase() === b.trim().replace(/[\\/]+$/, '').toLowerCase();
}

const chatDirError = computed(() => validateDir(chatDir.value));
const filesDirError = computed(() => validateDir(filesDir.value));
const sameDirError = computed(() => {
  if (chatDir.value.trim() === '' || filesDir.value.trim() === '') return '';
  if (chatDirError.value !== '' || filesDirError.value !== '') return '';
  return sameDir(chatDir.value, filesDir.value) ? t('文件目录不能与聊天目录相同') : '';
});
const dirsValid = computed(
  () => chatDirError.value === '' && filesDirError.value === '' && sameDirError.value === '',
);

function joinFilesPath(chat: string): string {
  const trimmed = chat.trim().replace(/[\\/]+$/, '');
  if (trimmed === '') return '';
  const sep = trimmed.includes('\\') ? '\\' : '/';
  return `${trimmed}${sep}files`;
}

function onChatDirInput(event: Event): void {
  const value = (event.target as HTMLInputElement).value;
  chatDir.value = value;
  if (!filesDirTouched.value) filesDir.value = joinFilesPath(value);
}

function onFilesDirInput(event: Event): void {
  filesDirTouched.value = true;
  filesDir.value = (event.target as HTMLInputElement).value;
}

let defaultsSeq = 0;

async function loadDefaults(): Promise<void> {
  if (!createMode.value) return;
  const seq = ++defaultsSeq;
  defaultsLoading.value = true;
  defaultsFailed.value = false;
  const loaded = await fetchSetupDefaults();
  if (seq !== defaultsSeq || !createMode.value) return;
  defaultsLoading.value = false;
  if (loaded === null) {
    defaultsFailed.value = true;
    return;
  }
  chatDir.value = loaded.chatDir ?? '';
  filesDir.value = loaded.filesDir || joinFilesPath(loaded.chatDir ?? '');
  filesDirTouched.value = false;
  if (nickname.value.trim() === '') {
    nickname.value = (loaded.nickname ?? '').trim() || `匿名用户${String(Math.floor(Math.random() * 10000)).padStart(4, '0')}`;
  }
}

async function browseDir(kind: 'chat' | 'files'): Promise<void> {
  if (props.busy || picking.value !== null) return;
  picking.value = kind;
  const initial = kind === 'chat' ? chatDir.value : filesDir.value;
  const picked = await chooseDirectory(initial);
  picking.value = null;
  if (picked === null) return;
  if (kind === 'chat') {
    chatDir.value = picked;
    if (!filesDirTouched.value) filesDir.value = joinFilesPath(picked);
  } else {
    filesDirTouched.value = true;
    filesDir.value = picked;
  }
}

const canSubmit = computed(() => {
  if (props.busy || defaultsLoading.value) return false;
  if (password.value === '') return false;
  if (!createMode.value) return true;
  return (
    passwordValid.value &&
    confirmation.value === password.value &&
    hint.value.trim() !== '' &&
    nicknameError.value === '' &&
    dirsValid.value
  );
});

const submitLabel = computed(() => (createMode.value ? t('创建本地库') : t('解锁')));

watch(
  () => props.error,
  async (error) => {
    if (!error) return;
    shake.value = true;
    password.value = '';
    confirmation.value = '';
    await nextTick();
    firstField.value?.focus();
    window.setTimeout(() => {
      shake.value = false;
    }, 240);
  },
);

watch(
  () => props.vault.spaceId,
  async () => {
    password.value = '';
    confirmation.value = '';
    hint.value = '';
    nickname.value = '';
    chatDir.value = '';
    filesDir.value = '';
    filesDirTouched.value = false;
    defaultsFailed.value = false;
    hintOpen.value = false;
    closeMenus();
    if (createMode.value) void loadDefaults();
    await nextTick();
    firstField.value?.focus();
  },
);

watch(createMode, (value) => {
  if (value) void loadDefaults();
});

function submit(): void {
  if (!canSubmit.value) return;
  if (createMode.value) {
    emit('create', password.value, hint.value.trim(), {
      nickname: nickname.value.trim(),
      chatDir: chatDir.value.trim(),
      filesDir: filesDir.value.trim(),
    });
  } else {
    emit('unlock', password.value);
  }
}

function onKeydown(event: KeyboardEvent): void {
  if (event.key === 'Escape') {
    if (menu.value !== null) {
      closeMenus();
      return;
    }
    password.value = '';
    confirmation.value = '';
    hint.value = '';
    return;
  }
  if (event.key !== 'Enter') return;
  const target = event.target as HTMLElement | null;
  // 焦点在按钮上时让按钮自行处理 Enter（空间菜单、显隐密码等）。
  if (target && target.tagName === 'BUTTON') return;
  event.preventDefault();
  submit();
}

function pickSpace(id: string): void {
  if (props.busy) return;
  closeMenus();
  emit('switchSpace', id);
}

function pickNewSpace(): void {
  if (props.busy) return;
  closeMenus();
  emit('createSpace', t('空间 {n}', { n: props.spaces.length + 1 }));
}

const segments = [0, 1, 2, 3];

onMounted(() => {
  if (createMode.value) void loadDefaults();
  firstField.value?.focus();
});
</script>

<template>
  <div class="lock" @keydown="onKeydown">
    <AmbientBackground variant="lock" />

    <header class="lock-topbar">
      <div class="top-actions">
        <div class="menu-switch">
          <button
            type="button"
            class="space-trigger"
            :aria-expanded="spaceMenuOpen"
            aria-haspopup="listbox"
            :aria-label="t('切换空间')"
            :disabled="busy"
            @click="toggleMenu('space')"
          >
            <Layers class="glyph" aria-hidden="true" />
            <span class="space-trigger-name">{{ t(vault.spaceName) }}</span>
            <ChevronDown class="glyph chevron" :class="{ open: spaceMenuOpen }" aria-hidden="true" />
          </button>

          <div v-if="spaceMenuOpen" class="popover space-pop" role="listbox" :aria-label="t('数据空间')">
            <div class="space-list">
              <button
                v-for="space in spaces"
                :key="space.id"
                type="button"
                class="space-item"
                :class="{ active: space.active }"
                role="option"
                :aria-selected="space.active"
                :disabled="busy || space.active"
                @click="pickSpace(space.id)"
              >
                <span class="space-item-name">{{ t(space.name) }}</span>
                <span v-if="!space.initialized" class="space-item-meta">{{ t('未设置密码') }}</span>
                <Check v-if="space.active" class="glyph" aria-hidden="true" />
              </button>
            </div>
            <button
              type="button"
              class="space-add tip"
              :aria-label="t('新建空间')"
              :data-tip="t('新建空间')"
              :disabled="busy"
              @click="pickNewSpace"
            >
              <Plus class="glyph" aria-hidden="true" />
            </button>
          </div>
        </div>

        <div class="menu-switch">
          <button
            type="button"
            class="icon-trigger"
            :aria-expanded="langMenuOpen"
            aria-haspopup="listbox"
            :aria-label="t('切换语言')"
            @click="toggleMenu('lang')"
          >
            <Languages class="glyph" aria-hidden="true" />
          </button>

          <div v-if="langMenuOpen" class="popover lang-pop" role="listbox" :aria-label="t('语言')">
            <button
              v-for="option in languageOptions"
              :key="option.id"
              type="button"
              class="menu-item"
              :class="{ active: language === option.id }"
              role="option"
              :aria-selected="language === option.id"
              @click="chooseLanguage(option.id)"
            >
              <span class="menu-item-label">{{ option.label }}</span>
              <Check v-if="language === option.id" class="glyph" aria-hidden="true" />
            </button>
          </div>
        </div>

        <div class="menu-switch">
          <button
            type="button"
            class="icon-trigger"
            :aria-expanded="themeMenuOpen"
            aria-haspopup="listbox"
            :aria-label="t('切换主题与皮肤')"
            @click="toggleMenu('theme')"
          >
            <Palette class="glyph" aria-hidden="true" />
          </button>

          <div v-if="themeMenuOpen" class="popover theme-pop" role="listbox" :aria-label="t('主题与皮肤')">
            <button
              v-for="option in themeOptions"
              :key="option.id"
              type="button"
              class="menu-item"
              :class="{ active: activeTheme === option.id }"
              role="option"
              :aria-selected="activeTheme === option.id"
              @click="chooseTheme(option.id)"
            >
              <component :is="option.icon" class="glyph" aria-hidden="true" />
              <span class="menu-item-label">{{ option.label }}</span>
              <Check v-if="activeTheme === option.id" class="glyph" aria-hidden="true" />
            </button>
          </div>
        </div>

        <UpdateIndicator
          :show="updateAvailable"
          :downloading="updateDownloading"
          :version="updateVersion"
          :progress="updateProgress"
          @download="emit('downloadUpdate')"
        />

        <WindowControls floating />
      </div>

      <div v-if="menu !== null" class="menu-backdrop" @click="closeMenus" />
    </header>

    <main class="lock-shell">
      <section
        class="auth-panel"
        :class="{ shake }"
        :aria-busy="busy"
        :aria-label="createMode ? t('创建密码') : t('输入密码解锁')"
      >
        <header class="brand">
          <BrandMark :size="56" />
          <span class="brand-name">{{ appName() }}</span>
        </header>

        <div class="field" :class="{ invalid: error !== null }">
          <input
            ref="firstField"
            v-model="password"
            class="input"
            :type="reveal ? 'text' : 'password'"
            :placeholder="createMode ? t('设置密码（至少 10 位）') : t('密码')"
            :aria-label="t('密码')"
            autocomplete="off"
            spellcheck="false"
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
          <button
            type="button"
            class="submit tip"
            :disabled="!canSubmit"
            :aria-label="submitLabel"
            :data-tip="submitLabel"
            @click="submit"
          >
            <LoaderCircle v-if="busy" class="glyph spin" aria-hidden="true" />
            <ArrowRight v-else class="glyph" aria-hidden="true" />
          </button>
        </div>

        <template v-if="createMode">
          <div class="field">
            <input
              v-model="confirmation"
              class="input"
              :type="reveal ? 'text' : 'password'"
              :placeholder="t('再次输入')"
              :aria-label="t('确认密码')"
              autocomplete="off"
              spellcheck="false"
              :disabled="busy"
            />
          </div>

          <div class="field">
            <input
              v-model="hint"
              class="input hint-text"
              type="text"
              maxlength="120"
              :placeholder="t('密码提示词（必填，遗忘时可查看）')"
              :aria-label="t('密码提示词')"
              autocomplete="off"
              spellcheck="false"
              :disabled="busy"
            />
          </div>

          <div class="field compact" :class="{ invalid: nicknameError !== '' }">
            <UserRound class="field-icon glyph" aria-hidden="true" />
            <input
              v-model="nickname"
              class="input plain"
              type="text"
              maxlength="32"
              autocomplete="off"
              spellcheck="false"
              :placeholder="t('昵称（可选）')"
              :aria-label="t('昵称（可选）')"
              :disabled="busy"
            />
          </div>
          <p v-if="nicknameError" class="hint danger">
            <TriangleAlert class="glyph" aria-hidden="true" />
            {{ nicknameError }}
          </p>

          <div
            class="field compact path-field"
            :class="{ invalid: chatDirError !== '' || sameDirError !== '' }"
          >
            <input
              id="lock-chat-dir"
              :value="chatDir"
              class="input plain path"
              type="text"
              autocomplete="off"
              spellcheck="false"
              :placeholder="defaultsLoading ? t('正在读取默认目录…') : t('聊天数据目录')"
              :aria-label="t('聊天数据目录')"
              :disabled="busy"
              @input="onChatDirInput"
            />
            <button
              type="button"
              class="browse tip"
              :aria-label="t('选择聊天数据目录')"
              :data-tip="t('选择目录')"
              :disabled="busy || picking !== null"
              @click="browseDir('chat')"
            >
              <LoaderCircle v-if="picking === 'chat'" class="glyph spin" aria-hidden="true" />
              <FolderOpen v-else class="glyph" aria-hidden="true" />
            </button>
          </div>
          <p v-if="chatDirError" class="hint danger">
            <TriangleAlert class="glyph" aria-hidden="true" />
            {{ chatDirError }}
          </p>

          <div
            class="field compact path-field"
            :class="{ invalid: filesDirError !== '' || sameDirError !== '' }"
          >
            <input
              id="lock-files-dir"
              :value="filesDir"
              class="input plain path"
              type="text"
              autocomplete="off"
              spellcheck="false"
              :placeholder="t('文件数据目录')"
              :aria-label="t('文件数据目录')"
              :disabled="busy"
              @input="onFilesDirInput"
            />
            <button
              type="button"
              class="browse tip"
              :aria-label="t('选择文件数据目录')"
              :data-tip="t('选择目录')"
              :disabled="busy || picking !== null"
              @click="browseDir('files')"
            >
              <LoaderCircle v-if="picking === 'files'" class="glyph spin" aria-hidden="true" />
              <FolderOpen v-else class="glyph" aria-hidden="true" />
            </button>
          </div>
          <p v-if="filesDirError || sameDirError" class="hint danger">
            <TriangleAlert class="glyph" aria-hidden="true" />
            {{ filesDirError || sameDirError }}
          </p>
          <p v-else-if="defaultsFailed && chatDir === ''" class="hint">
            {{ t('未能读取默认目录，可手动填写绝对路径') }}
          </p>

          <div class="strength" role="img" :aria-label="t('密码强度 {score}/4', { score })">
            <span
              v-for="segment in segments"
              :key="segment"
              class="seg"
              :class="{ on: segment < score, weak: score === 1, mid: score === 2, strong: score >= 3 }"
            />
          </div>
          <p v-if="password !== '' && !passwordValid" class="hint">
            {{ t('密码至少 10 个字符且强度需达到「强」') }}
          </p>
        </template>

        <template v-else>
          <div class="hint-row">
            <button
              type="button"
              class="icon-action tip"
              :aria-label="t('查看密码提示词')"
              :aria-expanded="hintOpen"
              :data-tip="t('查看密码提示词')"
              @click="hintOpen = !hintOpen"
            >
              <CircleHelp class="glyph" aria-hidden="true" />
            </button>
            <div v-if="hintOpen" class="hint-reveal" role="status">
              <p class="hint-reveal-text">
                {{ vault.passwordHint ? vault.passwordHint : t('该空间未设置密码提示词') }}
              </p>
            </div>
          </div>
        </template>

        <p v-if="mismatch" class="hint danger">
          <TriangleAlert class="glyph" aria-hidden="true" />
          {{ t('两次输入不一致') }}
        </p>
        <p v-else-if="error" class="hint danger">
          <TriangleAlert class="glyph" aria-hidden="true" />
          {{ createMode ? t(error.message) : t('密码错误') }}
        </p>
      </section>
    </main>
  </div>
</template>

<style scoped>
.lock {
  --lock-fg: #eef8fa;
  --lock-muted: rgba(214, 234, 240, 0.64);
  --lock-border: rgba(186, 232, 244, 0.16);
  --lock-border-strong: rgba(186, 232, 244, 0.3);
  --lock-control: rgba(255, 255, 255, 0.07);
  --lock-control-hover: rgba(255, 255, 255, 0.13);
  --lock-accent: #63e0f4;
  --lock-accent-strong: #27a9c6;
  --lock-on-accent: #03151b;
  --lock-danger: #ff8f8f;
  --lock-danger-soft: rgba(255, 120, 120, 0.16);
  --lock-warning: #f6c85f;
  --lock-success: #6fe3b0;

  position: fixed;
  inset: 0;
  z-index: var(--z-overlay);
  display: flex;
  flex-direction: column;
  overflow: hidden;
  background: #04090c;
  color: var(--lock-fg);
  -webkit-app-region: drag;
  app-region: drag;
  --wails-draggable: drag;
}

.lock :focus-visible {
  outline: 2px solid var(--lock-accent);
  outline-offset: 2px;
}

.lock-topbar {
  position: relative;
  z-index: 3;
  display: flex;
  align-items: center;
  justify-content: flex-end;
  height: 48px;
  padding: 8px 14px 0 20px;
  flex: 0 0 auto;
}

.top-actions {
  display: flex;
  align-items: center;
  gap: 8px;
  -webkit-app-region: no-drag;
  app-region: no-drag;
  --wails-draggable: no-drag;
}

.menu-switch {
  position: relative;
  z-index: 2;
  -webkit-app-region: no-drag;
  app-region: no-drag;
  --wails-draggable: no-drag;
}

.menu-backdrop {
  position: fixed;
  inset: 0;
  z-index: 1;
  -webkit-app-region: no-drag;
  app-region: no-drag;
  --wails-draggable: no-drag;
}

.space-trigger {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  height: 34px;
  max-width: 210px;
  padding: 0 10px;
  border-radius: 10px;
  background: rgba(8, 16, 22, 0.55);
  border: 1px solid var(--lock-border);
  color: var(--lock-fg);
  font-size: 13px;
  font-weight: 600;
  backdrop-filter: blur(16px) saturate(120%);
  transition: color var(--dur-fast) var(--ease-out), border-color var(--dur-fast) var(--ease-out),
    background var(--dur-fast) var(--ease-out);
}

.space-trigger:hover:not(:disabled) {
  background: rgba(255, 255, 255, 0.12);
  border-color: var(--lock-border-strong);
  color: #ffffff;
}

.space-trigger:disabled {
  opacity: 0.55;
  cursor: not-allowed;
}

.space-trigger-name {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.icon-trigger {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 34px;
  height: 34px;
  border-radius: 10px;
  background: rgba(8, 16, 22, 0.55);
  border: 1px solid var(--lock-border);
  color: rgba(232, 246, 250, 0.82);
  backdrop-filter: blur(16px) saturate(120%);
  transition: color var(--dur-fast) var(--ease-out), border-color var(--dur-fast) var(--ease-out),
    background var(--dur-fast) var(--ease-out);
}

.icon-trigger:hover {
  background: rgba(255, 255, 255, 0.12);
  border-color: var(--lock-border-strong);
  color: #ffffff;
}

.chevron {
  transition: transform var(--dur-fast) var(--ease-out);
}

.chevron.open {
  transform: rotate(180deg);
}

.popover {
  position: absolute;
  top: calc(100% + 8px);
  right: 0;
  z-index: 3;
  padding: 6px;
  border-radius: 12px;
  background: rgba(9, 17, 23, 0.92);
  border: 1px solid var(--lock-border);
  box-shadow: 0 18px 44px rgba(0, 0, 0, 0.5), inset 0 1px 0 rgba(255, 255, 255, 0.06);
  backdrop-filter: blur(22px) saturate(130%);
  text-align: left;
  -webkit-app-region: no-drag;
  app-region: no-drag;
  --wails-draggable: no-drag;
}

.space-pop {
  width: 260px;
}

.lang-pop {
  width: 148px;
}

.theme-pop {
  width: 196px;
}

.space-list {
  display: flex;
  flex-direction: column;
  gap: 2px;
  max-height: 232px;
  overflow-y: auto;
}

.space-item,
.menu-item {
  display: flex;
  align-items: center;
  gap: 8px;
  width: 100%;
  padding: 9px 10px;
  border-radius: 8px;
  color: var(--lock-fg);
  font-size: 13px;
  text-align: left;
  transition: background var(--dur-fast) var(--ease-out);
}

.space-item:hover:not(:disabled),
.menu-item:hover {
  background: var(--lock-control-hover);
}

.space-item:disabled {
  cursor: default;
}

.space-item.active,
.menu-item.active {
  background: rgba(99, 224, 244, 0.14);
}

.space-item-name {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-weight: 600;
}

.space-item-meta {
  color: var(--lock-muted);
  font-size: 12px;
  white-space: nowrap;
}

.menu-item-label {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.menu-item .glyph,
.space-item .glyph {
  flex: 0 0 auto;
  color: var(--lock-muted);
}

.menu-item.active .glyph,
.space-item.active .glyph {
  color: var(--lock-accent);
}

.space-add {
  position: relative;
  display: flex;
  align-items: center;
  justify-content: center;
  width: 100%;
  height: 34px;
  margin-top: 6px;
  border-radius: 8px;
  border: 1px dashed rgba(186, 232, 244, 0.24);
  color: var(--lock-muted);
  transition: color var(--dur-fast) var(--ease-out), background var(--dur-fast) var(--ease-out);
}

.space-add:hover:not(:disabled) {
  background: var(--lock-control-hover);
  color: var(--lock-fg);
}

.space-add:disabled {
  opacity: 0.55;
  cursor: not-allowed;
}

.space-add.tip::after {
  top: auto;
  bottom: calc(100% + 6px);
}

.lock-shell {
  position: relative;
  z-index: 2;
  display: flex;
  align-items: center;
  justify-content: center;
  flex: 1;
  padding: 16px 20px 36px;
  min-height: 0;
  overflow-y: auto;
  scrollbar-width: none;
  -ms-overflow-style: none;
}

.lock-shell::-webkit-scrollbar {
  display: none;
  width: 0;
  height: 0;
}

.auth-panel {
  display: flex;
  flex-direction: column;
  align-items: stretch;
  gap: 10px;
  width: min(392px, 92vw);
  max-height: calc(100vh - 88px);
  overflow-y: auto;
  scrollbar-width: none;
  -ms-overflow-style: none;
  overscroll-behavior: contain;
  margin: auto;
  padding: 26px 24px 22px;
  border-radius: 18px;
  background: linear-gradient(180deg, rgba(12, 22, 29, 0.7) 0%, rgba(6, 12, 17, 0.78) 100%);
  border: 1px solid var(--lock-border);
  box-shadow: 0 28px 70px rgba(0, 0, 0, 0.5), inset 0 1px 0 rgba(255, 255, 255, 0.08),
    inset 0 0 0 1px rgba(255, 255, 255, 0.03);
  backdrop-filter: blur(24px) saturate(125%);
  --wails-draggable: no-drag;
}

.auth-panel::-webkit-scrollbar {
  display: none;
  width: 0;
  height: 0;
}

.auth-panel.shake {
  animation: shake-x var(--dur-shake) var(--ease-in-out) 2;
}

.brand {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 10px;
  margin-bottom: 6px;
}

.brand-name {
  color: #f2fbfd;
  font-size: 20px;
  font-weight: 700;
  letter-spacing: 3px;
  text-indent: 3px;
  text-shadow: 0 2px 18px rgba(99, 224, 244, 0.24);
}

.field {
  display: flex;
  align-items: center;
  width: 100%;
  height: 44px;
  padding-right: 4px;
  border-radius: 12px;
  background: var(--lock-control);
  border: 1px solid rgba(186, 232, 244, 0.16);
  box-shadow: inset 0 1px 0 rgba(255, 255, 255, 0.05);
  transition: border-color var(--dur-fast) var(--ease-out), box-shadow var(--dur-fast) var(--ease-out);
}

.field:focus-within {
  border-color: rgba(99, 224, 244, 0.72);
  box-shadow: 0 0 0 3px rgba(99, 224, 244, 0.14), inset 0 1px 0 rgba(255, 255, 255, 0.05);
}

.field.invalid {
  border-color: var(--lock-danger);
  box-shadow: 0 0 0 3px var(--lock-danger-soft);
}

.field.compact {
  height: 38px;
}

.field-icon {
  flex: 0 0 auto;
  margin-left: 12px;
  color: var(--lock-muted);
}

.input {
  flex: 1;
  min-width: 0;
  height: 100%;
  padding: 0 12px;
  color: var(--lock-fg);
  font-size: 14px;
  letter-spacing: 1.4px;
}

.input.plain {
  font-size: 13px;
  letter-spacing: 0;
}

.input.path {
  font-size: 12.5px;
  font-family: var(--font-mono, ui-monospace, SFMono-Regular, Menlo, Consolas, monospace);
}

.input::placeholder {
  color: rgba(210, 232, 238, 0.5);
  letter-spacing: 0;
}

.input:disabled {
  opacity: 0.6;
}

.hint-text {
  letter-spacing: 0;
}

.eye,
.browse {
  position: relative;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  flex: 0 0 auto;
  width: 34px;
  height: 34px;
  border-radius: 10px;
  color: var(--lock-muted);
  transition: color var(--dur-fast) var(--ease-out), background var(--dur-fast) var(--ease-out);
}

.eye:hover:not(:disabled),
.browse:hover:not(:disabled) {
  background: var(--lock-control-hover);
  color: var(--lock-fg);
}

.browse:disabled {
  opacity: 0.5;
  cursor: not-allowed;
}

.glyph {
  width: 16px;
  height: 16px;
  stroke-width: var(--icon-stroke);
}

.hint-row {
  display: flex;
  align-items: flex-start;
  justify-content: center;
  gap: 8px;
}

.icon-action {
  position: relative;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  flex: 0 0 auto;
  width: 34px;
  height: 34px;
  border-radius: 999px;
  color: var(--lock-muted);
  transition: color var(--dur-fast) var(--ease-out), background var(--dur-fast) var(--ease-out);
}

.icon-action:hover {
  background: var(--lock-control-hover);
  color: var(--lock-fg);
}

.hint-reveal {
  flex: 1 1 0;
  min-width: 0;
  padding: 8px 12px;
  border-radius: 10px;
  background: var(--lock-control);
  border: 1px solid rgba(186, 232, 244, 0.14);
}

.hint-reveal-text {
  margin: 0;
  color: var(--lock-fg);
  font-size: 13px;
  line-height: 1.5;
  word-break: break-word;
}

.strength {
  display: flex;
  gap: 5px;
  width: 100%;
}

.seg {
  flex: 1;
  height: 4px;
  border-radius: 999px;
  background: rgba(186, 232, 244, 0.18);
}

.seg.on.weak {
  background: var(--lock-danger);
}

.seg.on.mid {
  background: var(--lock-warning);
}

.seg.on.strong {
  background: var(--lock-success);
}

.hint {
  display: flex;
  align-items: flex-start;
  gap: 5px;
  min-height: 16px;
  color: var(--lock-muted);
  font-size: 13px;
  line-height: 1.45;
  word-break: break-word;
}

.hint .glyph {
  flex: 0 0 auto;
  margin-top: 2px;
}

.hint.danger {
  color: var(--lock-danger);
}

.submit {
  position: relative;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 36px;
  height: 36px;
  margin: 0 2px 0 2px;
  flex: 0 0 auto;
  border-radius: 999px;
  background: linear-gradient(135deg, #8cefff 0%, var(--lock-accent-strong) 100%);
  color: var(--lock-on-accent);
  box-shadow: 0 12px 28px rgba(34, 170, 200, 0.32), inset 0 1px 0 rgba(255, 255, 255, 0.45);
  transition: opacity var(--dur-fast) var(--ease-out), transform var(--dur-fast) var(--ease-out),
    box-shadow var(--dur-fast) var(--ease-out);
}

.submit:hover:not(:disabled) {
  transform: translateY(-1px);
  box-shadow: 0 16px 34px rgba(34, 170, 200, 0.4), inset 0 1px 0 rgba(255, 255, 255, 0.45);
}

.submit:disabled {
  opacity: 0.4;
  cursor: not-allowed;
  box-shadow: none;
}

.submit .glyph {
  width: 19px;
  height: 19px;
  stroke-width: 2.2;
}

.submit.tip::after,
.icon-action.tip::after {
  top: auto;
  bottom: calc(100% + 8px);
}

.lock :deep(.window-controls.floating) {
  background: rgba(8, 16, 22, 0.55);
  border-color: var(--lock-border);
  box-shadow: none;
  backdrop-filter: blur(16px) saturate(120%);
}

.lock :deep(.window-controls .icon-btn) {
  color: rgba(232, 246, 250, 0.8);
}

.lock :deep(.window-controls .icon-btn:hover:not(:disabled)) {
  background: rgba(255, 255, 255, 0.12);
  color: #ffffff;
}

.lock :deep(.update-wrap .icon-btn) {
  color: var(--lock-accent);
}

@keyframes shake-x {
  0%,
  100% {
    transform: translateX(0);
  }
  25% {
    transform: translateX(-4px);
  }
  75% {
    transform: translateX(4px);
  }
}

@media (prefers-reduced-motion: reduce) {
  .auth-panel.shake {
    animation: none;
  }
}
</style>
