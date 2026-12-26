<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue';
import { onLoad, onShow } from '@dcloudio/uni-app';
import '@/styles/index.css';
import { getBridge, type AppInfo, type Language } from '@/api';
import { t } from '@/i18n';
import {
  useChannelStore,
  useNotifyStore,
  useSettingsStore,
  useThemeStore,
  useToastStore,
  useVaultStore,
} from '@/stores';
import type { ThemeMode } from '@/stores';
import { previewNotifySound, type NotificationSoundId } from '@/utils/sound';
import AppNav from '@/components/ui/AppNav.vue';
import SegmentedTabs from '@/components/ui/SegmentedTabs.vue';
import TabBar from '@/components/ui/TabBar.vue';
import ToastHost from '@/components/ui/ToastHost.vue';
import UiIcon from '@/components/ui/UiIcon.vue';
import FailedBell from '@/components/FailedBell.vue';
import { navigateBackOr, useBackPress } from '@/components/ui/useBackPress';
import { useVaultGuard } from '@/components/ui/useVaultGuard';
import { eventChecked } from '@/components/ui/events';
import {
  avatarGradient,
  formatBytes,
  initialOf,
  uiLabel,
} from '@/components/ui/labels';
import BackupPanel from '@/components/BackupPanel.vue';
import ChangePasswordSheet from '@/components/ChangePasswordSheet.vue';
import UpdatePanel from '@/components/UpdatePanel.vue';

useVaultGuard();

const vault = useVaultStore();
const settings = useSettingsStore();
const channels = useChannelStore();
const toast = useToastStore();
const theme = useThemeStore();
const notify = useNotifyStore();

const soundOptions: Array<{ id: NotificationSoundId; zh: string; en: string }> = [
  { id: 'chime', zh: '清脆', en: 'Chime' },
  { id: 'ding', zh: '叮咚', en: 'Ding' },
  { id: 'pop', zh: '气泡', en: 'Pop' },
  { id: 'soft', zh: '柔和', en: 'Soft' },
  { id: 'marimba', zh: '木琴', en: 'Marimba' },
  { id: 'ascend', zh: '上行四音', en: 'Ascending 4 notes' },
  { id: 'bell', zh: '铃音四音', en: 'Bell arpeggio' },
  { id: 'spark', zh: '星光四音', en: 'Sparkle 4 notes' },
];

async function chooseNotifySound(sound: NotificationSoundId): Promise<void> {
  try {
    await settings.setNotificationSound(sound);
    previewNotifySound(sound);
    notify.syncKeepAlive();
  } catch (err) {
    const errObj = err as { code?: string; message?: string };
    toast.pushError({ code: errObj.code ?? 'INTERNAL', message: errObj.message ?? t('error.INTERNAL') });
  }
}

const loaded = ref(false);
const appInfo = ref<AppInfo | null>(null);
const nicknameInput = ref('');
const nicknameSaving = ref(false);
const nicknameError = ref('');
const selectedChannelId = ref('');
const channelNicknameInput = ref('');
const channelNicknameSaving = ref(false);
const changePwVisible = ref(false);
const backupVisible = ref(false);
const backupTab = ref<'export' | 'import'>('export');
const locking = ref(false);

const autoLockChoices = [1, 5, 10, 30] as const;
const autoReceiveMb = ref(2);
const autoReceiveSaving = ref(false);
const autoReceiveError = ref('');

async function loadAutoReceiveLimit(): Promise<void> {
  try {
    const res = await getBridge().system.autoReceiveLimit();
    autoReceiveMb.value = Math.max(1, Math.round(res.maxBytes / (1024 * 1024)));
  } catch {
    autoReceiveMb.value = 2;
  }
}

