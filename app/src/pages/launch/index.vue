<script setup lang="ts">
import { computed, ref } from 'vue';
import { onLoad } from '@dcloudio/uni-app';
import '@/styles/index.css';
import { t } from '@/i18n';
import { useSettingsStore, useToastStore, useVaultStore } from '@/stores';
import ActionSheet from '@/components/ui/ActionSheet.vue';
import BrandMark from '@/components/ui/BrandMark.vue';
import ToastHost from '@/components/ui/ToastHost.vue';
import UiIcon from '@/components/ui/UiIcon.vue';
import { useBackPress } from '@/components/ui/useBackPress';
import { uiLabel } from '@/components/ui/labels';
import SpaceSheet from '@/components/SpaceSheet.vue';
import BackupPanel from '@/components/BackupPanel.vue';
import ChangePasswordSheet from '@/components/ChangePasswordSheet.vue';

const vault = useVaultStore();
const settings = useSettingsStore();
const toast = useToastStore();

/** 移动端随机背景：/static/bg/m1..m5.webp，每次进入页面重新抽取。 */
const LAUNCH_BG_COUNT = 5;
function pickBackground(): string {
  return `/static/bg/m${1 + Math.floor(Math.random() * LAUNCH_BG_COUNT)}.webp`;
}
const bgUrl = ref(pickBackground());

const password = ref('');
const confirmPassword = ref('');
const hint = ref('');
const nickname = ref('');
const unlockPassword = ref('');
const showPassword = ref(false);
const showUnlock = ref(false);
const hintRevealed = ref(false);
const setupBusy = ref(false);
const unlockBusy = ref(false);
const langBusy = ref(false);
const error = ref('');

const spaceSheet = ref(false);
const backupVisible = ref(false);
const backupTab = ref<'export' | 'import'>('import');
const changePwVisible = ref(false);
const autoLockSheet = ref(false);

const uninitialized = computed(() => vault.state === 'uninitialized');
const locked = computed(() => vault.state === 'locked' || vault.state === 'error' || vault.softLocked);
const unlocked = computed(() => vault.state === 'unlocked' && !vault.softLocked);
const unlocking = computed(() => vault.unlocking || unlockBusy.value);
const hintLength = computed(() => hint.value.length);

const autoLockActions = computed(() =>
  ([1, 5, 10, 30] as const).map((n) => ({
    key: String(n),
    label: `${t('launch.minutes', { n })}${n === vault.autoLockMinutes ? ` · ${uiLabel('当前', 'Current')}` : ''}`,
    icon: n === vault.autoLockMinutes ? 'check' : 'clock',
  })),
);

onLoad(async () => {
  bgUrl.value = pickBackground();
  try {
    await vault.init();
    await vault.setup();
    if (!nickname.value.trim()) {
      nickname.value = vault.setupDefaults.nickname || '';
    }
    // 锁屏态也可读取并持久化界面语言，保证右上角语言切换与全局一致。
    await settings.load().catch(() => undefined);
  } catch {
    // 状态由卡片展示
  }
});

useBackPress(() => {
  if (autoLockSheet.value) {
    autoLockSheet.value = false;
    return true;
  }
  if (spaceSheet.value) {
    spaceSheet.value = false;
    return true;
  }
  if (backupVisible.value) {
    backupVisible.value = false;
    return true;
  }
  if (changePwVisible.value) {
    changePwVisible.value = false;
    return true;
  }
  // 锁屏/启动页不因侧滑直接退出 App。
  return true;
});

function clearError(): void {
  error.value = '';
}

function enterApp(): void {
  uni.reLaunch({ url: '/pages/chat/index' });
}

