/**
 * 每数据空间独立 IndexedDB 库 `cryhub-mobile-<spaceId>`。
 *
 * 所有值均为 XChaCha20-Poly1305 密文：
 *  - kv / messages / outbox / dedupe / transfers / personal_meta：`{n, ct}` 加密 JSON 记录；
 *  - blobs / personal_blobs：原始块密文字节（nonce||ct||tag），密钥为按文件包裹的 DEK。
 */
import { CHUNK_SIZE, sealWithNonce, chunkNonce, blobChunkAAD, wrapDEK, randomBytes } from '../crypto';
import type { Bytes } from '../crypto';
import {
  idbClear,
  idbDelete,
  idbDeleteAll,
  idbGet,
  idbGetAllEntries,
  idbPut,
  openDatabase,
} from './idb';
import { openJson, sealJson, type SealedRecord } from './vault';
import { fileIdToBytes, localBlobPrefix } from './blobCrypt';

export const SPACE_DB_VERSION = 1;
export const SPACE_STORES = [
  'kv',
  'messages',
  'blobs',
  'outbox',
  'dedupe',
  'personal_meta',
  'personal_blobs',
  'transfers',
] as const;

export type SpaceStoreName = (typeof SPACE_STORES)[number];

export const DEDUPE_MAX_ENTRIES = 200_000;

export interface SpaceKeys {
  storeKey: Uint8Array;
  blobKey: Uint8Array;
}

export interface StoredMessage {
  id: string;
  channelId: string;
  peerId: string | null;
  senderId: string;
  senderName?: string;
  kind: number;
  ts: number;
  /** 本机收发时间（ms）：收到消息为本地接收时间，自己发送为本地发送时间；旧记录缺省回退 ts。 */
  localTs?: number;
  state: string;
  mine?: boolean;
  text: string | null;
  file?: unknown | null;
  replyTo?: string | null;
  targetId?: string | null;
  recalled?: boolean;
  /** 群聊发送回执：服务端 Ack 中已入队接收的在线成员 ID 列表。 */
  deliveredTo?: string[];
  /** 阅后即焚时长（秒）：0/缺省=普通；1..30。 */
  ttlSec?: number;
  /** 阅后即焚状态：缺省=普通（none）；到期后置为 burned（保留 tombstone）。 */
  burnState?: 'counting' | 'burned';
  /** 阅后即焚锚点（ms）：发送=本地发送时间，接收=本地接收时间。 */
  burnAnchorTs?: number;
  /** 到期时间（ms）= burnAnchorTs + ttlSec*1000；仅 counting 时有意义。 */
  burnAt?: number;
}

export interface StoredOutboxItem {
  msgId: string;
  channelId: string;
  peerId: string | null;
  keyId: number;
  kind: number;
  ts: number;
  ciphertext: string; // base64
  targetId?: string | null;
  attempts: number;
  /** 下次允许重发的时间戳（ms）；0/缺省表示立即可发（等待对方上线后触发）。 */
  nextTryAt?: number;
}

export interface StoredTransfer {
  id: string;
  channelId: string;
  peerId?: string | null;
  [key: string]: unknown;
}

export function spaceDbName(spaceId: string, prefix = 'cryhub-mobile'): string {
  return `${prefix}-${spaceId}`;
}

export function conversationKey(channelId: string, peerId: string | null | undefined): string {
  return `${channelId.toUpperCase()}:${(peerId ?? '').toLowerCase()}`;
}

export class SpaceStorage {
  readonly storeKey: Uint8Array;
  readonly blobKey: Uint8Array;

  private constructor(
    private readonly db: IDBDatabase,
    readonly spaceId: string,
    storeKey: Uint8Array,
    blobKey: Uint8Array,
  ) {
    // 拷贝密钥，避免锁定清零 VaultKeys 时影响进行中的存储操作。
    this.storeKey = new Uint8Array(storeKey);
    this.blobKey = new Uint8Array(blobKey);
  }

