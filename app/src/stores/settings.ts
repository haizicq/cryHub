import { defineStore } from 'pinia';
import { computed, ref } from 'vue';
import { getBridge, type Language, type ProfileSettings, type ScreenshotProtectionState, type NotificationSettings, type NotificationSoundId, type CiphertextDebugState } from '@/api';
import { locale, setLocale } from '@/i18n';

export const useSettingsStore = defineStore('settings', () => {
  const language = ref<Language>('zh-CN');
  const profile = ref<ProfileSettings>({ nickname: '', channelNicknames: {} });
  const notifications = ref<NotificationSettings>({ enabled: true, sound: 'chime' });
  const screenshot = ref<ScreenshotProtectionState>({ enabled: false, supported: false });
  const debugCiphertext = ref<CiphertextDebugState>({ enabled: false });
  const loaded = ref(false);

  const nickname = computed(() => profile.value.nickname);
  const channelNicknames = computed(() => profile.value.channelNicknames);

  async function load(): Promise<void> {
    const bridge = getBridge();
    try {
      const lang = await bridge.system.language();
      language.value = lang.language;
      setLocale(lang.language);
      profile.value = await bridge.system.profile();
      notifications.value = await bridge.system.notifications();
      screenshot.value = await bridge.system.screenshotProtection();
      debugCiphertext.value = await bridge.system.debugCiphertext();
      loaded.value = true;
    } catch {
      // 锁定或未初始化时忽略
    }
  }

  async function onLocked(): Promise<void> {
    loaded.value = false;
    profile.value = { nickname: '', channelNicknames: {} };
    debugCiphertext.value = { enabled: false };
  }

  async function setLanguage(next: Language): Promise<void> {
    const res = await getBridge().system.setLanguage(next);
    language.value = res.language;
    setLocale(res.language);
  }

  async function setProfile(nickname: string): Promise<ProfileSettings> {
    profile.value = await getBridge().system.setProfile(nickname);
    return profile.value;
  }

  async function setChannelNickname(channelId: string, nickname: string): Promise<ProfileSettings> {
    profile.value = await getBridge().system.setChannelNickname(channelId, nickname);
    return profile.value;
  }

  async function setNotificationsEnabled(enabled: boolean): Promise<void> {
    notifications.value = await getBridge().system.setNotificationsEnabled(enabled);
  }

  async function setNotificationSound(sound: NotificationSoundId): Promise<void> {
    notifications.value = await getBridge().system.setNotificationSound(sound);
  }

  async function setScreenshotProtection(enabled: boolean): Promise<ScreenshotProtectionState> {
    screenshot.value = await getBridge().system.setScreenshotProtection(enabled);
    return screenshot.value;
  }

  async function setDebugCiphertext(enabled: boolean): Promise<CiphertextDebugState> {
    debugCiphertext.value = await getBridge().system.setDebugCiphertext(enabled);
    return debugCiphertext.value;
  }

  return {
    language,
    locale,
    profile,
    notifications,
    screenshot,
    debugCiphertext,
    loaded,
    nickname,
    channelNicknames,
    load,
    onLocked,
    setLanguage,
    setProfile,
    setChannelNickname,
    setNotificationsEnabled,
    setNotificationSound,
    setScreenshotProtection,
    setDebugCiphertext,
  };
});
