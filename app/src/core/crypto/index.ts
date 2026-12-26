/**
 * CryHub 密码学核心（逐字节对齐 shared/crypto/{crypto,identity,box,dm,format}.go）。
 *
 * 所有算法同步可用（Argon2id 为异步 WASM）；使用前必须 `await initCrypto()`。
 */
import sodium from 'libsodium-wrappers-sumo';
import { argon2id } from 'hash-wasm';
import { blake3 } from '@noble/hashes/blake3';
import { hkdf as nobleHkdf } from '@noble/hashes/hkdf';
import { hmac as nobleHmac } from '@noble/hashes/hmac';
import { sha256 } from '@noble/hashes/sha256';
import {
  DEFAULT_ARGON,
  DEKModeChannelFileKey,
  DEKModeChannelRSA,
  DomainBox,
  DomainChannelID,
  DomainChunk,
  DomainData,
  DomainDEKNonce,
  DomainDM,
  DomainFile,
  DomainHello,
  DomainIdentity,
  DomainJoin,
  DomainJoinVerifier,
  DomainKeyID,
  DomainMsg,
  DomainSAS,
  DomainWatermark,
  MAX_MEMBERS,
  SALT_LEN,
} from './constants';
import {
  concatBytes,
  constantTimeEqual,
  bytesToHex,
  encodeCrockford,
  equalBytes,
  hexToBytes,
  isAllZero,
  isValidChannelId,
  normalizeChannelId,
  readU16be,
  readU32be,
  readU64be,
  u16be,
  u32be,
  u64be,
  utf8,
  zeroize,
  type Bytes,
} from './util';

export * from './constants';
export * from './util';

export type CryptoErrorCode = 'NOT_INITIALIZED' | 'DECRYPT_FAILED' | 'INVALID_KEY' | 'INVALID_INPUT';

export class CryptoError extends Error {
  readonly code: CryptoErrorCode;
  constructor(code: CryptoErrorCode, message?: string) {
    super(message ?? code);
    this.name = 'CryptoError';
    this.code = code;
  }
}

let initialized = false;

/** 初始化 WASM（libsodium ready）。幂等。 */
export async function initCrypto(): Promise<void> {
  if (initialized) return;
  await sodium.ready;
  initialized = true;
}

export function isCryptoReady(): boolean {
  return initialized;
}

function sodiumApi(): typeof sodium {
  if (!initialized) throw new CryptoError('NOT_INITIALIZED', 'crypto 尚未初始化，请先 await initCrypto()');
  return sodium;
}

/* ------------------------------------------------------------------ */
/* 基础原语                                                             */
/* ------------------------------------------------------------------ */

export function randomBytes(length: number): Uint8Array {
  return sodiumApi().randombytes_buf(length);
}

/** BLAKE3 32 字节（按顺序拼接 parts）。 */
export function blake3Bytes(...parts: Uint8Array[]): Uint8Array {
  return blake3(concatBytes(...parts));
}

export function blake3Hex(...parts: Uint8Array[]): string {
  const out = blake3Bytes(...parts);
  let hex = '';
  for (let i = 0; i < out.length; i += 1) hex += out[i]!.toString(16).padStart(2, '0');
  return hex;
}

/** HKDF-SHA256（salt 缺省等价 zeros(32)；info 可为字符串或字节）。 */
export function hkdf(ikm: Uint8Array, salt: Uint8Array | undefined, info: string | Uint8Array, length = 32): Uint8Array {
  const infoBytes = typeof info === 'string' ? utf8(info) : info;
  const saltBytes = salt && salt.length > 0 ? salt : new Uint8Array(32);
  return nobleHkdf(sha256, ikm, saltBytes, infoBytes, length);
}

export function hmacSha256(key: Uint8Array, message: Uint8Array): Uint8Array {
  return nobleHmac(sha256, key, message);
}

export interface ArgonParams {
  memoryKiB: number;
  time: number;
  threads: number;
}