async function saveAutoReceiveLimit(): Promise<void> {
  if (autoReceiveSaving.value) return;
  autoReceiveError.value = '';
  const mb = Math.round(Number(autoReceiveMb.value));
  if (!Number.isFinite(mb) || mb < 1 || mb > 1024) {
    autoReceiveError.value = uiLabel('请输入 1～1024 的 MB 数值', 'Enter 1-1024 MB');
    return;
  }
  autoReceiveSaving.value = true;
  try {
    const res = await getBridge().system.setAutoReceiveLimit(mb * 1024 * 1024);
    autoReceiveMb.value = Math.max(1, Math.round(res.maxBytes / (1024 * 1024)));
  } catch (err) {
    const e = err as { message?: string };
    autoReceiveError.value = e.message ?? uiLabel('保存失败', 'Save failed');
  } finally {
    autoReceiveSaving.value = false;
  }
}
const languageItems = computed(() => [
  { key: 'zh-CN', label: t('settings.language.zh-CN') },
  { key: 'en', label: t('settings.language.en') },
]);
const themeItems = computed(() => [
  { key: 'system', label: t('settings.theme.system'), icon: 'monitor' },
  { key: 'light', label: t('settings.theme.light'), icon: 'sun' },
  { key: 'dark', label: t('settings.theme.dark'), icon: 'moon' },
  { key: 'guixu', label: t('settings.theme.guixu'), icon: 'sparkles' },
]);
const selectedChannel = computed(
  () => channels.channels.find((c) => c.id === selectedChannelId.value) ?? null,
);
const effectiveChannelNick = computed(() => {
  if (!selectedChannelId.value) return '';
  return settings.channelNicknames[selectedChannelId.value] ?? '';
});
const storage = computed(() => vault.storageSettings);
const versionText = computed(() => appInfo.value?.version ?? '0.1.0');

useBackPress(() => {
  if (backupVisible.value) {
    backupVisible.value = false;
    return true;
  }
  if (changePwVisible.value) {
    changePwVisible.value = false;
    return true;
  }
  navigateBackOr('/pages/chat/index');
  return true;
});

const queryChannelId = ref('');

onLoad(async (query?: Record<string, unknown>) => {
  const st = await vault.init().catch(() => null);
  if (!st || st.state !== 'unlocked') return;
  queryChannelId.value = String(query?.channelId ?? '').toUpperCase();
  await loadAll();
  loaded.value = true;
});

onShow(() => {
  notify.refreshAndroidState();
  if (loaded.value && vault.state === 'unlocked') void refreshQuiet();
});

onMounted(async () => {
  try {
    appInfo.value = await getBridge().app.info();
  } catch {
    // ignore
  }
});

watch(
  () => settings.nickname,
  (name) => {
    if (!nicknameSaving.value) nicknameInput.value = name;
  },
);

watch(selectedChannelId, () => {
  channelNicknameInput.value = effectiveChannelNick.value;
});

watch(
  () => settings.channelNicknames,
  () => {
    channelNicknameInput.value = effectiveChannelNick.value;
  },
);

async function loadAll(): Promise<void> {
  try {
    await settings.load();
  } catch {
    // ignore
  }
  nicknameInput.value = settings.nickname;
  try {
    if (channels.channels.length === 0) await channels.load();
  } catch {
    // ignore
  }
  if (!selectedChannelId.value) {
    selectedChannelId.value =
      queryChannelId.value && channels.channels.some((c) => c.id === queryChannelId.value)
        ? queryChannelId.value
        : channels.channels[0]?.id ?? '';
  }
  channelNicknameInput.value = effectiveChannelNick.value;
  try {
    await vault.loadStorageSettings();
  } catch {
    // ignore
  }
  await loadAutoReceiveLimit();
}

async function refreshQuiet(): Promise<void> {
  try {
    await settings.load();
    nicknameInput.value = settings.nickname;
    await vault.loadStorageSettings();
    await loadAutoReceiveLimit();
  } catch {
    // ignore
  }
}

async function saveNickname(): Promise<void> {
  if (nicknameSaving.value) return;
  nicknameError.value = '';
  const clean = nicknameInput.value.trim();
  if (clean.length > 32) {
    nicknameError.value = uiLabel('昵称最多 32 字符', 'Nickname must be at most 32 characters');
    return;
  }
  nicknameSaving.value = true;
  try {
    await settings.setProfile(clean);
    nicknameInput.value = settings.nickname;
    toast.success(uiLabel('昵称已保存', 'Nickname saved'));
  } catch (err) {
    const e = err as { code?: string; message?: string };
    nicknameError.value = e.message ?? t('error.INTERNAL');
    toast.pushError({ code: e.code ?? 'INTERNAL', message: nicknameError.value });
  } finally {
    nicknameSaving.value = false;
  }
}

