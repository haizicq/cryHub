import { afterEach, beforeEach, describe, expect, it } from 'vitest';
import { createPinia, setActivePinia } from 'pinia';
import type { Channel, CryHubBridge, Member, Message, NotifyRequest } from '@/api';
import { InMemoryEventBus } from '@/api/events';
import { setBridge, resetBridge } from '@/api';
import {
  createDefaultPlatform,
  detectPlatform,
  hasAndroidBridge,
  onAndroidEvent,
  parseAndroidNotificationPayload,
  androidCancelNotifications,
  androidConsumeNotificationIntent,
  androidIsAppInBackground,
  androidIsNotificationPermissionGranted,
  androidRequestNotificationPermission,
  androidSetBadge,
  androidShowNotification,
  androidStartForegroundService,
  androidStopForegroundService,
} from '@/net/platform';
import { formatUnread } from '@/components/ui/labels';
import { setLocale } from '@/i18n';
import { createNotifySound } from '@/utils/sound';
import {
  appDisplayName,
  buildNotifyRequest,
  decideIncomingAlert,
  genericNotifyBody,
  notifyDedupeKey,
  peerIdOfMessage,
  toastTextForMessage,
  toastTextForNotifyRequest,
} from '@/utils/notify';
import { useChannelStore } from '@/stores/channels';
import { useChatStore } from '@/stores/chat';
import { useNotifyStore } from '@/stores/notify';
import { useSettingsStore } from '@/stores/settings';
import { useToastStore } from '@/stores/toast';
import { useVaultStore } from '@/stores/vault';
import { setupStoreListeners } from '@/stores';

function sampleChannel(over: Partial<Channel> = {}): Channel {
  return {
    id: 'A1B2C3D4E5F60708',
    name: '测试群',
    role: 'owner',
    keyId: '00000001',
    memberCount: 2,
    onlineCount: 2,
    unread: 0,
    dmUnread: 0,
    muted: false,
    archived: false,
    relayAddr: '127.0.0.1:9444',
    networkId: 'net-1',
    networkName: '本地',
    lastMessage: null,
    createdAt: 1000,
    lastActiveAt: 1000,
    ...over,
  };
}

function sampleMember(over: Partial<Member> = {}): Member {
  return {
    id: 'aabbccddeeff0011',
    fingerprint: 'fp',
    displayName: '演示成员',
    status: 'online',
    isSelf: false,
    trust: 'tofu',
    keyChanged: false,
    lastSeen: 1000,
    unread: 0,
    terminalType: 'desktop',
    ...over,
  };
}

function sampleMessage(over: Partial<Message> = {}): Message {
  return {
    id: '11111111-1111-4111-8111-111111111111',
    channelId: 'A1B2C3D4E5F60708',
    senderId: 'aabbccddeeff0011',
    senderName: '张三',
    kind: 1,
    ts: 2000,
    state: 'received',
    mine: false,
    text: '秘密正文不可进入通知',
    file: null,
    replyTo: null,
    recalled: false,
    targetId: null,
    ...over,
  };
}

function unlockedVaultState() {
  return {
    state: 'unlocked' as const,
    autoLockMinutes: 5 as const,
    vaultVersion: 1,
    lastError: null,
    spaceId: 'default',
    spaceName: '默认空间',
    passwordHint: '',
  };
}

function makeFakeBridge() {
  const bus = new InMemoryEventBus();
  const notified: NotifyRequest[] = [];
  const markReadCalls: Array<[string, string]> = [];
  const bridge = {
    events: bus,
    system: {
      notify: async (request: NotifyRequest) => {
        notified.push(request);
        return { shown: true, transport: 'in-app', reason: null };
      },
    },
    messages: {
      markRead: async (channelId: string, messageId: string) => {
        markReadCalls.push([channelId, messageId]);
      },
    },
  } as unknown as CryHubBridge;
  return { bridge, notified, markReadCalls };
}