/** Argon2id 派生 32 字节 KEK。salt 必须 32 字节；参数零值回退默认。 */
export async function deriveKEK(password: string, salt: Uint8Array, params: ArgonParams = DEFAULT_ARGON): Promise<Uint8Array> {
  if (salt.length !== SALT_LEN) throw new CryptoError('INVALID_INPUT', 'salt must be 32 bytes');
  const p =
    params.memoryKiB > 0 && params.time > 0 && params.threads > 0
      ? params
      : { memoryKiB: DEFAULT_ARGON.memoryKiB, time: DEFAULT_ARGON.time, threads: DEFAULT_ARGON.threads };
  const out = await argon2id({
    password,
    salt,
    parallelism: p.threads,
    iterations: p.time,
    memorySize: p.memoryKiB,
    hashLength: 32,
    outputType: 'binary',
  });
  return out instanceof Uint8Array ? out : utf8(String(out));
}

/** 显式 nonce 的 XChaCha20-Poly1305 加密，返回 ciphertext+tag(16)（不含 nonce）。 */
export function sealWithNonce(key: Uint8Array, nonce: Uint8Array, plaintext: Uint8Array, aad: Uint8Array): Uint8Array {
  if (key.length !== 32) throw new CryptoError('INVALID_KEY', 'key must be 32 bytes');
  if (nonce.length !== 24) throw new CryptoError('INVALID_INPUT', 'nonce must be 24 bytes');
  return sodiumApi().crypto_aead_xchacha20poly1305_ietf_encrypt(plaintext, aad, null, nonce, key);
}

export function openWithNonce(
  key: Uint8Array,
  nonce: Uint8Array,
  ciphertext: Uint8Array,
  aad: Uint8Array,
): Uint8Array {
  if (key.length !== 32 || nonce.length !== 24) throw new CryptoError('DECRYPT_FAILED');
  try {
    return sodiumApi().crypto_aead_xchacha20poly1305_ietf_decrypt(null, ciphertext, aad, nonce, key);
  } catch {
    throw new CryptoError('DECRYPT_FAILED');
  }
}

/** XChaCha20-Poly1305 加密，输出 nonce(24)||ciphertext||tag(16)。 */
export function seal(key: Uint8Array, plaintext: Uint8Array, aad: Uint8Array): Uint8Array {
  const nonce = randomBytes(24);
  const ct = sealWithNonce(key, nonce, plaintext, aad);
  return concatBytes(nonce, ct);
}

/** 解密 seal 输出。失败统一抛 DECRYPT_FAILED。 */
export function open(key: Uint8Array, box: Uint8Array, aad: Uint8Array): Uint8Array {
  if (key.length !== 32 || box.length < 24 + 16) throw new CryptoError('DECRYPT_FAILED');
  const nonce = box.subarray(0, 24);
  const ct = box.subarray(24);
  return openWithNonce(key, nonce, ct, aad);
}

/** 用 KEK 包裹 32B MasterKey：返回 nonce(24) 与 wrapped(48)。 */
export function wrapMasterKey(kek: Uint8Array, masterKey: Uint8Array, aad: Uint8Array): { nonce: Uint8Array; wrapped: Uint8Array } {
  if (masterKey.length !== 32) throw new CryptoError('INVALID_INPUT', 'master key must be 32 bytes');
  if (kek.length !== 32) throw new CryptoError('INVALID_KEY');
  const nonce = randomBytes(24);
  const wrapped = sealWithNonce(kek, nonce, masterKey, aad);
  return { nonce, wrapped };
}

export function unwrapMasterKey(kek: Uint8Array, nonce: Uint8Array, wrapped: Uint8Array, aad: Uint8Array): Uint8Array {
  if (wrapped.length !== 48) throw new CryptoError('DECRYPT_FAILED');
  const out = openWithNonce(kek, nonce, wrapped, aad);
  if (out.length !== 32) throw new CryptoError('DECRYPT_FAILED');
  return out;
}

/* ------------------------------------------------------------------ */
/* 身份与信道派生                                                        */
/* ------------------------------------------------------------------ */

export interface Identity {
  ed25519Pub: Uint8Array;
  ed25519Priv: Uint8Array;
  x25519Pub: Uint8Array;
  x25519Priv: Uint8Array;
}

