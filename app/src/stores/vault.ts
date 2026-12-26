import { defineStore } from 'pinia';
import { computed, ref } from 'vue';
import { getBridge, parseAppError, type VaultState, type SpaceInfo, type BackupInfo, type VaultCreateOptions, type StorageSettings, type VaultSetupDefaults } from '@/api';
import { setLocale } from '@/i18n';

export const useVaultStore = defineStore('vault', () => {
  const vault = ref<VaultState | null>(null);
  const spaces = ref<SpaceInfo[]>([]);
  const busy = ref(false);
  const unlocking = ref(false);
  const setupDefaults = ref<VaultSetupDefaults>({ chatDir: '', filesDir: '', nickname: '' });
  const storageSettings = ref<StorageSettings | null>(null);

  const state = computed(() => vault.value?.state ?? 'uninitialized');
  const unlocked = computed(() => state.value === 'unlocked');
  const softLocked = computed(() => vault.value?.softLocked === true);
  const locked = computed(() => state.value === 'locked');
  const uninitialized = computed(() => state.value === 'uninitialized');
  const autoLockMinutes = computed(() => vault.value?.autoLockMinutes ?? 5);
  const passwordHint = computed(() => vault.value?.passwordHint ?? '');
  const spaceId = computed(() => vault.value?.spaceId ?? 'default');
  const spaceName = computed(() => vault.value?.spaceName ?? '默认空间');

  function applyState(next: VaultState | null): void {
    vault.value = next;
    unlocking.value = next?.state === 'unlocking';
  }

  async function init(): Promise<VaultState> {
    const bridge = getBridge();
    const st = await bridge.vault.status();
    applyState(st);
    spaces.value = await bridge.vault.listSpaces();
    return st;
  }

  async function refresh(): Promise<VaultState> {
    return init();
  }

  async function setup(): Promise<VaultSetupDefaults> {
    const d = await getBridge().vault.setupDefaults();
    setupDefaults.value = d;
    return d;
  }

  async function create(password: string, hint: string, options?: Partial<VaultCreateOptions>): Promise<VaultState> {
    busy.value = true;
    try {
      const opts: VaultCreateOptions = {
        nickname: options?.nickname ?? setupDefaults.value.nickname ?? '',
        chatDir: options?.chatDir ?? '',
        filesDir: options?.filesDir ?? '',
      };
      const st = await getBridge().vault.createWithOptions(password, hint, opts);
      applyState(st);
      spaces.value = await getBridge().vault.listSpaces();
      return st;
    } catch (err) {
      throw parseAppError(err);
    } finally {
      busy.value = false;
    }
  }

  async function unlock(password: string): Promise<VaultState> {
    unlocking.value = true;
    busy.value = true;
    try {
      const st = await getBridge().vault.unlock(password);
      applyState(st);
      return st;
    } catch (err) {
      const e = parseAppError(err);
      if (vault.value?.softLocked) {
        vault.value = { ...vault.value, lastError: e };
      } else {
        vault.value = { ...(vault.value ?? { autoLockMinutes: 5, vaultVersion: 1, spaceId: 'default', spaceName: '', passwordHint: '' } as VaultState), state: 'locked', lastError: e };
      }
      throw e;
    } finally {
      unlocking.value = false;
      busy.value = false;
    }
  }

  async function lock(): Promise<void> {
    await getBridge().vault.lock();
    applyState(await getBridge().vault.status());
  }

  async function changePassword(oldPassword: string, newPassword: string): Promise<void> {
    await getBridge().vault.changePassword(oldPassword, newPassword);
  }

  async function setAutoLock(minutes: 1 | 5 | 10 | 30): Promise<VaultState> {
    const st = await getBridge().vault.setAutoLock(minutes);
    applyState(st);
    return st;
  }

  async function listSpaces(): Promise<SpaceInfo[]> {
    spaces.value = await getBridge().vault.listSpaces();
    return spaces.value;
  }

  async function createSpace(name: string): Promise<VaultState> {
    const st = await getBridge().vault.createSpace(name);
    applyState(st);
    spaces.value = await getBridge().vault.listSpaces();
    return st;
  }

  async function switchSpace(id: string): Promise<VaultState> {
    const st = await getBridge().vault.switchSpace(id);
    applyState(st);
    spaces.value = await getBridge().vault.listSpaces();
    return st;
  }

  async function exportBackup(destPath = ''): Promise<BackupInfo> {
    return getBridge().vault.exportBackup(destPath);
  }

  async function exportBackupText(): Promise<string> {
    return getBridge().vault.exportBackupText();
  }

  async function importBackupText(password: string, text: string): Promise<VaultState> {
    const st = await getBridge().vault.importBackupText(password, text);
    applyState(st);
    spaces.value = await getBridge().vault.listSpaces();
    return st;
  }

  async function loadStorageSettings(): Promise<StorageSettings> {
    const s = await getBridge().vault.storageSettings();
    storageSettings.value = s;
    return s;
  }

  function syncLocaleFromHint(): void {
    // 由 settings store 负责语言；此处保留占位避免循环依赖。
    void setLocale;
  }

  return {
    vault,
    spaces,
    busy,
    unlocking,
    setupDefaults,
    storageSettings,
    state,
    unlocked,
    softLocked,
    locked,
    uninitialized,
    autoLockMinutes,
    passwordHint,
    spaceId,
    spaceName,
    applyState,
    init,
    refresh,
    setup,
    create,
    unlock,
    lock,
    changePassword,
    setAutoLock,
    listSpaces,
    createSpace,
    switchSpace,
    exportBackup,
    exportBackupText,
    importBackupText,
    loadStorageSettings,
    syncLocaleFromHint,
  };
});