describe('未读展示与统计（契约 §1）', () => {
  it('formatUnread：0 不显示、>99 显示 99+、底层计数不截断', () => {
    expect(formatUnread(0)).toBe('');
    expect(formatUnread(-3)).toBe('');
    expect(formatUnread(null)).toBe('');
    expect(formatUnread(undefined)).toBe('');
    expect(formatUnread(NaN)).toBe('');
    expect(formatUnread(1)).toBe('1');
    expect(formatUnread(99)).toBe('99');
    expect(formatUnread(100)).toBe('99+');
    expect(formatUnread(12345)).toBe('99+');
  });

  it('频道 store：总未读含静音，提醒未读排除静音；本地清零只影响目标会话', () => {
    setActivePinia(createPinia());
    const channels = useChannelStore();
    const groupA = sampleChannel({ id: 'AAAAAAAAAAAAAAAA', unread: 2, dmUnread: 0 });
    const groupB = sampleChannel({ id: 'BBBBBBBBBBBBBBBB', unread: 4, dmUnread: 1 });
    const mutedC = sampleChannel({ id: 'CCCCCCCCCCCCCCCC', unread: 3, dmUnread: 5, muted: true });
    channels.channels = [groupA, groupB, mutedC];
    expect(channels.unreadTotal).toBe(15);
    expect(channels.attentionUnread).toBe(7);

    channels.clearLocalUnread(groupA.id, null);
    expect(channels.channels.find((c) => c.id === groupA.id)?.unread).toBe(0);
    expect(channels.channels.find((c) => c.id === groupB.id)?.unread).toBe(4);
    expect(channels.unreadTotal).toBe(13);

    const dmChannel = sampleChannel({ id: 'DDDDDDDDDDDDDDDD', unread: 3, dmUnread: 7 });
    const peer1 = sampleMember({ id: 'aabbccddeeff0011', unread: 5 });
    const peer2 = sampleMember({ id: '1122334455667788', unread: 2, displayName: '另一成员' });
    const self = sampleMember({ id: 'ffffffffffffffff', isSelf: true, unread: 0 });
    channels.channels = [dmChannel];
    channels.membersByChannel = { [dmChannel.id]: [self, peer1, peer2] };
    channels.clearLocalUnread(dmChannel.id, peer1.id);
    const after = channels.channels[0]!;
    expect(after.unread).toBe(3); // 群聊未读不受单聊清零影响
    expect(after.dmUnread).toBe(2); // 仅重算被清 peer
    const members = channels.membersByChannel[dmChannel.id]!;
    expect(members.find((m) => m.id === peer1.id)?.unread).toBe(0);
    expect(members.find((m) => m.id === peer2.id)?.unread).toBe(2);
  });
});