/** 由 MasterKey 派生 Ed25519 / X25519 身份密钥。 */
export function deriveIdentity(masterKey: Uint8Array): Identity {
  if (masterKey.length !== 32) throw new CryptoError('INVALID_INPUT', 'master key must be 32 bytes');
  const seed = hkdf(masterKey, undefined, DomainIdentity, 32);
  const kp = sodiumApi().crypto_sign_seed_keypair(seed);
  zeroize(seed);
  const xPriv = hkdf(masterKey, undefined, DomainBox, 32);
  const xPub = sodiumApi().crypto_scalarmult_base(xPriv);
  return {
    ed25519Pub: new Uint8Array(kp.publicKey),
    ed25519Priv: new Uint8Array(kp.privateKey),
    x25519Pub: new Uint8Array(xPub),
    x25519Priv: new Uint8Array(xPriv),
  };
}

/** 由 32B 种子直接构造 Ed25519 密钥对（对齐 Go ed25519.NewKeyFromSeed）。 */
export function ed25519KeyFromSeed(seed: Uint8Array): { publicKey: Uint8Array; privateKey: Uint8Array } {
  if (seed.length !== 32) throw new CryptoError('INVALID_INPUT', 'seed must be 32 bytes');
  const kp = sodiumApi().crypto_sign_seed_keypair(seed);
  return { publicKey: new Uint8Array(kp.publicKey), privateKey: new Uint8Array(kp.privateKey) };
}

/** memberId = BLAKE3(ed25519Pub)[:8]。 */
export function memberId(edPub: Uint8Array): Uint8Array {
  return blake3Bytes(edPub).slice(0, 8);
}

export function newChannelKey(): Uint8Array {
  return randomBytes(32);
}

/** channelId = Crockford32(BLAKE3(key, "cryhub/v1/channel-id")[:10])。 */
export function channelId(channelKey: Uint8Array): string {
  return encodeCrockford(blake3Bytes(channelKey, utf8(DomainChannelID)).slice(0, 10));
}

/** verifierSeed = BLAKE3(key, "cryhub/v1/join-verifier")。 */
export function verifierSeed(channelKey: Uint8Array): Uint8Array {
  return blake3Bytes(channelKey, utf8(DomainJoinVerifier));
}

/** keyId = BE32(BLAKE3(key, "cryhub/v1/key-id")[:4])。 */
export function keyId(channelKey: Uint8Array): number {
  return readU32be(blake3Bytes(channelKey, utf8(DomainKeyID)), 0);
}

export function keyIdHex(id: number): string {
  return (id >>> 0).toString(16).padStart(8, '0');
}

/** msgKey = HKDF(channelKey, nil, "cryhub/v1/msg/" || keyIdBE4, 32)。 */
export function msgKey(channelKey: Uint8Array, kid: number): Uint8Array {
  return hkdf(channelKey, undefined, concatBytes(utf8(DomainMsg), u32be(kid)), 32);
}

/** fileKey = HKDF(channelKey, nil, "cryhub/v1/file/" || keyIdBE4, 32)。 */
export function fileKey(channelKey: Uint8Array, kid: number): Uint8Array {
  return hkdf(channelKey, undefined, concatBytes(utf8(DomainFile), u32be(kid)), 32);
}

/** X25519 公钥（scalarmult_base）。 */
export function x25519Base(priv: Uint8Array): Uint8Array {
  if (priv.length !== 32) throw new CryptoError('INVALID_INPUT');
  return sodiumApi().crypto_scalarmult_base(priv);
}

export function sign(privateKey: Uint8Array, message: Uint8Array): Uint8Array {
  return sodiumApi().crypto_sign_detached(message, privateKey);
}

export function verify(publicKey: Uint8Array, message: Uint8Array, signature: Uint8Array): boolean {
  if (publicKey.length !== 32 || signature.length !== 64) return false;
  try {
    return sodiumApi().crypto_sign_verify_detached(signature, message, publicKey);
  } catch {
    return false;
  }
}

