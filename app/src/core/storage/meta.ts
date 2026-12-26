/**
 * 元数据库 `cryhub-mobile-meta`：空间列表、Vault 头、明文提示词、非敏感设置。
 * 不保存任何消息/文件/密钥明文。
 */
import { openDatabase, idbGet, idbPut, idbDelete, idbGetAllEntries } from './idb';
import type { VaultHeadRecord } from './vault';

export const META_DB_NAME = 'cryhub-mobile-meta';
export const META_DB_VERSION = 1;
export const DEFAULT_SPACE_ID = 'default';

export type AutoLockMinutes = 1 | 5 | 10 | 30;
export type Language = 'zh-CN' | 'en';

export interface SpaceRecord {
  id: string;
  name: string;
  initialized: boolean;
  active: boolean;
  createdAt: number;
}

export interface SpaceSettingsRecord {
  language: Language;
  nickname: string;
  channelNicknames: Record<string, string>;
  autoLockMinutes: AutoLockMinutes;
  notificationsEnabled: boolean;
  /** 内置消息提示音样式（chime/ding/pop/soft/marimba）。 */
  notificationSound?: string;
  screenshotProtection: boolean;
  debugCiphertext: boolean;
  /** 自动接收图片/文件的单文件大小上限（字节；默认移动端 2 MiB）。 */
  autoReceiveMaxBytes?: number;
}

export function defaultSettings(): SpaceSettingsRecord {
  return {
    language: 'zh-CN',
    nickname: '',
    channelNicknames: {},
    autoLockMinutes: 5,
    notificationsEnabled: true,
    notificationSound: 'chime',
    screenshotProtection: false,
    debugCiphertext: false,
    autoReceiveMaxBytes: 2 << 20,
  };
}

export class MetaStorage {
  private db: IDBDatabase | null = null;
  constructor(
    private readonly factory: IDBFactory = indexedDB,
    private readonly dbName: string = META_DB_NAME,
  ) {}

  async init(): Promise<void> {
    if (this.db) return;
    this.db = await openDatabase(this.dbName, META_DB_VERSION, (db) => {
      for (const name of ['spaces', 'vaults', 'settings', 'hints']) {
        if (!db.objectStoreNames.contains(name)) db.createObjectStore(name);
      }
    }, this.factory);
  }

  close(): void {
    this.db?.close();
    this.db = null;
  }

  private requireDb(): IDBDatabase {
    if (!this.db) throw new Error('MetaStorage 尚未初始化');
    return this.db;
  }

  async listSpaces(): Promise<SpaceRecord[]> {
    const entries = await idbGetAllEntries<SpaceRecord>(this.requireDb(), 'spaces');
    const list = entries.map((e) => e.value);
    list.sort((a, b) => {
      if (a.id === DEFAULT_SPACE_ID && b.id !== DEFAULT_SPACE_ID) return -1;
      if (b.id === DEFAULT_SPACE_ID && a.id !== DEFAULT_SPACE_ID) return 1;
      return a.createdAt - b.createdAt;
    });
    return list;
  }

  async getSpace(id: string): Promise<SpaceRecord | undefined> {
    return idbGet<SpaceRecord>(this.requireDb(), 'spaces', id);
  }

  async putSpace(space: SpaceRecord): Promise<void> {
    await idbPut(this.requireDb(), 'spaces', space, space.id);
  }

  async getActiveSpaceId(): Promise<string> {
    const spaces = await this.listSpaces();
    return spaces.find((s) => s.active)?.id ?? DEFAULT_SPACE_ID;
  }

  async setActiveSpaceId(id: string): Promise<void> {
    const spaces = await this.listSpaces();
    const target = spaces.find((s) => s.id === id);
    if (!target) throw new Error('数据空间不存在');
    for (const s of spaces) {
      const active = s.id === id;
      if (s.active !== active) await this.putSpace({ ...s, active });
    }
  }

  /** 确保默认空间存在（不初始化 vault）。 */
  async ensureDefaultSpace(now = Date.now()): Promise<SpaceRecord> {
    const existing = await this.getSpace(DEFAULT_SPACE_ID);
    if (existing) return existing;
    const all = await this.listSpaces();
    const created: SpaceRecord = {
      id: DEFAULT_SPACE_ID,
      name: '默认空间',
      initialized: false,
      active: all.length === 0,
      createdAt: now,
    };
    await this.putSpace(created);
    return created;
  }

  async getVaultHead(spaceId: string): Promise<VaultHeadRecord | undefined> {
    return idbGet<VaultHeadRecord>(this.requireDb(), 'vaults', spaceId);
  }

  async putVaultHead(spaceId: string, head: VaultHeadRecord): Promise<void> {
    await idbPut(this.requireDb(), 'vaults', head, spaceId);
  }

  async deleteVaultHead(spaceId: string): Promise<void> {
    await idbDelete(this.requireDb(), 'vaults', spaceId);
  }

  /** 明文密码提示词（≤120 字符，不参与派生，锁定状态可读）。 */
  async getHint(spaceId: string): Promise<string> {
    return (await idbGet<string>(this.requireDb(), 'hints', spaceId)) ?? '';
  }

  async setHint(spaceId: string, hint: string): Promise<void> {
    const trimmed = hint.trim();
    if (trimmed.length > 120) throw new Error('密码提示词最多 120 字符');
    await idbPut(this.requireDb(), 'hints', trimmed, spaceId);
  }

  async getSettings(spaceId: string): Promise<SpaceSettingsRecord> {
    const stored = await idbGet<Partial<SpaceSettingsRecord>>(this.requireDb(), 'settings', spaceId);
    return { ...defaultSettings(), ...(stored ?? {}) };
  }

  async setSettings(spaceId: string, patch: Partial<SpaceSettingsRecord>): Promise<SpaceSettingsRecord> {
    const current = await this.getSettings(spaceId);
    const next: SpaceSettingsRecord = { ...current, ...patch };
    if (patch.channelNicknames) next.channelNicknames = { ...patch.channelNicknames };
    await idbPut(this.requireDb(), 'settings', next, spaceId);
    return next;
  }
}