  static async open(
    spaceId: string,
    keys: SpaceKeys,
    options: { factory?: IDBFactory; dbPrefix?: string } = {},
  ): Promise<SpaceStorage> {
    const db = await openDatabase(
      spaceDbName(spaceId, options.dbPrefix),
      SPACE_DB_VERSION,
      (upgradeDb) => {
        for (const name of SPACE_STORES) {
          if (!upgradeDb.objectStoreNames.contains(name)) upgradeDb.createObjectStore(name);
        }
      },
      options.factory ?? indexedDB,
    );
    return new SpaceStorage(db, spaceId, keys.storeKey, keys.blobKey);
  }

  close(): void {
    this.db.close();
  }

  /* ---------------- 加密 JSON 记录 ---------------- */

  async putSealedJson<T>(store: SpaceStoreName, key: string, value: T): Promise<void> {
    const rec = sealJson(this.storeKey, this.spaceId, store, key, value);
    await idbPut(this.db, store, rec, key);
  }

  async getSealedJson<T>(store: SpaceStoreName, key: string): Promise<T | undefined> {
    const rec = await idbGet<SealedRecord>(this.db, store, key);
    if (rec === undefined) return undefined;
    return openJson<T>(this.storeKey, this.spaceId, store, key, rec);
  }

  async listSealedJson<T>(store: SpaceStoreName, keyPrefix = ''): Promise<Array<{ key: string; value: T }>> {
    const entries = await idbGetAllEntries<SealedRecord>(this.db, store);
    const out: Array<{ key: string; value: T }> = [];
    for (const entry of entries) {
      const key = String(entry.key);
      if (keyPrefix && !key.startsWith(keyPrefix)) continue;
      const rec = entry.value;
      if (!rec || typeof rec !== 'object' || typeof (rec as SealedRecord).ct !== 'string') continue;
      out.push({ key, value: openJson<T>(this.storeKey, this.spaceId, store, key, rec) });
    }
    return out;
  }

  async deleteSealed(store: SpaceStoreName, key: string): Promise<void> {
    await idbDelete(this.db, store, key);
  }

  /** 备份恢复/迁移：直接写入已加密的原始记录（不重新加密）。 */
  async putSealedRecordRaw(store: SpaceStoreName, key: string, record: SealedRecord): Promise<void> {
    await idbPut(this.db, store, record, key);
  }

  /** 清空全部 object store（备份恢复前调用）。 */
  async clearAllStores(): Promise<void> {
    for (const store of SPACE_STORES) await idbClear(this.db, store);
  }

  async deleteSealedMany(store: SpaceStoreName, keys: string[]): Promise<void> {
    await idbDeleteAll(this.db, store, keys);
  }

  async countSealed(store: SpaceStoreName): Promise<number> {
    const entries = await idbGetAllEntries(this.db, store);
    return entries.length;
  }

  /* ---------------- kv ---------------- */

  kvGet<T>(key: string): Promise<T | undefined> {
    return this.getSealedJson<T>('kv', key);
  }

  kvSet<T>(key: string, value: T): Promise<void> {
    return this.putSealedJson('kv', key, value);
  }

  kvDelete(key: string): Promise<void> {
    return this.deleteSealed('kv', key);
  }

  /* ---------------- messages ---------------- */

  private messageStoreKey(channelId: string, peerId: string | null | undefined, messageId: string): string {
    return `${conversationKey(channelId, peerId)}|${messageId}`;
  }

  async putMessage(msg: StoredMessage): Promise<void> {
    const key = this.messageStoreKey(msg.channelId, msg.peerId, msg.id);
    await this.putSealedJson('messages', key, msg);
  }

  async getMessage(channelId: string, peerId: string | null | undefined, messageId: string): Promise<StoredMessage | undefined> {
    return this.getSealedJson<StoredMessage>('messages', this.messageStoreKey(channelId, peerId, messageId));
  }

  async listMessages(channelId: string, peerId: string | null | undefined): Promise<StoredMessage[]> {
    const prefix = `${conversationKey(channelId, peerId)}|`;
    const rows = await this.listSealedJson<StoredMessage>('messages', prefix);
    const items = rows.map((r) => r.value);
    // 时间倒序（新在前）：按本机收发时间（localTs 缺省回退 ts），同时间按 id 倒序。
    items.sort((a, b) => {
      const at = a.localTs && a.localTs > 0 ? a.localTs : a.ts;
      const bt = b.localTs && b.localTs > 0 ? b.localTs : b.ts;
      return at !== bt ? bt - at : a.id < b.id ? 1 : a.id > b.id ? -1 : 0;
    });
    return items;
  }

