import 'fake-indexeddb/auto';
import { describe, expect, it, beforeAll } from 'vitest';
import {
  initCrypto,
  randomBytes,
  base64Encode,
  base64Decode,
  concatBytes,
  bytesToHex,
  utf8,
  seal,
  open,
  CHUNK_SIZE,
} from '@/core/crypto';
import {
  MetaStorage,
  SpaceStorage,
  spaceDbName,
  createVaultHead,
  unlockVaultHead,
  rewrapVaultHead,
  verifyVaultHead,
  VaultError,
  deriveVaultKeys,
  sealRecord,
  openRecord,
  recordAAD,
  type VaultHeadRecord,
} from '@/core/storage';
import { sealBackup, openBackup, BackupError, BACKUP_MAGIC, type BackupDump } from '@/core/backup/backup';
import { openDatabase, idbGetAllEntries } from '@/core/storage/idb';

beforeAll(async () => {
  await initCrypto();
});

const LOW_ARGON = { memoryKiB: 1024, time: 1, threads: 1 };

function uniquePrefix(): string {
  return `test-${bytesToHex(randomBytes(6))}`;
}

async function rawDumpAll(dbName: string): Promise<string> {
  const db = await openDatabase(dbName, 1, () => undefined);
  try {
    const names = Array.from(db.objectStoreNames);
    const parts: string[] = [];
    for (const store of names) {
      const entries = await idbGetAllEntries(db, store);
      for (const e of entries) {
        parts.push(String(e.key));
        const v = e.value as unknown;
        if (v instanceof Uint8Array) parts.push(bytesToHex(v));
        else if (v instanceof ArrayBuffer) parts.push(bytesToHex(new Uint8Array(v)));
        else parts.push(JSON.stringify(v));
      }
    }
    return parts.join('\n');
  } finally {
    db.close();
  }
}

describe('Vault 头与密钥派生', () => {
  it('create / unlock / 错误密码 / 篡改 / 身份公钥一致', async () => {
    const { head, keys } = await createVaultHead('correct horse', 'default', { argon: LOW_ARGON });
    verifyVaultHead(head);
    expect(head.version).toBe(1);
    expect(head.argon).toEqual(LOW_ARGON);
    expect(head.identityPub).toBe(base64Encode(keys.identity.ed25519Pub));
    expect(head.boxPub).toBe(base64Encode(keys.identity.x25519Pub));
    expect(head.wrappedMasterKey).toBeTruthy();

    const unlocked = await unlockVaultHead(head, 'correct horse', 'default');
    expect(unlocked.storeKey).toEqual(keys.storeKey);
    expect(unlocked.blobKey).toEqual(keys.blobKey);
    expect(unlocked.backupKey).toEqual(keys.backupKey);
    expect(unlocked.identity.ed25519Pub).toEqual(keys.identity.ed25519Pub);

    await expect(unlockVaultHead(head, 'wrong', 'default')).rejects.toMatchObject({ code: 'INVALID_PASSWORD' });

    // 头部篡改被校验和发现
    const tampered: VaultHeadRecord = { ...head, createdAt: head.createdAt + 1 };
    await expect(unlockVaultHead(tampered, 'correct horse', 'default')).rejects.toMatchObject({ code: 'CORRUPT' });

    // 换空间 AAD 绑定 → 解包失败
    await expect(unlockVaultHead(head, 'correct horse', 'other-space')).rejects.toMatchObject({ code: 'INVALID_PASSWORD' });
  });

  it('修改密码仅重包 MasterKey，数据密钥不变', async () => {
    const { head, keys } = await createVaultHead('old-pass', 'default', { argon: LOW_ARGON });
    const nextHead = await rewrapVaultHead(head, keys.masterKey, 'new-pass', 'default', { argon: LOW_ARGON });
    verifyVaultHead(nextHead);
    await expect(unlockVaultHead(head, 'new-pass', 'default')).rejects.toMatchObject({ code: 'INVALID_PASSWORD' });
    await expect(unlockVaultHead(nextHead, 'old-pass', 'default')).rejects.toMatchObject({ code: 'INVALID_PASSWORD' });
    const next = await unlockVaultHead(nextHead, 'new-pass', 'default');
    expect(next.masterKey).toEqual(keys.masterKey);
    expect(next.storeKey).toEqual(keys.storeKey);
  });
});