describe('通知决策与隐私文案（契约 §2 / §3.1）', () => {
  afterEach(() => {
    setLocale('zh-CN');
  });

  it('decideIncomingAlert：锁定/关闭/本人/非文本/静音/可见会话均不提醒', () => {
    const base = {
      unlocked: true,
      notificationsEnabled: true,
      muted: false,
      visible: false,
      mine: false,
      kind: 1,
      appVisible: true,
    };
    expect(decideIncomingAlert(base)).toBe('sound-toast');
    expect(decideIncomingAlert({ ...base, appVisible: false })).toBe('system-notify');
    expect(decideIncomingAlert({ ...base, kind: 12 })).toBe('sound-toast');
    expect(decideIncomingAlert({ ...base, unlocked: false })).toBe('none');
    expect(decideIncomingAlert({ ...base, notificationsEnabled: false })).toBe('none');
    expect(decideIncomingAlert({ ...base, mine: true })).toBe('none');
    expect(decideIncomingAlert({ ...base, muted: true })).toBe('none');
    expect(decideIncomingAlert({ ...base, visible: true })).toBe('none');
    expect(decideIncomingAlert({ ...base, kind: 20 })).toBe('none');
  });

  it('通知标题/正文固定通用文案，不含消息正文与发送者昵称；中英文切换', () => {
    setLocale('zh-CN');
    const groupMsg = sampleMessage({ id: 'm-1', channelId: 'CH1', kind: 1 });
    const dmMsg = sampleMessage({ id: 'm-2', channelId: 'CH1', kind: 12, senderId: 'AABBCCDDEEFF0011' });
    expect(appDisplayName()).toBe('归墟');
    expect(genericNotifyBody(1)).toBe('收到一条新消息');
    expect(genericNotifyBody(12)).toBe('收到一条新私聊');
    expect(peerIdOfMessage(groupMsg)).toBeNull();
    expect(peerIdOfMessage(dmMsg)).toBe('aabbccddeeff0011');
    const req = buildNotifyRequest(groupMsg);
    expect(req).toEqual({
      title: '归墟',
      body: '收到一条新消息',
      channelId: 'CH1',
      peerId: null,
      messageId: 'm-1',
    });
    expect(JSON.stringify(req)).not.toContain('秘密正文');
    expect(JSON.stringify(req)).not.toContain('张三');
    const dmReq = buildNotifyRequest(dmMsg);
    expect(dmReq.body).toBe('收到一条新私聊');
    expect(dmReq.peerId).toBe('aabbccddeeff0011');
    expect(JSON.stringify(dmReq)).not.toContain('秘密正文');

    expect(toastTextForMessage(groupMsg, '测试群', '')).toBe('新消息 · 测试群');
    expect(toastTextForMessage(dmMsg, '测试群', '小明')).toBe('新私聊 · 小明');
    expect(toastTextForNotifyRequest({ body: '收到一条新消息', channelId: 'CH1', peerId: null }, '测试群')).toBe(
      '新消息 · 测试群',
    );
    expect(toastTextForNotifyRequest({ body: '收到一条新私聊', channelId: 'CH1', peerId: 'p' }, '测试群')).toBe(
      '新私聊 · 测试群',
    );
    expect(notifyDedupeKey({ channelId: 'ab', peerId: 'PEER', messageId: 'm1' })).toBe('AB:peer:m1');

    setLocale('en');
    expect(appDisplayName()).toBe('CryHub');
    expect(genericNotifyBody(1)).toBe('New message');
    expect(genericNotifyBody(12)).toBe('New private message');
    expect(buildNotifyRequest(groupMsg).title).toBe('CryHub');
    expect(toastTextForMessage(groupMsg, 'Team', '')).toBe('New message · Team');
  });
});

