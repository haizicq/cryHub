/**
 * 文件传输引擎（对齐 docs/03 §7 与 client/internal/transfer）：
 *  - 256 KiB 明文分块；块密文 = XChaCha20-Poly1305(DEK, nonce=DEK[:16]||index BE8, aad=ChunkAAD)；
 *  - OFFER 携带 RSA 包裹的 DEK（尾部 8B peerID 用于单聊归属过滤）；
 *  - 接收端逐块解密后立即用本地 DEK 重加密落库（无明文落盘）；
 *  - 位图续传：CTRL(accept/bitmap/retryAll) 携带缺失区间；
 *  - 转发/转存仅在内存中解密源内容后重加密发送/入库。
 */
import {
  CHUNK_SIZE,
  CHUNK_OVERHEAD,
  CtrlAccept,
  CtrlBitmap,
  CtrlBusy,
  CtrlCancel,
  CtrlDone,
  CtrlReject,
  CtrlRetryAll,
  DEKModeChannelFileKey,
  DEKModeChannelRSA,
  KindFileChunk,
  KindFileCtrl,
  KindFileEnd,
  KindFileOffer,
  MAX_FILE_BYTES,
  base64Decode,
  base64Encode,
  blake3Bytes,
  bytesToHex,
  chunkAAD,
  chunkNonce,
  fileKey,
  hexToBytes,
  openWithNonce,
  randomBytes,
  sealWithNonce,
  unwrapDEK,
  wrapDEK,
  type Bytes,
} from '../crypto';
import { unwrapDEKWithPublicKey, wrapDEKWithPrivateKey } from '../crypto/rsa';
import { marshalChunk, marshalCtrl, marshalEnd, marshalOffer, parseChunk, parseCtrl, parseFileId, parseOffer, validateOffer } from '../protocol/frames';
import type { DataFrame } from '../protocol/relayProto';
import type { RelaySession } from '../net/relaySession';
import type { SpaceStorage } from '../storage/space';
import { Bitmap, type Range } from './bitmap';

export type TransferStateValue =
  | 'queued'
  | 'offering'
  | 'transferring'
  | 'paused'
  | 'verifying'
  | 'done'
  | 'failed'
  | 'canceled';

export interface TransferFileInfo {
  id: string;
  name: string;
  size: number;
  mime: string | null;
  blake3: string;
  totalChunks: number;
}

export interface TransferRecord {
  id: string; // 32 hex fileID
  channelId: string;
  peerId: string | null;
  messageId: string;
  file: TransferFileInfo;
  direction: 'in' | 'out';
  state: TransferStateValue;
  bytesDone: number;
  chunksDone: number;
  chunksTotal: number;
  createdAt: number;
  senderId: string; // 16 hex
  error: string | null;
  /** base64 DEK（传输层块加密密钥）；随记录密文存储。 */
  transferDek: string;
  /** 本地 blob DEK 经 BlobKey 包裹（48B base64）。 */
  localWrappedDek: string;
  /** 已接收/已发送块位图（base64）。 */
  bitmap: string;
  /** 出站 OFFER 元数据（便于重发）。 */
  offerPayload?: string;
  /** 图片缩略图（base64 JPEG），随 OFFER 先行到达供快速展示。 */
  thumbnail?: string;
}

export interface TransferChannelContext {
  channelId: string;
  keyId: number;
  channelKey: Uint8Array;
  chatPrivatePem: string;
  chatPublicPem: string;
  session: RelaySession;
}

export interface TransferOutboundInput {
  name: string;
  mime?: string | null;
  bytes: Uint8Array;
  /** 可选图片缩略图（JPEG 字节）；随 OFFER 发送。 */
  thumbnail?: Uint8Array | null;
}

export interface TransferEngineOptions {
  storage: SpaceStorage;
  selfMemberId: string; // 16 hex
  resolveChannel: (channelId: string) => Promise<TransferChannelContext | null>;
  onTransfer: (record: TransferRecord) => void;
  onMessageState?: (channelId: string, messageId: string, state: 'sent' | 'delivered' | 'failed') => void;
  /** 目标当前是否可投递（对方离线/信道无其他在线成员时返回 false，文件记录保持 queued）。 */
  peerAvailable?: (channelId: string, peerId: string | null) => boolean;
  /** 自动接收图片/文件的单文件字节上限；限额内自动接收，超出保持 offering 等手点接收。 */
  autoReceiveMaxBytes?: () => number;
  now?: () => number;
}

