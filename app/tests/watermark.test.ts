import 'fake-indexeddb/auto';
import { beforeAll, describe, expect, it } from 'vitest';
import { createPinia, setActivePinia } from 'pinia';
import {
  createMockBridge,
  createRealBridge,
  setBridge,
  resetBridge,
  type Channel,
  type CryHubBridge,
  type NetworkProfile,
} from '@/api';
import {
  initCrypto,
  base64Encode,
  bytesToHex,
  hexToBytes,
  randomBytes,
  watermarkCode,
} from '@/core/crypto';
import {
  openChannelBundle,
  sealChannelBundle,
  type ChannelExportBundle,
} from '@/core/crypto/invite';
import { setupStoreListeners, useChannelStore } from '@/stores';

beforeAll(async () => {
  await initCrypto();
});

const NET_INPUT = {
  id: '',
  name: '测试网络',
  host: '127.0.0.1',
  port: 18080,
  wsPort: 18081,
  channelId: '',
  insecure: true,
  serverName: '',
  tlsCaFile: '',
};

async function setupMockBridge(): Promise<{ bridge: CryHubBridge; channel: Channel; network: NetworkProfile }> {
  const bridge = createMockBridge({ autoAckMs: 0, autoTransferMs: 0 });
  await bridge.vault.createWithOptions('pw', 'hint', { nickname: '我', chatDir: '', filesDir: '' });
  const network = await bridge.relay.upsertNetwork(NET_INPUT);
  const channel = await bridge.channels.create('水印群', network.id);
  return { bridge, channel, network };
}

function rebuildBundle(openedLink: string): ChannelExportBundle {
  const opened = openChannelBundle(openedLink);
  return {
    version: 1,
    expiresAt: Math.floor(Date.now() / 1000) + 3600,
    relayAddr: `${opened.network.host}:${opened.network.port}`,
    network: opened.network,
    channel: {
      id: opened.channel.id,
      name: opened.channel.name,
      keyId: opened.channel.keyId,
      channelKey: base64Encode(opened.channel.channelKey),
      ownerFingerprint: opened.channel.ownerFingerprint,
    },
    chatKeys: opened.chatKeys,
  };
}

describe('水印追溯码派生（HKDF-SHA256 固定向量）', () => {
  it('info = "cryhub/v1/watermark" || channelID(大写) || memberID(小写)，8 位大写 HEX', () => {
    const key = Uint8Array.from({ length: 32 }, (_, i) => i);
    // 契约固定向量（PC/移动端/验收共用；由 #2 回帖确认）
    expect(watermarkCode(key, 'ABCDEFGH01234567', '0123456789abcdef')).toBe('F20407CC');
    // 大小写归一化
    expect(watermarkCode(key, 'abcdefgh01234567', '0123456789ABCDEF')).toBe('F20407CC');
    // channelKey / channelId / memberId 任一变化 → 结果变化
    const otherKey = new Uint8Array(key);
    otherKey[0] = 0xff;
    expect(watermarkCode(otherKey, 'ABCDEFGH01234567', '0123456789abcdef')).not.toBe('F20407CC');
    expect(watermarkCode(key, 'ABCDEFGH01234568', '0123456789abcdef')).not.toBe('F20407CC');
    expect(watermarkCode(key, 'ABCDEFGH01234567', 'ffffffffffffffff')).not.toBe('F20407CC');
    expect(watermarkCode(key, 'ABCDEFGH01234567', '0123456789abcdef')).toMatch(/^[0-9A-F]{8}$/);
    expect(() => watermarkCode(new Uint8Array(31), 'ABCDEFGH01234567', '0123456789abcdef')).toThrow();
    expect(() => watermarkCode(key, 'BAD', '0123456789abcdef')).toThrow();
    expect(() => watermarkCode(key, 'ABCDEFGH01234567', 'xyz')).toThrow();
  });
});

