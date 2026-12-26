/**
 * 个人加密文件库（多级目录 / 上传 / 重命名 / 移动 / 删除 / 内存预览）。
 * 元数据存于 personal_meta（整条密文），文件块存于 personal_blobs（DEK 重加密，无明文落盘）。
 */
import {
  CHUNK_SIZE,
  base64Decode,
  base64Encode,
  blake3Bytes,
  bytesToHex,
  hexToBytes,
  randomBytes,
  unwrapDEK,
  wrapDEK,
  type Bytes,
} from '../crypto';
import { classifyPreview, buildPreviewFromBytes, mimeForFileName, type PreviewContentKind, type PreviewKind } from '../../utils/preview';
import {
  decryptLocalChunk,
  encryptLocalChunk,
  fileIdToBytes,
  localBlobPrefix,
  newFileId,
} from '../storage/blobCrypt';
import { uuidV7Bytes, uuidString } from '../crypto/util';
import type { SpaceStorage } from '../storage/space';

export interface PersonalDirRecord {
  id: string;
  parentId: string | null;
  name: string;
  createdAt: number;
  updatedAt: number;
}

export interface PersonalFileRecord {
  id: string;
  dirId: string | null;
  name: string;
  size: number;
  mime: string | null;
  blake3: string;
  totalChunks: number;
  createdAt: number;
  updatedAt: number;
  sourceKind: 'upload' | 'attachment';
  sourceChannelId: string | null;
  sourcePeerId: string | null;
  sourceMessageId: string | null;
  wrappedDek: string;
}

export interface PersonalDirDTO {
  id: string;
  parentId: string | null;
  name: string;
  createdAt: number;
  updatedAt: number;
  fileCount: number;
  dirCount: number;
}

export interface PersonalFileDTO {
  id: string;
  dirId: string | null;
  name: string;
  size: number;
  mime: string | null;
  blake3: string;
  totalChunks: number;
  createdAt: number;
  updatedAt: number;
  sourceKind: 'upload' | 'attachment';
  sourceChannelId: string | null;
  sourcePeerId: string | null;
  sourceMessageId: string | null;
  previewKind: PreviewKind;
  previewable: boolean;
  encryption: { atRest: 'encrypted'; preview: 'memory-only' };
}

export interface PersonalPreviewDTO {
  fileId: string;
  kind: PreviewContentKind;
  fileName: string;
  mime: string | null;
  size: number;
  text: string | null;
  dataUrl: string | null;
  truncated: boolean;
  encryption: { atRest: 'encrypted'; preview: 'memory-only' };
}

export class PersonalError extends Error {
  readonly code: 'NOT_FOUND' | 'INVALID' | 'UNSUPPORTED' | 'CONFLICT';
  constructor(code: 'NOT_FOUND' | 'INVALID' | 'UNSUPPORTED' | 'CONFLICT', message: string) {
    super(message);
    this.name = 'PersonalError';
    this.code = code;
  }
}

const DIR_PREFIX = 'dir:';
const FILE_PREFIX = 'file:';

function nowMs(): number {
  return Date.now();
}

function newUuid(): string {
  return uuidString(uuidV7Bytes((n) => randomBytes(n), nowMs()));
}