  async deleteMessage(channelId: string, peerId: string | null | undefined, messageId: string): Promise<void> {
    await this.deleteSealed('messages', this.messageStoreKey(channelId, peerId, messageId));
  }

  async deleteConversationMessages(channelId: string, peerId: string | null | undefined): Promise<void> {
    const prefix = `${conversationKey(channelId, peerId)}|`;
    const rows = await this.listSealedJson<StoredMessage>('messages', prefix);
    await this.deleteSealedMany(
      'messages',
      rows.map((r) => r.key),
    );
  }

  /** 列出所有已到期的阅后即焚消息（burnState='counting' 且 burnAt<=nowMs）。 */
  async listDueBurnMessages(nowMs: number): Promise<StoredMessage[]> {
    const rows = await this.listSealedJson<StoredMessage>('messages');
    const out: StoredMessage[] = [];
    for (const row of rows) {
      const m = row.value;
      if (!m || m.burnState !== 'counting') continue;
      if (typeof m.burnAt !== 'number' || m.burnAt <= 0) continue;
      if (m.burnAt <= nowMs) out.push(m);
    }
    out.sort((a, b) => (a.burnAt ?? 0) - (b.burnAt ?? 0));
    return out;
  }

  /** 列出仍在倒计时的阅后即焚消息（用于解锁/重启后重建定时器）。 */
  async listCountingBurnMessages(): Promise<StoredMessage[]> {
    const rows = await this.listSealedJson<StoredMessage>('messages');
    return rows
      .map((r) => r.value)
      .filter((m) => m && m.burnState === 'counting' && typeof m.burnAt === 'number' && m.burnAt > 0)
      .sort((a, b) => (a.burnAt ?? 0) - (b.burnAt ?? 0));
  }

  /* ---------------- outbox ---------------- */

  async putOutboxItem(item: StoredOutboxItem): Promise<void> {
    const key = `${conversationKey(item.channelId, item.peerId)}|${item.msgId}`;
    await this.putSealedJson('outbox', key, item);
  }

  async listOutboxItems(): Promise<StoredOutboxItem[]> {
    const rows = await this.listSealedJson<StoredOutboxItem>('outbox');
    return rows.map((r) => r.value).sort((a, b) => a.ts - b.ts);
  }

  async getOutboxItem(channelId: string, peerId: string | null | undefined, msgId: string): Promise<StoredOutboxItem | undefined> {
    return this.getSealedJson<StoredOutboxItem>('outbox', `${conversationKey(channelId, peerId)}|${msgId}`);
  }

  async deleteOutboxItem(channelId: string, peerId: string | null | undefined, msgId: string): Promise<void> {
    await this.deleteSealed('outbox', `${conversationKey(channelId, peerId)}|${msgId}`);
  }

  /** 按 msgId 删除 outbox 项（不依赖 channelId/peerId；阅后即焚销毁时撤销待发内容）。 */
  async deleteOutboxByMsgId(msgId: string): Promise<void> {
    const rows = await this.listSealedJson<StoredOutboxItem>('outbox');
    const keys = rows.filter((r) => r.value?.msgId === msgId).map((r) => r.key);
    if (keys.length > 0) await this.deleteSealedMany('outbox', keys);
  }

  /* ---------------- dedupe ---------------- */

  async hasDedupe(senderId: string, msgId: string): Promise<boolean> {
    const rec = await this.getSealedJson<{ seenAt: number }>('dedupe', `${senderId}:${msgId}`);
    return rec !== undefined;
  }