function selectChannel(id: string): void {
  selectedChannelId.value = id;
  channelNicknameInput.value = settings.channelNicknames[id] ?? '';
}

async function saveChannelNickname(): Promise<void> {
  if (channelNicknameSaving.value || !selectedChannelId.value) return;
  channelNicknameSaving.value = true;
  try {
    await settings.setChannelNickname(selectedChannelId.value, channelNicknameInput.value.trim());
    toast.success(uiLabel('信道昵称已保存', 'Channel nickname saved'));
  } catch (err) {
    const e = err as { code?: string; message?: string };
    toast.pushError({ code: e.code ?? 'INTERNAL', message: e.message ?? t('error.INTERNAL') });
  } finally {
    channelNicknameSaving.value = false;
  }
}

async function clearChannelNickname(): Promise<void> {
  if (channelNicknameSaving.value || !selectedChannelId.value) return;
  channelNicknameSaving.value = true;
  try {
    await settings.setChannelNickname(selectedChannelId.value, '');
    channelNicknameInput.value = '';
    toast.success(uiLabel('已清除信道昵称覆盖', 'Channel nickname cleared'));
  } catch (err) {
    const e = err as { code?: string; message?: string };
    toast.pushError({ code: e.code ?? 'INTERNAL', message: e.message ?? t('error.INTERNAL') });
  } finally {
    channelNicknameSaving.value = false;
  }
}

async function changeLanguage(next: string): Promise<void> {
  if (next !== 'zh-CN' && next !== 'en') return;
  if (next === settings.language) return;
  try {
    await settings.setLanguage(next as Language);
  } catch (err) {
    const e = err as { code?: string; message?: string };
    toast.pushError({ code: e.code ?? 'INTERNAL', message: e.message ?? t('error.INTERNAL') });
  }
}

function changeTheme(next: string): void {
  if (next !== 'system' && next !== 'light' && next !== 'dark' && next !== 'guixu') return;
  theme.setMode(next as ThemeMode);
}

async function setAutoLock(minutes: number): Promise<void> {
  try {
    await vault.setAutoLock(minutes as 1 | 5 | 10 | 30);
    toast.success(uiLabel(`自动锁定已设为 ${minutes} 分钟`, `Auto-lock set to ${minutes} min`));
  } catch (err) {
    const e = err as { code?: string; message?: string };
    toast.pushError({ code: e.code ?? 'INTERNAL', message: e.message ?? t('error.INTERNAL') });
  }
}

async function onNotifyChange(e: Event): Promise<void> {
  const next = eventChecked(e);
  try {
    await settings.setNotificationsEnabled(next);
    notify.syncKeepAlive();
  } catch (err) {
    const errObj = err as { code?: string; message?: string };
    toast.pushError({ code: errObj.code ?? 'INTERNAL', message: errObj.message ?? t('error.INTERNAL') });
  }
}

async function onDebugChange(e: Event): Promise<void> {
  const next = eventChecked(e);
  try {
    await settings.setDebugCiphertext(next);
  } catch (err) {
    const errObj = err as { code?: string; message?: string };
    toast.pushError({ code: errObj.code ?? 'INTERNAL', message: errObj.message ?? t('error.INTERNAL') });
  }
}

function openBackup(tab: 'export' | 'import'): void {
  backupTab.value = tab;
  backupVisible.value = true;
}

async function lockAndManageSpaces(): Promise<void> {
  try {
    await vault.lock();
    uni.reLaunch({ url: '/pages/launch/index' });
  } catch (err) {
    const e = err as { code?: string; message?: string };
    toast.pushError({ code: e.code ?? 'INTERNAL', message: e.message ?? t('error.INTERNAL') });
  }
}

async function lockNow(): Promise<void> {
  if (locking.value) return;
  locking.value = true;
  try {
    await vault.lock();
    toast.success(uiLabel('已锁定并退出登录状态', 'Locked and signed out'));
    uni.reLaunch({ url: '/pages/launch/index' });
  } catch (err) {
    const e = err as { code?: string; message?: string };
    toast.pushError({ code: e.code ?? 'INTERNAL', message: e.message ?? t('error.INTERNAL') });
  } finally {
    locking.value = false;
  }
}
</script>