function randomUuidV7Like(random: (n: number) => Uint8Array, now: number): string {
  const b = random(16);
  const ms = BigInt(Math.trunc(now));
  for (let i = 5; i >= 0; i -= 1) {
    b[i] = Number((ms >> BigInt((5 - i) * 8)) & 0xffn);
  }
  b[6] = ((b[6]! & 0x0f) | 0x70) & 0xff;
  b[8] = ((b[8]! & 0x3f) | 0x80) & 0xff;
  const h = bytesToHex(b);
  return `${h.slice(0, 8)}-${h.slice(8, 12)}-${h.slice(12, 16)}-${h.slice(16, 20)}-${h.slice(20, 32)}`;
}

function chunksOf(size: number): number {
  return size === 0 ? 0 : Math.ceil(size / CHUNK_SIZE);
}

/** 分块发送节流：不高于中继默认出向带宽（5 MiB/s）与突发限制，避免被限流/慢消费者断开。 */
const CHUNK_PACE_MS = 60;
const CHUNK_ACK_TIMEOUT_MS = 9000;
const CHUNK_MAX_ATTEMPTS = 6;

function sleep(ms: number): Promise<void> {
  return new Promise((resolve) => setTimeout(resolve, ms));
}

export class TransferEngine {
  private readonly storage: SpaceStorage;
  private readonly selfMemberId: string;
  private readonly resolveChannel: TransferEngineOptions['resolveChannel'];
  private readonly onTransfer: TransferEngineOptions['onTransfer'];
  private readonly onMessageState: TransferEngineOptions['onMessageState'];
  private readonly peerAvailable: TransferEngineOptions['peerAvailable'];
  private readonly autoReceiveMaxBytes: () => number;
  private readonly now: () => number;
  private readonly cache = new Map<string, TransferRecord>();
  private readonly sendLocks = new Set<string>();
  private readonly pendingResend = new Map<string, Range[] | null>();
  private readonly offerBuffers = new Map<string, Map<number, Uint8Array>>();

  constructor(options: TransferEngineOptions) {
    this.storage = options.storage;
    this.selfMemberId = options.selfMemberId.toLowerCase();
    this.resolveChannel = options.resolveChannel;
    this.onTransfer = options.onTransfer;
    this.onMessageState = options.onMessageState;
    this.peerAvailable = options.peerAvailable;
    this.autoReceiveMaxBytes = options.autoReceiveMaxBytes ?? (() => 0);
    this.now = options.now ?? (() => Date.now());
  }

  private async save(record: TransferRecord): Promise<void> {
    this.cache.set(record.id, record);
    await this.storage.putSealedJson('transfers', record.id, record);
  }

  async getRecord(id: string): Promise<TransferRecord | null> {
    const cached = this.cache.get(id);
    if (cached) return cached;
    const stored = await this.storage.getSealedJson<TransferRecord>('transfers', id);
    if (stored) this.cache.set(id, stored);
    return stored ?? null;
  }

  async list(channelId?: string): Promise<TransferRecord[]> {
    const rows = await this.storage.listSealedJson<TransferRecord>('transfers');
    const list = rows.map((r) => r.value).filter((r) => !channelId || r.channelId === channelId.toUpperCase());
    for (const r of list) this.cache.set(r.id, r);
    list.sort((a, b) => b.createdAt - a.createdAt);
    return list;
  }

  /** 是否允许内联预览/完成读取。 */
  isDone(record: TransferRecord | null): boolean {
    return !!record && record.state === 'done';
  }

  /* ------------------------------------------------------------------ */
  /* 发送                                                                */
  /* ------------------------------------------------------------------ */

  async sendFiles(channelId: string, peerId: string | null, files: TransferOutboundInput[]): Promise<TransferRecord[]> {
    const ch = channelId.toUpperCase();
    const ctx = await this.resolveChannel(ch);
    if (!ctx) throw new Error('信道不存在或未连接');
    const target = peerId ? peerId.toLowerCase() : null;
    const deliverable = ctx.session.isActive() && (this.peerAvailable ? this.peerAvailable(ch, target) : true);
    const out: TransferRecord[] = [];
    for (const f of files) {
      out.push(await this.sendOne(ctx, ch, target, f, deliverable));
    }
    return out;
  }