describe('提示音节流（契约 §2.2）', () => {
  it('500ms 合并、1s 全局最多一次；异常静默降级；reset 取消延迟播放', () => {
    let now = 0;
    let tones = 0;
    const scheduled: Array<{ at: number; fn: () => void; canceled: boolean }> = [];
    const sound = createNotifySound({
      now: () => now,
      schedule: (fn, delayMs) => {
        const item = { at: now + delayMs, fn, canceled: false };
        scheduled.push(item);
        return item;
      },
      cancel: (handle) => {
        (handle as { canceled: boolean }).canceled = true;
      },
      playTone: () => {
        tones += 1;
        return true;
      },
    });

    expect(sound.play()).toBe(true); // t=0 立即响
    expect(tones).toBe(1);
    now = 100;
    expect(sound.play()).toBe(false); // 500ms 内合并
    now = 600;
    expect(sound.play()).toBe(true); // 落在 500~1000ms：延后到 1s 边界
    expect(tones).toBe(1);
    expect(scheduled).toHaveLength(1);
    expect(scheduled[0]!.at).toBe(1000);
    now = 700;
    expect(sound.play()).toBe(false); // 已有 pending：合并
    expect(scheduled).toHaveLength(1);
    now = 1000;
    scheduled[0]!.fn();
    expect(tones).toBe(2);
    now = 1200;
    expect(sound.play()).toBe(false); // 距上次播放 200ms
    now = 2100;
    expect(sound.play()).toBe(true);
    expect(tones).toBe(3);
    now = 2500;
    expect(sound.play()).toBe(false); // 距 2100 为 400ms → 合并
    now = 3100;
    expect(sound.play()).toBe(true);
    expect(tones).toBe(4);
  });

  it('reset 取消挂起定时器；播放失败不抛错', () => {
    let now = 0;
    const scheduled: Array<{ fn: () => void; canceled: boolean }> = [];
    let tones = 0;
    const sound = createNotifySound({
      now: () => now,
      schedule: (fn) => {
        const item = { fn, canceled: false };
        scheduled.push(item);
        return item;
      },
      cancel: (handle) => {
        (handle as { canceled: boolean }).canceled = true;
      },
      playTone: () => {
        tones += 1;
        return true;
      },
    });
    expect(sound.play()).toBe(true); // t=0 tones=1
    now = 600;
    expect(sound.play()).toBe(true); // pending scheduled
    expect(scheduled).toHaveLength(1);
    sound.reset();
    expect(scheduled[0]!.canceled).toBe(true);
    expect(sound.lastPlayedAt).toBe(Number.NEGATIVE_INFINITY);
    // reset 后可立即重新播放（节流状态已清空）
    expect(sound.play()).toBe(true);
    expect(tones).toBe(2);

    const bad = createNotifySound({
      now: () => 0,
      schedule: () => null,
      cancel: () => undefined,
      playTone: () => {
        throw new Error('autoplay blocked');
      },
    });
    expect(bad.play()).toBe(false);
  });
});

