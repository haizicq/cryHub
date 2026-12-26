/**
 * 业务帧明文载荷编解码（对齐 client/internal/transfer/payload.go
 * 与 client/internal/service/messages.go 的 text body / outbox 格式）。
 */
import {
  CHUNK_OVERHEAD,
  CHUNK_SIZE,
  DEKModeChannelFileKey,
  DEKModeChannelRSA,
  KindDirectText,
  MAX_FILE_BYTES,
  MAX_MESSAGE_BYTES,
  MAX_NAME_BYTES,
  TARGET_ALLOWED_KINDS,
} from '../crypto/constants';
import {
  concatBytes,
  isValidChannelId,
  readU16be,
  readU32be,
  readU64be,
  u16be,
  u32be,
  u64be,
  utf8,
  fromUtf8,
} from '../crypto/util';
import { WIRE_CODE, WireError } from './errors';

/* ------------------------------------------------------------------ */
/* TEXT 内层：UTF-8 文本 [+ 0x00 + refMsgID(16)] [+ 0x00 + CHX1 扩展(8)] */
/* ------------------------------------------------------------------ */

/** 阅后即焚 TTL 边界（秒）。 */
export const EPHEMERAL_MIN_SEC = 1;
export const EPHEMERAL_MAX_SEC = 30;
/** CHX1 固定后缀长度：0x00 'C''H''X''1' VER(1) TTL(1) FLAGS(1)。 */
export const TEXT_EXT_SUFFIX_BYTES = 8;
const CHX1_VERSION = 0x01;

function hasChx1Suffix(body: Uint8Array): boolean {
  const n = body.length;
  if (n < TEXT_EXT_SUFFIX_BYTES) return false;
  const off = n - TEXT_EXT_SUFFIX_BYTES;
  return (
    body[off] === 0 &&
    body[off + 1] === 0x43 &&
    body[off + 2] === 0x48 &&
    body[off + 3] === 0x58 &&
    body[off + 4] === 0x31 &&
    body[off + 5] === CHX1_VERSION
  );
}

export function encodeTextBody(
  text: string,
  replyMsgId?: Uint8Array | null,
  ttlSec?: number | null,
): Uint8Array {
  if (text.includes('\u0000')) throw new WireError(WIRE_CODE.INTERNAL, '消息不能包含 NUL 字符');
  let body = utf8(text);
  if (replyMsgId && replyMsgId.length === 16) {
    body = concatBytes(body, new Uint8Array([0]), replyMsgId);
  }
  const ttl = ttlSec ?? 0;
  if (ttl !== 0) {
    if (!Number.isInteger(ttl) || ttl < EPHEMERAL_MIN_SEC || ttl > EPHEMERAL_MAX_SEC) {
      throw new WireError(WIRE_CODE.INTERNAL, '阅后即焚时长必须为 1–30 秒');
    }
    if (body.length + TEXT_EXT_SUFFIX_BYTES > MAX_MESSAGE_BYTES) {
      throw new WireError(WIRE_CODE.FRAME_TOO_LARGE, '单条消息不能超过 64 KiB');
    }
    // 0x00 'C''H''X''1' VER(0x01) TTL(1) FLAGS(0x00)
    body = concatBytes(body, new Uint8Array([0, 0x43, 0x48, 0x58, 0x31, CHX1_VERSION, ttl, 0]));
  } else if (body.length > MAX_MESSAGE_BYTES) {
    throw new WireError(WIRE_CODE.FRAME_TOO_LARGE, '单条消息不能超过 64 KiB');
  }
  return body;
}

export function decodeTextBody(body: Uint8Array): { text: string; reply: Uint8Array | null; ttlSec: number } {
  let ttlSec = 0;
  let payload = body;
  if (hasChx1Suffix(body)) {
    ttlSec = body[body.length - 2]!;
    if (ttlSec === 0) ttlSec = EPHEMERAL_MIN_SEC;
    if (ttlSec > EPHEMERAL_MAX_SEC) ttlSec = EPHEMERAL_MAX_SEC;
    payload = body.subarray(0, body.length - TEXT_EXT_SUFFIX_BYTES);
  }
  if (payload.length >= 17 && payload[payload.length - 17] === 0) {
    return {
      text: fromUtf8(payload.subarray(0, payload.length - 17)),
      reply: payload.slice(payload.length - 16),
      ttlSec,
    };
  }
  return { text: fromUtf8(payload), reply: null, ttlSec };
}