  /** 连接恢复/成员上线时：重发仍处于 queued 的出站 OFFER（保持 queued，收到对端 CTRL 后由既有流程推进）。 */
  async resendPendingOffers(): Promise<void> {
    const rows = await this.list();
    for (const record of rows) {
      if (record.direction !== 'out') continue;
      if (record.state !== 'queued' && !(record.state === 'offering' && record.chunksDone === 0)) continue;
      if (!record.offerPayload) continue;
      const ctx = await this.resolveChannel(record.channelId);
      if (!ctx || !ctx.session.isActive()) continue;
      try {
        const offerBytes = base64Decode(record.offerPayload);
        const msgId = this.uuidToBytes(record.messageId);
        ctx.session.sendData({ kind: KindFileOffer, payload: offerBytes, msgId: msgId ?? undefined });
        if (record.state === 'queued') {
          record.state = 'offering';
          await this.save(record);
          this.onTransfer(record);
        }
      } catch {
        // 发送失败保持 queued，下次连接/上线事件再重试
      }
    }
  }

  private async sendOne(
    ctx: TransferChannelContext,
    channelId: string,
    peerId: string | null,
    input: TransferOutboundInput,
    deliverable = true,
  ): Promise<TransferRecord> {
    const bytes = input.bytes;
    if (bytes.length > MAX_FILE_BYTES) throw new Error('文件超过 2 GiB 上限');
    const name = (input.name ?? '').trim() || 'file';
    if (new TextEncoder().encode(name).length > 512) throw new Error('文件名过长');
    const fileId = randomBytes(16);
    const id = bytesToHex(fileId);
    const totalChunks = chunksOf(bytes.length);
    const sum = blake3Bytes(bytes);
    const transferDek = randomBytes(32);
    const rsaWrapped = wrapDEKWithPrivateKey(ctx.chatPrivatePem, transferDek);
    const offerBytes = marshalOffer({
      fileId,
      name,
      size: bytes.length,
      blake3: sum,
      totalChunks,
      dekMode: DEKModeChannelRSA,
      wrappedDEK: new Uint8Array(48),
      rsaWrappedDEK: rsaWrapped,
      peerId: peerId ? hexToBytes(peerId) : null,
      thumbnail: input.thumbnail && input.thumbnail.length > 0 ? input.thumbnail : null,
    });
    const localDek = randomBytes(32);
    const localWrapped = wrapDEK(this.storage.blobKey, localDek, fileId);
    // 出站文件先按 256 KiB 加密入库（不依赖原始路径，后续按块解密→重加密发送）。
    const prefix = blake3Bytes(new TextEncoder().encode('cryhub/v1/local-prefix'), fileId).slice(0, 16);
    for (let i = 0; i < totalChunks; i += 1) {
      const part = bytes.subarray(i * CHUNK_SIZE, Math.min(bytes.length, (i + 1) * CHUNK_SIZE));
      const nonce = chunkNonce(prefix, i);
      const aad = blobLocalAad(fileId, i, totalChunks);
      const ct = sealWithNonce(localDek, nonce, part, aad);
      const stored = new Uint8Array(nonce.length + ct.length);
      stored.set(nonce, 0);
      stored.set(ct, nonce.length);
      await this.storage.putRawBlob('blobs', `${id}|${i}`, stored);
    }
    const messageId = randomUuidV7Like((n) => randomBytes(n), this.now());
    const record: TransferRecord = {
      id,
      channelId,
      peerId,
      messageId,
      file: {
        id,
        name,
        size: bytes.length,
        mime: input.mime ?? null,
        blake3: bytesToHex(sum),
        totalChunks,
      },
      direction: 'out',
      state: deliverable ? 'offering' : 'queued',
      bytesDone: 0,
      chunksDone: 0,
      chunksTotal: totalChunks,
      createdAt: this.now(),
      senderId: this.selfMemberId,
      error: null,
      transferDek: base64Encode(transferDek),
      localWrappedDek: base64Encode(localWrapped),
      bitmap: base64Encode(new Bitmap(totalChunks).toBytes()),
      offerPayload: base64Encode(offerBytes),
      ...(input.thumbnail && input.thumbnail.length > 0 ? { thumbnail: base64Encode(input.thumbnail) } : {}),
    };
    await this.save(record);
    this.onTransfer(record);
    if (!deliverable) return record;
    const msgId = this.uuidToBytes(messageId);
    try {
      ctx.session.sendData({ kind: KindFileOffer, payload: offerBytes, msgId: msgId ?? undefined });
    } catch {
      record.state = 'queued';
      await this.save(record);
      this.onTransfer(record);
    }
    return record;
  }