describe('平台适配器：CryHubAndroid 桥与 H5/Node 降级（契约 §4）', () => {
  const g = globalThis as unknown as { window?: unknown };
  let originalWindow: unknown;

  beforeEach(() => {
    originalWindow = g.window;
  });

  afterEach(() => {
    if (originalWindow === undefined) delete g.window;
    else g.window = originalWindow;
  });

  it('存在 window.CryHubAndroid 时识别为 android 并透传通知/角标/保活/事件', async () => {
    const calls: unknown[] = [];
    let running = false;
    const fakeBridge = {
      platform: () => 'android',
      isNotificationPermissionGranted: () => false,
      requestNotificationPermission: () => calls.push(['requestPermission']),
      startForegroundService: () => {
        running = true;
        calls.push(['startForeground']);
        return true;
      },
      stopForegroundService: () => {
        running = false;
        calls.push(['stopForeground']);
      },
      isForegroundServiceRunning: () => running,
      showNotification: (title: string, body: string, payloadJson: string) => {
        calls.push(['showNotification', title, body, payloadJson]);
        return true;
      },
      cancelNotifications: () => calls.push(['cancelNotifications']),
      setBadge: (count: number) => {
        calls.push(['setBadge', count]);
        return true;
      },
      consumeNotificationIntent: () =>
        JSON.stringify({ channelId: 'A1B2C3D4E5F60708', peerId: 'AABBCCDDEEFF0011', messageId: 'm-1' }),
      isAppInBackground: () => true,
    };
    g.window = { CryHubAndroid: fakeBridge };

    expect(detectPlatform()).toBe('android');
    expect(androidIsAppInBackground()).toBe(true);
    expect(hasAndroidBridge()).toBe(true);
    const platform = createDefaultPlatform();
    expect(platform.platform).toBe('android');

    expect(await platform.notifyNative('归墟', '收到一条新消息', { channelId: 'CH', peerId: null, messageId: 'M1' })).toBe(true);
    const showCall = calls.find((c) => Array.isArray(c) && c[0] === 'showNotification') as unknown[];
    expect(showCall?.[1]).toBe('归墟');
    expect(showCall?.[2]).toBe('收到一条新消息');
    expect(JSON.parse(String(showCall?.[3]))).toEqual({ channelId: 'CH', peerId: null, messageId: 'M1' });

    expect(androidIsNotificationPermissionGranted()).toBe(false);
    androidRequestNotificationPermission();
    expect(androidStartForegroundService()).toBe(true);
    expect(platform.isForegroundServiceRunning()).toBe(true);
    androidStopForegroundService();
    expect(platform.isForegroundServiceRunning()).toBe(false);
    expect(androidShowNotification('t', 'b', { channelId: null, peerId: null, messageId: null })).toBe(true);
    androidCancelNotifications();
    expect(androidSetBadge(130)).toBe(true);
    expect(androidSetBadge(-5)).toBe(true);
    expect(calls.filter((c) => Array.isArray(c) && c[0] === 'setBadge').map((c) => (c as unknown[])[1])).toEqual([130, 0]);
    expect(androidConsumeNotificationIntent()).toEqual({
      channelId: 'A1B2C3D4E5F60708',
      peerId: 'aabbccddeeff0011',
      messageId: 'm-1',
    });

    const events: Array<[string, unknown]> = [];
    const off = onAndroidEvent((name, payload) => events.push([name, payload]));
    const win = g.window as { __CRYHUB_ANDROID_EVENT__?: (name: string, payload: unknown) => void };
    expect(typeof win.__CRYHUB_ANDROID_EVENT__).toBe('function');
    win.__CRYHUB_ANDROID_EVENT__!('permission', { granted: true });
    win.__CRYHUB_ANDROID_EVENT__!('notificationClick', { channelId: 'CH', peerId: null, messageId: 'm-2' });
    expect(events).toEqual([
      ['permission', { granted: true }],
      ['notificationClick', { channelId: 'CH', peerId: null, messageId: 'm-2' }],
    ]);
    off();
    win.__CRYHUB_ANDROID_EVENT__!('permission', { granted: false });
    expect(events).toHaveLength(2);
  });

  it('旧 APK（缺新方法）与纯 Node 环境逐项降级且不抛错', async () => {
    // 旧 APK：只有 platform()
    g.window = { CryHubAndroid: { platform: () => 'android' } };
    expect(detectPlatform()).toBe('android');
    const oldPlatform = createDefaultPlatform();
    expect(oldPlatform.platform).toBe('android');
    expect(oldPlatform.showNotification('t', 'b')).toBe(false);
    expect(oldPlatform.startForegroundService()).toBe(false);
    expect(oldPlatform.isForegroundServiceRunning()).toBe(false);
    expect(oldPlatform.setBadge(3)).toBe(false);
    expect(oldPlatform.consumeNotificationIntent()).toBeNull();
    expect(oldPlatform.isNotificationPermissionGranted()).toBe(true);
    expect(androidIsAppInBackground()).toBe(false);
    expect(() => oldPlatform.cancelNotifications()).not.toThrow();
    expect(() => oldPlatform.stopForegroundService()).not.toThrow();
    expect(() => oldPlatform.requestNotificationPermission()).not.toThrow();
    await expect(oldPlatform.notifyNative('t', 'b')).resolves.toBe(false);

    // 纯 Node（无 window）
    delete g.window;
    expect(hasAndroidBridge()).toBe(false);
    expect(detectPlatform()).toBe('node');
    const nodePlatform = createDefaultPlatform();
    expect(nodePlatform.platform).toBe('node');
    expect(nodePlatform.startForegroundService()).toBe(false);
    expect(nodePlatform.setBadge(1)).toBe(false);
    expect(androidShowNotification('t', 'b', { channelId: null, peerId: null, messageId: null })).toBe(false);

    expect(parseAndroidNotificationPayload('')).toBeNull();
    expect(parseAndroidNotificationPayload('not-json')).toBeNull();
    expect(parseAndroidNotificationPayload({})).toBeNull();
    expect(parseAndroidNotificationPayload({ channelId: ' CH ', peerId: 'AB', messageId: ' M ' })).toEqual({
      channelId: 'CH',
      peerId: 'ab',
      messageId: 'M',
    });
  });
});

