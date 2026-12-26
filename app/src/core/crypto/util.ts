/** 字节/编码工具（纯 TS，无平台依赖）。 */

export type Bytes = Uint8Array;

const textEncoder = new TextEncoder();
const textDecoder = new TextDecoder('utf-8', { fatal: false });

export function utf8(text: string): Uint8Array {
  return textEncoder.encode(text);
}

export function fromUtf8(bytes: Uint8Array): string {
  return textDecoder.decode(bytes);
}

export function concatBytes(...parts: Uint8Array[]): Uint8Array {
  let total = 0;
  for (const p of parts) total += p.length;
  const out = new Uint8Array(total);
  let off = 0;
  for (const p of parts) {
    out.set(p, off);
    off += p.length;
  }
  return out;
}

export function equalBytes(a: Uint8Array | null | undefined, b: Uint8Array | null | undefined): boolean {
  if (!a || !b || a.length !== b.length) return false;
  let diff = 0;
  for (let i = 0; i < a.length; i += 1) diff |= a[i]! ^ b[i]!;
  return diff === 0;
}

export function isAllZero(bytes: Uint8Array): boolean {
  let acc = 0;
  for (let i = 0; i < bytes.length; i += 1) acc |= bytes[i]!;
  return acc === 0;
}

export function u16be(value: number): Uint8Array {
  return new Uint8Array([(value >>> 8) & 0xff, value & 0xff]);
}

export function readU16be(bytes: Uint8Array, offset = 0): number {
  return ((bytes[offset]! << 8) | bytes[offset + 1]!) >>> 0;
}

export function u32be(value: number): Uint8Array {
  return new Uint8Array([(value >>> 24) & 0xff, (value >>> 16) & 0xff, (value >>> 8) & 0xff, value & 0xff]);
}

export function readU32be(bytes: Uint8Array, offset = 0): number {
  return (
    ((bytes[offset]! << 24) | (bytes[offset + 1]! << 16) | (bytes[offset + 2]! << 8) | bytes[offset + 3]!) >>> 0
  );
}

export function u64be(value: number | bigint): Uint8Array {
  let v = typeof value === 'bigint' ? value : BigInt(Math.trunc(value));
  if (v < 0n) v = BigInt.asUintN(64, v);
  const out = new Uint8Array(8);
  for (let i = 7; i >= 0; i -= 1) {
    out[i] = Number(v & 0xffn);
    v >>= 8n;
  }
  return out;
}

export function readU64be(bytes: Uint8Array, offset = 0): bigint {
  let v = 0n;
  for (let i = 0; i < 8; i += 1) v = (v << 8n) | BigInt(bytes[offset + i]!);
  return v;
}

export function bytesToHex(bytes: Uint8Array): string {
  let out = '';
  for (let i = 0; i < bytes.length; i += 1) out += bytes[i]!.toString(16).padStart(2, '0');
  return out;
}

export function hexToBytes(hex: string): Uint8Array {
  const clean = hex.trim().replace(/^0x/i, '');
  if (clean.length % 2 !== 0) throw new Error('invalid hex length');
  const out = new Uint8Array(clean.length / 2);
  for (let i = 0; i < out.length; i += 1) {
    const byte = Number.parseInt(clean.slice(i * 2, i * 2 + 2), 16);
    if (Number.isNaN(byte)) throw new Error('invalid hex');
    out[i] = byte;
  }
  return out;
}

const B64_ALPHABET = 'ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/';
const B64URL_ALPHABET = 'ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_';

function encodeB64(bytes: Uint8Array, alphabet: string, pad: boolean): string {
  let out = '';
  for (let i = 0; i < bytes.length; i += 3) {
    const b0 = bytes[i]!;
    const b1 = i + 1 < bytes.length ? bytes[i + 1]! : 0;
    const b2 = i + 2 < bytes.length ? bytes[i + 2]! : 0;
    out += alphabet[b0 >> 2];
    out += alphabet[((b0 & 3) << 4) | (b1 >> 4)];
    if (i + 1 < bytes.length) out += alphabet[((b1 & 15) << 2) | (b2 >> 6)];
    else if (pad) out += '=';
    if (i + 2 < bytes.length) out += alphabet[b2 & 63];
    else if (pad) out += '=';
  }
  return out;
}

function decodeB64(text: string, alphabet: string): Uint8Array {
  const norm = text.replace(/[^A-Za-z0-9\-_+/]/g, '');
  const lookup = new Map<string, number>();
  for (let i = 0; i < alphabet.length; i += 1) lookup.set(alphabet[i]!, i);
  const out: number[] = [];
  let buffer = 0;
  let bits = 0;
  for (const ch of norm) {
    const v = lookup.get(ch);
    if (v === undefined) throw new Error('invalid base64');
    buffer = (buffer << 6) | v;
    bits += 6;
    if (bits >= 8) {
      bits -= 8;
      out.push((buffer >> bits) & 0xff);
    }
  }
  return new Uint8Array(out);
}