async function submitSetup(): Promise<void> {
  if (setupBusy.value) return;
  clearError();
  if (!password.value) {
    error.value = uiLabel('请设置保险库密码', 'Enter a vault password');
    return;
  }
  if (password.value !== confirmPassword.value) {
    error.value = uiLabel('两次输入的密码不一致', 'Passwords do not match');
    return;
  }
  const hintText = hint.value.trim();
  if (!hintText) {
    error.value = t('launch.needHint');
    return;
  }
  if (hintText.length > 120) {
    error.value = uiLabel('密码提示词最多 120 字符', 'Hint must be at most 120 characters');
    return;
  }
  if (nickname.value.trim().length > 32) {
    error.value = uiLabel('昵称最多 32 字符', 'Nickname must be at most 32 characters');
    return;
  }
  setupBusy.value = true;
  try {
    const st = await vault.create(password.value, hintText, { nickname: nickname.value.trim() });
    if (st.state === 'unlocked') {
      await settings.load().catch(() => undefined);
      toast.success(uiLabel('保险库已创建', 'Vault created'));
      password.value = '';
      confirmPassword.value = '';
      hint.value = '';
      enterApp();
    } else {
      error.value = uiLabel('创建后未能解锁，请重试', 'Vault created but not unlocked; please retry');
    }
  } catch (err) {
    const e = err as { code?: string; message?: string };
    error.value = e.message ?? t('error.INTERNAL');
    toast.pushError({ code: e.code ?? 'INTERNAL', message: error.value });
  } finally {
    setupBusy.value = false;
  }
}

async function submitUnlock(): Promise<void> {
  if (unlocking.value) return;
  clearError();
  if (!unlockPassword.value) {
    error.value = uiLabel('请输入密码', 'Enter your password');
    return;
  }
  unlockBusy.value = true;
  try {
    const st = await vault.unlock(unlockPassword.value);
    if (st.state === 'unlocked') {
      await settings.load().catch(() => undefined);
      toast.success(uiLabel('已解锁', 'Unlocked'));
      unlockPassword.value = '';
      hintRevealed.value = false;
      enterApp();
    }
  } catch (err) {
    const e = err as { code?: string; message?: string };
    error.value = e.message ?? t('launch.wrongPassword');
    toast.pushError({ code: e.code ?? 'INTERNAL', message: error.value });
  } finally {
    unlockBusy.value = false;
  }
}

async function lockNow(): Promise<void> {
  try {
    await vault.lock();
    toast.info(uiLabel('已锁定保险库', 'Vault locked'));
    unlockPassword.value = '';
    hintRevealed.value = false;
  } catch (err) {
    const e = err as { code?: string; message?: string };
    toast.pushError({ code: e.code ?? 'INTERNAL', message: e.message ?? t('error.INTERNAL') });
  }
}

function openBackup(tab: 'export' | 'import'): void {
  backupTab.value = tab;
  backupVisible.value = !backupVisible.value;
}

async function onAutoLockSelect(key: string): Promise<void> {
  autoLockSheet.value = false;
  const minutes = Number(key);
  if (![1, 5, 10, 30].includes(minutes)) return;
  try {
    await vault.setAutoLock(minutes as 1 | 5 | 10 | 30);
    toast.success(uiLabel(`自动锁定已设为 ${minutes} 分钟`, `Auto-lock set to ${minutes} min`));
  } catch (err) {
    const e = err as { code?: string; message?: string };
    toast.pushError({ code: e.code ?? 'INTERNAL', message: e.message ?? t('error.INTERNAL') });
  }
}

function toggleShowPassword(): void {
  showPassword.value = !showPassword.value;
}

function toggleShowUnlock(): void {
  showUnlock.value = !showUnlock.value;
}

function toggleHint(): void {
  hintRevealed.value = !hintRevealed.value;
}

/** 复用 settings store 的语言切换逻辑：右上角图标点击即在中/英间切换并持久化。 */
async function toggleLanguage(): Promise<void> {
  if (langBusy.value) return;
  langBusy.value = true;
  try {
    await settings.setLanguage(settings.language === 'en' ? 'zh-CN' : 'en');
  } catch (err) {
    const e = err as { code?: string; message?: string };
    toast.pushError({ code: e.code ?? 'INTERNAL', message: e.message ?? t('error.INTERNAL') });
  } finally {
    langBusy.value = false;
  }
}