/* ------------------------------------------------------------------ */
/* Target 校验（wire.ValidateTarget）                                    */
/* ------------------------------------------------------------------ */

export function validateTarget(kind: number, senderId: Uint8Array, targetId: Uint8Array | null | undefined): void {
  const target = targetId ?? new Uint8Array(0);
  const required = kind === KindDirectText;
  if (target.length === 0) {
    if (required) throw new WireError(WIRE_CODE.TARGET_FORBIDDEN, 'wire: target_id forbidden');
    return;
  }
  if (target.length !== 8 || !TARGET_ALLOWED_KINDS.has(kind)) {
    throw new WireError(WIRE_CODE.TARGET_FORBIDDEN, 'wire: target_id forbidden');
  }
  if (required && target.length === senderId.length) {
    let same = true;
    for (let i = 0; i < 8; i += 1) if (senderId[i] !== target[i]) { same = false; break; }
    if (same) throw new WireError(WIRE_CODE.TARGET_FORBIDDEN, 'wire: target_id forbidden');
  }
}

/* ------------------------------------------------------------------ */
/* FILE_OFFER 载荷                                                      */
/* ------------------------------------------------------------------ */

export interface Offer {
  fileId: Uint8Array; // 16
  name: string;
  size: number;
  blake3: Uint8Array; // 32
  totalChunks: number;
  dekMode: number;
  wrappedDEK: Uint8Array; // 48
  rsaWrappedDEK?: Uint8Array;
  peerId?: Uint8Array | null; // 8 or empty
  /** 可选图片缩略图（JPEG）；随 OFFER 先到，用于大图完成前快速展示。 */
  thumbnail?: Uint8Array | null;
}

/** OFFER 缩略图上限（与服务端帧限制匹配）。 */
export const MAX_THUMBNAIL_BYTES = 96 << 10;

const OFFER_MIN_BYTES = 16 + 2 + 1 + 8 + 32 + 4 + 1 + 48;

export function marshalOffer(o: Offer): Uint8Array {
  const nameBytes = utf8(o.name);
  if (nameBytes.length === 0 || nameBytes.length > MAX_NAME_BYTES) throw new Error('transfer: bad file name length');
  if (o.fileId.length !== 16) throw new Error('transfer: bad file id');
  if (o.blake3.length !== 32) throw new Error('transfer: bad blake3');
  if (o.wrappedDEK.length !== 48) throw new Error('transfer: bad wrapped dek');
  const peerId = o.peerId ?? new Uint8Array(0);
  const out: Uint8Array[] = [
    o.fileId,
    u16be(nameBytes.length),
    nameBytes,
    u64be(o.size),
    o.blake3,
    u32be(o.totalChunks),
    new Uint8Array([o.dekMode & 0xff]),
    o.wrappedDEK,
  ];
  if (o.dekMode === DEKModeChannelRSA) {
    if (peerId.length !== 0 && peerId.length !== 8) throw new Error('transfer: bad peer id length');
    out.push(new Uint8Array([peerId.length]));
    if (peerId.length > 0) out.push(peerId);
    const rsa = o.rsaWrappedDEK ?? new Uint8Array(0);
    if (rsa.length === 0 || rsa.length > 1024) throw new Error('transfer: bad rsa wrapped dek length');
    out.push(u16be(rsa.length), rsa);
    const thumb = o.thumbnail ?? new Uint8Array(0);
    if (thumb.length > 0) {
      if (thumb.length > MAX_THUMBNAIL_BYTES) throw new Error('transfer: thumbnail too large');
      out.push(u32be(thumb.length), thumb);
    }
    return concatBytes(...out);
  }
  if (peerId.length > 0) {
    if (peerId.length !== 8) throw new Error('transfer: bad peer id length');
    out.push(peerId);
  }
  return concatBytes(...out);
}