  async markDedupe(senderId: string, msgId: string, now = Date.now()): Promise<void> {
    await this.putSealedJson('dedupe', `${senderId}:${msgId}`, { seenAt: now });
    const rows = await this.listSealedJson<{ seenAt: number }>('dedupe');
    if (rows.length > DEDUPE_MAX_ENTRIES) {
      rows.sort((a, b) => (a.value.seenAt ?? 0) - (b.value.seenAt ?? 0));
      const remove = rows.slice(0, rows.length - DEDUPE_MAX_ENTRIES).map((r) => r.key);
      await this.deleteSealedMany('dedupe', remove);
    }
  }

  /* ---------------- 原始密文块（blobs / personal_blobs） ---------------- */

  async putRawBlob(store: 'blobs' | 'personal_blobs', key: string, bytes: Uint8Array): Promise<void> {
    await idbPut(this.db, store, bytes, key);
  }

  async getRawBlob(store: 'blobs' | 'personal_blobs', key: string): Promise<Uint8Array | undefined> {
    const v = await idbGet<Uint8Array>(this.db, store, key);
    return v === undefined ? undefined : v instanceof Uint8Array ? v : new Uint8Array(v);
  }

  async deleteRawBlob(store: 'blobs' | 'personal_blobs', key: string): Promise<void> {
    await idbDelete(this.db, store, key);
  }

  async deleteRawBlobs(store: 'blobs' | 'personal_blobs', keys: string[]): Promise<void> {
    await idbDeleteAll(this.db, store, keys);
  }

  async listRawBlobKeys(store: 'blobs' | 'personal_blobs', prefix = ''): Promise<string[]> {
    const entries = await idbGetAllEntries(this.db, store);
    return entries.map((e) => String(e.key)).filter((k) => !prefix || k.startsWith(prefix));
  }

  async clearRawBlobFile(store: 'blobs' | 'personal_blobs', fileId: string): Promise<void> {
    const prefix = `${fileId}|`;
    const keys = await this.listRawBlobKeys(store, prefix);
    if (keys.length > 0) await this.deleteRawBlobs(store, keys);
  }

  /* ---------------- raw inspection（测试/验证用） ---------------- */

  async rawEntries(store: SpaceStoreName): Promise<Array<{ key: string; value: unknown }>> {
    const entries = await idbGetAllEntries(this.db, store);
    return entries.map((e) => ({ key: String(e.key), value: e.value }));
  }

  /**
   * 分块加密写入本地 blob（返回写入的块数）。用于个人文件/出站附件入库。
   */
  async writeEncryptedChunks(
    store: 'blobs' | 'personal_blobs',
    fileId: string,
    dek: Uint8Array,
    plain: Uint8Array,
    chunkSize: number = CHUNK_SIZE,
  ): Promise<number> {
    const idBytes = fileIdToBytes(fileId);
    const total = plain.length === 0 ? 0 : Math.ceil(plain.length / chunkSize);
    const prefix = localBlobPrefix(idBytes);
    for (let i = 0; i < total; i += 1) {
      const part = plain.subarray(i * chunkSize, Math.min(plain.length, (i + 1) * chunkSize));
      const nonce = chunkNonce(prefix, i);
      const ct = sealWithNonce(dek, nonce, part, blobChunkAAD(idBytes, i, total));
      const out = new Uint8Array(nonce.length + ct.length);
      out.set(nonce, 0);
      out.set(ct, nonce.length);
      await this.putRawBlob(store, `${fileId}|${i}`, out);
    }
    return total;
  }

  async readEncryptedChunks(store: 'blobs' | 'personal_blobs', fileId: string, total: number): Promise<Uint8Array[]> {
    const out: Uint8Array[] = [];
    for (let i = 0; i < total; i += 1) {
      const chunk = await this.getRawBlob(store, `${fileId}|${i}`);
      if (!chunk) throw new Error('blob chunk missing');
      out.push(chunk);
    }
    return out;
  }

  /** 为新文件生成 DEK 并包裹（返回 48B wrappedDEK 与内存 DEK）。 */
  createDek(fileId: string): { dek: Uint8Array; wrappedDek: Uint8Array } {
    const dek = randomBytes(32);
    const wrappedDek = wrapDEK(this.blobKey, dek, fileIdToBytes(fileId));
    return { dek, wrappedDek };
  }
}

export type { Bytes };