describe('通知层 store 集成（前台/后台/可见会话/静音/开关/notify:show）', () => {
  let dispose: (() => void) | null = null;
  let notified: NotifyRequest[];
  let markReadCalls: Array<[string, string]>;

  beforeEach(() => {
    setLocale('zh-CN');
    setActivePinia(createPinia());
    const fake = makeFakeBridge();
    notified = fake.notified;
    markReadCalls = fake.markReadCalls;
    setBridge(fake.bridge, 'mock');
    dispose = setupStoreListeners(fake.bridge);
    const vault = useVaultStore();
    vault.applyState(unlockedVaultState());
    const settings = useSettingsStore();
    settings.notifications.enabled = true;
  });

  afterEach(() => {
    dispose?.();
    dispose = null;
    useToastStore().clear();
    resetBridge();
  });

  it('前台其他会话 → Toast（本地会话名，无正文）；当前可见会话/静音/关闭开关 → 不提示', () => {
    const notify = useNotifyStore();
    const channels = useChannelStore();
    const toast = useToastStore();
    const channel = sampleChannel({ id: 'A1B2C3D4E5F60708', name: '测试群', muted: false });
    channels.channels = [channel];
    notify.setAppVisible(true);
    notify.setChatConversation(false);

    notify.onMessageNew(sampleMessage({ id: 'm-1', channelId: channel.id, kind: 1 }));
    expect(notified).toHaveLength(0);
    expect(toast.items).toHaveLength(1);
    expect(toast.items[0]!.message).toBe('新消息 · 测试群');
    expect(toast.items[0]!.message).not.toContain('秘密正文');
    expect(typeof toast.items[0]!.action).toBe('function');

    // 当前可见会话：不提示、不通知（未读由聊天页 markRead 清零）
    const before = toast.items.length;
    notify.setChatConversation(true, channel.id, null);
    expect(notify.isConversationVisible(channel.id, null)).toBe(true);
    notify.onMessageNew(sampleMessage({ id: 'm-2', channelId: channel.id, kind: 1 }));
    expect(toast.items).toHaveLength(before);
    expect(notified).toHaveLength(0);

    // 可见判定：应用不可见或单聊 peer 不匹配 → false
    notify.setAppVisible(false);
    expect(notify.isConversationVisible(channel.id, null)).toBe(false);
    notify.setAppVisible(true);
    expect(notify.isConversationVisible(channel.id, 'aabbccddeeff0011')).toBe(false);

    // 静音信道：不提示音/不通知/不 Toast
    notify.setChatConversation(false);
    channels.channels = [{ ...channel, muted: true }];
    notify.onMessageNew(sampleMessage({ id: 'm-3', channelId: channel.id, kind: 1 }));
    expect(toast.items).toHaveLength(before);
    expect(notified).toHaveLength(0);

    // 总开关关闭：不提示
    channels.channels = [channel];
    const settings = useSettingsStore();
    settings.notifications.enabled = false;
    notify.onMessageNew(sampleMessage({ id: 'm-4', channelId: channel.id, kind: 1 }));
    expect(toast.items).toHaveLength(before);
    expect(notified).toHaveLength(0);

    // 本人消息 / 非文本消息：不提示
    settings.notifications.enabled = true;
    notify.onMessageNew(sampleMessage({ id: 'm-5', channelId: channel.id, kind: 1, mine: true }));
    notify.onMessageNew(sampleMessage({ id: 'm-6', channelId: channel.id, kind: 20 }));
    expect(toast.items).toHaveLength(before);
    expect(notified).toHaveLength(0);
  });

  it('后台新消息 → bridge.system.notify（固定通用文案），不弹前台 Toast；单聊携带 peerId', async () => {
    const notify = useNotifyStore();
    const channels = useChannelStore();
    const toast = useToastStore();
    const channel = sampleChannel({ id: 'A1B2C3D4E5F60708', name: '测试群' });
    channels.channels = [channel];
    notify.setAppVisible(false);
    notify.setChatConversation(false);

    notify.onMessageNew(sampleMessage({ id: 'm-bg-1', channelId: channel.id, kind: 1 }));
    await Promise.resolve();
    await Promise.resolve();
    expect(toast.items).toHaveLength(0);
    expect(notified).toHaveLength(1);
    expect(notified[0]).toEqual({
      title: '归墟',
      body: '收到一条新消息',
      channelId: channel.id,
      peerId: null,
      messageId: 'm-bg-1',
    });
    expect(JSON.stringify(notified[0])).not.toContain('秘密正文');
    expect(JSON.stringify(notified[0])).not.toContain('张三');

    const dmMsg = sampleMessage({
      id: 'm-bg-2',
      channelId: channel.id,
      kind: 12,
      senderId: 'AABBCCDDEEFF0011',
    });
    notify.onMessageNew(dmMsg);
    await Promise.resolve();
    await Promise.resolve();
    expect(notified).toHaveLength(2);
    expect(notified[1]).toMatchObject({
      title: '归墟',
      body: '收到一条新私聊',
      channelId: channel.id,
      peerId: 'aabbccddeeff0011',
      messageId: 'm-bg-2',
    });
  });

  it('notify:show 前台 Toast 2 秒去重并可跳转；后台不弹', () => {
    const notify = useNotifyStore();
    const channels = useChannelStore();
    const toast = useToastStore();
    const channel = sampleChannel({ id: 'A1B2C3D4E5F60708', name: '测试群' });
    channels.channels = [channel];
    notify.setAppVisible(true);
    const req: NotifyRequest = {
      title: '归墟',
      body: '收到一条新消息',
      channelId: channel.id,
      peerId: null,
      messageId: 'm-show-1',
    };
    notify.onNotifyShow(req);
    notify.onNotifyShow({ ...req });
    expect(toast.items).toHaveLength(1);
    expect(toast.items[0]!.message).toBe('新消息 · 测试群');
    expect(typeof toast.items[0]!.action).toBe('function');

    // 不同 messageId 不去重
    notify.onNotifyShow({ ...req, messageId: 'm-show-2' });
    expect(toast.items).toHaveLength(2);

    // 后台：不强行弹 Toast
    notify.setAppVisible(false);
    notify.onNotifyShow({ ...req, messageId: 'm-show-3' });
    expect(toast.items).toHaveLength(2);
  });

  it('chat.store.markRead 对空 messageId 不发桥调用；有效 id 正常透传', async () => {
    const chat = useChatStore();
    await chat.markRead('A1B2C3D4E5F60708', '');
    await chat.markRead('A1B2C3D4E5F60708', '   ');
    expect(markReadCalls).toHaveLength(0);
    await chat.markRead('A1B2C3D4E5F60708', 'msg-1');
    expect(markReadCalls).toEqual([['A1B2C3D4E5F60708', 'msg-1']]);
  });
});

