import { afterEach, beforeEach, describe, expect, it } from 'vitest';
import { createPinia, setActivePinia } from 'pinia';
import {
  createBridge,
  setBridge,
  resetBridge,
  onEvent,
  type CryHubBridge,
} from '@/api';
import {
  setupStoreListeners,
  useVaultStore,
  useSettingsStore,
  useRelayStore,
  useChannelStore,
  useChatStore,
  useTransferStore,
  usePersonalStore,
  usePreviewStore,
  useSearchStore,
  useToastStore,
  useUpdateStore,
  conversationKey,
} from '@/stores';
import { openChannelBundle } from '@/core/crypto/invite';
import { bytesToHex } from '@/core/crypto';

let bridge: CryHubBridge;
let dispose: () => void;

beforeEach(async () => {
  setActivePinia(createPinia());
  bridge = createBridge('mock', { autoAckMs: 0, autoTransferMs: 0 });
  setBridge(bridge, 'mock');
  dispose = setupStoreListeners(bridge);
});

afterEach(() => {
  dispose();
  resetBridge();
});

describe('Stores × MockBridge 完整交互链路', () => {
  it('设密 → 网络/信道 → 群聊/单聊/搜索 → 附件/转发 → 个人文件/预览 → 锁定清理', async () => {
    const vault = useVaultStore();
    const settings = useSettingsStore();
    const relay = useRelayStore();
    const channels = useChannelStore();
    const chat = useChatStore();
    const transfers = useTransferStore();
    const personal = usePersonalStore();
    const preview = usePreviewStore();
    const search = useSearchStore();
    const toast = useToastStore();
    const update = useUpdateStore();

    // ---- 启动 / 设密 ----
    const st0 = await vault.init();
    expect(st0.state).toBe('uninitialized');
    expect(vault.uninitialized).toBe(true);
    expect(vault.spaces.length).toBe(1);
    const defaults = await vault.setup();
    expect(defaults.nickname).toMatch(/^匿名用户\d{4}$/);

    await expect(vault.create('pw', '')).rejects.toBeTruthy();
    const st1 = await vault.create('pw123456', '我的宠物名', { nickname: '小明' });
    expect(st1.state).toBe('unlocked');
    expect(vault.unlocked).toBe(true);
    expect(vault.passwordHint).toBe('我的宠物名');
    await settings.load();
    expect(settings.nickname).toBe('小明');

    // ---- 网络与连接 ----
    await relay.load();
    expect(relay.relayState.state).toBe('disconnected');
    const net = await relay.upsertNetwork({
      id: '',
      name: '本地中继',
      host: '127.0.0.1',
      port: 8080,
      wsPort: 8081,
      channelId: '',
      insecure: true,
      serverName: '',
      tlsCaFile: '',
    });
    expect(net.id).toBeTruthy();
    expect(relay.networks.length).toBe(1);
    expect(relay.testing).toBe(false);
    const testRes = await relay.testNetwork({ ...net });
    expect(testRes.ok).toBe(true);

    // ---- 信道创建 / SAS / 邀请 ----
    const ch = await channels.create('测试群', net.id);
    expect(ch.id.length).toBe(16);
    expect(ch.memberCount).toBe(2);
    expect(ch.networkId).toBe(net.id);
    expect(channels.channels.length).toBe(1);
    const members = await channels.loadMembers(ch.id);
    expect(members.length).toBe(2);
    expect(members.find((m) => m.isSelf)?.displayName).toBe('小明');
    const peer = members.find((m) => !m.isSelf)!;
    expect(peer.status).toBe('online');
    const sas = await channels.loadSas(ch.id);
    expect(sas.ready).toBe(true);
    expect(sas.code).toMatch(/^\d{4}-\d{4}-\d{4}-\d{4}-\d{4}-\d{4}$/);
    const verified = await channels.verifySas(ch.id, sas.code);
    expect(verified.state).toBe('verified');
    const conflict = await channels.verifySas(ch.id, '0000-0000-0000-0000-0000-0000');
    expect(conflict.state).toBe('conflict');
    expect(toast.items.some((t) => t.code === 'MEMBER_CONFLICT')).toBe(true);

    const invite = await channels.exportInvite(ch.id);
    expect(invite.link.startsWith('cryhub://invite/')).toBe(true);
    expect(invite.file).toBe(invite.link.slice('cryhub://invite/'.length));
    expect(invite.network.channelId).toBe('');
    const opened = openChannelBundle(invite.link);
    expect(opened.channel.id).toBe(ch.id);
    expect(opened.chatKeys.privateKey).toContain('RSA PRIVATE KEY');
    expect(invite.expiresAt).toBeGreaterThan(Date.now());
    expect(invite.ownerFingerprint).toBeTruthy();
    await expect(channels.importInvite(invite.link)).rejects.toMatchObject({ code: 'ALREADY_JOINED' });
    await expect(channels.importInvite('not-an-invite')).rejects.toMatchObject({ code: 'CHANNEL_INVALID' });

    const renamed = await channels.rename(ch.id, '改名群');
    expect(renamed.name).toBe('改名群');
    const rotated = await channels.rotateKey(ch.id);
    expect(rotated.keyId).not.toBe(ch.keyId);

    // ---- 群聊消息 ----
    chat.setActiveConversation(ch.id, null);
    const groupConv = conversationKey(ch.id, null);
    const msg1 = await chat.send(ch.id, '大家好 hello-group');
    expect(msg1.state).toBe('sent');
    expect(msg1.mine).toBe(true);
    expect(msg1.senderName).toBe('小明');
    chat.upsertMessage(msg1, null);
    expect(chat.messagesByConversation[groupConv]?.length).toBe(1);
    await expect(chat.send(ch.id, '   ')).rejects.toMatchObject({ code: 'EMPTY_BODY' });
    const hist = await chat.loadHistory(ch.id, null);
    expect(hist.length).toBe(1);
    expect(hist[0]?.text).toBe('大家好 hello-group');

    // ---- 单聊 ----
    const dm = await chat.sendDirect(ch.id, peer.id, '单聊内容 dm-secret');
    expect(dm.kind).toBe(12);
    chat.upsertMessage(dm, peer.id);
    const dmConv = conversationKey(ch.id, peer.id);
    expect(chat.messagesByConversation[dmConv]?.length).toBe(1);
    const dmHist = await chat.loadHistory(ch.id, peer.id);
    expect(dmHist[0]?.text).toBe('单聊内容 dm-secret');
    await expect(chat.sendDirect(ch.id, 'deadbeefdeadbeef', 'hi')).rejects.toMatchObject({ code: 'TARGET_OFFLINE' });

    // 会话内搜索 & 全局搜索
    const hits = await search.search('hello-group');
    expect(hits.length).toBe(1);
    expect(hits[0]?.conversation).toBe('group');
    const hitsDm = await search.searchInConversation(ch.id, peer.id, 'dm-secret');
    expect(hitsDm.length).toBe(1);
    expect(hitsDm[0]?.message.text).toBe('单聊内容 dm-secret');
    expect((await search.search('不存在的关键词')).length).toBe(0);

    // 撤回
    await chat.recall(ch.id, msg1.id);
    expect((await chat.loadHistory(ch.id, null))[0]?.recalled).toBe(true);

    // ---- 文件附件 ----
    const mdBytes = new TextEncoder().encode('# 标题\n附件内容 ATTACH_MARKER');
    const [tf] = await transfers.sendUploads(ch.id, [{ name: 'notes.md', mime: 'text/markdown', bytes: mdBytes }]);
    expect(tf?.direction).toBe('out');
    expect(tf?.state).toBe('done');
    const atts = await transfers.loadAttachments(ch.id, null);
    expect(atts.length).toBe(1);
    expect(atts[0]?.previewKind).toBe('markdown');
    expect(atts[0]?.previewable).toBe(true);
    const all = await transfers.loadAllAttachments();
    expect(all.length).toBe(1);
    expect(all[0]?.channelName).toBe('改名群');

    const pv = await preview.openTransfer(tf!.id);
    expect(pv?.kind).toBe('markdown');
    expect(pv?.text).toContain('ATTACH_MARKER');
    expect(preview.isTextLike).toBe(true);
    expect(preview.error).toBeNull();

    // 非白名单格式拒绝预览
    const [pdf] = await transfers.sendUploads(ch.id, [
      { name: 'report.pdf', mime: 'application/pdf', bytes: new Uint8Array([0x25, 0x50, 0x44, 0x46]) },
    ]);
    expect(pdf?.state).toBe('done');
    const badPv = await preview.openTransfer(pdf!.id);
    expect(badPv).toBeNull();
    expect(preview.error).toBe('该格式暂不支持在线预览');

    // 转发到另一个信道
    const ch2 = await channels.create('二号群', net.id);
    const fwd = await transfers.forward(tf!.id, ch2.id);
    expect(fwd.id).not.toBe(tf!.id);
    expect(fwd.channelId).toBe(ch2.id);
    expect(fwd.state).toBe('done');
    const atts2 = await transfers.loadAttachments(ch2.id, null);
    expect(atts2.length).toBe(1);

    // ---- 个人文件 ----
    await personal.refresh(null);
    const dir = await personal.createDir('工作', null);
    expect(dir.parentId).toBeNull();
    const uploaded = await personal.uploadBytes(null, [
      { name: 'todo.txt', mime: 'text/plain', bytes: new TextEncoder().encode('待办 1\n待办 2') },
    ]);
    expect(uploaded[0]?.previewKind).toBe('text');
    await personal.loadFiles(null);
    expect(personal.currentFiles.some((f) => f.name === 'todo.txt')).toBe(true);
    const moved = await personal.moveFile(uploaded[0]!.id, dir.id);
    expect(moved.dirId).toBe(dir.id);
    const imported = await personal.importAttachment(tf!.id, dir.id);
    expect(imported.name).toBe('notes.md');
    expect(imported.sourceKind).toBe('attachment');
    expect(imported.sourceChannelId).toBe(ch.id);
    await personal.setCurrentDir(dir.id);
    await personal.loadFiles(dir.id);
    expect(personal.currentFiles.length).toBe(2);
    const pvPer = await preview.openPersonal(imported.id);
    expect(pvPer?.kind).toBe('markdown');
    expect(pvPer?.text).toContain('ATTACH_MARKER');
    const renamedFile = await personal.renameFile(imported.id, 'notes-renamed.md');
    expect(renamedFile.name).toBe('notes-renamed.md');
    await personal.deleteFile(imported.id);
    await expect(personal.deleteDir(dir.id, false)).rejects.toBeTruthy(); // 仍有 todo.txt
    await personal.deleteFile(uploaded[0]!.id);
    await personal.deleteDir(dir.id, false);
    expect(personal.dirs.some((d) => d.id === dir.id)).toBe(false);

    // ---- 设置 / 昵称 / 语言 / 通知 / 剪贴板 / 更新 ----
    const p1 = await settings.setProfile('  新昵称  ');
    expect(p1.nickname).toBe('新昵称');
    expect(settings.nickname).toBe('新昵称');
    const p2 = await settings.setChannelNickname(ch.id, '群里的小明');
    expect(p2.channelNicknames[ch.id]).toBe('群里的小明');
    await expect(settings.setChannelNickname('bad', 'x')).rejects.toMatchObject({ code: 'CHANNEL_INVALID' });
    await settings.setLanguage('en');
    expect(settings.language).toBe('en');
    await settings.setNotificationsEnabled(false);
    expect(settings.notifications.enabled).toBe(false);
    await settings.setNotificationsEnabled(true);
    await settings.setDebugCiphertext(true);
    expect(settings.debugCiphertext.enabled).toBe(true);

    const clip = await bridge.system.clipboardCopy('敏感文本', true);
    expect(clip.pending).toBe(true);
    expect(clip.sensitive).toBe(true);
    const clipState = await bridge.system.clipboardState();
    expect(clipState.pending).toBe(true);
    const canceled = await bridge.system.clipboardCancel();
    expect(canceled.pending).toBe(false);

    const notifyRes = await bridge.system.notify({ title: 't', body: 'b', channelId: ch.id, messageId: msg1.id });
    expect(notifyRes.transport).toBe('in-app');
    expect((await bridge.system.screenshotProtection()).supported).toBe(false);

    const upd = await update.check();
    expect(upd?.currentVersion).toBe('0.1.0');
    expect(update.hasUpdate).toBe(false);
    update.applyProgress({ phase: 'downloading', downloaded: 5, total: 10, percent: 50 });
    expect(update.percent).toBe(50);

    // ---- 事件订阅（非 store 组件用） ----
    const seen: string[] = [];
    const off = onEvent('channel:update', (c) => seen.push(c.name));
    await channels.rename(ch.id, '事件群');
    off();
    await channels.rename(ch.id, '事件群2');
    expect(seen).toEqual(['事件群']);

    // ---- 锁定清理敏感状态 ----
    expect(chat.messagesByConversation[groupConv]?.length).toBeGreaterThan(0);
    await vault.lock();
    expect(vault.locked).toBe(true);
    expect(channels.channels.length).toBe(0);
    expect(Object.keys(chat.messagesByConversation).length).toBe(0);
    expect(transfers.pendingAttachments.length).toBe(0);
    expect(personal.dirs.length).toBe(0);
    expect(preview.active).toBeNull();
    expect(search.results.length).toBe(0);

    // 错误密码解锁失败后仍为 locked
    await expect(vault.unlock('wrong-pass')).rejects.toMatchObject({ message: '密码错误' });
    expect(vault.locked).toBe(true);
    const unlocked = await vault.unlock('pw123456');
    expect(unlocked.state).toBe('unlocked');
    expect(vault.unlocked).toBe(true);
  });

  it('数据空间（锁定态新建/切换）与 toast 去重', async () => {
    const vault = useVaultStore();
    const toast = useToastStore();
    await vault.init();
    await vault.create('pw', '提示', { nickname: '' });
    await vault.lock();
    expect(vault.locked).toBe(true);
    const created = await vault.createSpace('工作空间');
    expect(created.spaceId).not.toBe('default');
    expect(created.state).toBe('uninitialized');
    expect(vault.spaces.length).toBe(2);
    const sw = await vault.switchSpace('default');
    expect(sw.spaceId).toBe('default');
    expect(sw.state).toBe('locked');
    await expect(vault.switchSpace('missing')).rejects.toBeTruthy();
    expect(vault.spaceId).toBe('default');

    toast.push({ code: 'INTERNAL', message: '重复错误' });
    toast.push({ code: 'INTERNAL', message: '重复错误' });
    expect(toast.items.filter((t) => t.message === '重复错误').length).toBe(1);
    toast.success('ok');
    expect(toast.items.some((t) => t.kind === 'success')).toBe(true);
    void bytesToHex;
  });
});