/** X25519(priv, peerPub)，拒绝全零输出。 */
export function x25519Shared(priv: Uint8Array, peerPub: Uint8Array): Uint8Array {
  if (priv.length !== 32 || peerPub.length !== 32) throw new CryptoError('INVALID_INPUT');
  let shared: Uint8Array;
  try {
    shared = sodiumApi().crypto_scalarmult(priv, peerPub);
  } catch {
    throw new CryptoError('INVALID_INPUT', 'x25519 failed');
  }
  if (isAllZero(shared)) throw new CryptoError('INVALID_INPUT', 'low-order x25519 point');
  return shared;
}

/** "cryhub/v1/dm" || channelID(16) || keyId(4BE) || sender(8) || target(8)。 */
export function directMsgInfo(channelIdValue: string, kid: number, senderId: Uint8Array, targetId: Uint8Array): Uint8Array {
  const ch = normalizeChannelId(channelIdValue);
  if (senderId.length !== 8 || targetId.length !== 8) throw new CryptoError('INVALID_INPUT');
  if (equalBytes(senderId, targetId)) throw new CryptoError('INVALID_INPUT', 'direct target must differ from sender');
  return concatBytes(utf8(DomainDM), utf8(ch), u32be(kid), senderId, targetId);
}

export function directMsgKeyFromShared(
  shared: Uint8Array,
  channelKey: Uint8Array,
  channelIdValue: string,
  kid: number,
  senderId: Uint8Array,
  targetId: Uint8Array,
): Uint8Array {
  if (shared.length !== 32 || channelKey.length !== 32) throw new CryptoError('INVALID_INPUT');
  return hkdf(shared, channelKey, directMsgInfo(channelIdValue, kid, senderId, targetId), 32);
}

export function dmKey(
  privSelf: Uint8Array,
  peerPub: Uint8Array,
  channelKey: Uint8Array,
  channelIdValue: string,
  kid: number,
  senderId: Uint8Array,
  targetId: Uint8Array,
): Uint8Array {
  const shared = x25519Shared(privSelf, peerPub);
  try {
    return directMsgKeyFromShared(shared, channelKey, channelIdValue, kid, senderId, targetId);
  } finally {
    zeroize(shared);
  }
}

/** join proof = HMAC-SHA256(seed, "cryhub/v1/join" || channelID || memberID || nonce)。 */
export function joinProof(seed: Uint8Array, channelIdValue: string, memberIdValue: Uint8Array, nonce: Uint8Array): Uint8Array {
  return hmacSha256(seed, concatBytes(utf8(DomainJoin), utf8(channelIdValue), memberIdValue, nonce));
}

/**
 * 水印可追溯码（8 位大写 HEX）：
 * info = "cryhub/v1/watermark" || channelID(16 ASCII 大写) || memberID(16 ASCII 小写)
 * code = UPPER(HEX(HKDF-SHA256(channelKey, nil, info, 4)))
 */
export function watermarkCode(channelKey: Uint8Array, channelIdValue: string, memberIdValue: string): string {
  if (channelKey.length !== 32) throw new CryptoError('INVALID_INPUT', 'channel key must be 32 bytes');
  const ch = normalizeChannelId(channelIdValue ?? '');
  if (!isValidChannelId(ch)) throw new CryptoError('INVALID_INPUT', 'invalid channel id');
  const mid = String(memberIdValue ?? '').trim().toLowerCase();
  if (!/^[0-9a-f]{16}$/.test(mid)) throw new CryptoError('INVALID_INPUT', 'member id must be 16 hex chars');
  const out = hkdf(channelKey, undefined, utf8(`${DomainWatermark}${ch}${mid}`), 4);
  return bytesToHex(out).toUpperCase();
}

/** 别名（兼容旧调用名）：成员 ID 同样为 16 位 hex 字符串。 */
export function watermarkCodeHex(channelKey: Uint8Array, channelIdValue: string, memberIdHex: string): string {
  return watermarkCode(channelKey, channelIdValue, memberIdHex);
}

