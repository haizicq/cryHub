import 'fake-indexeddb/auto';
import { describe, expect, it, beforeAll } from 'vitest';
import {
  initCrypto,
  randomBytes,
  bytesToHex,
  channelId as deriveChannelId,
  keyId as deriveKeyId,
  deriveIdentity,
  memberId,
  newChannelKey,
  KindFileOffer,
  KindFileChunk,
  KindFileEnd,
  KindFileCtrl,
  CtrlAccept,
  CtrlReject,
  CtrlCancel,
  CtrlDone,
  CHUNK_SIZE,
} from '@/core/crypto';
import { generateChatRSAKeyPair } from '@/core/crypto/rsa';
import { parseOffer, parseCtrl, parseChunk, parseFileId, marshalCtrl } from '@/core/protocol/frames';
import type { RelaySession } from '@/core/net/relaySession';
import { TransferEngine, type TransferChannelContext } from '@/core/transfer/engine';
import { Bitmap } from '@/core/transfer/bitmap';
import { SpaceStorage, createVaultHead } from '@/core/storage';

beforeAll(async () => {
  await initCrypto();
});

class FakeSession {
  active = true;
  sent: Array<{ kind: number; payload: Uint8Array; targetId?: Uint8Array; msgId?: Uint8Array }> = [];
  isActive(): boolean {
    return this.active;
  }
  sendData(params: { kind: number; payload: Uint8Array; targetId?: Uint8Array; msgId?: Uint8Array }): string {
    if (!this.active) throw new Error('not active');
    if (!params.payload || params.payload.length === 0) throw new Error('empty payload');
    this.sent.push({ kind: params.kind, payload: params.payload, targetId: params.targetId, msgId: params.msgId });
    return `msg-${this.sent.length}`;
  }
}

async function setupChannel(session: FakeSession, selfIdHex: string, chatKeys: { privatePem: string; publicPem: string }) {
  const channelKey = newChannelKey();
  const chId = deriveChannelId(channelKey);
  const kid = deriveKeyId(channelKey);
  const ctx: TransferChannelContext = {
    channelId: chId,
    keyId: kid,
    channelKey,
    chatPrivatePem: chatKeys.privatePem,
    chatPublicPem: chatKeys.publicPem,
    session: session as unknown as RelaySession,
  };
  return ctx;
}

async function openStore(keys: { storeKey: Uint8Array; blobKey: Uint8Array }) {
  const prefix = `test-${bytesToHex(randomBytes(6))}`;
  const storage = await SpaceStorage.open('default', keys, { dbPrefix: prefix });
  return storage;
}

describe('Bitmap 位图续传', () => {
  it('set/clear/count/complete/missing/received/applyRanges', () => {
    const bm = new Bitmap(10);
    expect(bm.complete()).toBe(false);
    expect(bm.missing()).toEqual([{ start: 0, end: 10 }]);
    for (const i of [0, 1, 2, 5, 8, 9]) bm.set(i);
    expect(bm.count()).toBe(6);
    expect(bm.missing()).toEqual([
      { start: 3, end: 5 },
      { start: 6, end: 8 },
    ]);
    expect(bm.received()).toEqual([
      { start: 0, end: 3 },
      { start: 5, end: 6 },
      { start: 8, end: 10 },
    ]);
    const clone = bm.clone();
    clone.applyRanges([
      { start: 3, end: 5 },
      { start: 6, end: 8 },
    ]);
    expect(clone.complete()).toBe(true);
    clone.clear(4);
    expect(clone.has(4)).toBe(false);
    expect(clone.count()).toBe(9);
    // 序列化往返
    const restored = new Bitmap(10, bm.toBytes());
    expect(restored.count()).toBe(6);
    expect(() => {
      const bad = new Bitmap(3);
      bad.set(5);
      bad.set(-1);
      expect(bad.count()).toBe(0);
    }).not.toThrow();
  });
});

