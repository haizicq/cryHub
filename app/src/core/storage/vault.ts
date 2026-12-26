/**
 * Vault 头与密钥派生（Argon2id + XChaCha20-Poly1305 包裹 MasterKey）。
 * 头部只保存非敏感参数与密文；密码提示词单独明文保存（不参与派生）。
 */
import {
  DEFAULT_ARGON,
  DomainBackup,
  DomainBlob,
  DomainStore,
  DomainVaultHead,
  SALT_LEN,
  base64Decode,
  base64Encode,
  blake3Hex,
  concatBytes,
  deriveIdentity,
  deriveKEK,
  fromUtf8,
  hkdf,
  open,
  randomBytes,
  seal,
  unwrapMasterKey,
  utf8,
  wrapMasterKey,
  type ArgonParams,
  type Identity,
} from '../crypto';

export interface VaultHeadRecord {
  version: 1;
  argon: ArgonParams;
  salt: string;
  wrapNonce: string;
  wrappedMasterKey: string;
  identityPub: string;
  boxPub: string;
  createdAt: number;
  checksum: string;
}

export interface VaultKeys {
  masterKey: Uint8Array;
  identity: Identity;
  storeKey: Uint8Array;
  blobKey: Uint8Array;
  backupKey: Uint8Array;
}

export class VaultError extends Error {
  readonly code: 'INVALID_PASSWORD' | 'CORRUPT' | 'IDENTITY_MISMATCH' | 'INVALID_INPUT';
  constructor(code: 'INVALID_PASSWORD' | 'CORRUPT' | 'IDENTITY_MISMATCH' | 'INVALID_INPUT', message: string) {
    super(message);
    this.name = 'VaultError';
    this.code = code;
  }
}

export function vaultHeadAAD(spaceId: string): Uint8Array {
  return utf8(`${DomainVaultHead}/${spaceId}`);
}

function checksumOf(head: Omit<VaultHeadRecord, 'checksum'>): string {
  const canonical = JSON.stringify([
    head.version,
    head.argon.memoryKiB,
    head.argon.time,
    head.argon.threads,
    head.salt,
    head.wrapNonce,
    head.wrappedMasterKey,
    head.identityPub,
    head.boxPub,
    head.createdAt,
  ]);
  return blake3Hex(utf8(canonical));
}

/** 由 MasterKey 派生存储/备份密钥与身份密钥（不保留额外副本以外的状态）。 */
export function deriveVaultKeys(masterKey: Uint8Array): VaultKeys {
  if (masterKey.length !== 32) throw new VaultError('INVALID_INPUT', 'master key must be 32 bytes');
  return {
    masterKey: new Uint8Array(masterKey),
    identity: deriveIdentity(masterKey),
    storeKey: hkdf(masterKey, undefined, DomainStore, 32),
    blobKey: hkdf(masterKey, undefined, DomainBlob, 32),
    backupKey: hkdf(masterKey, undefined, DomainBackup, 32),
  };
}

export interface CreateVaultHeadOptions {
  argon?: ArgonParams;
  createdAt?: number;
  /** 测试可注入固定 salt（仅测试使用）。 */
  salt?: Uint8Array;
}

/** 用指定 MasterKey + 密码构造 Vault 头（首次建库 / 备份恢复共用）。 */
export async function createVaultHeadForMasterKey(
  masterKey: Uint8Array,
  password: string,
  spaceId: string,
  options: CreateVaultHeadOptions = {},
): Promise<VaultHeadRecord> {
  if (!password) throw new VaultError('INVALID_INPUT', '密码不能为空');
  if (masterKey.length !== 32) throw new VaultError('INVALID_INPUT', 'master key must be 32 bytes');
  const argon = options.argon ?? { ...DEFAULT_ARGON };
  const salt = options.salt ?? randomBytes(SALT_LEN);
  if (salt.length !== SALT_LEN) throw new VaultError('INVALID_INPUT', 'salt must be 32 bytes');
  const createdAt = options.createdAt ?? Date.now();
  const kek = await deriveKEK(password, salt, argon);
  const { nonce, wrapped } = wrapMasterKey(kek, masterKey, vaultHeadAAD(spaceId));
  kek.fill(0);
  const identity = deriveIdentity(masterKey);
  const partial: Omit<VaultHeadRecord, 'checksum'> = {
    version: 1,
    argon: { memoryKiB: argon.memoryKiB, time: argon.time, threads: argon.threads },
    salt: base64Encode(salt),
    wrapNonce: base64Encode(nonce),
    wrappedMasterKey: base64Encode(wrapped),
    identityPub: base64Encode(identity.ed25519Pub),
    boxPub: base64Encode(identity.x25519Pub),
    createdAt,
  };
  return { ...partial, checksum: checksumOf(partial) };
}

/** 首次建库：随机 MasterKey + Argon2id 派生 KEK + 包裹 MasterKey，生成 Vault 头。 */
export async function createVaultHead(
  password: string,
  spaceId: string,
  options: CreateVaultHeadOptions = {},
): Promise<{ head: VaultHeadRecord; keys: VaultKeys }> {
  if (!password) throw new VaultError('INVALID_INPUT', '密码不能为空');
  const masterKey = randomBytes(32);
  const head = await createVaultHeadForMasterKey(masterKey, password, spaceId, options);
  return { head, keys: deriveVaultKeys(masterKey) };
}