export function base64Encode(bytes: Uint8Array): string {
  return encodeB64(bytes, B64_ALPHABET, true);
}

export function base64Decode(text: string): Uint8Array {
  return decodeB64(text, B64_ALPHABET);
}

/** base64url（无填充，RFC 4648 §5；对齐 Go base64.RawURLEncoding）。 */
export function base64UrlEncode(bytes: Uint8Array): string {
  return encodeB64(bytes, B64URL_ALPHABET, false);
}

export function base64UrlDecode(text: string): Uint8Array {
  if (/[+/=]/.test(text)) {
    // 同时兼容带填充的标准 base64 形式。
    const normalized = text.replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '');
    return decodeB64(normalized, B64URL_ALPHABET);
  }
  return decodeB64(text, B64URL_ALPHABET);
}

/** 常量时间比较（用于 SAS/proof 等）。 */
export function constantTimeEqual(a: Uint8Array, b: Uint8Array): boolean {
  if (a.length !== b.length) return false;
  let diff = 0;
  for (let i = 0; i < a.length; i += 1) diff |= a[i]! ^ b[i]!;
  return diff === 0;
}

/** 清零敏感缓冲（尽力而为）。 */
export function zeroize(bytes: Uint8Array | null | undefined): void {
  if (!bytes) return;
  bytes.fill(0);
}

/** Crockford Base32 编码（对齐 shared/ids.EncodeCrockford）。 */
const CROCKFORD = '0123456789ABCDEFGHJKMNPQRSTVWXYZ';

export function encodeCrockford(bytes: Uint8Array): string {
  if (bytes.length === 0) return '';
  let out = '';
  let buf = 0;
  let bits = 0;
  for (const c of bytes) {
    buf = (buf << 8) | c;
    bits += 8;
    while (bits >= 5) {
      bits -= 5;
      out += CROCKFORD[(buf >> bits) & 0x1f];
    }
  }
  if (bits > 0) out += CROCKFORD[(buf << (5 - bits)) & 0x1f];
  return out;
}

/** 16 字符 Crockford Base32 channelID 校验。 */
export function isValidChannelId(id: string): boolean {
  if (id.length !== 16) return false;
  for (const ch of id.toUpperCase()) {
    if (!/[0-9A-HJKMNP-TV-Z]/.test(ch)) return false;
  }
  return true;
}

export function normalizeChannelId(id: string): string {
  const upper = id.toUpperCase();
  if (!isValidChannelId(upper)) throw new Error('invalid channel id');
  return upper;
}

/** 16 hex memberID 校验（8 字节）。 */
export function isValidMemberId(id: string): boolean {
  return /^[0-9a-fA-F]{16}$/.test(id);
}

/** UUID 字符串（8-4-4-4-12）转 16 字节；非法返回 null。 */
export function parseUuid(value: string): Uint8Array | null {
  const clean = value.trim().replace(/-/g, '');
  if (clean.length !== 32 || !/^[0-9a-fA-F]+$/.test(clean)) return null;
  return hexToBytes(clean);
}

/** 16 字节转小写带连字符 UUID 字符串。 */
export function uuidString(bytes: Uint8Array): string {
  const h = bytesToHex(bytes);
  if (bytes.length !== 16) return h;
  return `${h.slice(0, 8)}-${h.slice(8, 12)}-${h.slice(12, 16)}-${h.slice(16, 20)}-${h.slice(20, 32)}`;
}

/** 生成 RFC 9562 UUIDv7（16 字节）。 */
export function uuidV7Bytes(random: (n: number) => Uint8Array, nowMs = Date.now()): Uint8Array {
  const b = random(16);
  let ms = BigInt(Math.trunc(nowMs));
  for (let i = 5; i >= 0; i -= 1) {
    b[i] = Number(ms & 0xffn);
    ms >>= 8n;
  }
  b[6] = ((b[6]! & 0x0f) | 0x70) & 0xff;
  b[8] = ((b[8]! & 0x3f) | 0x80) & 0xff;
  return b;
}

/** 类似 Go ids.Fingerprint：4 字符一组的带连字符大写十六进制。 */
export function fingerprint(bytes: Uint8Array): string {
  if (bytes.length === 0) return '';
  const hex = bytesToHex(bytes).toUpperCase();
  const parts: string[] = [];
  for (let i = 0; i < hex.length; i += 4) parts.push(hex.slice(i, i + 4));
  return parts.join('-');
}

export function shortFingerprint(bytes: Uint8Array): string {
  if (bytes.length === 0) return '';
  return bytesToHex(bytes).toUpperCase().slice(0, 4);
}

export function clampInt(value: number, min: number, max: number): number {
  if (!Number.isFinite(value)) return min;
  return Math.min(max, Math.max(min, Math.trunc(value)));
}