/** 空间切换/新建后清理敏感输入与上一空间的错误、提示词展开状态。 */
function onSpaceChanged(): void {
  error.value = '';
  unlockPassword.value = '';
  hintRevealed.value = false;
  password.value = '';
  confirmPassword.value = '';
  hint.value = '';
}
</script>

<template>
  <view class="page launch-page">
    <image class="launch-bg" :src="bgUrl" mode="aspectFill" />
    <view class="launch-scrim" />

    <view class="launch-topbar">
      <view
        class="launch-topbar__btn"
        :class="{ 'launch-topbar__btn--busy': langBusy }"
        role="button"
        :aria-label="t('launch.language')"
        @tap="toggleLanguage"
      >
        <view v-if="langBusy" class="spinner spinner--sm" />
        <UiIcon v-else name="link" :size="20" />
      </view>
      <view
        class="launch-topbar__btn"
        role="button"
        :aria-label="t('launch.spaces')"
        @tap="spaceSheet = true"
      >
        <UiIcon name="folder" :size="20" />
      </view>
    </view>

    <scroll-view scroll-y class="launch-scroll">
      <view class="launch-inner">
        <view class="launch-hero">
          <BrandMark size="lg" center :subtitle="false" />
        </view>

        <!-- first-time vault setup -->
        <view v-if="uninitialized" class="launch-card">
          <view class="launch-form">
            <view class="launch-input">
              <UiIcon name="key" :size="18" class="launch-input__icon" />
              <input
                v-model="password"
                class="input-el"
                :type="showPassword ? 'text' : 'password'"
                :placeholder="t('launch.password')"
                :maxlength="128"
              />
              <view
                class="icon-btn icon-btn--plain"
                role="button"
                :aria-label="showPassword ? t('launch.hidePassword') : t('launch.showPassword')"
                @tap="toggleShowPassword"
              >
                <UiIcon :name="showPassword ? 'eye-off' : 'eye'" :size="18" />
              </view>
            </view>
            <view class="launch-input">
              <UiIcon name="shield" :size="18" class="launch-input__icon" />
              <input
                v-model="confirmPassword"
                class="input-el"
                :type="showPassword ? 'text' : 'password'"
                :placeholder="t('launch.confirmPassword')"
                :maxlength="128"
              />
            </view>
            <view class="launch-input">
              <UiIcon name="info" :size="18" class="launch-input__icon" />
              <input
                v-model="hint"
                class="input-el"
                type="text"
                :placeholder="t('launch.hintPlaceholder')"
                :maxlength="120"
              />
              <text class="launch-counter">{{ hintLength }}/120</text>
            </view>
            <view class="launch-input">
              <UiIcon name="user" :size="18" class="launch-input__icon" />
              <input
                v-model="nickname"
                class="input-el"
                type="text"
                :maxlength="32"
                :placeholder="t('launch.setNickname')"
              />
            </view>
          </view>

          <view v-if="error" class="launch-notice">
            <UiIcon name="alert" :size="16" />
            <text class="launch-notice__text">{{ error }}</text>
          </view>

          <view class="launch-setup-actions">
            <view class="launch-tool" role="button" :aria-label="t('launch.importBackup')" @tap="openBackup('import')">
              <UiIcon name="upload" :size="19" />
            </view>
            <view
              class="launch-confirm"
              :class="{ 'launch-confirm--busy': setupBusy }"
              role="button"
              :aria-label="t('launch.create')"
              @tap="submitSetup"
            >
              <view v-if="setupBusy" class="spinner spinner--sm spinner--light" />
              <UiIcon v-else name="check" :size="20" />
            </view>
          </view>
        </view>

        <!-- locked / unlock: brand, password and icon actions only -->
        <view v-else-if="locked" class="launch-card">
          <view class="launch-unlock-row">
            <view class="launch-input">
              <UiIcon name="lock" :size="18" class="launch-input__icon" />
              <input
                v-model="unlockPassword"
                class="input-el"
                :type="showUnlock ? 'text' : 'password'"
                :placeholder="t('launch.password')"
                :maxlength="128"
                confirm-type="done"
                @confirm="submitUnlock"
              />
              <view
                class="icon-btn icon-btn--plain"
                role="button"
                :aria-label="showUnlock ? t('launch.hidePassword') : t('launch.showPassword')"
                @tap="toggleShowUnlock"
              >
                <UiIcon :name="showUnlock ? 'eye-off' : 'eye'" :size="18" />
              </view>
            </view>
            <view
              class="launch-confirm"
              :class="{ 'launch-confirm--busy': unlocking, 'launch-confirm--disabled': !unlockPassword }"
              role="button"
              :aria-label="t('launch.unlock')"
              @tap="submitUnlock"
            >
              <view v-if="unlocking" class="spinner spinner--sm spinner--light" />
              <UiIcon v-else name="unlock" :size="20" />
            </view>
          </view>

          <view v-if="error && !unlocking" class="launch-notice">
            <UiIcon name="alert" :size="16" />
            <text class="launch-notice__text">{{ error }}</text>
          </view>

          <view v-if="hintRevealed" class="launch-hint-row">
            <UiIcon name="info" :size="16" />
            <text class="launch-hint-row__text">{{ vault.passwordHint || t('launch.hintEmpty') }}</text>
          </view>

          <view class="launch-tools">
            <view
              class="launch-tool"
              :class="{ 'launch-tool--active': hintRevealed }"
              role="button"
              :aria-label="hintRevealed ? t('launch.hideHint') : t('launch.hintReveal')"
              @tap="toggleHint"
            >
              <UiIcon :name="hintRevealed ? 'eye-off' : 'eye'" :size="19" />
            </view>
            <view class="launch-tool" role="button" :aria-label="t('launch.importBackup')" @tap="openBackup('import')">
              <UiIcon name="upload" :size="19" />
            </view>
            <view class="launch-tool" role="button" :aria-label="t('launch.autoLock')" @tap="autoLockSheet = true">
              <UiIcon name="clock" :size="19" />
            </view>
          </view>
        </view>

        <!-- already unlocked (e.g. returning to launch page) -->
        <view v-else-if="unlocked" class="launch-card launch-card--unlocked">
          <view class="launch-confirm launch-confirm--lg" role="button" :aria-label="t('launch.enterApp')" @tap="enterApp">
            <UiIcon name="arrow-right" :size="24" />
          </view>
          <view class="launch-tools">
            <view class="launch-tool" role="button" :aria-label="t('launch.lock')" @tap="lockNow">
              <UiIcon name="lock" :size="19" />
            </view>
            <view class="launch-tool" role="button" :aria-label="t('launch.changePassword')" @tap="changePwVisible = true">
              <UiIcon name="key" :size="19" />
            </view>
            <view class="launch-tool" role="button" :aria-label="t('launch.exportBackup')" @tap="openBackup('export')">
              <UiIcon name="download" :size="19" />
            </view>
            <view class="launch-tool" role="button" :aria-label="t('launch.autoLock')" @tap="autoLockSheet = true">
              <UiIcon name="clock" :size="19" />
            </view>
          </view>
        </view>

        <view v-else class="launch-card launch-card--busy">
          <view class="spinner spinner--sm" />
        </view>
      </view>
    </scroll-view>

    <SpaceSheet :visible="spaceSheet" @close="spaceSheet = false" @changed="onSpaceChanged" />
    <BackupPanel
      :visible="backupVisible"
      :tab="backupTab"
      @close="backupVisible = false"
      @imported="error = ''; unlockPassword = ''; hintRevealed = false"
    />
    <ChangePasswordSheet :visible="changePwVisible" @close="changePwVisible = false" />
    <ActionSheet
      :visible="autoLockSheet"
      :title="t('launch.autoLock')"
      :actions="autoLockActions"
      @select="onAutoLockSelect"
      @close="autoLockSheet = false"
    />
    <ToastHost />
  </view>
</template>