  /** 用完整明文内容（转发/转存来源）发送：仅内存，不落明文。 */
  async sendContent(
    channelId: string,
    peerId: string | null,
    content: { name: string; mime?: string | null; bytes: Uint8Array },
  ): Promise<TransferRecord> {
    return (await this.sendFiles(channelId, peerId, [content]))[0]!;
  }

  private uuidToBytes(uuid: string): Uint8Array | null {
    const clean = uuid.replace(/-/g, '');
    if (clean.length !== 32 || !/^[0-9a-fA-F]+$/.test(clean)) return null;
    return hexToBytes(clean);
  }

  /* ------------------------------------------------------------------ */
  /* 入站分发                                                            */
  /* ------------------------------------------------------------------ */

  async handleInbound(data: DataFrame): Promise<void> {
    if (!data || !data.sender_id || !data.kind) return;
    const senderId = bytesToHex(data.sender_id);
    if (senderId === this.selfMemberId) return;
    const payload = data.ciphertext ?? data.sig;
    // 注意：ciphertext 已由上层用 MsgKey 解密后传入；此接口接收明文载荷由 handleDecrypted 提供。
    void payload;
  }

  /** 上层解密 Data.ciphertext 后调用；payload 为文件子协议明文载荷。 */
  async handleDecrypted(frame: { channelId: string; senderId: string; kind: number; payload: Uint8Array; msgId?: string }): Promise<void> {
    if (frame.senderId.toLowerCase() === this.selfMemberId) return;
    switch (frame.kind) {
      case KindFileOffer:
        return this.handleOffer(frame.channelId, frame.senderId.toLowerCase(), frame.payload, frame.msgId);
      case KindFileChunk:
        return this.handleChunk(frame.channelId, frame.senderId.toLowerCase(), frame.payload);
      case KindFileEnd:
        return this.handleEnd(frame.channelId, frame.senderId.toLowerCase(), frame.payload);
      case KindFileCtrl:
        return this.handleCtrl(frame.channelId, frame.senderId.toLowerCase(), frame.payload);
      default:
        return;
    }
  }

  private async handleOffer(channelId: string, senderId: string, payload: Uint8Array, msgId?: string): Promise<void> {
    let offer;
    try {
      offer = parseOffer(payload);
      validateOffer(offer);
    } catch {
      return;
    }
    const id = bytesToHex(offer.fileId);
    const existing = await this.getRecord(id);
    if (existing) {
      // 幂等：重复 OFFER 仅重发提示。
      this.onTransfer(existing);
      return;
    }
    const peerBytes = offer.peerId && offer.peerId.length === 8 ? offer.peerId : null;
    const peerId = peerBytes ? bytesToHex(peerBytes) : null;
    // 单聊附件仅目标成员处理（尾 8B peerID 应用层过滤）。
    if (peerId && peerId !== this.selfMemberId) return;
    const ctx = await this.resolveChannel(channelId.toUpperCase());
    if (!ctx) return;
    let dek: Uint8Array;
    try {
      if (offer.dekMode === DEKModeChannelRSA) {
        dek = unwrapDEKWithPublicKey(ctx.chatPublicPem, offer.rsaWrappedDEK ?? new Uint8Array(0));
      } else if (offer.dekMode === DEKModeChannelFileKey) {
        const fk = fileKey(ctx.channelKey, ctx.keyId);
        dek = unwrapDEK(fk, offer.wrappedDEK, offer.fileId);
        fk.fill(0);
      } else {
        return;
      }
    } catch {
      return;
    }
    const record: TransferRecord = {
      id,
      channelId: channelId.toUpperCase(),
      // 单聊入站记录的 peerId 归属发送者（会话对端）；群聊为 null。
      peerId: peerId ? senderId : null,
      messageId: msgId ?? '',
      file: {
        id,
        name: offer.name,
        size: offer.size,
        mime: null,
        blake3: bytesToHex(offer.blake3),
        totalChunks: offer.totalChunks,
      },
      direction: 'in',
      state: 'offering',
      bytesDone: 0,
      chunksDone: 0,
      chunksTotal: offer.totalChunks,
      createdAt: this.now(),
      senderId,
      error: null,
      transferDek: base64Encode(dek),
      localWrappedDek: '',
      bitmap: base64Encode(new Bitmap(offer.totalChunks).toBytes()),
      ...(offer.thumbnail && offer.thumbnail.length > 0 ? { thumbnail: base64Encode(offer.thumbnail) } : {}),
    };
    await this.save(record);
    this.onTransfer(record);
    const limit = this.autoReceiveMaxBytes();
    if (limit > 0 && offer.size <= limit) {
      // 在设置的大小限制内：无需手动确认，直接接收下载。
      try {
        await this.accept(record.id);
      } catch {
        // 中继暂不可用时保持 offering，连接恢复后可手动接收
      }
    }
  }