export function verifyJoinProof(
  seed: Uint8Array,
  channelIdValue: string,
  memberIdValue: Uint8Array,
  nonce: Uint8Array,
  proof: Uint8Array,
): boolean {
  return constantTimeEqual(joinProof(seed, channelIdValue, memberIdValue, nonce), proof);
}

/* ------------------------------------------------------------------ */
/* DATA / Hello 签名与 AAD                                              */
/* ------------------------------------------------------------------ */

export interface DataHeader {
  channelId: string;
  senderId: Uint8Array;
  msgId: Uint8Array;
  keyId: number;
  kind: number;
  ts: number;
  targetId?: Uint8Array;
}

export function newDataHeader(
  channelIdValue: string,
  senderId: Uint8Array,
  msgIdValue: Uint8Array,
  kid: number,
  kind: number,
  ts: number,
  targetId?: Uint8Array,
): DataHeader {
  const ch = normalizeChannelId(channelIdValue);
  if (senderId.length !== 8) throw new CryptoError('INVALID_INPUT', 'sender id must be 8 bytes');
  if (msgIdValue.length !== 16) throw new CryptoError('INVALID_INPUT', 'msg id must be 16 bytes');
  if (!Number.isInteger(kind) || kind < 0 || kind > 255) throw new CryptoError('INVALID_INPUT', 'kind must fit one byte');
  if (targetId && targetId.length !== 0 && targetId.length !== 8) throw new CryptoError('INVALID_INPUT', 'target id must be 0 or 8 bytes');
  return {
    channelId: ch,
    senderId: new Uint8Array(senderId),
    msgId: new Uint8Array(msgIdValue),
    keyId: kid >>> 0,
    kind,
    ts,
    targetId: targetId ? new Uint8Array(targetId) : new Uint8Array(0),
  };
}

export function encodeDataHeader(h: DataHeader): Uint8Array {
  const target = h.targetId ?? new Uint8Array(0);
  return concatBytes(
    utf8(h.channelId),
    h.senderId,
    h.msgId,
    u32be(h.keyId),
    new Uint8Array([h.kind & 0xff]),
    u64be(h.ts),
    new Uint8Array([target.length]),
    target,
  );
}

export function dataAAD(h: DataHeader): Uint8Array {
  return concatBytes(utf8(DomainData), encodeDataHeader(h));
}

export function dataSignInput(h: DataHeader, ciphertext: Uint8Array): Uint8Array {
  return concatBytes(dataAAD(h), ciphertext);
}

export function signData(privateKey: Uint8Array, h: DataHeader, ciphertext: Uint8Array): Uint8Array {
  return sign(privateKey, blake3Bytes(dataSignInput(h, ciphertext)));
}

export function verifyData(publicKey: Uint8Array, h: DataHeader, ciphertext: Uint8Array, signature: Uint8Array): boolean {
  return verify(publicKey, blake3Bytes(dataSignInput(h, ciphertext)), signature);
}

export function helloSignInput(
  seq: number,
  channelIdValue: string,
  memberIdValue: Uint8Array,
  deviceId: Uint8Array,
  edPub: Uint8Array,
  xPub: Uint8Array,
  nonce: Uint8Array,
  ts: number,
): Uint8Array {
  return concatBytes(
    utf8(DomainHello),
    u32be(seq),
    utf8(channelIdValue),
    memberIdValue,
    deviceId,
    edPub,
    xPub,
    nonce,
    u64be(ts),
  );
}

export function signHello(
  privateKey: Uint8Array,
  seq: number,
  channelIdValue: string,
  memberIdValue: Uint8Array,
  deviceId: Uint8Array,
  edPub: Uint8Array,
  xPub: Uint8Array,
  nonce: Uint8Array,
  ts: number,
): Uint8Array {
  return sign(
    privateKey,
    blake3Bytes(helloSignInput(seq, channelIdValue, memberIdValue, deviceId, edPub, xPub, nonce, ts)),
  );
}

