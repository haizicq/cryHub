/**
 * 本地文件块加密（DEK + XChaCha20-Poly1305，块 nonce 由 fileId 确定性派生、AAD 绑定 fileId/index/total）。
 * 落盘形态：nonce(24) || ciphertext || tag(16)；明文永不落 IndexedDB。
 */
import {
  chunkNonce,
  blobChunkAAD,
  blake3Bytes,
  openWithNonce,
  sealWithNonce,
  unwrapDEK,
  utf8,
  wrapDEK,
  randomBytes,
  type Bytes,
} from '../crypto';

/** fileId 字符串（UUID 或 32 hex）转 16 字节。 */
export function fileIdToBytes(fileId: string): Uint8Array {
  const clean = fileId.replace(/-/g, '');
  if (!/^[0-9a-fA-F]{32}$/.test(clean)) throw new Error('invalid file id');
  const out = new Uint8Array(16);
  for (let i = 0; i < 16; i += 1) out[i] = Number.parseInt(clean.slice(i * 2, i * 2 + 2), 16);
  return out;
}

export function bytesToFileId(bytes: Uint8Array): string {
  if (bytes.length !== 16) throw new Error('invalid file id bytes');
  let hex = '';
  for (let i = 0; i < 16; i += 1) hex += bytes[i]!.toString(16).padStart(2, '0');
  return `${hex.slice(0, 8)}-${hex.slice(8, 12)}-${hex.slice(12, 16)}-${hex.slice(16, 20)}-${hex.slice(20, 32)}`;
}

export function newFileId(): { id: string; bytes: Uint8Array } {
  const bytes = randomBytes(16);
  return { id: bytesToFileId(bytes), bytes };
}

/** 为本地 blob 生成随机 DEK，并用 BlobKey 包裹（48B）。 */
export function createBlobDek(blobKey: Uint8Array, fileIdBytes: Uint8Array): { dek: Uint8Array; wrappedDek: Uint8Array } {
  const dek = randomBytes(32);
  const wrappedDek = wrapDEK(blobKey, dek, fileIdBytes);
  return { dek, wrappedDek };
}

export function openBlobDek(blobKey: Uint8Array, wrappedDek: Uint8Array, fileIdBytes: Uint8Array): Uint8Array {
  return unwrapDEK(blobKey, wrappedDek, fileIdBytes);
}

/** 本地块 nonce 前缀（与 DEK 包裹 nonce 域分离）。 */
export function localBlobPrefix(fileIdBytes: Uint8Array): Uint8Array {
  return blake3Bytes(utf8('cryhub/v1/local-chunk'), fileIdBytes).slice(0, 16);
}

/** 加密一个本地文件块，返回 nonce(24)||ct||tag(16)。 */
export function encryptLocalChunk(
  dek: Uint8Array,
  fileIdBytes: Uint8Array,
  index: number,
  total: number,
  plain: Uint8Array,
): Uint8Array {
  const nonce = chunkNonce(localBlobPrefix(fileIdBytes), index);
  const aad = blobChunkAAD(fileIdBytes, index, total);
  const ct = sealWithNonce(dek, nonce, plain, aad);
  const out = new Uint8Array(nonce.length + ct.length);
  out.set(nonce, 0);
  out.set(ct, nonce.length);
  return out;
}

export function decryptLocalChunk(
  dek: Uint8Array,
  fileIdBytes: Uint8Array,
  index: number,
  total: number,
  stored: Uint8Array,
): Uint8Array {
  if (stored.length < 24 + 16) throw new Error('blob chunk too short');
  const nonce = stored.subarray(0, 24);
  const ct = stored.subarray(24);
  const aad = blobChunkAAD(fileIdBytes, index, total);
  return openWithNonce(dek, nonce, ct, aad);
}

/** 直接把明文按 CHUNK_SIZE 切块并加密为本地块数组（个人文件上传/附件入库用）。 */
export function encryptLocalFile(
  dek: Uint8Array,
  fileIdBytes: Uint8Array,
  plain: Uint8Array,
  chunkSize: number,
): Uint8Array[] {
  const total = plain.length === 0 ? 0 : Math.ceil(plain.length / chunkSize);
  const chunks: Uint8Array[] = [];
  for (let i = 0; i < total; i += 1) {
    const part = plain.subarray(i * chunkSize, Math.min(plain.length, (i + 1) * chunkSize));
    chunks.push(encryptLocalChunk(dek, fileIdBytes, i, total, part));
  }
  return chunks;
}

/** 将块密文数组解密拼回明文（测试/导出/预览用，仅内存）。 */
export function decryptLocalFileChunks(
  dek: Uint8Array,
  fileIdBytes: Uint8Array,
  chunks: Uint8Array[],
  chunkSize: number,
): Uint8Array {
  const total = chunks.length;
  const parts: Bytes[] = [];
  for (let i = 0; i < total; i += 1) {
    parts.push(decryptLocalChunk(dek, fileIdBytes, i, total, chunks[i]!));
  }
  let size = 0;
  for (const p of parts) size += p.length;
  const out = new Uint8Array(size);
  let off = 0;
  for (const p of parts) {
    out.set(p, off);
    off += p.length;
  }
  return out;
}