export function parseOffer(b: Uint8Array): Offer {
  if (b.length < OFFER_MIN_BYTES) throw new Error('transfer: payload too short');
  const fileId = b.slice(0, 16);
  const nameLen = readU16be(b, 16);
  if (nameLen === 0 || nameLen > MAX_NAME_BYTES) throw new Error('transfer: payload invalid: name length');
  let off = 18;
  if (b.length < off + nameLen + 8 + 32 + 4 + 1 + 48) throw new Error('transfer: payload too short');
  const nameBytes = b.subarray(off, off + nameLen);
  let name: string;
  try {
    name = new TextDecoder('utf-8', { fatal: true }).decode(nameBytes);
  } catch {
    throw new Error('transfer: payload invalid: file name is not utf-8');
  }
  off += nameLen;
  const size = Number(readU64be(b, off));
  off += 8;
  const blake3 = b.slice(off, off + 32);
  off += 32;
  const totalChunks = readU32be(b, off);
  off += 4;
  const dekMode = b[off]!;
  off += 1;
  const wrappedDEK = b.slice(off, off + 48);
  off += 48;
  const offer: Offer = { fileId, name, size, blake3, totalChunks, dekMode, wrappedDEK };

  if (dekMode === DEKModeChannelRSA) {
    if (off + 1 > b.length) throw new Error('transfer: payload too short');
    const peerLen = b[off]!;
    off += 1;
    if (peerLen !== 0 && peerLen !== 8) throw new Error('transfer: payload invalid: peer length');
    if (b.length < off + peerLen + 2) throw new Error('transfer: payload too short');
    if (peerLen > 0) {
      offer.peerId = b.slice(off, off + peerLen);
      off += peerLen;
    }
    const rsaLen = readU16be(b, off);
    off += 2;
    if (rsaLen === 0 || rsaLen > b.length - off) throw new Error('transfer: payload invalid: rsa wrapped dek');
    offer.rsaWrappedDEK = b.slice(off, off + rsaLen);
    off += rsaLen;
    if (b.length - off >= 4) {
      const thumbLen = readU32be(b, off);
      off += 4;
      if (thumbLen > MAX_THUMBNAIL_BYTES || thumbLen > b.length - off) {
        throw new Error('transfer: payload invalid: thumbnail');
      }
      if (thumbLen > 0) offer.thumbnail = b.slice(off, off + thumbLen);
    }
    return offer;
  }
  if (b.length - off >= 8) offer.peerId = b.slice(off, off + 8);
  return offer;
}

export function validateOffer(o: Offer, maxFileBytes: number = MAX_FILE_BYTES): void {
  const wantChunks = o.size === 0 ? 0 : Math.ceil(o.size / CHUNK_SIZE);
  if (o.totalChunks === 0 && o.size !== 0) throw new Error('transfer: payload invalid: zero chunks');
  if (o.totalChunks !== wantChunks) throw new Error('transfer: payload invalid: totalChunks mismatch');
  if (o.size > maxFileBytes) throw new Error('transfer: payload invalid: file size exceeds limit');
  if (o.dekMode !== DEKModeChannelFileKey && o.dekMode !== DEKModeChannelRSA) {
    throw new Error('transfer: payload invalid: unsupported dek mode');
  }
  if (o.dekMode === DEKModeChannelRSA && (!o.rsaWrappedDEK || o.rsaWrappedDEK.length === 0)) {
    throw new Error('transfer: payload invalid: missing rsa wrapped dek');
  }
  if (o.thumbnail && o.thumbnail.length > MAX_THUMBNAIL_BYTES) {
    throw new Error('transfer: payload invalid: thumbnail too large');
  }
}

/* ------------------------------------------------------------------ */
/* FILE_CHUNK / FILE_END / FILE_CTRL                                    */
/* ------------------------------------------------------------------ */

export const CHUNK_HEADER_BYTES = 24;

export function marshalChunk(fileId: Uint8Array, index: number, total: number, cipher: Uint8Array): Uint8Array {
  if (fileId.length !== 16) throw new Error('transfer: bad file id');
  return concatBytes(fileId, u32be(index), u32be(total), cipher);
}

export function parseChunk(b: Uint8Array): { fileId: Uint8Array; index: number; total: number; cipher: Uint8Array } {
  if (b.length < CHUNK_HEADER_BYTES + CHUNK_OVERHEAD) throw new Error('transfer: payload too short');
  return {
    fileId: b.slice(0, 16),
    index: readU32be(b, 16),
    total: readU32be(b, 20),
    cipher: b.subarray(CHUNK_HEADER_BYTES),
  };
}

export function marshalEnd(fileId: Uint8Array): Uint8Array {
  if (fileId.length !== 16) throw new Error('transfer: bad file id');
  return fileId.slice();
}