function normalizeName(raw: string): string {
  const name = (raw ?? '').trim();
  if (!name) throw new PersonalError('INVALID', '名称不能为空');
  if (name.length > 128 || /[\\/:*?"<>|]/.test(name)) throw new PersonalError('INVALID', '名称包含非法字符或过长');
  return name;
}

export interface ImportPersonalParams {
  name: string;
  mime?: string | null;
  bytes: Uint8Array;
  sourceKind?: 'upload' | 'attachment';
  sourceChannelId?: string | null;
  sourcePeerId?: string | null;
  sourceMessageId?: string | null;
}

export class PersonalFileStore {
  constructor(private readonly storage: SpaceStorage) {}

  /* ---------------- 内部读写 ---------------- */

  private async listDirRecords(): Promise<PersonalDirRecord[]> {
    const rows = await this.storage.listSealedJson<PersonalDirRecord>('personal_meta', DIR_PREFIX);
    return rows.map((r) => r.value);
  }

  private async listFileRecords(): Promise<PersonalFileRecord[]> {
    const rows = await this.storage.listSealedJson<PersonalFileRecord>('personal_meta', FILE_PREFIX);
    return rows.map((r) => r.value).filter((f) => f && typeof f.id === 'string');
  }

  private async getDirRecord(dirId: string): Promise<PersonalDirRecord> {
    const rec = await this.storage.getSealedJson<PersonalDirRecord>('personal_meta', DIR_PREFIX + dirId);
    if (!rec) throw new PersonalError('NOT_FOUND', '目录不存在');
    return rec;
  }

  private async getFileRecord(fileId: string): Promise<PersonalFileRecord> {
    const rec = await this.storage.getSealedJson<PersonalFileRecord>('personal_meta', FILE_PREFIX + fileId);
    if (!rec) throw new PersonalError('NOT_FOUND', '文件不存在');
    return rec;
  }

  private toFileDTO(f: PersonalFileRecord): PersonalFileDTO {
    const { kind, previewable } = classifyPreview(f.name, f.size);
    return {
      id: f.id,
      dirId: f.dirId,
      name: f.name,
      size: f.size,
      mime: f.mime,
      blake3: f.blake3,
      totalChunks: f.totalChunks,
      createdAt: f.createdAt,
      updatedAt: f.updatedAt,
      sourceKind: f.sourceKind,
      sourceChannelId: f.sourceChannelId,
      sourcePeerId: f.sourcePeerId,
      sourceMessageId: f.sourceMessageId,
      previewKind: kind,
      previewable,
      encryption: { atRest: 'encrypted', preview: 'memory-only' },
    };
  }

  /* ---------------- 目录 ---------------- */

  async dirs(): Promise<PersonalDirDTO[]> {
    const dirs = await this.listDirRecords();
    const files = await this.listFileRecords();
    return dirs
      .map((d) => ({
        id: d.id,
        parentId: d.parentId,
        name: d.name,
        createdAt: d.createdAt,
        updatedAt: d.updatedAt,
        fileCount: files.filter((f) => f.dirId === d.id).length,
        dirCount: dirs.filter((x) => x.parentId === d.id).length,
      }))
      .sort((a, b) => a.createdAt - b.createdAt || a.name.localeCompare(b.name));
  }

  async createDir(name: string, parentId: string | null): Promise<PersonalDirDTO> {
    const clean = normalizeName(name);
    if (parentId) await this.getDirRecord(parentId);
    const siblings = (await this.listDirRecords()).filter((d) => d.parentId === parentId);
    if (siblings.some((d) => d.name === clean)) throw new PersonalError('CONFLICT', '同级目录已存在同名文件夹');
    const ts = nowMs();
    const rec: PersonalDirRecord = {
      id: newUuid(),
      parentId: parentId ?? null,
      name: clean,
      createdAt: ts,
      updatedAt: ts,
    };
    await this.storage.putSealedJson('personal_meta', DIR_PREFIX + rec.id, rec);
    return { ...rec, fileCount: 0, dirCount: 0 };
  }

  async renameDir(dirId: string, name: string): Promise<PersonalDirDTO> {
    const rec = await this.getDirRecord(dirId);
    const clean = normalizeName(name);
    const siblings = (await this.listDirRecords()).filter((d) => d.parentId === rec.parentId && d.id !== dirId);
    if (siblings.some((d) => d.name === clean)) throw new PersonalError('CONFLICT', '同级目录已存在同名文件夹');
    rec.name = clean;
    rec.updatedAt = nowMs();
    await this.storage.putSealedJson('personal_meta', DIR_PREFIX + rec.id, rec);
    const allDirs = await this.listDirRecords();
    const allFiles = await this.listFileRecords();
    return {
      ...rec,
      fileCount: allFiles.filter((f) => f.dirId === rec.id).length,
      dirCount: allDirs.filter((d) => d.parentId === rec.id).length,
    };
  }

  private async isDescendant(candidateId: string, ancestorId: string): Promise<boolean> {
    const dirs = await this.listDirRecords();
    const byId = new Map(dirs.map((d) => [d.id, d]));
    let cur = byId.get(candidateId);
    while (cur) {
      if (cur.parentId === ancestorId) return true;
      cur = cur.parentId ? byId.get(cur.parentId) : undefined;
    }
    return false;
  }

  async moveDir(dirId: string, parentId: string | null): Promise<PersonalDirDTO> {
    const rec = await this.getDirRecord(dirId);
    if (parentId) {
      if (parentId === dirId) throw new PersonalError('INVALID', '不能移动到自身');
      await this.getDirRecord(parentId);
      if (await this.isDescendant(parentId, dirId)) throw new PersonalError('INVALID', '不能移动到子目录');
    }
    const siblings = (await this.listDirRecords()).filter((d) => d.parentId === parentId && d.id !== dirId);
    if (siblings.some((d) => d.name === rec.name)) throw new PersonalError('CONFLICT', '目标目录存在同名文件夹');
    rec.parentId = parentId ?? null;
    rec.updatedAt = nowMs();
    await this.storage.putSealedJson('personal_meta', DIR_PREFIX + rec.id, rec);
    const allDirs = await this.listDirRecords();
    const allFiles = await this.listFileRecords();
    return {
      ...rec,
      fileCount: allFiles.filter((f) => f.dirId === rec.id).length,
      dirCount: allDirs.filter((d) => d.parentId === rec.id).length,
    };
  }

  async deleteDir(dirId: string, recursive: boolean): Promise<void> {
    await this.getDirRecord(dirId);
    const dirs = await this.listDirRecords();
    const files = await this.listFileRecords();
    const children = dirs.filter((d) => d.parentId === dirId);
    const ownFiles = files.filter((f) => f.dirId === dirId);
    if (!recursive && (children.length > 0 || ownFiles.length > 0)) {
      throw new PersonalError('CONFLICT', '目录非空，需确认递归删除');
    }
    // 收集整棵子树
    const toDeleteDirs: string[] = [];
    const queue: string[] = [dirId];
    while (queue.length > 0) {
      const cur = queue.shift()!;
      toDeleteDirs.push(cur);
      for (const d of dirs) if (d.parentId === cur) queue.push(d.id);
    }
    const dirSet = new Set(toDeleteDirs);
    const filesToDelete = files.filter((f) => f.dirId && dirSet.has(f.dirId));
    for (const f of filesToDelete) {
      await this.storage.clearRawBlobFile('personal_blobs', f.id);
      await this.storage.deleteSealed('personal_meta', FILE_PREFIX + f.id);
    }
    for (const id of toDeleteDirs) {
      await this.storage.deleteSealed('personal_meta', DIR_PREFIX + id);
    }
  }

  /* ---------------- 文件 ---------------- */

  async listFiles(dirId: string | null): Promise<PersonalFileDTO[]> {
    if (dirId) await this.getDirRecord(dirId);
    const files = await this.listFileRecords();
    return files
      .filter((f) => (f.dirId ?? null) === (dirId ?? null))
      .sort((a, b) => b.createdAt - a.createdAt || a.name.localeCompare(b.name))
      .map((f) => this.toFileDTO(f));
  }

  /** 上传/写入文件（仅内存输入 → 加密块落 personal_blobs）。 */
  async importBytes(dirId: string | null, params: ImportPersonalParams): Promise<PersonalFileDTO> {
    if (dirId) await this.getDirRecord(dirId);
    const name = normalizeName(params.name);
    const siblings = (await this.listFileRecords()).filter(
      (f) => (f.dirId ?? null) === (dirId ?? null) && f.name === name,
    );
    if (siblings.length > 0) throw new PersonalError('CONFLICT', '该目录已存在同名文件');
    const bytes = params.bytes;
    const { id: fileId, bytes: fileIdBytes } = newFileId();
    const totalChunks = bytes.length === 0 ? 0 : Math.ceil(bytes.length / CHUNK_SIZE);
    const dek = randomBytes(32);
    const wrappedDek = wrapDEK(this.storage.blobKey, dek, fileIdBytes);
    const prefix = localBlobPrefix(fileIdBytes);
    for (let i = 0; i < totalChunks; i += 1) {
      const part = bytes.subarray(i * CHUNK_SIZE, Math.min(bytes.length, (i + 1) * CHUNK_SIZE));
      const stored = encryptLocalChunkWith(dek, fileIdBytes, i, totalChunks, part, prefix);
      await this.storage.putRawBlob('personal_blobs', `${fileId}|${i}`, stored);
    }
    dek.fill(0);
    const ts = nowMs();
    const rec: PersonalFileRecord = {
      id: fileId,
      dirId: dirId ?? null,
      name,
      size: bytes.length,
      mime: params.mime ?? mimeForFileName(name),
      blake3: bytesToHex(blake3Bytes(bytes)),
      totalChunks,
      createdAt: ts,
      updatedAt: ts,
      sourceKind: params.sourceKind ?? 'upload',
      sourceChannelId: params.sourceChannelId ?? null,
      sourcePeerId: params.sourcePeerId ?? null,
      sourceMessageId: params.sourceMessageId ?? null,
      wrappedDek: base64Encode(wrappedDek),
    };
    await this.storage.putSealedJson('personal_meta', FILE_PREFIX + rec.id, rec);
    return this.toFileDTO(rec);
  }

  async renameFile(fileId: string, name: string): Promise<PersonalFileDTO> {
    const rec = await this.getFileRecord(fileId);
    const clean = normalizeName(name);
    const siblings = (await this.listFileRecords()).filter(
      (f) => f.id !== fileId && (f.dirId ?? null) === (rec.dirId ?? null) && f.name === clean,
    );
    if (siblings.length > 0) throw new PersonalError('CONFLICT', '该目录已存在同名文件');
    rec.name = clean;
    rec.updatedAt = nowMs();
    await this.storage.putSealedJson('personal_meta', FILE_PREFIX + rec.id, rec);
    return this.toFileDTO(rec);
  }

  async moveFile(fileId: string, dirId: string | null): Promise<PersonalFileDTO> {
    const rec = await this.getFileRecord(fileId);
    if (dirId) await this.getDirRecord(dirId);
    const siblings = (await this.listFileRecords()).filter(
      (f) => f.id !== fileId && (f.dirId ?? null) === (dirId ?? null) && f.name === rec.name,
    );
    if (siblings.length > 0) throw new PersonalError('CONFLICT', '目标目录已存在同名文件');
    rec.dirId = dirId ?? null;
    rec.updatedAt = nowMs();
    await this.storage.putSealedJson('personal_meta', FILE_PREFIX + rec.id, rec);
    return this.toFileDTO(rec);
  }

  async deleteFile(fileId: string): Promise<void> {
    await this.getFileRecord(fileId);
    await this.storage.clearRawBlobFile('personal_blobs', fileId);
    await this.storage.deleteSealed('personal_meta', FILE_PREFIX + fileId);
  }

  /** 读取文件明文（仅内存；用于预览/测试）。 */
  async readBytes(fileId: string): Promise<Uint8Array> {
    const rec = await this.getFileRecord(fileId);
    const fileIdBytes = fileIdToBytes(rec.id);
    const dek = unwrapDEK(this.storage.blobKey, base64Decode(rec.wrappedDek), fileIdBytes);
    const prefix = localBlobPrefix(fileIdBytes);
    const parts: Uint8Array[] = [];
    for (let i = 0; i < rec.totalChunks; i += 1) {
      const stored = await this.storage.getRawBlob('personal_blobs', `${rec.id}|${i}`);
      if (!stored) throw new PersonalError('NOT_FOUND', '文件块缺失');
      parts.push(decryptLocalChunkWith(dek, fileIdBytes, i, rec.totalChunks, stored, prefix));
    }
    dek.fill(0);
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

  /** 内存预览（白名单 + ≤20 MiB；其余明确拒绝）。不写任何临时文件。 */
  async previewFile(fileId: string): Promise<PersonalPreviewDTO> {
    const rec = await this.getFileRecord(fileId);
    const cls = classifyPreview(rec.name, rec.size);
    if (!cls.previewable) throw new PersonalError('UNSUPPORTED', cls.reason ?? '该格式暂不支持在线预览');
    const bytes = await this.readBytes(fileId);
    const built = buildPreviewFromBytes(rec.name, rec.mime, bytes);
    return {
      fileId: rec.id,
      kind: built.kind,
      fileName: rec.name,
      mime: rec.mime,
      size: rec.size,
      text: built.text,
      dataUrl: built.dataUrl,
      truncated: built.truncated,
      encryption: { atRest: 'encrypted', preview: 'memory-only' },
    };
  }

  /** 测试/诊断：确认文件块为密文且不含明文特征。 */
  async getFileRecordForTest(fileId: string): Promise<PersonalFileRecord | undefined> {
    return this.storage.getSealedJson<PersonalFileRecord>('personal_meta', FILE_PREFIX + fileId);
  }
}

function encryptLocalChunkWith(
  dek: Uint8Array,
  fileIdBytes: Uint8Array,
  index: number,
  total: number,
  plain: Uint8Array,
  prefix: Uint8Array,
): Uint8Array {
  return encryptLocalChunkWithPrefix(dek, fileIdBytes, index, total, plain, prefix);
}

import { chunkNonce, blobChunkAAD, sealWithNonce, openWithNonce } from '../crypto';

function encryptLocalChunkWithPrefix(
  dek: Uint8Array,
  fileIdBytes: Uint8Array,
  index: number,
  total: number,
  plain: Uint8Array,
  prefix: Uint8Array,
): Uint8Array {
  const nonce = chunkNonce(prefix, index);
  const aad = blobChunkAAD(fileIdBytes, index, total);
  const ct = sealWithNonce(dek, nonce, plain, aad);
  const out = new Uint8Array(nonce.length + ct.length);
  out.set(nonce, 0);
  out.set(ct, nonce.length);
  return out;
}

function decryptLocalChunkWith(
  dek: Uint8Array,
  fileIdBytes: Uint8Array,
  index: number,
  total: number,
  stored: Uint8Array,
  _prefix: Uint8Array,
): Uint8Array {
  if (stored.length < 24 + 16) throw new PersonalError('INVALID', '文件块损坏');
  const nonce = stored.subarray(0, 24);
  const ct = stored.subarray(24);
  const aad = blobChunkAAD(fileIdBytes, index, total);
  return openWithNonce(dek, nonce, ct, aad);
}

export type { Bytes, PreviewKind };