describe('Android 生命周期联动：权限、前台常驻、角标与锁定清理', () => {
  const g = globalThis as unknown as { window?: unknown };
  let originalWindow: unknown;
  let dispose: (() => void) | null = null;

  beforeEach(() => {
    originalWindow = g.window;
  });

  afterEach(() => {
    dispose?.();
    dispose = null;
    useToastStore().clear();
    resetBridge();
    if (originalWindow === undefined) delete g.window;
    else g.window = originalWindow;
  });

  it('解锁并前台 → 请求权限并启动前台服务；角标随提醒未读同步；锁定 → 停止服务/清通知/清角标', async () => {
    const calls: unknown[] = [];
    let running = false;
    const fakeBridge = {
      platform: () => 'android',
      isNotificationPermissionGranted: () => false,
      requestNotificationPermission: () => calls.push(['requestPermission']),
      startForegroundService: () => {
        running = true;
        calls.push(['startForeground']);
        return true;
      },
      stopForegroundService: () => {
        running = false;
        calls.push(['stopForeground']);
      },
      isForegroundServiceRunning: () => running,
      showNotification: () => true,
      cancelNotifications: () => calls.push(['cancelNotifications']),
      setBadge: (count: number) => {
        calls.push(['setBadge', count]);
        return true;
      },
      consumeNotificationIntent: () => null,
    };
    g.window = { CryHubAndroid: fakeBridge };

    setActivePinia(createPinia());
    const fake = makeFakeBridge();
    setBridge(fake.bridge, 'mock');
    dispose = setupStoreListeners(fake.bridge);

    const notify = useNotifyStore();
    const vault = useVaultStore();
    const channels = useChannelStore();
    const settings = useSettingsStore();
    settings.notifications.enabled = true;
    notify.setAppVisible(true);
    notify.setChatConversation(false);

    channels.channels = [
      sampleChannel({ id: 'AAAAAAAAAAAAAAAA', unread: 3, dmUnread: 0, muted: false }),
      sampleChannel({ id: 'BBBBBBBBBBBBBBBB', unread: 5, dmUnread: 0, muted: true }),
    ];
    expect(notify.androidShell).toBe(true);
    expect(notify.permissionGranted).toBe(false);
    expect(notify.permissionNeedsAttention).toBe(true);

    vault.applyState(unlockedVaultState());
    notify.onVaultState('unlocked');
    expect(calls.some((c) => Array.isArray(c) && c[0] === 'requestPermission')).toBe(true);
    expect(calls.some((c) => Array.isArray(c) && c[0] === 'startForeground')).toBe(true);
    expect(notify.foregroundRunning).toBe(true);

    // 角标 50ms 防抖：只统计非静音信道的 attentionUnread = 3
    await new Promise((r) => setTimeout(r, 80));
    const badges = calls.filter((c) => Array.isArray(c) && c[0] === 'setBadge').map((c) => (c as unknown[])[1]);
    expect(badges[badges.length - 1]).toBe(3);

    // 权限事件回传 granted
    const win = g.window as { __CRYHUB_ANDROID_EVENT__?: (name: string, payload: unknown) => void };
    win.__CRYHUB_ANDROID_EVENT__!('permission', { granted: true });
    expect(notify.permissionGranted).toBe(true);
    expect(notify.permissionNeedsAttention).toBe(false);

    // 关闭总开关：停止前台服务、清通知、角标归零
    const cancelBefore = calls.filter((c) => Array.isArray(c) && c[0] === 'cancelNotifications').length;
    settings.notifications.enabled = false;
    await new Promise((r) => setTimeout(r, 80));
    expect(notify.foregroundRunning).toBe(false);
    expect(calls.filter((c) => Array.isArray(c) && c[0] === 'cancelNotifications').length).toBeGreaterThan(cancelBefore);
    const badgesAfterDisable = calls.filter((c) => Array.isArray(c) && c[0] === 'setBadge').map((c) => (c as unknown[])[1]);
    expect(badgesAfterDisable[badgesAfterDisable.length - 1]).toBe(0);

    // 重新开启并解锁态 → 服务重新启动；随后锁定 → 停止并清理
    settings.notifications.enabled = true;
    await new Promise((r) => setTimeout(r, 80));
    expect(calls.filter((c) => Array.isArray(c) && c[0] === 'startForeground').length).toBeGreaterThanOrEqual(2);

    vault.applyState({ ...unlockedVaultState(), state: 'locked' });
    notify.onVaultState('locked');
    expect(running).toBe(false);
    expect(notify.foregroundRunning).toBe(false);
    const badgesAfterLock = calls.filter((c) => Array.isArray(c) && c[0] === 'setBadge').map((c) => (c as unknown[])[1]);
    expect(badgesAfterLock[badgesAfterLock.length - 1]).toBe(0);
  });
});
