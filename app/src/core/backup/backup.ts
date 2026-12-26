/**
 * 加密备份（文件头 CRYHUB-BACKUP-1）：
 *  - 导出无需再次输入密码：备份内嵌当前 Vault 头（本身已被用户密码包裹）；
 *  - 全库 dump（已是密文记录）用 BackupKey = HKDF(MasterKey, "cryhub/v1/backup") + AEAD 整体加密；
 *  - 导入需锁定：用备份内嵌 Vault 头 + 用户密码解锁得到 MasterKey → 派生 BackupKey 解密 dump → 还原数据。
 * 记录 AAD 绑定 spaceId，因此导入会还原到原 spaceId 数据空间（不存在则创建并切过去）。
 */
import {
  DomainBackup,
  base64Decode,
  base64Encode,
  blake3Hex,
  hkdf,
  open,
  seal,
  utf8,
  fromUtf8,
} from '../crypto';
import { openVaultHeadRecord, unlockVaultHead, verifyVaultHead, type VaultHeadRecord } from '../storage/vault';
import { WireError, WIRE_CODE } from '../protocol/errors';

export const BACKUP_MAGIC = 'CRYHUB-BACKUP-1';
const BACKUP_DATA_AAD = 'cryhub/v1/backup/data';

export interface BackupDump {
  format: 1;
  spaceId: string;
  spaceName: string;
  hint: string;
  settings: unknown;
  createdAt: number;
  stores: {
    kv: Array<[string, unknown]>;
    messages: Array<[string, unknown]>;
    outbox: Array<[string, unknown]>;
    dedupe: Array<[string, unknown]>;
    transfers: Array<[string, unknown]>;
    personal_meta: Array<[string, unknown]>;
    blobs: Array<[string, string]>;
    personal_blobs: Array<[string, string]>;
  };
}

interface BackupEnvelope {
  version: 1;
  createdAt: number;
  spaceId: string;
  head: VaultHeadRecord;
  sealed: string;
  checksum: string;
}

export class BackupError extends Error {
  readonly code: 'INVALID_PASSWORD' | 'CORRUPT' | 'INVALID_INPUT';
  constructor(code: 'INVALID_PASSWORD' | 'CORRUPT' | 'INVALID_INPUT', message: string) {
    super(message);
    this.name = 'BackupError';
    this.code = code;
  }
}

function checksumOf(env: Omit<BackupEnvelope, 'checksum'>): string {
  return blake3Hex(utf8(JSON.stringify(env)));
}

/** 生成加密备份文本（依赖当前已解锁 MasterKey 与现存 Vault 头）。 */
export async function sealBackup(
  masterKey: Uint8Array,
  head: VaultHeadRecord,
  dump: BackupDump,
  createdAt: number = Date.now(),
): Promise<string> {
  if (masterKey.length !== 32) throw new BackupError('INVALID_INPUT', 'master key must be 32 bytes');
  verifyVaultHead(head);
  const backupKey = hkdf(masterKey, undefined, DomainBackup, 32);
  const sealed = seal(backupKey, utf8(JSON.stringify(dump)), utf8(BACKUP_DATA_AAD));
  backupKey.fill(0);
  const partial: Omit<BackupEnvelope, 'checksum'> = {
    version: 1,
    createdAt,
    spaceId: dump.spaceId,
    head,
    sealed: base64Encode(sealed),
  };
  const envelope: BackupEnvelope = { ...partial, checksum: checksumOf(partial) };
  return `${BACKUP_MAGIC}\n${JSON.stringify(envelope)}`;
}

export interface OpenedBackup {
  masterKey: Uint8Array;
  dump: BackupDump;
  createdAt: number;
  spaceId: string;
  spaceName: string;
  hint: string;
}

/** 解析并解密备份；密码错误与损坏不泄露内部细节。 */
export async function openBackup(password: string, text: string): Promise<OpenedBackup> {
  const trimmed = (text ?? '').trim();
  if (!trimmed.startsWith(`${BACKUP_MAGIC}\n`)) throw new BackupError('CORRUPT', '备份文件格式无效');
  let env: BackupEnvelope;
  try {
    env = JSON.parse(trimmed.slice(BACKUP_MAGIC.length + 1)) as BackupEnvelope;
  } catch {
    throw new BackupError('CORRUPT', '备份文件格式无效');
  }
  if (!env || env.version !== 1 || !env.head) throw new BackupError('CORRUPT', '备份版本不支持');
  const { checksum, ...rest } = env;
  if (checksumOf(rest) !== checksum) throw new BackupError('CORRUPT', '备份文件已损坏');
  let keys;
  try {
    keys = await unlockVaultHead(env.head, password, env.spaceId || 'default');
  } catch {
    throw new BackupError('INVALID_PASSWORD', '备份密码错误或文件已损坏');
  }
  const backupKey = hkdf(keys.masterKey, undefined, DomainBackup, 32);
  let dump: BackupDump;
  try {
    const plain = open(backupKey, base64Decode(env.sealed), utf8(BACKUP_DATA_AAD));
    dump = JSON.parse(fromUtf8(plain)) as BackupDump;
  } catch {
    keys.masterKey.fill(0);
    throw new BackupError('CORRUPT', '备份内容解密失败');
  } finally {
    backupKey.fill(0);
  }
  if (!dump || dump.format !== 1 || !dump.stores) {
    keys.masterKey.fill(0);
    throw new BackupError('CORRUPT', '备份内容格式无效');
  }
  return {
    masterKey: keys.masterKey,
    dump,
    createdAt: env.createdAt,
    spaceId: dump.spaceId || env.spaceId,
    spaceName: dump.spaceName || '',
    hint: dump.hint ?? '',
  };
}

export function backupErrorToWire(err: unknown): WireError {
  if (err instanceof BackupError) return new WireError(WIRE_CODE.INTERNAL, err.message);
  return new WireError(WIRE_CODE.INTERNAL, '备份操作失败');
}

export { openVaultHeadRecord };