  private async localDekFor(record: TransferRecord): Promise<Uint8Array> {
    const fileIdBytes = hexToBytes(record.id);
    if (record.localWrappedDek) {
      return unwrapDEK(this.storage.blobKey, base64Decode(record.localWrappedDek), fileIdBytes);
    }
    const dek = randomBytes(32);
    record.localWrappedDek = base64Encode(wrapDEK(this.storage.blobKey, dek, fileIdBytes));
    return dek;
  }

  async accept(transferId: string): Promise<void> {
    const record = await this.getRecord(transferId);
    if (!record || record.direction !== 'in') throw new Error('传输不存在');
    if (record.state !== 'offering' && record.state !== 'paused') return;
    const ctx = await this.resolveChannel(record.channelId);
    if (!ctx || !ctx.session.isActive()) throw new Error('中继尚未连接，无法接收文件');
    await this.localDekFor(record);
    record.state = 'transferring';
    await this.save(record);
    this.onTransfer(record);
    if (record.chunksTotal === 0) {
      await this.finishIncoming(record);
      return;
    }
    const bm = new Bitmap(record.chunksTotal, base64Decode(record.bitmap));
    const ranges = bm.missing();
    const payload = marshalCtrl(hexToBytes(record.id), CtrlAccept, ranges);
    ctx.session.sendData({
      kind: KindFileCtrl,
      payload,
      targetId: hexToBytes(record.senderId),
    });
  }

  async reject(transferId: string): Promise<void> {
    const record = await this.getRecord(transferId);
    if (!record || record.direction !== 'in') throw new Error('传输不存在');
    if (record.state === 'done') return;
    const ctx = await this.resolveChannel(record.channelId);
    if (ctx?.session.isActive()) {
      try {
        ctx.session.sendData({
          kind: KindFileCtrl,
          payload: marshalCtrl(hexToBytes(record.id), CtrlReject, []),
          targetId: hexToBytes(record.senderId),
        });
      } catch {
        // 忽略
      }
    }
    record.state = 'canceled';
    await this.save(record);
    this.onTransfer(record);
  }

  async cancel(transferId: string): Promise<void> {
    const record = await this.getRecord(transferId);
    if (!record) throw new Error('传输不存在');
    if (record.state === 'done' || record.state === 'canceled') return;
    const ctx = await this.resolveChannel(record.channelId);
    if (ctx?.session.isActive()) {
      try {
        const target = record.direction === 'out' && record.peerId ? hexToBytes(record.peerId) : record.direction === 'in' ? hexToBytes(record.senderId) : undefined;
        ctx.session.sendData({
          kind: KindFileCtrl,
          payload: marshalCtrl(hexToBytes(record.id), CtrlCancel, []),
          ...(target ? { targetId: target } : {}),
        });
      } catch {
        // ignore
      }
    }
    record.state = 'canceled';
    await this.save(record);
    this.onTransfer(record);
    this.onMessageState?.(record.channelId, record.messageId, 'failed');
  }

  private async handleChunk(channelId: string, senderId: string, payload: Uint8Array): Promise<void> {
    let parsed;
    try {
      parsed = parseChunk(payload);
    } catch {
      return;
    }
    const id = bytesToHex(parsed.fileId);
    const record = await this.getRecord(id);
    if (!record || record.direction !== 'in' || record.channelId !== channelId.toUpperCase()) return;
    if (record.senderId !== senderId) return;
    if (record.state !== 'transferring' && record.state !== 'verifying' && record.state !== 'paused') return;
    if (parsed.index >= record.chunksTotal || parsed.total !== record.chunksTotal) return;
    const bm = new Bitmap(record.chunksTotal, base64Decode(record.bitmap));
    if (bm.has(parsed.index)) return;
    const transferDek = base64Decode(record.transferDek);
    const nonce = chunkNonce(transferDek.subarray(0, 16), parsed.index);
    const aad = chunkAAD(record.channelId, hexToBytes(senderId), parsed.fileId, parsed.index, record.chunksTotal);
    let plain: Uint8Array;
    try {
      plain = openWithNonce(transferDek, nonce, parsed.cipher, aad);
    } catch {
      return;
    }
    const localDek = await this.localDekFor(record);
    const prefix = localBlobPrefixFor(parsed.fileId);
    const localNonce = chunkNonce(prefix, parsed.index);
    const localAad = blobLocalAad(parsed.fileId, parsed.index, record.chunksTotal);
    const localCt = sealWithNonce(localDek, localNonce, plain, localAad);
    const stored = new Uint8Array(localNonce.length + localCt.length);
    stored.set(localNonce, 0);
    stored.set(localCt, localNonce.length);
    await this.storage.putRawBlob('blobs', `${id}|${parsed.index}`, stored);
    bm.set(parsed.index);
    record.bitmap = base64Encode(bm.toBytes());
    record.chunksDone = bm.count();
    record.bytesDone = Math.min(record.file.size, record.bytesDone + plain.length);
    record.state = 'transferring';
    await this.save(record);
    this.onTransfer(record);
  }