describe('加密本地存储（IndexedDB 不落明文）', () => {
  it('记录/消息/文件块全部密文落盘，扫描原始库无明文', async () => {
    const prefix = uniquePrefix();
    const spaceId = 'default';
    const { head, keys } = await createVaultHead('pw', spaceId, { argon: LOW_ARGON });
    const meta = new MetaStorage(indexedDB, `${prefix}-meta`);
    await meta.init();
    await meta.ensureDefaultSpace(1000);
    await meta.putVaultHead(spaceId, head);
    await meta.setHint(spaceId, '我的提示：宠物名');

    const space = await SpaceStorage.open(spaceId, { storeKey: keys.storeKey, blobKey: keys.blobKey }, { dbPrefix: prefix });
    const marker1 = 'TOP_SECRET_MESSAGE_MARKER_9f3a';
    const marker2 = '秘密文件名-预算表.xlsx';
    const marker3 = 'CHUNK_PLAINTEXT_MARKER_7c2d';

    await space.kvSet('channels', [{ id: 'ABCDEFGH12345678', name: '秘密信道名-测试', key: 'k' }]);
    await space.putMessage({
      id: '11111111-2222-4333-8444-555555555555',
      channelId: 'ABCDEFGH12345678',
      peerId: null,
      senderId: '0102030405060708',
      senderName: '张三',
      kind: 1,
      ts: 1700000000000,
      state: 'received',
      text: marker1,
      file: { name: marker2 },
      replyTo: null,
      targetId: null,
      recalled: false,
    });
    await space.putOutboxItem({
      msgId: '11111111-2222-4333-8444-555555555555',
      channelId: 'ABCDEFGH12345678',
      peerId: null,
      keyId: 1,
      kind: 1,
      ts: 1700000000000,
      ciphertext: base64Encode(utf8('cipher-out')),
      attempts: 0,
    });

    const fileId = 'aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee';
    const { dek, wrappedDek } = space.createDek(fileId);
    const payload = new Uint8Array(CHUNK_SIZE + 100);
    payload.fill(0x41);
    payload.set(utf8(marker3), 1000);
    const chunks = await space.writeEncryptedChunks('blobs', fileId, dek, payload);
    expect(chunks).toBe(2);
    await space.kvSet(`file:${fileId}`, { wrappedDek: base64Encode(wrappedDek), total: chunks, name: marker2 });

    // ---- 扫描原始 IndexedDB ----
    const raw = await rawDumpAll(spaceDbName(spaceId, prefix));
    expect(raw).not.toContain(marker1);
    expect(raw).not.toContain(marker2);
    expect(raw).not.toContain(marker3);
    expect(raw).not.toContain('秘密信道名');
    expect(raw).not.toContain('张三');
    // meta 库中的提示词按契约是明文元数据
    const metaDb = await openDatabase(`${prefix}-meta`, 1, () => undefined);
    const hints = await idbGetAllEntries(metaDb, 'hints');
    expect(hints.map((h) => h.value)).toContain('我的提示：宠物名');
    metaDb.close();
    // 密文记录存在
    expect(raw.length).toBeGreaterThan(100);

    // ---- 解密读取恢复 ----
    const kv = await space.kvGet<Array<{ name: string }>>('channels');
    expect(kv?.[0]?.name).toBe('秘密信道名-测试');
    const msgs = await space.listMessages('ABCDEFGH12345678', null);
    expect(msgs[0]?.text).toBe(marker1);
    expect((msgs[0]?.file as { name: string }).name).toBe(marker2);
    const rawChunks = await space.readEncryptedChunks('blobs', fileId, chunks);
    const parts = rawChunks.map((_, i) => i);
    expect(parts.length).toBe(2);

    space.close();
    meta.close();
  });

  it('记录 AAD 绑定 store/space/key，篡改与错位均解密失败', async () => {
    const prefix = uniquePrefix();
    const { keys } = await createVaultHead('pw', 'default', { argon: LOW_ARGON });
    const space = await SpaceStorage.open('default', { storeKey: keys.storeKey, blobKey: keys.blobKey }, { dbPrefix: prefix });
    await space.kvSet('alpha', { v: 'alpha-value' });
    const rawA = (await space.rawEntries('kv')).find((e) => e.key === 'alpha')!.value as { n: string; ct: string };
    await space.putSealedRecordRaw('kv', 'beta', rawA);
    await expect(space.kvGet('beta')).rejects.toThrow();
    // 篡改密文
    const bytes = base64Decode(rawA.ct);
    bytes[0] = bytes[0]! ^ 0xff;
    await space.putSealedRecordRaw('kv', 'tampered', { n: rawA.n, ct: base64Encode(bytes) });
    await expect(space.kvGet('tampered')).rejects.toThrow();
    expect((await space.kvGet<{ v: string }>('alpha'))?.v).toBe('alpha-value');
    space.close();

    // 不同空间同 key 的 AAD 不同
    const aadA = recordAAD('space-a', 'kv', 'k');
    const aadB = recordAAD('space-b', 'kv', 'k');
    expect(bytesToHex(aadA)).not.toBe(bytesToHex(aadB));
    const rec = sealRecord(keys.storeKey, 'space-a', 'kv', 'k', utf8('x'));
    expect(() => openRecord(keys.storeKey, 'space-b', 'kv', 'k', rec)).toThrow();
    expect(new TextDecoder().decode(openRecord(keys.storeKey, 'space-a', 'kv', 'k', rec))).toBe('x');
    // 直接 seal/open AAD 语义
    const box = seal(keys.storeKey, utf8('aad-bind'), aadA);
    expect(() => open(keys.storeKey, box, aadB)).toThrow();
    expect(concatBytes(aadA).length).toBeGreaterThan(0);
  });

  it('删除与去重存储（dedupe/outbox/transfers）', async () => {
    const prefix = uniquePrefix();
    const { keys } = await createVaultHead('pw', 'default', { argon: LOW_ARGON });
    const space = await SpaceStorage.open('default', { storeKey: keys.storeKey, blobKey: keys.blobKey }, { dbPrefix: prefix });
    await space.putMessage({
      id: 'm1', channelId: 'ABCDEFGH12345678', peerId: null, senderId: '0102030405060708', kind: 1, ts: 1, state: 'received', text: 'a', file: null,
    });
    await space.putMessage({
      id: 'm2', channelId: 'ABCDEFGH12345678', peerId: '1111111111111111', senderId: '0102030405060708', kind: 12, ts: 2, state: 'received', text: 'b', file: null,
    });
    expect((await space.listMessages('ABCDEFGH12345678', null)).length).toBe(1);
    expect((await space.listMessages('ABCDEFGH12345678', '1111111111111111')).length).toBe(1);
    await space.deleteConversationMessages('ABCDEFGH12345678', null);
    expect((await space.listMessages('ABCDEFGH12345678', null)).length).toBe(0);
    expect((await space.listMessages('ABCDEFGH12345678', '1111111111111111')).length).toBe(1);

    expect(await space.hasDedupe('0102030405060708', 'abcdef')).toBe(false);
    await space.markDedupe('0102030405060708', 'abcdef', 100);
    expect(await space.hasDedupe('0102030405060708', 'abcdef')).toBe(true);
    await space.putSealedJson('transfers', 't1', { id: 't1', channelId: 'ABCDEFGH12345678' });
    expect((await space.listSealedJson<{ id: string }>('transfers'))[0]?.value.id).toBe('t1');
    await space.deleteSealed('transfers', 't1');
    expect((await space.listSealedJson('transfers')).length).toBe(0);
    space.close();
  });

  it('备份 sealBackup/openBackup：密码错误与篡改均拒绝', async () => {
    const { head, keys } = await createVaultHead('backup-pass', 'default', { argon: LOW_ARGON });
    const dump: BackupDump = {
      format: 1,
      spaceId: 'default',
      spaceName: '默认空间',
      hint: '提示词',
      settings: { language: 'zh-CN' },
      createdAt: 1700000000000,
      stores: { kv: [['k', { n: 'n', ct: 'ct' }]], messages: [], outbox: [], dedupe: [], transfers: [], personal_meta: [], blobs: [['b', 'AAAA']], personal_blobs: [] },
    };
    const text = await sealBackup(keys.masterKey, head, dump, 1700000000000);
    expect(text.startsWith(`${BACKUP_MAGIC}\n`)).toBe(true);
    expect(text).not.toContain('默认空间');
    expect(text).not.toContain('提示词');

    const opened = await openBackup('backup-pass', text);
    expect(opened.dump).toEqual(dump);
    expect(opened.masterKey).toEqual(keys.masterKey);
    expect(opened.hint).toBe('提示词');

    await expect(openBackup('wrong-pass', text)).rejects.toMatchObject({ code: 'INVALID_PASSWORD' });
    await expect(openBackup('backup-pass', text.replace('CRYHUB-BACKUP-1', 'CRYHUB-BACKUP-2'))).rejects.toBeInstanceOf(BackupError);
    // 篡改密文
    const parsed = JSON.parse(text.slice(BACKUP_MAGIC.length + 1));
    parsed.sealed = base64Encode(new Uint8Array([1, 2, 3]));
    await expect(openBackup('backup-pass', `${BACKUP_MAGIC}\n${JSON.stringify(parsed)}`)).rejects.toMatchObject({ code: 'CORRUPT' });
    deriveVaultKeys(keys.masterKey);
  });
});