describe('文件传输 / 转发（真实引擎 + 加密存储）', () => {
  it('OFFER → CTRL ACCEPT → CHUNK → END → 校验完成 → CTRL DONE，且不落明文', async () => {
    const chatKeys = await generateChatRSAKeyPair();
    const senderId = bytesToHex(memberId(deriveIdentity(randomBytes(32)).ed25519Pub));
    const receiverId = bytesToHex(memberId(deriveIdentity(randomBytes(32)).ed25519Pub));
    const keys = await (await import('@/core/crypto')).deriveIdentity(randomBytes(32));
    void keys;

    const senderStorage = await openStore({ storeKey: randomBytes(32), blobKey: randomBytes(32) });
    const receiverStorage = await openStore({ storeKey: randomBytes(32), blobKey: randomBytes(32) });
    const senderSession = new FakeSession();
    const receiverSession = new FakeSession();
    const senderCtx = await setupChannel(senderSession, senderId, chatKeys);
    const receiverCtx = await setupChannel(receiverSession, receiverId, chatKeys);
    // 同一信道：共享 channelId/keyId/channelKey
    receiverCtx.channelId = senderCtx.channelId;
    receiverCtx.keyId = senderCtx.keyId;
    receiverCtx.channelKey = senderCtx.channelKey;

    const senderEvents: string[] = [];
    const receiverEvents: string[] = [];
    const senderEngine = new TransferEngine({
      storage: senderStorage,
      selfMemberId: senderId,
      resolveChannel: async (id) => (id === senderCtx.channelId ? senderCtx : null),
      onTransfer: (r) => senderEvents.push(`${r.state}:${r.chunksDone}`),
    });
    const receiverEngine = new TransferEngine({
      storage: receiverStorage,
      selfMemberId: receiverId,
      resolveChannel: async (id) => (id === receiverCtx.channelId ? receiverCtx : null),
      onTransfer: (r) => receiverEvents.push(`${r.state}:${r.chunksDone}`),
    });

    const marker = 'TRANSFER_PLAINTEXT_MARKER_9f2c';
    const data = new Uint8Array(CHUNK_SIZE + 512);
    data.fill(0x5a);
    data.set(new TextEncoder().encode(marker), CHUNK_SIZE - 100);
    const name = 'secret-report.txt';

    const [outRec] = await senderEngine.sendFiles(senderCtx.channelId, null, [{ name, mime: 'text/plain', bytes: data }]);
    expect(outRec!.state).toBe('offering');
    expect(outRec!.direction).toBe('out');
    expect(outRec!.chunksTotal).toBe(2);
    const offerFrame = senderSession.sent.find((f) => f.kind === KindFileOffer)!;
    const offer = parseOffer(offerFrame.payload);
    expect(offer.name).toBe(name);
    expect(offer.totalChunks).toBe(2);
    expect(offer.dekMode).toBe(1);
    expect(offer.peerId).toBeUndefined();

    // 接收端处理 OFFER（明文载荷来自上层解密）
    await receiverEngine.handleDecrypted({
      channelId: receiverCtx.channelId,
      senderId,
      kind: KindFileOffer,
      payload: offerFrame.payload,
      msgId: 'aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa',
    });
    const incoming = (await receiverEngine.list(receiverCtx.channelId))[0]!;
    expect(incoming.state).toBe('offering');
    expect(incoming.file.name).toBe(name);
    expect(incoming.peerId).toBeNull();

    // 接收端 accept → 发送 ACCEPT（缺失区间 = 全部）
    await receiverEngine.accept(incoming.id);
    const ctrlAcceptFrame = receiverSession.sent.find((f) => f.kind === KindFileCtrl)!;
    const ctrlAccept = parseCtrl(ctrlAcceptFrame.payload);
    expect(ctrlAccept.action).toBe(CtrlAccept);
    expect(ctrlAccept.ranges).toEqual([{ start: 0, end: 2 }]);

    // 发送端处理 ACCEPT → 发送 CHUNK × 2 + END
    await senderEngine.handleDecrypted({
      channelId: senderCtx.channelId,
      senderId: receiverId,
      kind: KindFileCtrl,
      payload: ctrlAcceptFrame.payload,
    });
    const chunksSent = senderSession.sent.filter((f) => f.kind === KindFileChunk);
    const endSent = senderSession.sent.find((f) => f.kind === KindFileEnd);
    expect(chunksSent.length).toBe(2);
    expect(endSent).toBeTruthy();
    expect(parseFileId(endSent!.payload)).toEqual(offer.fileId);
    // 块载荷结构
    const chunk0 = parseChunk(chunksSent[0]!.payload);
    expect(chunk0.index).toBe(0);
    expect(chunk0.total).toBe(2);
    expect(chunk0.cipher.length).toBeGreaterThan(16);

    // 投递 CHUNK / END 给接收端
    for (const f of chunksSent) {
      await receiverEngine.handleDecrypted({ channelId: receiverCtx.channelId, senderId, kind: KindFileChunk, payload: f.payload });
    }
    const partial = await receiverEngine.getRecord(incoming.id);
    expect(partial!.chunksDone).toBe(2);
    expect(partial!.bytesDone).toBe(data.length);
    expect(partial!.state).toBe('transferring');

    await receiverEngine.handleDecrypted({ channelId: receiverCtx.channelId, senderId, kind: KindFileEnd, payload: endSent!.payload });
    const doneIn = (await receiverEngine.getRecord(incoming.id))!;
    expect(doneIn.error).toBeNull();
    expect(doneIn.state).toBe('done');
    expect(doneIn.bytesDone).toBe(data.length);
    const doneCtrl = receiverSession.sent.filter((f) => f.kind === KindFileCtrl).at(-1)!;
    expect(parseCtrl(doneCtrl.payload).action).toBe(CtrlDone);
    // 接收端内存读回内容完全一致
    const received = await receiverEngine.readCompletedBytes(doneIn);
    expect(received.length).toBe(data.length);
    expect(bytesToHex(received)).toBe(bytesToHex(data));

    // 发送端收到 DONE
    await senderEngine.handleDecrypted({ channelId: senderCtx.channelId, senderId: receiverId, kind: KindFileCtrl, payload: doneCtrl.payload });
    expect((await senderEngine.getRecord(outRec!.id))!.state).toBe('done');

    // ---- 转发（内存解密→目标重加密发送）：新 fileId、内容一致、原记录不受影响 ----
    const forwarded = await senderEngine.sendContent(senderCtx.channelId, null, {
      name: doneIn.file.name,
      mime: doneIn.file.mime,
      bytes: await receiverEngine.readCompletedBytes(doneIn),
    });
    expect(forwarded.id).not.toBe(incoming.id);
    expect(forwarded.chunksTotal).toBe(2);
    expect(forwarded.state).toBe('offering');

    // ---- 落盘扫描：不出现明文文件名/内容标记 ----
    const scan = async (storage: SpaceStorage): Promise<string> => {
      const parts: string[] = [];
      for (const store of ['blobs', 'transfers', 'messages'] as const) {
        for (const e of await storage.rawEntries(store)) {
          const v = e.value;
          if (v instanceof Uint8Array) parts.push(new TextDecoder('utf-8', { fatal: false }).decode(v));
          else parts.push(JSON.stringify(v));
        }
      }
      return parts.join('\n');
    };
    const rawSender = await scan(senderStorage);
    const rawReceiver = await scan(receiverStorage);
    for (const raw of [rawSender, rawReceiver]) {
      expect(raw).not.toContain(marker);
      expect(raw).not.toContain(name);
    }
    expect(senderEvents.some((e) => e.startsWith('done'))).toBe(true);
    expect(receiverEvents.some((e) => e.startsWith('done'))).toBe(true);
    senderStorage.close();
    receiverStorage.close();
  });

  it('单聊 peerID 过滤、拒绝/取消与缺失块续传', async () => {
    const chatKeys = await generateChatRSAKeyPair();
    const senderId = bytesToHex(memberId(deriveIdentity(randomBytes(32)).ed25519Pub));
    const receiverId = bytesToHex(memberId(deriveIdentity(randomBytes(32)).ed25519Pub));
    const otherId = bytesToHex(memberId(deriveIdentity(randomBytes(32)).ed25519Pub));
    const storage = await openStore({ storeKey: randomBytes(32), blobKey: randomBytes(32) });
    const session = new FakeSession();
    const ctx = await setupChannel(session, senderId, chatKeys);
    const engine = new TransferEngine({
      storage,
      selfMemberId: senderId,
      resolveChannel: async () => ctx,
      onTransfer: () => undefined,
    });
    const bytes = new TextEncoder().encode('direct attachment body');
    const [rec] = await engine.sendFiles(ctx.channelId, receiverId, [{ name: 'direct.txt', mime: 'text/plain', bytes }]);
    expect(rec!.peerId).toBe(receiverId);
    const offerFrame = session.sent.find((f) => f.kind === KindFileOffer)!;
    const offer = parseOffer(offerFrame.payload);
    expect(bytesToHex(offer.peerId!)).toBe(receiverId);

    // 非目标成员 selfMemberId=otherId 忽略该 OFFER
    const otherSession = new FakeSession();
    const otherCtx = { ...ctx, session: otherSession as unknown as RelaySession };
    const otherEngine = new TransferEngine({
      storage: await openStore({ storeKey: randomBytes(32), blobKey: randomBytes(32) }),
      selfMemberId: otherId,
      resolveChannel: async () => otherCtx,
      onTransfer: () => undefined,
    });
    await otherEngine.handleDecrypted({ channelId: ctx.channelId, senderId, kind: KindFileOffer, payload: offerFrame.payload, msgId: 'b'.repeat(32) });
    expect((await otherEngine.list(ctx.channelId)).length).toBe(0);

    // 目标成员接收 → 拒绝
    const targetSession = new FakeSession();
    const targetCtx = { ...ctx, session: targetSession as unknown as RelaySession };
    const targetEngine = new TransferEngine({
      storage: await openStore({ storeKey: randomBytes(32), blobKey: randomBytes(32) }),
      selfMemberId: receiverId,
      resolveChannel: async () => targetCtx,
      onTransfer: () => undefined,
    });
    await targetEngine.handleDecrypted({ channelId: ctx.channelId, senderId, kind: KindFileOffer, payload: offerFrame.payload, msgId: 'c'.repeat(32) });
    const targetRec = (await targetEngine.list(ctx.channelId))[0]!;
    expect(targetRec.peerId).toBe(senderId);
    await targetEngine.reject(targetRec.id);
    const rejectFrame = targetSession.sent.find((f) => f.kind === KindFileCtrl)!;
    expect(parseCtrl(rejectFrame.payload).action).toBe(CtrlReject);
    await engine.handleDecrypted({ channelId: ctx.channelId, senderId: receiverId, kind: KindFileCtrl, payload: rejectFrame.payload });
    expect((await engine.getRecord(rec!.id))!.state).toBe('canceled');

    // 新传输：先接收一块后 END → 请求缺失位图；再补发剩余块后完成
    const [rec2] = await engine.sendFiles(ctx.channelId, null, [{ name: 'resume.bin', bytes: new Uint8Array(CHUNK_SIZE * 2 + 10).fill(7) }]);
    const offer2Frame = senderFindOffer(session, 2);
    const tSession = new FakeSession();
    const tCtx = { ...ctx, session: tSession as unknown as RelaySession };
    const tEngine = new TransferEngine({
      storage: await openStore({ storeKey: randomBytes(32), blobKey: randomBytes(32) }),
      selfMemberId: receiverId,
      resolveChannel: async () => tCtx,
      onTransfer: () => undefined,
    });
    await tEngine.handleDecrypted({ channelId: ctx.channelId, senderId, kind: KindFileOffer, payload: offer2Frame.payload, msgId: 'd'.repeat(32) });
    const tRec = (await tEngine.list(ctx.channelId))[0]!;
    await tEngine.accept(tRec.id);
    await engine.handleDecrypted({ channelId: ctx.channelId, senderId: receiverId, kind: KindFileCtrl, payload: tSession.sent.find((f) => f.kind === KindFileCtrl)!.payload });
    const sentChunks = session.sent.filter((f) => f.kind === KindFileChunk && parseChunk(f.payload).fileId[0] === offer2Frame.payload[0]);
    // 由于同一 session 里包含两次传输的块，按 offer2 的 fileId 过滤
    const parsedOffer2 = parseOffer(offer2Frame.payload);
    const rec2State = await engine.getRecord(rec2!.id);
    expect(rec2State!.error).toBeNull();
    const chunks2 = session.sent.filter((f) => f.kind === KindFileChunk && bytesToHex(parseChunk(f.payload).fileId) === bytesToHex(parsedOffer2.fileId));
    void sentChunks;
    expect(chunks2.length).toBe(3);
    // 只投递第一块，然后发 END → 接收端不完成并发 CTRL(bitmap)
    await tEngine.handleDecrypted({ channelId: ctx.channelId, senderId, kind: KindFileChunk, payload: chunks2[0]!.payload });
    const end2 = session.sent.filter((f) => f.kind === KindFileEnd).at(-1)!;
    await tEngine.handleDecrypted({ channelId: ctx.channelId, senderId, kind: KindFileEnd, payload: end2.payload });
    const bitmapCtrl = tSession.sent.filter((f) => f.kind === KindFileCtrl).at(-1)!;
    const parsedBitmap = parseCtrl(bitmapCtrl.payload);
    expect(parsedBitmap.action).toBe(4); // CtrlBitmap
    expect(parsedBitmap.ranges).toEqual([{ start: 1, end: 3 }]);
    // 发送端按位图补发缺失块
    const sentBefore = session.sent.length;
    await engine.handleDecrypted({ channelId: ctx.channelId, senderId: receiverId, kind: KindFileCtrl, payload: bitmapCtrl.payload });
    const resendChunks = session.sent.slice(sentBefore).filter((f) => f.kind === KindFileChunk && bytesToHex(parseChunk(f.payload).fileId) === bytesToHex(parsedOffer2.fileId));
    expect(resendChunks.length).toBe(2);
    for (const f of resendChunks) {
      await tEngine.handleDecrypted({ channelId: ctx.channelId, senderId, kind: KindFileChunk, payload: f.payload });
    }
    await tEngine.handleDecrypted({ channelId: ctx.channelId, senderId, kind: KindFileEnd, payload: end2.payload });
    expect((await tEngine.getRecord(tRec.id))!.state).toBe('done');

    // 取消
    const [rec3] = await engine.sendFiles(ctx.channelId, null, [{ name: 'cancel.txt', bytes: new TextEncoder().encode('x') }]);
    await engine.cancel(rec3!.id);
    expect((await engine.getRecord(rec3!.id))!.state).toBe('canceled');
    storage.close();
  });

  it('离线附件：目标离线时 queued 不发帧，上线后 resendPendingOffers 重发 OFFER', async () => {
    const chatKeys = await generateChatRSAKeyPair();
    const senderId = bytesToHex(memberId(deriveIdentity(randomBytes(32)).ed25519Pub));
    const storage = await openStore({ storeKey: randomBytes(32), blobKey: randomBytes(32) });
    const session = new FakeSession();
    const ctx = await setupChannel(session, senderId, chatKeys);
    let online = false;
    const engine = new TransferEngine({
      storage,
      selfMemberId: senderId,
      resolveChannel: async (id) => (id === ctx.channelId ? ctx : null),
      onTransfer: () => undefined,
      peerAvailable: () => online,
    });
    const [rec] = await engine.sendFiles(ctx.channelId, 'aaaaaaaaaaaaaaaa', [
      { name: 'offline.txt', bytes: new TextEncoder().encode('offline payload') },
    ]);
    expect(rec!.state).toBe('queued');
    expect(session.sent.filter((f) => f.kind === KindFileOffer).length).toBe(0);
    online = true;
    await engine.resendPendingOffers();
    expect(session.sent.filter((f) => f.kind === KindFileOffer).length).toBe(1);
    expect((await engine.getRecord(rec!.id))!.state).toBe('offering');
    storage.close();
  });

  it('分块发送按 Ack 流控：首次限流后重试成功再标记已发送', async () => {
    class RateLimitedSession extends FakeSession {
      retried = new Set<number>();
      async sendDataAwait(
        params: { kind: number; payload: Uint8Array },
        _timeoutMs?: number,
      ): Promise<{ status: number; detail: string }> {
        if (params.kind === KindFileChunk) {
          const index = parseChunk(params.payload).index;
          if (!this.retried.has(index)) {
            this.retried.add(index);
            return { status: 2, detail: 'rate limited' };
          }
        }
        if (params.kind === KindFileChunk) this.sendData(params);
        else this.sendData(params);
        return { status: 0, detail: '' };
      }
    }
    const chatKeys = await generateChatRSAKeyPair();
    const senderId = bytesToHex(memberId(deriveIdentity(randomBytes(32)).ed25519Pub));
    const receiverId = bytesToHex(memberId(deriveIdentity(randomBytes(32)).ed25519Pub));
    const storage = await openStore({ storeKey: randomBytes(32), blobKey: randomBytes(32) });
    const session = new RateLimitedSession();
    const ctx = await setupChannel(session, senderId, chatKeys);
    const engine = new TransferEngine({
      storage,
      selfMemberId: senderId,
      resolveChannel: async (id) => (id === ctx.channelId ? ctx : null),
      onTransfer: () => undefined,
    });
    const [rec] = await engine.sendFiles(ctx.channelId, null, [
      { name: 'rate.txt', bytes: new Uint8Array(CHUNK_SIZE + 8) },
    ]);
    const offer = parseOffer(senderFindOffer(session).payload);
    await engine.handleDecrypted({
      channelId: ctx.channelId,
      senderId: receiverId,
      kind: KindFileCtrl,
      payload: marshalCtrl(offer.fileId, CtrlAccept, [{ start: 0, end: 2 }]),
    });
    const sentChunks = session.sent.filter((f) => f.kind === KindFileChunk);
    expect(sentChunks.length).toBe(2);
    expect(session.retried.size).toBe(2);
    expect((await engine.getRecord(rec!.id))!.state).toBe('verifying');
    expect(session.sent.some((f) => f.kind === KindFileEnd)).toBe(true);
    storage.close();
  });
});

function senderFindOffer(session: FakeSession, _nth = 1) {
  const offers = session.sent.filter((f) => f.kind === KindFileOffer);
  return offers[offers.length - 1]!;
}

// 防止未使用导入告警
void marshalCtrl;
void CtrlCancel;
void parseOffer;