  private async handleEnd(channelId: string, senderId: string, payload: Uint8Array): Promise<void> {
    let fileId: Uint8Array;
    try {
      fileId = parseFileId(payload);
    } catch {
      return;
    }
    const id = bytesToHex(fileId);
    const record = await this.getRecord(id);
    if (!record || record.direction !== 'in' || record.channelId !== channelId.toUpperCase()) return;
    if (record.senderId !== senderId) return;
    if (record.state === 'done') return;
    const bm = new Bitmap(record.chunksTotal, base64Decode(record.bitmap));
    if (!bm.complete()) {
      // 续传：请求缺失块。
      const ctx = await this.resolveChannel(record.channelId);
      if (ctx?.session.isActive()) {
        try {
          ctx.session.sendData({
            kind: KindFileCtrl,
            payload: marshalCtrl(fileId, CtrlBitmap, bm.missing()),
            targetId: hexToBytes(senderId),
          });
        } catch {
          // ignore
        }
      }
      return;
    }
    record.state = 'verifying';
    await this.save(record);
    this.onTransfer(record);
    await this.finishIncoming(record);
  }

  private async finishIncoming(record: TransferRecord): Promise<void> {
    try {
      const content = await this.readCompletedBytes(record, true);
      const sum = bytesToHex(blake3Bytes(content));
      if (sum !== record.file.blake3) {
        record.state = 'failed';
        record.error = '文件校验失败';
        await this.save(record);
        this.onTransfer(record);
        return;
      }
      record.state = 'done';
      record.bytesDone = record.file.size;
      record.chunksDone = record.chunksTotal;
      record.error = null;
      await this.save(record);
      this.onTransfer(record);
      const ctx = await this.resolveChannel(record.channelId);
      if (ctx?.session.isActive()) {
        try {
          ctx.session.sendData({
            kind: KindFileCtrl,
            payload: marshalCtrl(hexToBytes(record.id), CtrlDone, []),
            targetId: hexToBytes(record.senderId),
          });
        } catch {
          // ignore
        }
      }
      this.onMessageState?.(record.channelId, record.messageId, 'delivered');
    } catch (err) {
      record.state = 'failed';
      record.error = `文件读取失败:${(err as Error).message}`;
      await this.save(record);
      this.onTransfer(record);
    }
  }

  private async handleCtrl(channelId: string, senderId: string, payload: Uint8Array): Promise<void> {
    let ctrl;
    try {
      ctrl = parseCtrl(payload);
    } catch {
      return;
    }
    const id = bytesToHex(ctrl.fileId);
    const record = await this.getRecord(id);
    if (!record || record.channelId !== channelId.toUpperCase()) return;
    if (record.direction === 'out') {
      if (record.state === 'canceled' || record.state === 'done') return;
      if (ctrl.action === CtrlReject) {
        record.state = 'canceled';
        await this.save(record);
        this.onTransfer(record);
        this.onMessageState?.(record.channelId, record.messageId, 'failed');
        return;
      }
      if (ctrl.action === CtrlCancel) {
        record.state = 'canceled';
        await this.save(record);
        this.onTransfer(record);
        return;
      }
      if (ctrl.action === CtrlBusy) {
        if (record.state !== 'paused') {
          record.state = 'paused';
          await this.save(record);
          this.onTransfer(record);
        }
        setTimeout(() => {
          void this.sendMissingChunks(record, null);
        }, 2000);
        return;
      }
      if (ctrl.action === CtrlDone) {
        record.state = 'done';
        record.bytesDone = record.file.size;
        record.chunksDone = record.chunksTotal;
        await this.save(record);
        this.onTransfer(record);
        this.onMessageState?.(record.channelId, record.messageId, 'delivered');
        return;
      }
      if (ctrl.action === CtrlAccept || ctrl.action === CtrlBitmap || ctrl.action === CtrlRetryAll) {
        const ranges = ctrl.action === CtrlRetryAll || ctrl.ranges.length === 0 ? null : ctrl.ranges;
        await this.sendMissingChunks(record, ranges);
      }
      return;
    }
    // 入站：发送方取消
    if (ctrl.action === CtrlCancel || ctrl.action === CtrlReject) {
      if (record.state !== 'done') {
        record.state = 'canceled';
        await this.save(record);
        this.onTransfer(record);
      }
    }
  }