export function verifyHello(
  pub: Uint8Array,
  seq: number,
  channelIdValue: string,
  memberIdValue: Uint8Array,
  deviceId: Uint8Array,
  edPub: Uint8Array,
  xPub: Uint8Array,
  nonce: Uint8Array,
  ts: number,
  signature: Uint8Array,
): boolean {
  return verify(
    pub,
    blake3Bytes(helloSignInput(seq, channelIdValue, memberIdValue, deviceId, edPub, xPub, nonce, ts)),
    signature,
  );
}

/* ------------------------------------------------------------------ */
/* SAS                                                                 */
/* ------------------------------------------------------------------ */

export interface SASMember {
  memberId: Uint8Array;
  ed25519Pub: Uint8Array;
}

export function sasDigest(channelIdValue: string, kid: number, members: SASMember[]): Uint8Array {
  const ch = normalizeChannelId(channelIdValue);
  if (members.length === 0 || members.length > MAX_MEMBERS) throw new CryptoError('INVALID_INPUT', 'invalid member count');
  const seen = new Set<string>();
  const sorted = members.map((m) => {
    if (m.memberId.length !== 8 || m.ed25519Pub.length !== 32) throw new CryptoError('INVALID_INPUT', 'invalid member key');
    if (!constantTimeEqual(memberId(m.ed25519Pub), m.memberId)) throw new CryptoError('INVALID_INPUT', 'member id/pub mismatch');
    const key = Array.from(m.memberId).join(',');
    if (seen.has(key)) throw new CryptoError('INVALID_INPUT', 'duplicate member');
    seen.add(key);
    return { memberId: new Uint8Array(m.memberId), ed25519Pub: new Uint8Array(m.ed25519Pub) };
  });
  sorted.sort((a, b) => {
    for (let i = 0; i < 8; i += 1) {
      if (a.memberId[i]! !== b.memberId[i]!) return a.memberId[i]! - b.memberId[i]!;
    }
    return 0;
  });
  const parts: Uint8Array[] = [utf8(DomainSAS), utf8(ch), u32be(kid), new Uint8Array([sorted.length])];
  for (const m of sorted) parts.push(m.memberId, m.ed25519Pub);
  return blake3Bytes(...parts);
}

/** 6 组 4 位十进制 SAS 码（如 "1234-5678-..."）。 */
export function sas(channelIdValue: string, kid: number, members: SASMember[]): string {
  const d = sasDigest(channelIdValue, kid, members);
  const groups: string[] = [];
  for (let i = 0; i < 6; i += 1) {
    const v = readU16be(d, i * 2);
    groups.push(String(v % 2048).padStart(4, '0'));
  }
  return groups.join('-');
}

/* ------------------------------------------------------------------ */
/* Blob 格式（本地文件块 / DEK 包裹）                                     */
/* ------------------------------------------------------------------ */

export const BLOB_MAGIC = 'CRYBLB1\u0000';
export const BLOB_VERSION = 1;
export const BLOB_ALG_XCHACHA = 1;
export const BLOB_HEADER_BYTES = 135;

export function wrapDEK(fileKeyValue: Uint8Array, dek: Uint8Array, fileIdBytes: Uint8Array): Uint8Array {
  if (fileIdBytes.length !== 16) throw new CryptoError('INVALID_INPUT');
  if (dek.length !== 32) throw new CryptoError('INVALID_INPUT');
  const nonce = blake3Bytes(utf8(DomainDEKNonce), fileIdBytes).slice(0, 24);
  const aad = blake3Bytes(utf8('cryhub/v1/blob'), fileIdBytes);
  return sealWithNonce(fileKeyValue, nonce, dek, aad);
}

export function unwrapDEK(fileKeyValue: Uint8Array, wrapped: Uint8Array, fileIdBytes: Uint8Array): Uint8Array {
  if (fileIdBytes.length !== 16 || wrapped.length !== 48) throw new CryptoError('DECRYPT_FAILED');
  const nonce = blake3Bytes(utf8(DomainDEKNonce), fileIdBytes).slice(0, 24);
  const aad = blake3Bytes(utf8('cryhub/v1/blob'), fileIdBytes);
  const dek = openWithNonce(fileKeyValue, nonce, wrapped, aad);
  if (dek.length !== 32) throw new CryptoError('DECRYPT_FAILED');
  return dek;
}

