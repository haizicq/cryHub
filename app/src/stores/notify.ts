/**
 * 移动端通知 / 角标 / 后台常驻协调层（契约 §2 / §3 / §4 / §5）。
 *
 * 职责：
 * - 订阅 message:new / channel:update / notify:show / vault:state；
 * - 前台非当前会话：Web 提示音 + 应用内 Toast；后台：经 bridge.system.notify → Android 原生通知；
 * - 当前可见会话不提示、不通知；静音信道/总开关关闭不提示（未读仍计数）；
 * - 解锁且通知开启时启动 Android 前台常驻服务（前台可见时），锁定/关闭时停止并清通知/角标；
 * - 桌面角标随提醒用未读（attentionUnread）50ms 防抖同步；
 * - 通知权限申请与结果事件、通知点击路由（热/冷启动）、回到前台重连中继。
 */
import { defineStore } from 'pinia';
import { computed, ref, watch } from 'vue';
import type { Message, NotifyRequest } from '@/api';
import { getBridge } from '@/api';
import {
  androidCancelNotifications,
  androidConsumeNotificationIntent,
  androidIsAppInBackground,
  androidIsForegroundServiceRunning,
  androidIsNotificationPermissionGranted,
  androidRequestNotificationPermission,
  androidSetBadge,
  androidStartForegroundService,
  androidSetNotificationSound,
  androidStopForegroundService,
  hasAndroidBridge,
  onAndroidEvent,
  parseAndroidNotificationPayload,
  type AndroidNotificationPayload,
} from '@/net/platform';
import { playNotifySound, primeNotifySoundOnGesture } from '@/utils/sound';
import {
  buildNotifyRequest,
  decideIncomingAlert,
  notifyDedupeKey,
  peerIdOfMessage,
  toastTextForMessage,
  toastTextForNotifyRequest,
} from '@/utils/notify';
import { useVaultStore } from './vault';
import { useSettingsStore } from './settings';
import { useChannelStore } from './channels';
import { useRelayStore } from './relay';
import { useToastStore } from './toast';

const BADGE_DEBOUNCE_MS = 50;
const NOTIFY_TOAST_DEDUPE_MS = 2000;

function isDocumentVisible(): boolean {
  if (typeof document !== 'undefined' && document.visibilityState === 'hidden') return false;
  // Android 壳可选扩展：即使 WebView 的 visibilitychange 未触发，也能在消息到达时准确判定后台。
  if (hasAndroidBridge() && androidIsAppInBackground()) return false;
  return true;
}

function normalizeEventPayload(payload: unknown): Record<string, unknown> | null {
  let raw: unknown = payload;
  if (typeof raw === 'string') {
    const text = raw.trim();
    if (!text || text === 'null') return null;
    try {
      raw = JSON.parse(text);
    } catch {
      return null;
    }
  }
  if (!raw || typeof raw !== 'object') return null;
  return raw as Record<string, unknown>;
}