  private rangeHas(ranges: Range[] | null, index: number): boolean {
    if (!ranges) return true;
    for (const r of ranges) if (index >= r.start && index < r.end) return true;
    return false;
  }

  private async sendMissingChunks(record: TransferRecord, requestedRanges: Range[] | null): Promise<void> {
    if (this.sendLocks.has(record.id)) {
      // 发送循环进行中收到补发请求（如对端 CTRL bitmap）：登记待补发区间，当前轮结束后再执行。
      this.pendingResend.set(record.id, requestedRanges ?? null);
      return;
    }
    this.sendLocks.add(record.id);
    try {
      const ctx = await this.resolveChannel(record.channelId);
      if (!ctx || !ctx.session.isActive()) throw new Error('中继尚未连接');
      const fileId = hexToBytes(record.id);
      const sent = new Bitmap(record.chunksTotal, base64Decode(record.bitmap));
      const localDek = await this.localDekFor(record);
      const transferDek = base64Decode(record.transferDek);
      const prefix = localBlobPrefixFor(fileId);
      let changed = false;
      if (record.state !== 'transferring') {
        record.state = 'transferring';
        changed = true;
      }
      for (let i = 0; i < record.chunksTotal; i += 1) {
        // 请求区间（CtrlAccept/CtrlBitmap/CtrlRetryAll）为准：即使发送端位图已标记也需重发；
        // 仅在无显式区间时按已发送位图跳过。
        if (!this.rangeHas(requestedRanges, i)) continue;
        if (requestedRanges === null && sent.has(i)) continue;
        const stored = await this.storage.getRawBlob('blobs', `${record.id}|${i}`);
        if (!stored || stored.length < 24 + CHUNK_OVERHEAD) throw new Error('源文件块缺失');
        const localNonce = stored.subarray(0, 24);
        const localCt = stored.subarray(24);
        const plain = openWithNonce(localDek, localNonce, localCt, blobLocalAad(fileId, i, record.chunksTotal));
        const nonce = chunkNonce(transferDek.subarray(0, 16), i);
        const aad = chunkAAD(record.channelId, hexToBytes(this.selfMemberId), fileId, i, record.chunksTotal);
        const cipher = sealWithNonce(transferDek, nonce, plain, aad);
        const payload = marshalChunk(fileId, i, record.chunksTotal, cipher);
        // 逐块确认：中继限流时返回非 0 Ack，退避后重试同一块；避免静默丢块。
        let delivered = false;
        let lastDetail = '';
        for (let attempt = 0; attempt < CHUNK_MAX_ATTEMPTS; attempt += 1) {
          if (!ctx.session.isActive()) throw new Error('中继尚未连接');
          const session = ctx.session as unknown as {
            sendDataAwait?: (
              params: { kind: number; payload: Uint8Array },
              timeoutMs?: number,
            ) => Promise<{ status: number; detail: string }>;
          };
          if (typeof session.sendDataAwait === 'function') {
            const result = await session.sendDataAwait({ kind: KindFileChunk, payload }, CHUNK_ACK_TIMEOUT_MS);
            if (result.status === 0) {
              delivered = true;
              break;
            }
            lastDetail = result.detail || `ack status ${result.status}`;
            await sleep(120 + attempt * 120);
          } else {
            ctx.session.sendData({ kind: KindFileChunk, payload });
            delivered = true;
            break;
          }
        }
        if (!delivered) throw new Error(`发送文件块失败：中继限流或网络异常（${lastDetail || 'ack failed'}）`);
        sent.set(i);
        record.bitmap = base64Encode(sent.toBytes());
        record.chunksDone = sent.count();
        record.bytesDone = Math.min(record.file.size, record.bytesDone + plain.length);
        await this.save(record);
        this.onTransfer(record);
        // 节流：让出宏任务并按中继带宽限制缓慢发送，避免被限流丢块或队列溢出断连。
        await sleep(CHUNK_PACE_MS);
        void prefix;
      }
      if (changed && record.chunksTotal === 0) {
        record.state = 'transferring';
        await this.save(record);
        this.onTransfer(record);
      }
      // 全部发送后发 FILE_END（同样逐块确认，避免 END 被限流丢失导致双方永久停在等待状态）。
      const complete = sent.count() === record.chunksTotal;
      if (complete) {
        const endPayload = marshalEnd(fileId);
        let endDelivered = false;
        let endDetail = '';
        for (let attempt = 0; attempt < CHUNK_MAX_ATTEMPTS; attempt += 1) {
          if (!ctx.session.isActive()) throw new Error('中继尚未连接');
          const session = ctx.session as unknown as {
            sendDataAwait?: (
              params: { kind: number; payload: Uint8Array },
              timeoutMs?: number,
            ) => Promise<{ status: number; detail: string }>;
          };
          if (typeof session.sendDataAwait === 'function') {
            const result = await session.sendDataAwait({ kind: KindFileEnd, payload: endPayload }, CHUNK_ACK_TIMEOUT_MS);
            if (result.status === 0) {
              endDelivered = true;
              break;
            }
            endDetail = result.detail || `ack status ${result.status}`;
            await sleep(160 + attempt * 160);
          } else {
            ctx.session.sendData({ kind: KindFileEnd, payload: endPayload });
            endDelivered = true;
            break;
          }
        }
        if (!endDelivered) throw new Error(`发送文件结束帧失败：${endDetail || 'ack failed'}`);
        record.state = 'verifying';
        await this.save(record);
        this.onTransfer(record);
      }
    } catch (err) {
      record.state = 'failed';
      record.error = (err as Error).message;
      await this.save(record);
      this.onTransfer(record);
    } finally {
      this.sendLocks.delete(record.id);
      if (this.pendingResend.has(record.id)) {
        const ranges = this.pendingResend.get(record.id) ?? null;
        this.pendingResend.delete(record.id);
        if (record.state !== 'failed' && record.state !== 'canceled' && record.state !== 'done') {
          void this.sendMissingChunks(record, ranges);
        }
      }
    }
  }