export function chunkNonce(prefix16: Uint8Array, index: number): Uint8Array {
  return concatBytes(prefix16.slice(0, 16), u64be(index));
}

/** 传输块 AAD：chunk || channelID || sender || fileID || index(8BE) || total(4BE)。 */
export function chunkAAD(
  channelIdValue: string,
  senderId: Uint8Array,
  fileIdBytes: Uint8Array,
  index: number,
  total: number,
): Uint8Array {
  return concatBytes(utf8(DomainChunk), utf8(channelIdValue), senderId, fileIdBytes, u64be(index), u32be(total));
}

/** 本地落盘块 AAD：blob || fileID || index(8BE) || total(4BE)。 */
export function blobChunkAAD(fileIdBytes: Uint8Array, index: number, total: number): Uint8Array {
  return concatBytes(utf8('cryhub/v1/blob'), fileIdBytes, u64be(index), u32be(total));
}

export interface BlobHeader {
  version: number;
  alg: number;
  chunkSize: number;
  fileId: Uint8Array;
  noncePrefix: Uint8Array;
  wrappedDEK: Uint8Array;
  plainSize: bigint;
  blake3: Uint8Array;
}

export function marshalBlobHeader(h: BlobHeader): Uint8Array {
  if (h.fileId.length !== 16 || h.noncePrefix.length !== 16 || h.wrappedDEK.length !== 48 || h.blake3.length !== 32) {
    throw new CryptoError('INVALID_INPUT');
  }
  const out = new Uint8Array(BLOB_HEADER_BYTES);
  out.set(utf8(BLOB_MAGIC), 0);
  out.set(u16be(h.version), 8);
  out[10] = h.alg;
  out.set(u32be(h.chunkSize), 11);
  out.set(h.fileId, 15);
  out.set(h.noncePrefix, 31);
  out.set(h.wrappedDEK, 47);
  out.set(u64be(h.plainSize), 95);
  out.set(h.blake3, 103);
  return out;
}

export function parseBlobHeader(b: Uint8Array): BlobHeader {
  if (b.length < BLOB_HEADER_BYTES) throw new CryptoError('INVALID_INPUT', 'blob header too short');
  for (let i = 0; i < 8; i += 1) {
    if (b[i] !== utf8(BLOB_MAGIC)[i]) throw new CryptoError('INVALID_INPUT', 'bad blob magic');
  }
  const version = readU16be(b, 8);
  const alg = b[10]!;
  const chunkSize = readU32be(b, 11);
  if (version !== BLOB_VERSION || alg !== BLOB_ALG_XCHACHA) throw new CryptoError('INVALID_INPUT', 'unsupported blob version/alg');
  if (chunkSize === 0 || chunkSize > 256 * 1024) throw new CryptoError('INVALID_INPUT', 'bad blob chunk size');
  return {
    version,
    alg,
    chunkSize,
    fileId: b.slice(15, 31),
    noncePrefix: b.slice(31, 47),
    wrappedDEK: b.slice(47, 95),
    plainSize: readU64be(b, 95),
    blake3: b.slice(103, 135),
  };
}

/** 计算 WASM 就绪后的同步安全包装（测试/内部使用）。 */
export function bytesToBigintBE(bytes: Uint8Array): bigint {
  let out = 0n;
  for (const b of bytes) out = (out << 8n) | BigInt(b);
  return out;
}

export function bigintToBytesBE(value: bigint, length: number): Uint8Array {
  const out = new Uint8Array(length);
  let v = value;
  for (let i = length - 1; i >= 0 && v > 0n; i -= 1) {
    out[i] = Number(v & 0xffn);
    v >>= 8n;
  }
  if (v > 0n) throw new CryptoError('INVALID_INPUT', 'integer too large');
  return out;
}

/** 仅用于测试/诊断：判断十六进制字符串合法性。 */
export function isHex(value: string): boolean {
  return /^(?:[0-9a-fA-F]{2})+$/.test(value);
}

export { hexToBytes };