export function parseFileId(b: Uint8Array): Uint8Array {
  if (b.length < 16) throw new Error('transfer: payload too short');
  return b.slice(0, 16);
}

export interface ByteRange {
  start: number;
  end: number;
}

export function marshalCtrl(fileId: Uint8Array, action: number, ranges: ByteRange[] = []): Uint8Array {
  if (fileId.length !== 16) throw new Error('transfer: bad file id');
  const parts: Uint8Array[] = [fileId, new Uint8Array([action & 0xff]), u32be(ranges.length)];
  for (const r of ranges) parts.push(u32be(r.start), u32be(r.end));
  return concatBytes(...parts);
}

export function parseCtrl(b: Uint8Array): { fileId: Uint8Array; action: number; ranges: ByteRange[] } {
  if (b.length < 21) throw new Error('transfer: payload too short');
  const fileId = b.slice(0, 16);
  const action = b[16]!;
  const n = readU32be(b, 17);
  if (n > 1 << 16) throw new Error('transfer: payload invalid: too many ranges');
  const rest = b.subarray(21);
  if (rest.length < n * 8) throw new Error('transfer: payload too short');
  const ranges: ByteRange[] = [];
  for (let i = 0; i < n; i += 1) {
    const start = readU32be(rest, i * 8);
    const end = readU32be(rest, i * 8 + 4);
    if (end <= start) throw new Error('transfer: payload invalid: bad range');
    ranges.push({ start, end });
  }
  return { fileId, action, ranges };
}

/* ------------------------------------------------------------------ */
/* 控制类载荷                                                            */
/* ------------------------------------------------------------------ */

/** READ 载荷：targetMsgID(16) || ts(8 BE)。 */
export function marshalReceipt(targetMsgId: Uint8Array, ts: number): Uint8Array {
  if (targetMsgId.length !== 16) throw new Error('transfer: bad receipt target');
  return concatBytes(targetMsgId, u64be(ts));
}

export function parseReceipt(body: Uint8Array): { targetMsgId: Uint8Array; ts: number } | null {
  if (body.length < 16) return null;
  const ts = body.length >= 24 ? Number(readU64be(body, 16)) : 0;
  return { targetMsgId: body.slice(0, 16), ts };
}

/** 校验 16 字符 channelId（wire.ValidChannelID 语义）。 */
export function validChannelId(id: string): boolean {
  return isValidChannelId(id);
}

/** 构建/解析 outbox 信封（与 Go packEnvelope / packEnvelopeDirect 兼容）。 */
export function packEnvelope(keyIdValue: number, msgId: Uint8Array, ciphertext: Uint8Array): Uint8Array {
  if (msgId.length !== 16) throw new Error('bad msg id');
  return concatBytes(utf8('CHOB1'), u32be(keyIdValue), msgId, ciphertext);
}

export function packEnvelopeDirect(
  keyIdValue: number,
  msgId: Uint8Array,
  targetId: Uint8Array,
  ciphertext: Uint8Array,
): Uint8Array {
  if (msgId.length !== 16 || targetId.length !== 8) throw new Error('bad direct envelope');
  return concatBytes(utf8('CHOB2'), u32be(keyIdValue), msgId, targetId, ciphertext);
}

export function unpackEnvelope(
  b: Uint8Array,
  fallbackKeyId: number,
): { msgId: Uint8Array; keyId: number; targetId: Uint8Array | null; ciphertext: Uint8Array } {
  const magic = (off: number, s: string): boolean => {
    for (let i = 0; i < s.length; i += 1) if (b[off + i] !== s.charCodeAt(i)) return false;
    return true;
  };
  if (b.length >= 5 + 4 + 16 + 8 + 1 && magic(0, 'CHOB2')) {
    return {
      keyId: readU32be(b, 5),
      msgId: b.slice(9, 25),
      targetId: b.slice(25, 33),
      ciphertext: b.slice(33),
    };
  }
  if (b.length >= 5 + 4 + 16 + 1 && magic(0, 'CHOB1')) {
    return {
      keyId: readU32be(b, 5),
      msgId: b.slice(9, 25),
      targetId: null,
      ciphertext: b.slice(25),
    };
  }
  if (b.length < 17) throw new Error('bad outbox envelope');
  return { msgId: b.slice(0, 16), keyId: fallbackKeyId, targetId: null, ciphertext: b.slice(16) };
}