export const useNotifyStore = defineStore('notify', () => {
  const vault = useVaultStore();
  const settings = useSettingsStore();
  const channels = useChannelStore();
  const relay = useRelayStore();
  const toast = useToastStore();

  const appVisible = ref(isDocumentVisible());
  const androidShell = ref(hasAndroidBridge());
  const permissionGranted = ref(true);
  const permissionRequested = ref(false);
  const foregroundRunning = ref(false);

  /** 聊天页当前可见且已进入具体会话（群聊 peerId=null / 单聊 peerId）。 */
  const chatVisible = ref(false);
  const visibleChannelId = ref<string | null>(null);
  const visiblePeerId = ref<string | null>(null);

  const permissionNeedsAttention = computed(() => androidShell.value && !permissionGranted.value);

  let attached = false;
  let detachFns: Array<() => void> = [];
  let watchStops: Array<() => void> = [];
  let badgeTimer: ReturnType<typeof setTimeout> | null = null;
  let lastBadge = -1;
  const recentNotifyToasts = new Map<string, number>();

  /** 可见会话判定：解锁 + 应用前台可见 + 聊天页可见且停在对应会话。 */
  function isConversationVisible(channelId: string, peerId?: string | null): boolean {
    if (!vault.unlocked || vault.softLocked) return false;
    if (!appVisible.value || !isDocumentVisible() || !chatVisible.value) return false;
    const id = (channelId ?? '').toUpperCase();
    if (!id || visibleChannelId.value !== id) return false;
    const peer = peerId ? peerId.toLowerCase() : null;
    return (visiblePeerId.value ?? null) === peer;
  }

  function setChatConversation(visible: boolean, channelId?: string | null, peerId?: string | null): void {
    const on = !!visible && !!channelId;
    chatVisible.value = on;
    visibleChannelId.value = on && channelId ? channelId.toUpperCase() : null;
    visiblePeerId.value = on ? (peerId ? peerId.toLowerCase() : null) : null;
    if (on && vault.unlocked && appVisible.value) {
      cancelNotifications();
    }
  }

  function setAppVisible(visible: boolean): void {
    appVisible.value = !!visible;
  }

  function cancelNotifications(): void {
    if (!hasAndroidBridge()) return;
    androidCancelNotifications();
  }

  function applyBadge(count: number): void {
    if (!androidShell.value) return;
    const safe = Number.isFinite(count) ? Math.max(0, Math.trunc(count)) : 0;
    if (safe === lastBadge) return;
    lastBadge = safe;
    androidSetBadge(safe);
  }

  function applyBadgeNow(): void {
    if (!androidShell.value) return;
    if (!vault.unlocked || !settings.notifications.enabled) {
      applyBadge(0);
      return;
    }
    applyBadge(channels.attentionUnread);
  }

  function scheduleBadge(): void {
    if (!androidShell.value) return;
    if (badgeTimer) clearTimeout(badgeTimer);
    badgeTimer = setTimeout(() => {
      badgeTimer = null;
      applyBadgeNow();
    }, BADGE_DEBOUNCE_MS);
  }

  function ensureForeground(): void {
    if (!androidShell.value) return;
    if (!vault.unlocked || !settings.notifications.enabled) return;
    if (foregroundRunning.value) return;
    foregroundRunning.value = androidStartForegroundService();
  }

  function stopForeground(): void {
    if (!androidShell.value) return;
    if (foregroundRunning.value || androidIsForegroundServiceRunning()) {
      androidStopForegroundService();
    }
    foregroundRunning.value = false;
  }

  function refreshAndroidState(): void {
    androidShell.value = hasAndroidBridge();
    if (!androidShell.value) {
      permissionGranted.value = true;
      foregroundRunning.value = false;
      return;
    }
    permissionGranted.value = androidIsNotificationPermissionGranted();
    foregroundRunning.value = androidIsForegroundServiceRunning();
  }

  /**
   * 同步前台常驻服务：
   * 启动条件：解锁 + 通知总开关开启 + 应用处于前台（Android 12+ 限制）；
   * 停止条件：锁定/切换空间/通知关闭。
   */
  function syncKeepAlive(): void {
    if (!androidShell.value) return;
    androidSetNotificationSound(settings.notifications.sound);
    if (!vault.unlocked || !settings.notifications.enabled) {
      stopForeground();
      cancelNotifications();
      applyBadge(0);
      return;
    }
    if (!permissionGranted.value && !permissionRequested.value) {
      permissionRequested.value = true;
      androidRequestNotificationPermission();
    }
    if (appVisible.value && isDocumentVisible()) ensureForeground();
    scheduleBadge();
  }

  function navigateToPayload(payload: AndroidNotificationPayload | null | undefined): void {
    if (!payload || !vault.unlocked) return;
    const channelId = payload.channelId;
    if (!channelId) return;
    const query: string[] = [`channelId=${encodeURIComponent(channelId)}`];
    if (payload.peerId) query.push(`peerId=${encodeURIComponent(payload.peerId)}`);
    if (payload.messageId) query.push(`messageId=${encodeURIComponent(payload.messageId)}`);
    const url = `/pages/chat/index?${query.join('&')}`;
    try {
      const g = globalThis as unknown as { uni?: { reLaunch?: (opts: { url: string }) => void } };
      if (typeof g.uni?.reLaunch === 'function') g.uni.reLaunch({ url });
    } catch {
      // 导航失败不影响消息流程
    }
  }

  function pushNavigationToast(text: string, payload: AndroidNotificationPayload): void {
    const code = `NOTIFY:${(payload.channelId ?? '').toUpperCase()}:${payload.messageId ?? ''}`;
    toast.push({ code, message: text }, 'info', 4000, () => navigateToPayload(payload));
  }

  function findChannelName(channelId: string | null | undefined): string {
    if (!channelId) return '';
    const id = channelId.toUpperCase();
    return channels.channels.find((c) => c.id.toUpperCase() === id)?.name ?? '';
  }

  function onMessageNew(message: Message): void {
    const channelId = (message.channelId ?? '').toUpperCase();
    const channel = channels.channels.find((c) => c.id.toUpperCase() === channelId) ?? null;
    const peerId = peerIdOfMessage(message);
    const visible = isConversationVisible(message.channelId, peerId);
    const mode = decideIncomingAlert({
      unlocked: vault.unlocked,
      notificationsEnabled: settings.notifications.enabled,
      muted: !!channel?.muted,
      visible,
      mine: !!message.mine,
      kind: message.kind,
      appVisible: appVisible.value && isDocumentVisible(),
    });
    if (mode === 'none') return;
    const payload: AndroidNotificationPayload = {
      channelId: message.channelId,
      peerId,
      messageId: message.id,
    };
    if (mode === 'sound-toast') {
      // 前台可见但不在该会话：Web 提示音 + 应用内 Toast，不发系统通知（避免双提示）。
      playNotifySound(settings.notifications.sound);
      const member = peerId
        ? (channels.membersByChannel[channelId] ?? []).find((m) => m.id.toLowerCase() === peerId) ?? null
        : null;
      const text = toastTextForMessage(message, channel?.name ?? '', member?.displayName ?? '');
      pushNavigationToast(text, payload);
      return;
    }
    // 后台/息屏：不播 Web 提示音，由系统通知（Android 通知渠道默认提示音/震动）提示。
    const request = buildNotifyRequest(message);
    void getBridge()
      .system.notify(request)
      .catch(() => undefined);
  }

  function onNotifyShow(request: NotifyRequest): void {
    if (!vault.unlocked || !settings.notifications.enabled) return;
    if (!appVisible.value || !isDocumentVisible()) return;
    const key = notifyDedupeKey(request);
    const now = Date.now();
    for (const [k, ts] of Array.from(recentNotifyToasts.entries())) {
      if (now - ts >= NOTIFY_TOAST_DEDUPE_MS) recentNotifyToasts.delete(k);
    }
    const prev = recentNotifyToasts.get(key);
    if (prev !== undefined && now - prev < NOTIFY_TOAST_DEDUPE_MS) return;
    recentNotifyToasts.set(key, now);
    const channelName = findChannelName(request.channelId);
    const text = toastTextForNotifyRequest(request, channelName);
    pushNavigationToast(text, {
      channelId: request.channelId,
      peerId: request.peerId ?? null,
      messageId: request.messageId,
    });
  }

  function onChannelUpdate(_channel: unknown): void {
    scheduleBadge();
    if (vault.unlocked && channels.unreadTotal === 0) cancelNotifications();
    if (
      vault.unlocked &&
      appVisible.value &&
      chatVisible.value &&
      visibleChannelId.value &&
      channels.unreadOfConversation(visibleChannelId.value, visiblePeerId.value) === 0
    ) {
      cancelNotifications();
    }
  }

  function onVaultState(state: string): void {
    if (state === 'unlocked') {
      permissionRequested.value = false;
      if (androidShell.value) {
        permissionGranted.value = androidIsNotificationPermissionGranted();
        foregroundRunning.value = androidIsForegroundServiceRunning();
      }
      syncKeepAlive();
      scheduleBadge();
      return;
    }
    permissionRequested.value = false;
    stopForeground();
    cancelNotifications();
    lastBadge = -1;
    applyBadge(0);
    recentNotifyToasts.clear();
    chatVisible.value = false;
    visibleChannelId.value = null;
    visiblePeerId.value = null;
  }

  function handleAndroidEvent(name: string, rawPayload: unknown): void {
    const payload = normalizeEventPayload(rawPayload);
    if (name === 'permission') {
      if (payload && typeof payload.granted === 'boolean') permissionGranted.value = payload.granted;
      // 拒绝时仍保持前台服务保活（Android 13+ 允许）；授权后通知可正常展示。
      syncKeepAlive();
      return;
    }
    if (name === 'foreground') {
      if (payload && typeof payload.running === 'boolean') foregroundRunning.value = payload.running;
      else foregroundRunning.value = androidIsForegroundServiceRunning();
      return;
    }
    if (name === 'notificationClick') {
      const route = parseAndroidNotificationPayload(rawPayload);
      if (route && vault.unlocked && route.channelId) {
        cancelNotifications();
        navigateToPayload(route);
      }
      // 锁定态忽略并丢弃（不缓存路由）。
    }
  }

  /** 冷启动/启动时读取一次性通知路由；锁定态读取后丢弃。 */
  function consumePendingIntent(): void {
    if (!hasAndroidBridge()) return;
    const payload = androidConsumeNotificationIntent();
    if (!payload) return;
    if (vault.unlocked && payload.channelId) {
      cancelNotifications();
      navigateToPayload(payload);
    }
  }

  function handleVisibilityChange(): void {
    const visible = isDocumentVisible();
    appVisible.value = visible;
    if (!visible) return;
    if (!vault.unlocked) return;
    // 每次回到前台会话重新检查一次权限（可能已在系统设置中授权/撤销）；不循环请求。
    if (androidShell.value) {
      permissionGranted.value = androidIsNotificationPermissionGranted();
      permissionRequested.value = false;
    }
    syncKeepAlive();
    if (!relay.connected) {
      void relay.reconnect().catch(() => undefined);
    }
    if (chatVisible.value && visibleChannelId.value) {
      // 回到前台且当前会话可见：取消系统通知，由聊天页 markLatestRead 清零。
      cancelNotifications();
    }
  }

  function attach(): void {
    if (attached) return;
    attached = true;
    appVisible.value = isDocumentVisible();
    refreshAndroidState();
    if (androidShell.value) {
      detachFns.push(
        onAndroidEvent((name, payload) => {
          try {
            handleAndroidEvent(name, payload);
          } catch {
            // 原生事件处理异常不影响 Web 运行
          }
        }),
      );
    }
    if (typeof document !== 'undefined' && typeof document.addEventListener === 'function') {
      const onVisibility = (): void => handleVisibilityChange();
      document.addEventListener('visibilitychange', onVisibility);
      detachFns.push(() => document.removeEventListener('visibilitychange', onVisibility));
    }
    primeNotifySoundOnGesture();

    watchStops.push(
      watch(
        () => channels.attentionUnread,
        () => {
          scheduleBadge();
        },
        { flush: 'post' },
      ),
    );
    watchStops.push(
      watch(
        () => channels.unreadTotal,
        (total) => {
          if (total === 0) cancelNotifications();
          scheduleBadge();
        },
        { flush: 'post' },
      ),
    );
    watchStops.push(
      watch(
        () => relay.connected,
        () => {
          syncKeepAlive();
        },
        { flush: 'post' },
      ),
    );
    watchStops.push(
      watch(
        () => settings.notifications.enabled,
        (enabled) => {
          if (!enabled) {
            stopForeground();
            cancelNotifications();
            lastBadge = -1;
            applyBadge(0);
          }
          syncKeepAlive();
          scheduleBadge();
        },
        { flush: 'post' },
      ),
    );
    watchStops.push(
      watch(
        () => settings.notifications.sound,
        (sound) => {
          if (androidShell.value) androidSetNotificationSound(sound);
        },
        { flush: 'post' },
      ),
    );
    syncKeepAlive();
  }

  function detach(): void {
    for (const fn of detachFns) {
      try {
        fn();
      } catch {
        // ignore
      }
    }
    detachFns = [];
    for (const stop of watchStops) {
      try {
        stop();
      } catch {
        // ignore
      }
    }
    watchStops = [];
    if (badgeTimer) {
      clearTimeout(badgeTimer);
      badgeTimer = null;
    }
    recentNotifyToasts.clear();
    attached = false;
  }

  return {
    appVisible,
    androidShell,
    permissionGranted,
    permissionRequested,
    foregroundRunning,
    permissionNeedsAttention,
    chatVisible,
    visibleChannelId,
    visiblePeerId,
    isConversationVisible,
    setChatConversation,
    setAppVisible,
    syncKeepAlive,
    refreshAndroidState,
    consumePendingIntent,
    onMessageNew,
    onNotifyShow,
    onChannelUpdate,
    onVaultState,
    attach,
    detach,
    navigateToPayload,
  };
});
