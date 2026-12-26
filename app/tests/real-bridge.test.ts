import 'fake-indexeddb/auto';
import { beforeAll, describe, expect, it } from 'vitest';
import { createRealBridge, createBridge } from '@/api';
import { openChannelBundle } from '@/core/crypto/invite';
import { randomBytes, bytesToHex, initCrypto } from '@/core/crypto';

beforeAll(async () => {
  await initCrypto();
});

const LOW_ARGON = { memoryKiB: 512, time: 1, threads: 1 };

function uniquePrefix(tag: string): string {
  return `rb-${tag}-${bytesToHex(randomBytes(6))}`;
}

describe('RealBridge（真实加密 IndexedDB + 真实邀请/备份）', () => {
  it('建库 → 网络/信道 → 邀请导出 → 锁定/解锁 → 改密 → 备份导出恢复', async () => {
    const prefixA = uniquePrefix('a');
    const bridge = createRealBridge({ dbPrefix: prefixA, autoConnect: false, argon: LOW_ARGON });

    expect((await bridge.app.info()).contractVersion).toBe('2.0.0');
    const st0 = await bridge.vault.status();
    expect(st0.state).toBe('uninitialized');
    expect((await bridge.vault.listSpaces()).map((s) => s.id)).toEqual(['default']);
    const defaults = await bridge.vault.setupDefaults();
    expect(defaults.chatDir).toContain('default');

    await expect(bridge.vault.createWithOptions('pw-one', '', { nickname: '', chatDir: '', filesDir: '' })).rejects.toMatchObject({
      message: '必须填写密码提示词',
    });
    const created = await bridge.vault.createWithOptions('pw-one', '宠物名', { nickname: '  小明  ', chatDir: '', filesDir: '' });
    expect(created.state).toBe('unlocked');
    expect(created.passwordHint).toBe('宠物名');
    expect(created.spaceId).toBe('default');
    expect((await bridge.system.profile()).nickname).toBe('小明');

    // 网络
    const net = await bridge.relay.upsertNetwork({
      id: 'net-1',
      name: '本地测试',
      host: '127.0.0.1',
      port: 18080,
      wsPort: 18081,
      channelId: '',
      insecure: true,
      serverName: '',
      tlsCaFile: '',
    });
    expect(net.id).toBe('net-1');
    expect((await bridge.relay.networks()).length).toBe(1);
    const testRes = await bridge.relay.testNetwork({ ...net });
    // Node 测试环境无 WebSocket 实现 → 明确失败而非抛错
    expect(testRes.ok).toBe(false);
    expect(testRes.message).toBeTruthy();

    // 信道（真实 RSA 聊天密钥、真实 channelId 派生）
    const ch = await bridge.channels.create('真实群', 'net-1');
    expect(ch.id.length).toBe(16);
    expect(ch.networkId).toBe('net-1');
    expect(ch.role).toBe('owner');
    expect((await bridge.channels.list()).length).toBe(1);
    expect((await bridge.channels.members(ch.id)).length).toBe(1); // 未连接前仅自己

    // 邀请导出（真实 RSA 软件固定私钥封装）
    const invite = await bridge.channels.exportInvite(ch.id);
    expect(invite.link.startsWith('cryhub://invite/')).toBe(true);
    expect(invite.file).toBe(invite.link.slice('cryhub://invite/'.length));
    expect(invite.network.channelId).toBe('');
    expect(invite.expiresAt).toBeGreaterThan(Date.now());
    const opened = openChannelBundle(invite.link);
    expect(opened.channel.id).toBe(ch.id);
    expect(opened.chatKeys.privateKey).toContain('RSA PRIVATE KEY');
    expect(opened.chatKeys.publicKey).toContain('PUBLIC KEY');

    // 个人文件（真实加密存储 + 内存预览）
    const [pf] = await bridge.personalFiles.uploadBytes(null, [
      { name: 'hello.md', mime: 'text/markdown', bytes: new TextEncoder().encode('# 真实标题\n内容') },
    ]);
    expect(pf?.previewKind).toBe('markdown');
    const pv = await bridge.personalFiles.previewFile(pf!.id);
    expect(pv.text).toContain('真实标题');
    await expect(
      bridge.personalFiles.uploadBytes(null, [{ name: 'x.pdf', mime: 'application/pdf', bytes: new Uint8Array([1, 2]) }]),
    ).resolves.toHaveLength(1);
    const badPreview = await bridge.personalFiles.uploadBytes(null, [
      { name: 'only.bin', mime: 'application/octet-stream', bytes: new Uint8Array([9]) },
    ]);
    await expect(bridge.personalFiles.previewFile(badPreview[0]!.id)).rejects.toMatchObject({ message: '该格式暂不支持在线预览' });

    // 备份文本导出（内嵌 vault head，dump 二次加密）
    const backupText = await bridge.vault.exportBackupText();
    expect(backupText.startsWith('CRYHUB-BACKUP-1\n')).toBe(true);
    expect(backupText).not.toContain('真实群');
    expect(backupText).not.toContain('小明');

    // 锁定 / 错误密码 / 正确解锁
    await bridge.vault.lock();
    expect((await bridge.vault.status()).state).toBe('locked');
    await expect(bridge.vault.unlock('wrong')).rejects.toMatchObject({ message: '密码错误' });
    expect((await bridge.vault.status()).state).toBe('locked');
    const st1 = await bridge.vault.unlock('pw-one');
    expect(st1.state).toBe('unlocked');
    expect((await bridge.channels.list())[0]?.name).toBe('真实群');
    expect((await bridge.system.profile()).nickname).toBe('小明');
    expect((await bridge.channels.list()).length).toBe(1);

    // 改密
    await expect(bridge.vault.changePassword('bad-old', 'pw-two')).rejects.toMatchObject({ message: '原密码错误' });
    await bridge.vault.changePassword('pw-one', 'pw-two');
    await bridge.vault.lock();
    await expect(bridge.vault.unlock('pw-one')).rejects.toBeTruthy();
    expect((await bridge.vault.unlock('pw-two')).state).toBe('unlocked');
    expect((await bridge.vault.setAutoLock(10)).autoLockMinutes).toBe(10);

    // 备份恢复到全新实例（新库前缀）
    const backup2 = await bridge.vault.exportBackupText();
    await bridge.vault.lock();
    const prefixB = uniquePrefix('b');
    const restored = createRealBridge({ dbPrefix: prefixB, autoConnect: false, argon: LOW_ARGON });
    expect((await restored.vault.status()).state).toBe('uninitialized');
    await expect(restored.vault.importBackupText('wrong', backup2)).rejects.toMatchObject({ message: '备份密码错误或文件已损坏' });
    const imported = await restored.vault.importBackupText('pw-two', backup2);
    expect(imported.state).toBe('locked');
    expect(imported.spaceId).toBe('default');
    expect(imported.passwordHint).toBe('宠物名');
    const restoredState = await restored.vault.unlock('pw-two');
    expect(restoredState.state).toBe('unlocked');
    const restoredChannels = await restored.channels.list();
    expect(restoredChannels.map((c) => c.name)).toEqual(['真实群']);
    expect(restoredChannels[0]?.id).toBe(ch.id);
    const restoredFiles = await restored.personalFiles.listFiles(null);
    expect(restoredFiles.map((f) => f.name).sort()).toEqual(['hello.md', 'only.bin', 'x.pdf']);
    const restoredPreview = await restored.personalFiles.previewFile(restoredFiles.find((f) => f.name === 'hello.md')!.id);
    expect(restoredPreview.text).toContain('真实标题');
    expect((await restored.system.profile()).nickname).toBe('小明');
    expect((await restored.relay.networks()).length).toBe(1);

    // 再次导入到同一已初始化空间（锁定态允许覆盖恢复）
    await bridge.vault.lock();
  });

  it('另一实例导入邀请加入信道（真实 RSA/RSA 导出包互通）', async () => {
    const bridgeA = createRealBridge({ dbPrefix: uniquePrefix('ia'), autoConnect: false, argon: LOW_ARGON });
    await bridgeA.vault.createWithOptions('pwA', 'hintA', { nickname: '', chatDir: '', filesDir: '' });
    await bridgeA.relay.upsertNetwork({
      id: 'netA',
      name: 'A 网络',
      host: '10.0.0.1',
      port: 8443,
      wsPort: 8444,
      channelId: '',
      insecure: false,
      serverName: 'relay.example',
      tlsCaFile: '',
    });
    const chA = await bridgeA.channels.create('跨端群', 'netA');
    const invite = await bridgeA.channels.exportInvite(chA.id);

    const bridgeB = createRealBridge({ dbPrefix: uniquePrefix('ib'), autoConnect: false, argon: LOW_ARGON });
    await bridgeB.vault.create('pwB', 'hintB');
    const importedCh = await bridgeB.channels.importInvite(invite.link);
    expect(importedCh.id).toBe(chA.id);
    expect(importedCh.name).toBe('跨端群');
    expect(importedCh.role).toBe('member');
    expect(importedCh.networkId).toBeTruthy();
    const netsB = await bridgeB.relay.networks();
    expect(netsB.some((n) => n.host === '10.0.0.1' && n.port === 8443)).toBe(true);
    await expect(bridgeB.channels.importInvite(invite.file)).rejects.toMatchObject({ code: 'ALREADY_JOINED' });
    // 导入损坏邀请
    await expect(bridgeB.channels.importInvite('cryhub://invite/garbage')).rejects.toMatchObject({ code: 'CHANNEL_INVALID' });
    await bridgeA.vault.lock();
    await bridgeB.vault.lock();
  });

  it('数据空间：锁定态新建/切换，独立密码与提示词', async () => {
    const bridge = createRealBridge({ dbPrefix: uniquePrefix('sp'), autoConnect: false, argon: LOW_ARGON });
    await bridge.vault.createWithOptions('space-default-pw', '默认提示', { nickname: '', chatDir: '', filesDir: '' });
    await expect(bridge.vault.createSpace('非法态')).rejects.toMatchObject({ message: '请先锁定保险库再管理数据空间' });
    await bridge.vault.lock();
    const created = await bridge.vault.createSpace('工作空间');
    expect(created.state).toBe('uninitialized');
    expect(created.spaceName).toBe('工作空间');
    expect(created.spaceId).not.toBe('default');
    const spaces = await bridge.vault.listSpaces();
    expect(spaces.length).toBe(2);
    expect(spaces.find((s) => s.id === created.spaceId)?.active).toBe(true);
    await expect(bridge.vault.switchSpace('missing')).rejects.toMatchObject({ message: '数据空间不存在' });
    expect((await bridge.vault.status()).spaceId).toBe(created.spaceId);

    // 新空间独立密码
    await bridge.vault.createWithOptions('space-work-pw', '工作提示', { nickname: '', chatDir: '', filesDir: '' });
    await bridge.vault.lock();
    const switched = await bridge.vault.switchSpace('default');
    expect(switched.spaceId).toBe('default');
    expect(switched.state).toBe('locked');
    expect(switched.passwordHint).toBe('默认提示');
    await expect(bridge.vault.unlock('space-work-pw')).rejects.toBeTruthy();
    expect((await bridge.vault.unlock('space-default-pw')).state).toBe('unlocked');
    await bridge.vault.lock();
  });

  it('createBridge 选择器：mock / real 模式', async () => {
    const mock = createBridge('mock', { autoAckMs: 0 });
    expect((await mock.app.info()).wailsVersion).toBe('mock');
    const real = createBridge('real', { socketFactory: () => { throw new Error('no'); } });
    expect((await real.app.info()).wailsVersion).toBe('mobile');
    await real.vault.lock();
  });
});