  /* ------------------------------------------------------------------ */
  /* 已完成内容读取（预览/转发/转存/保存，仅内存）                          */
  /* ------------------------------------------------------------------ */

  /** 读取已完成传输的明文内容（仅内存；不写临时文件）。allowNonDone 仅供内部完成前校验使用。 */
  async readCompletedBytes(recordOrId: TransferRecord | string, allowNonDone = false): Promise<Uint8Array> {
    const record = typeof recordOrId === 'string' ? await this.getRecord(recordOrId) : recordOrId;
    if (!record) throw new Error('传输不存在');
    if (!allowNonDone && record.state !== 'done') throw new Error('传输尚未完成');
    const fileId = hexToBytes(record.id);
    const localDek = await this.localDekFor(record);
    const chunks: Uint8Array[] = [];
    for (let i = 0; i < record.chunksTotal; i += 1) {
      const stored = await this.storage.getRawBlob('blobs', `${record.id}|${i}`);
      if (!stored) throw new Error('文件块缺失');
      const nonce = stored.subarray(0, 24);
      const ct = stored.subarray(24);
      chunks.push(openWithNonce(localDek, nonce, ct, blobLocalAad(fileId, i, record.chunksTotal)));
    }
    let total = 0;
    for (const c of chunks) total += c.length;
    const out = new Uint8Array(total);
    let off = 0;
    for (const c of chunks) {
      out.set(c, off);
      off += c.length;
    }
    return out;
  }
}

function blobLocalAad(fileIdBytes: Uint8Array, index: number, total: number): Uint8Array {
  return chunkAadLocal(fileIdBytes, index, total);
}

import { blobChunkAAD as chunkAadLocal } from '../crypto';

function localBlobPrefixFor(fileIdBytes: Uint8Array): Uint8Array {
  return blake3Bytes(new TextEncoder().encode('cryhub/v1/local-prefix'), fileIdBytes).slice(0, 16);
}

export { randomUuidV7Like };
export type { Bytes };