<template>
  <view class="page">
    <AppNav :title="t('settings.title')" :show-back="false">
      <template #right>
        <FailedBell />
      </template>
    </AppNav>

    <scroll-view scroll-y class="page-body">
      <view class="page-content pt-3" style="display: flex; flex-direction: column; gap: 10px">
        <!-- 个人资料 -->
        <view class="card settings-hero">
          <view class="avatar avatar--lg" :style="{ background: avatarGradient(nicknameInput || settings.nickname || 'self') }">
            <text>{{ initialOf(nicknameInput || settings.nickname || uiLabel('我', 'Me')) }}</text>
          </view>
          <view class="flex-1">
            <text class="card-title">{{ nicknameInput || settings.nickname || uiLabel('未设置昵称', 'No nickname') }}</text>
            <text class="card-sub block mt-1">{{ vault.spaceName }} · {{ vault.spaceId }}</text>
            <view class="flex items-center gap-2 mt-2">
              <text class="version-pill">v{{ versionText }}</text>
              <text class="tag tag--accent">{{ uiLabel('本地加密', 'Encrypted locally') }}</text>
            </view>
          </view>
        </view>

        <!-- 昵称 -->
        <view class="card">
          <view class="section-head" style="padding: 12px 14px 0">
            <text class="section-title">{{ t('settings.profile') }}</text>
          </view>
          <view class="px-4 pt-2">
            <text class="field-label">{{ t('settings.nickname') }}</text>
          </view>
          <view class="nickname-row">
            <view class="input-wrap">
              <input
                v-model="nicknameInput"
                class="input-el"
                type="text"
                :maxlength="32"
                :placeholder="uiLabel('其他成员看到的名字', 'Name shown to members')"
                @confirm="saveNickname"
              />
            </view>
            <view class="btn btn--primary btn--sm" :class="{ 'btn--loading': nicknameSaving, 'btn--disabled': !nicknameInput.trim() }" role="button" :aria-label="t('common.save')" @tap="saveNickname">
              <view v-if="nicknameSaving" class="spinner spinner--sm spinner--light" />
              <UiIcon v-else name="check" :size="15" />
              <text>{{ t('common.save') }}</text>
            </view>
          </view>
          <view v-if="nicknameError" class="px-4 pb-2">
            <text class="error-text">{{ nicknameError }}</text>
          </view>

          <template v-if="channels.sortedChannels.length > 0">
            <view class="divider" style="margin: 2px 14px 10px" />
            <view class="px-4">
              <text class="field-label">{{ t('settings.channelNickname') }}</text>
            </view>
            <view class="chip-row px-4 py-3">
              <view
                v-for="ch in channels.sortedChannels"
                :key="ch.id"
                class="chip"
                :class="{ 'chip--active': selectedChannelId === ch.id }"
                role="button"
                @tap="selectChannel(ch.id)"
              >
                <text>{{ ch.name }}</text>
              </view>
            </view>
            <view class="nickname-row" style="padding-top: 0">
              <view class="input-wrap">
                <input
                  v-model="channelNicknameInput"
                  class="input-el"
                  type="text"
                  :maxlength="32"
                  :placeholder="uiLabel('留空表示使用全局昵称', 'Empty = global nickname')"
                  @confirm="saveChannelNickname"
                />
              </view>
              <view class="icon-btn icon-btn--accent" :class="{ 'icon-btn--disabled': channelNicknameSaving || !channelNicknameInput.trim() }" role="button" :aria-label="t('common.save')" @tap="saveChannelNickname">
                <UiIcon name="check" :size="18" />
              </view>
              <view
                v-if="selectedChannel && effectiveChannelNick"
                class="icon-btn"
                role="button"
                :aria-label="uiLabel('清除', 'Clear')"
                @tap="clearChannelNickname"
              >
                <UiIcon name="close" :size="18" />
              </view>
            </view>
            <text class="sheet-note px-4" style="display: block; padding-bottom: 12px">
              {{ uiLabel('仅影响该信道，留空则用全局昵称', 'Only this channel; empty = global') }}
            </text>
          </template>
        </view>

        <!-- 外观主题 -->
        <view class="card card-pad">
          <view class="flex items-center gap-3 mb-2">
            <view class="settings-row__icon"><UiIcon name="sun" :size="17" /></view>
            <view class="flex-1">
              <text class="settings-row__title">{{ t('settings.theme') }}</text>
              <text class="block settings-row__desc">{{ t('settings.themeHint') }}</text>
            </view>
          </view>
          <SegmentedTabs
            class="segmented--grid"
            :model-value="theme.mode"
            :items="themeItems"
            @update:model-value="changeTheme"
          />
        </view>

        <!-- 语言 -->
        <view class="card card-pad">
          <view class="flex items-center gap-3 mb-2">
            <view class="settings-row__icon"><UiIcon name="link" :size="17" /></view>
            <view class="flex-1">
              <text class="settings-row__title">{{ t('settings.language') }}</text>
              <text class="block settings-row__desc">{{ uiLabel('立即切换并保存', 'Switch instantly') }}</text>
            </view>
          </view>
          <SegmentedTabs :model-value="settings.language" :items="languageItems" @update:model-value="changeLanguage" />
        </view>

        <!-- 安全与锁定 -->
        <view class="card">
          <view class="section-head" style="padding: 12px 14px 0">
            <text class="section-title">{{ uiLabel('安全与锁定', 'Security & lock') }}</text>
          </view>
          <view class="settings-group">
            <view class="settings-row">
              <view class="settings-row__icon"><UiIcon name="clock" :size="17" /></view>
              <view class="settings-row__main">
                <text class="settings-row__title">{{ t('settings.autoLock') }}</text>
                <text class="settings-row__desc">{{ uiLabel('无操作后自动锁定并清空内存缓存', 'Auto-lock after inactivity') }}</text>
              </view>
              <view class="settings-row__right">
                <view class="chip-row" style="display: flex; flex-direction: column; align-items: stretch; gap: 6px">
                  <view
                    v-for="n in autoLockChoices"
                    :key="n"
                    class="chip"
                    :class="{ 'chip--active': vault.autoLockMinutes === n }"
                    role="button"
                    @tap="setAutoLock(n)"
                  >
                    <text>{{ t('launch.minutes', { n }) }}</text>
                  </view>
                </view>
              </view>
            </view>

            <view class="settings-row">
              <view class="settings-row__icon"><UiIcon name="folder" :size="17" /></view>
              <view class="settings-row__main">
                <text class="settings-row__title">{{ uiLabel('自动接收图片/文件大小上限', 'Auto-receive size limit') }}</text>
                <text class="settings-row__desc">{{ uiLabel('范围内直接下载，超出需手点接收（默认 2 MB）', 'Auto-download within limit; larger needs tap-to-accept (default 2 MB)') }}</text>
                <text v-if="autoReceiveError" class="settings-row__desc" style="color: var(--danger)">{{ autoReceiveError }}</text>
              </view>
              <view class="settings-row__right" style="display: flex; align-items: center; gap: 4px">
                <input
                  v-model="autoReceiveMb"
                  class="dir-input"
                  type="number"
                  :disabled="autoReceiveSaving"
                  style="width: 64px; text-align: right"
                  :aria-label="uiLabel('自动接收大小上限 MB', 'Auto-receive limit MB')"
                  @blur="saveAutoReceiveLimit"
                  @confirm="saveAutoReceiveLimit"
                />
                <text class="settings-row__desc">MB</text>
              </view>
            </view>

            <view class="settings-row" @tap="changePwVisible = true">
              <view class="settings-row__icon"><UiIcon name="key" :size="17" /></view>
              <view class="settings-row__main">
                <text class="settings-row__title">{{ t('settings.changePassword') }}</text>
                <text class="settings-row__desc">{{ uiLabel('校验原密码后更新主密钥', 'Re-wrap master key after verifying old password') }}</text>
              </view>
              <view class="settings-row__right">
                <UiIcon name="chevron-right" :size="18" />
              </view>
            </view>

            <view class="settings-row">
              <view class="settings-row__icon"><UiIcon name="message" :size="17" /></view>
              <view class="settings-row__main">
                <text class="settings-row__title">{{ t('settings.notifications') }}</text>
                <text class="settings-row__desc">{{ uiLabel('新消息提示音、系统通知与未读角标', 'Sound, system notifications and unread badges') }}</text>
                <text v-if="notify.androidShell" class="settings-row__desc">
                  {{ notify.foregroundRunning ? uiLabel('后台保持连接：运行中', 'Background connection: running') : uiLabel('后台保持连接：已停止', 'Background connection: stopped') }}
                </text>
              </view>
              <view class="settings-row__right">
                <switch :checked="settings.notifications.enabled" :color="theme.colors.accent" @change="onNotifyChange" />
              </view>
            </view>

            <view v-if="settings.notifications.enabled" style="padding: 4px 16px 14px">
              <view style="display: flex; align-items: center; justify-content: space-between; margin-bottom: 8px">
                <text style="font-size: 13px; font-weight: 600; color: var(--text-secondary)">{{ uiLabel('消息提示音', 'Notification sound') }}</text>
                <text style="font-size: 12px; color: var(--text-muted)">{{ uiLabel('点击选择并试听', 'Tap to select & preview') }}</text>
              </view>
              <view style="display: flex; flex-wrap: wrap; gap: 8px">
                <view
                  v-for="opt in soundOptions"
                  :key="opt.id"
                  class="chip"
                  :class="{ 'chip--active': settings.notifications.sound === opt.id }"
                  role="button"
                  :aria-label="uiLabel(opt.zh, opt.en)"
                  @tap="chooseNotifySound(opt.id)"
                >
                  <text>{{ uiLabel(opt.zh, opt.en) }}</text>
                </view>
              </view>
            </view>

            <view v-if="notify.androidShell && !notify.permissionGranted" class="settings-row settings-row--disabled">
              <view class="settings-row__icon settings-row__icon--muted"><UiIcon name="alert" :size="17" /></view>
              <view class="settings-row__main">
                <text class="settings-row__title">{{ uiLabel('系统通知未授权', 'System notifications not granted') }}</text>
                <text class="settings-row__desc">{{ uiLabel('后台保持连接，但不显示系统通知；可在系统设置中开启', 'Background connection stays on, but system notifications are hidden; enable them in system settings') }}</text>
              </view>
            </view>

            <view class="settings-row settings-row--disabled">
              <view class="settings-row__icon settings-row__icon--muted">
                <UiIcon name="eye-off" :size="17" />
              </view>
              <view class="settings-row__main">
                <text class="settings-row__title">{{ t('settings.screenshot') }}</text>
                <text class="settings-row__desc">{{ uiLabel('当前平台不支持', 'Unavailable on this platform') }}</text>
              </view>
              <view class="settings-row__right">
                <switch :checked="settings.screenshot.enabled" disabled :color="theme.colors.accent" />
              </view>
            </view>

            <view class="settings-row">
              <view class="settings-row__icon"><UiIcon name="shield" :size="17" /></view>
              <view class="settings-row__main">
                <text class="settings-row__title">{{ t('settings.debugCiphertext') }}</text>
                <text class="settings-row__desc">{{ uiLabel('输出 Base64 密文，仅用于调试', 'Base64 ciphertext output for debugging') }}</text>
              </view>
              <view class="settings-row__right">
                <switch :checked="settings.debugCiphertext.enabled" :color="theme.colors.accent" @change="onDebugChange" />
              </view>
            </view>
          </view>
        </view>

        <!-- 存储与数据空间 -->
        <view class="card">
          <view class="section-head" style="padding: 12px 14px 0">
            <text class="section-title">{{ uiLabel('存储与数据空间', 'Storage & data spaces') }}</text>
          </view>
          <view class="settings-group">
            <view class="settings-row">
              <view class="settings-row__icon"><UiIcon name="shield" :size="17" /></view>
              <view class="settings-row__main">
                <text class="settings-row__title">{{ t('settings.spaces') }} · {{ vault.spaceName }}</text>
                <text class="settings-row__desc mono">{{ vault.spaceId }} · {{ vault.spaces.length }} {{ uiLabel('个空间', 'spaces') }}</text>
              </view>
              <view class="settings-row__right">
                <view class="btn btn--xs btn--ghost" role="button" @tap="lockAndManageSpaces">
                  <UiIcon name="lock" :size="13" />
                  <text>{{ uiLabel('锁定并管理', 'Lock to manage') }}</text>
                </view>
              </view>
            </view>

            <view v-if="storage" class="settings-row">
              <view class="settings-row__icon settings-row__icon--success">
                <UiIcon name="folder" :size="17" />
              </view>
              <view class="settings-row__main">
                <text class="settings-row__title">{{ uiLabel('加密存储位置', 'Encrypted storage') }}</text>
                <text class="settings-row__desc mono">{{ storage.chatDir }}</text>
                <text class="settings-row__desc mono">{{ storage.filesDir }}</text>
              </view>
            </view>

            <view class="settings-row" @tap="openBackup('export')">
              <view class="settings-row__icon"><UiIcon name="download" :size="17" /></view>
              <view class="settings-row__main">
                <text class="settings-row__title">{{ t('settings.backup') }}</text>
                <text class="settings-row__desc">{{ uiLabel('导出或恢复加密备份', 'Export or restore encrypted backup') }}</text>
              </view>
              <view class="settings-row__right">
                <UiIcon name="chevron-right" :size="18" />
              </view>
            </view>

            <view class="settings-row">
              <view class="settings-row__icon settings-row__icon--danger">
                <UiIcon name="log-out" :size="17" />
              </view>
              <view class="settings-row__main">
                <text class="settings-row__title">{{ t('settings.lockNow') }} / {{ uiLabel('退出登录', 'Sign out') }}</text>
                <text class="settings-row__desc">{{ uiLabel('锁定并清空内存密钥与缓存', 'Lock and wipe in-memory keys and caches') }}</text>
              </view>
              <view class="settings-row__right">
                <view class="btn btn--xs btn--danger" :class="{ 'btn--loading': locking }" role="button" :aria-label="t('settings.lockNow')" @tap="lockNow">
                  <view v-if="locking" class="spinner spinner--sm" />
                  <UiIcon v-else name="lock" :size="13" />
                  <text>{{ t('settings.lockNow') }}</text>
                </view>
              </view>
            </view>
          </view>
        </view>

        <!-- 更新与关于 -->
        <UpdatePanel />

        <view class="card about-box">
          <view class="flex items-center gap-3">
            <view class="settings-row__icon"><UiIcon name="info" :size="17" /></view>
            <view class="flex-1">
              <text class="settings-row__title">{{ t('settings.about') }} · {{ t('app.name') }}</text>
              <text class="block settings-row__desc">{{ t('settings.aboutText') }}</text>
            </view>
          </view>
          <view class="flex gap-2 wrap">
            <text class="version-pill">{{ uiLabel('版本', 'Version') }} {{ versionText }}</text>
            <text v-if="appInfo?.platform" class="version-pill">{{ uiLabel('平台', 'Platform') }} {{ appInfo.platform }}</text>
            <text v-if="appInfo?.contractVersion" class="version-pill">contract {{ appInfo.contractVersion }}</text>
          </view>
          <text class="sheet-note">
            {{ uiLabel('消息与文件仅以密文保存在本机；卸载前请先备份。', 'Stored locally as ciphertext; back up before uninstall.') }}
          </text>
        </view>

        <view style="height: 4px" />
      </view>
    </scroll-view>

    <TabBar active="settings" />

    <ChangePasswordSheet :visible="changePwVisible" @close="changePwVisible = false" />
    <BackupPanel :visible="backupVisible" :tab="backupTab" @close="backupVisible = false" />
    <ToastHost />
  </view>
</template>

<style scoped>
.page-content {
  padding: 8px 10px calc(18px + var(--safe-bottom));
}

:deep(.settings-hero) {
  padding: 10px 12px;
  gap: 10px;
}

:deep(.card) {
  border-radius: 12px;
  padding: 8px 10px;
}

:deep(.settings-group) {
  padding: 2px 10px;
}

:deep(.settings-row) {
  min-height: 44px;
  padding: 6px 0;
  gap: 9px;
}

:deep(.settings-row__icon) {
  width: 30px;
  height: 30px;
  border-radius: 9px;
}

:deep(.settings-row__title) {
  font-size: 14px;
}

:deep(.settings-row__desc) {
  font-size: 11px;
  line-height: 1.35;
}

:deep(.section-head) {
  padding: 8px 10px 0 !important;
}

:deep(.chip-row) {
  gap: 5px;
}

:deep(.chip) {
  min-height: 30px;
  padding: 0 9px;
  font-size: 12px;
  border-radius: 9px;
}

:deep(.nickname-row) {
  padding: 6px 10px 8px;
}

:deep(.sheet-note) {
  font-size: 11px;
  line-height: 1.35;
}
</style>