describe('信道水印状态（DTO / 开关持久化 / 事件 / 轮换）', () => {
  it('Channel DTO 默认开启并携带当前成员 watermarkCode；setWatermark 持久化并广播', async () => {
    const { bridge, channel } = await setupMockBridge();
    const members = await bridge.channels.members(channel.id);
    const self = members.find((m) => m.isSelf)!;
    const invite = await bridge.channels.exportInvite(channel.id);
    const opened = openChannelBundle(invite.link);

    expect(channel.watermarkEnabled).toBe(true);
    expect(channel.watermarkCode).toMatch(/^[0-9A-F]{8}$/);
    expect(channel.watermarkCode).toBe(watermarkCode(opened.channel.channelKey, channel.id, self.id));
    expect(opened.watermarkEnabled).toBe(true);

    const updates: Channel[] = [];
    const off = bridge.events.on('channel:update', (c) => updates.push(c));
    const disabled = await bridge.channels.setWatermark(channel.id, false);
    off();
    expect(disabled.watermarkEnabled).toBe(false);
    expect(disabled.watermarkCode).toBe(channel.watermarkCode);
    expect(updates.some((c) => c.id === channel.id && c.watermarkEnabled === false)).toBe(true);
    await expect(bridge.channels.setWatermark(channel.id, 'yes' as unknown as boolean)).rejects.toMatchObject({
      code: 'INTERNAL',
    });
    await expect(bridge.channels.setWatermark('IIIIIIIIIIIIIIII', true)).rejects.toMatchObject({
      code: 'CHANNEL_INVALID',
    });

    const invite2 = await bridge.channels.exportInvite(channel.id);
    expect(openChannelBundle(invite2.link).watermarkEnabled).toBe(false);
    expect((await bridge.channels.list()).find((c) => c.id === channel.id)?.watermarkEnabled).toBe(false);

    // 密钥轮换后 watermarkCode 随当前信道密钥变化
    const rotated = await bridge.channels.rotateKey(channel.id);
    expect(rotated.watermarkCode).toMatch(/^[0-9A-F]{8}$/);
    expect(rotated.watermarkCode).not.toBe(channel.watermarkCode);
  });

  it('channel store setWatermark 动作同步状态', async () => {
    setActivePinia(createPinia());
    const { bridge, channel } = await setupMockBridge();
    setBridge(bridge, 'mock');
    const dispose = setupStoreListeners(bridge);
    try {
      const store = useChannelStore();
      await store.load();
      expect(store.channels.find((c) => c.id === channel.id)?.watermarkEnabled).toBe(true);
      const next = await store.setWatermark(channel.id, false);
      expect(next.watermarkEnabled).toBe(false);
      expect(store.channels.find((c) => c.id === channel.id)?.watermarkEnabled).toBe(false);
    } finally {
      dispose();
      resetBridge();
    }
  });

  it('RealBridge：水印开关持久化跨锁定/解锁，并写入邀请包；watermarkCode 8 hex', async () => {
    const bridge = createRealBridge({
      dbPrefix: `wm-${bytesToHex(randomBytes(6))}`,
      autoConnect: false,
      argon: { memoryKiB: 512, time: 1, threads: 1 },
    });
    await bridge.vault.createWithOptions('pw', 'hint', { nickname: '我', chatDir: '', filesDir: '' });
    const net = await bridge.relay.upsertNetwork(NET_INPUT);
    const ch = await bridge.channels.create('真实水印群', net.id);
    expect(ch.watermarkEnabled).toBe(true);
    expect(ch.watermarkCode).toMatch(/^[0-9A-F]{8}$/);
    const opened = openChannelBundle((await bridge.channels.exportInvite(ch.id)).link);
    const self = (await bridge.channels.members(ch.id)).find((m) => m.isSelf)!;
    expect(ch.watermarkCode).toBe(watermarkCode(opened.channel.channelKey, ch.id, self.id));

    await bridge.channels.setWatermark(ch.id, false);
    await bridge.vault.lock();
    await bridge.vault.unlock('pw');
    const list = await bridge.channels.list();
    expect(list[0]?.watermarkEnabled).toBe(false);
    expect(list[0]?.watermarkCode).toBe(ch.watermarkCode);
    const opened2 = openChannelBundle((await bridge.channels.exportInvite(ch.id)).link);
    expect(opened2.watermarkEnabled).toBe(false);
    await bridge.vault.lock();
  });
});

describe('邀请包水印字段兼容与校验', () => {
  it('旧包缺失/null 默认 true；新包 enabled=false 导入后保留', async () => {
    const a = await setupMockBridge();
    const inv = await a.bridge.channels.exportInvite(a.channel.id);

    // 旧包：去掉 watermark 字段
    const oldBundle = rebuildBundle(inv.link);
    delete (oldBundle.channel as { watermark?: unknown }).watermark;
    const oldSealed = sealChannelBundle(oldBundle);
    expect(openChannelBundle(oldSealed).watermarkEnabled).toBe(true);
    const b = await setupMockBridge();
    const importedOld = await b.bridge.channels.importInvite(oldSealed);
    expect(importedOld.watermarkEnabled).toBe(true);

    // watermark: null 也按 true（旧端显式 null）
    const nullBundle = rebuildBundle(inv.link);
    (nullBundle.channel as { watermark?: unknown }).watermark = null;
    expect(openChannelBundle(sealChannelBundle(nullBundle)).watermarkEnabled).toBe(true);

    // 新包：watermark.enabled = false
    const newBundle = rebuildBundle(inv.link);
    newBundle.channel.watermark = { enabled: false };
    const newSealed = sealChannelBundle(newBundle);
    const c = await setupMockBridge();
    const importedNew = await c.bridge.channels.importInvite(newSealed);
    expect(importedNew.watermarkEnabled).toBe(false);
  });

  it('非法 watermark 类型 → 拒绝导入（CHANNEL_INVALID / 邀请中的水印设置无效）', async () => {
    const a = await setupMockBridge();
    const inv = await a.bridge.channels.exportInvite(a.channel.id);
    const badValues: unknown[] = ['on', 1, [], {}, { enabled: 'yes' }, { enabled: 1 }, { enabled: null }];
    for (const bad of badValues) {
      const bundle = rebuildBundle(inv.link);
      (bundle.channel as { watermark?: unknown }).watermark = bad;
      const sealed = sealChannelBundle(bundle);
      expect(() => openChannelBundle(sealed)).toThrowError('邀请中的水印设置无效');
      const b = await setupMockBridge();
      await expect(b.bridge.channels.importInvite(sealed)).rejects.toMatchObject({ code: 'CHANNEL_INVALID' });
    }
  });

  it('ALREADY_JOINED 不修改已有信道的 watermarkEnabled', async () => {
    const a = await setupMockBridge();
    await a.bridge.channels.setWatermark(a.channel.id, false);
    const inv = await a.bridge.channels.exportInvite(a.channel.id);
    // 用另一个开关值重建邀请包，但信道已存在且密钥相同 → ALREADY_JOINED
    const bundle = rebuildBundle(inv.link);
    bundle.channel.watermark = { enabled: true };
    await expect(a.bridge.channels.importInvite(sealChannelBundle(bundle))).rejects.toMatchObject({
      code: 'ALREADY_JOINED',
    });
    expect((await a.bridge.channels.list()).find((c) => c.id === a.channel.id)?.watermarkEnabled).toBe(false);
  });
});