/** 校验头部完整性（不派生密码）。 */
export function verifyVaultHead(head: VaultHeadRecord): void {
  if (head.version !== 1 || !head.argon) throw new VaultError('CORRUPT', '保险库头格式无效');
  const { checksum, ...rest } = head;
  if (checksumOf(rest) !== checksum) throw new VaultError('CORRUPT', '保险库头校验失败');
}

export function openVaultHeadRecord(raw: VaultHeadRecord): VaultHeadRecord {
  verifyVaultHead(raw);
  return raw;
}

/** 解锁：按头部参数派生 KEK → 解包 MasterKey → 校验身份公钥。 */
export async function unlockVaultHead(head: VaultHeadRecord, password: string, spaceId: string): Promise<VaultKeys> {
  verifyVaultHead(head);
  let kek: Uint8Array;
  try {
    kek = await deriveKEK(password, base64Decode(head.salt), head.argon);
  } catch {
    throw new VaultError('CORRUPT', '保险库参数无效');
  }
  let masterKey: Uint8Array;
  try {
    masterKey = unwrapMasterKey(
      kek,
      base64Decode(head.wrapNonce),
      base64Decode(head.wrappedMasterKey),
      vaultHeadAAD(spaceId),
    );
  } catch {
    throw new VaultError('INVALID_PASSWORD', '密码错误');
  } finally {
    kek.fill(0);
  }
  const keys = deriveVaultKeys(masterKey);
  const expectEd = base64Decode(head.identityPub);
  const expectX = base64Decode(head.boxPub);
  if (!sameBytes(keys.identity.ed25519Pub, expectEd) || !sameBytes(keys.identity.x25519Pub, expectX)) {
    masterKey.fill(0);
    throw new VaultError('IDENTITY_MISMATCH', '身份公钥不匹配');
  }
  return keys;
}

function sameBytes(a: Uint8Array, b: Uint8Array): boolean {
  if (a.length !== b.length) return false;
  let d = 0;
  for (let i = 0; i < a.length; i += 1) d |= a[i]! ^ b[i]!;
  return d === 0;
}

/** 改密：仅用新 KEK 重包同一 MasterKey（不改变身份与数据）。 */
export async function rewrapVaultHead(
  head: VaultHeadRecord,
  masterKey: Uint8Array,
  newPassword: string,
  spaceId: string,
  options: { argon?: ArgonParams; createdAt?: number; salt?: Uint8Array } = {},
): Promise<VaultHeadRecord> {
  verifyVaultHead(head);
  if (!newPassword) throw new VaultError('INVALID_INPUT', '新密码不能为空');
  const argon = options.argon ?? head.argon;
  const salt = options.salt ?? randomBytes(SALT_LEN);
  const kek = await deriveKEK(newPassword, salt, argon);
  const { nonce, wrapped } = wrapMasterKey(kek, masterKey, vaultHeadAAD(spaceId));
  kek.fill(0);
  const partial: Omit<VaultHeadRecord, 'checksum'> = {
    version: 1,
    argon: { memoryKiB: argon.memoryKiB, time: argon.time, threads: argon.threads },
    salt: base64Encode(salt),
    wrapNonce: base64Encode(nonce),
    wrappedMasterKey: base64Encode(wrapped),
    identityPub: head.identityPub,
    boxPub: head.boxPub,
    createdAt: options.createdAt ?? head.createdAt,
  };
  return { ...partial, checksum: checksumOf(partial) };
}

/* ------------------------------------------------------------------ */
/* 加密记录（统一 XChaCha20-Poly1305 + AAD 绑定 store/space/key）          */
/* ------------------------------------------------------------------ */

export interface SealedRecord {
  n: string;
  ct: string;
}

export function recordAAD(spaceId: string, store: string, key: string): Uint8Array {
  return utf8(`${DomainStore}/${store}/${spaceId}/${key}`);
}

export function sealRecord(storeKey: Uint8Array, spaceId: string, store: string, key: string, plaintext: Uint8Array): SealedRecord {
  const box = seal(storeKey, plaintext, recordAAD(spaceId, store, key));
  return {
    n: base64Encode(box.subarray(0, 24)),
    ct: base64Encode(box.subarray(24)),
  };
}

export function openRecord(storeKey: Uint8Array, spaceId: string, store: string, key: string, rec: SealedRecord): Uint8Array {
  if (!rec || typeof rec.n !== 'string' || typeof rec.ct !== 'string') {
    throw new VaultError('CORRUPT', '加密记录格式无效');
  }
  const box = concatBytes(base64Decode(rec.n), base64Decode(rec.ct));
  return open(storeKey, box, recordAAD(spaceId, store, key));
}

export function sealJson<T>(storeKey: Uint8Array, spaceId: string, store: string, key: string, value: T): SealedRecord {
  return sealRecord(storeKey, spaceId, store, key, utf8(JSON.stringify(value)));
}

export function openJson<T>(storeKey: Uint8Array, spaceId: string, store: string, key: string, rec: SealedRecord): T {
  return JSON.parse(fromUtf8(openRecord(storeKey, spaceId, store, key, rec))) as T;
}
