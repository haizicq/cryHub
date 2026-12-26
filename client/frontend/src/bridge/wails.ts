/**
 * Wails 适配层：只做「结构适配」，不做业务。
 *
 * 硬约束（契约 §6.5）：本文件**禁止** import `client/frontend/bindings/`。
 * 该目录由 `wails3 generate bindings` 在客户端 Go 内核落地后生成，本轮磁盘上不存在；
 * 一旦 import，`vite build` 与 `vue-tsc` 立即失败。因此这里只读取宿主注入的全局对象：
 *
 *   window.__CRYHUB_BRIDGE__ = { App: {...}, Vault: {...}, ... }   // 生成物命名空间
 * 或
 *   window.__CRYHUB_BRIDGE__ = { app: {...}, vault: {...}, ... }   // 归一化后的命名空间
 *
 * 适配职责：
 *  1. 命名空间/方法名大小写差异（App.Info / app.info）→ 统一调用。
 *  2. Go 侧 error（JSON AppError 字符串）→ parseAppError → BridgeError。
 *  3. 缺失方法 → 明确的 INTERNAL 错误（不静默返回假数据）。
 *
 * 未覆盖：Wails runtime 的事件订阅（Events.On）需要在 Go 内核落地时由宿主把 EventBus
 * 直接挂到 `__CRYHUB_BRIDGE__.events`；否则退化为本地空事件总线（UI 仍可渲染首屏，
 * 但收不到推送），并在控制台告警一次。
 */

import { BridgeError, parseAppError } from './errors';
import type {
  AppApi,
  Attachment,
  BackupInfo,
  Bootstrap,
  Channel,
  ChannelApi,
  ChannelRSAKeys,
  ChannelSAS,
  ClipboardState,
  CryHubBridge,
  EventBus,
  EventMap,
  GlobalAttachment,
  InviteExport,
  MessageApi,
  MessageHit,
  MessagePage,
  FailedMessage,
  AppInfo,
  AutoReceiveSettings,
  CiphertextDebugState,
  Member,
  Message,
  NetworkProfile,
  NetworkProfileInput,
  NetworkTestResult,
  PickedFile,
  ProfileSettings,
  RelaySwitchResult,
  NotificationSettings,
  NotifyResult,
  Language,
  LanguageState,
  OpenLocalResult,
  PersonalDir,
  PersonalFile,
  PersonalFilesApi,
  PersonalPreview,
  PreviewCacheCleanup,
  PreviewContent,
  RelayApi,
  RelayState,
  ScreenshotProtectionState,
  StorageMigrationRequest,
  StorageMigrationResult,
  StorageSettings,
  SystemApi,
  Transfer,
  TransferApi,
  UpdateInfo,
  VaultApi,
  VaultCreateOptions,
  VaultSetupDefaults,
  VaultState,
  SpaceInfo,
  AutoLockMinutes,
} from './types';

export const BRIDGE_GLOBAL = '__CRYHUB_BRIDGE__';

type RawCall = (...args: unknown[]) => unknown;
type RawGroup = Record<string, unknown>;
type RawBridge = Record<string, unknown>;

export function readRawBridge(): RawBridge | null {
  const host = globalThis as Record<string, unknown>;
  const raw = host[BRIDGE_GLOBAL];
  if (typeof raw !== 'object' || raw === null) return null;
  return raw as RawBridge;
}

function groupOf(raw: RawBridge, names: readonly string[]): RawGroup | null {
  for (const name of names) {
    const value = raw[name];
    if (typeof value === 'object' && value !== null) return value as RawGroup;
  }
  return null;
}

function methodOf(group: RawGroup | null, names: readonly string[]): RawCall | null {
  if (group === null) return null;
  for (const name of names) {
    const value = group[name];
    if (typeof value === 'function') return value as RawCall;
  }
  return null;
}

function warnOnce(message: string): void {
  const host = globalThis as Record<string, unknown>;
  const key = '__CRYHUB_BRIDGE_WARNED__';
  const seen = host[key];
  if (Array.isArray(seen) && seen.includes(message)) return;
  if (Array.isArray(seen)) seen.push(message);
  else host[key] = [message];
  // eslint-disable-next-line no-console
  console.warn(`[bridge] ${message}`);
}

/** 本地空事件总线：宿主管不了推送时的降级实现，保证 `on()` 永远返回可用的解绑函数。 */
function createLocalEventBus(): EventBus {
  const handlers = new Map<keyof EventMap, Set<(payload: never) => void>>();
  const off = (name: keyof EventMap, handler: (payload: never) => void): void => {
    handlers.get(name)?.delete(handler);
  };
  return {
    on(name, handler) {
      const set = handlers.get(name) ?? new Set<(payload: never) => void>();
      set.add(handler as unknown as (payload: never) => void);
      handlers.set(name, set);
      return () => {
        off(name, handler as unknown as (payload: never) => void);
      };
    },
    once(name, handler) {
      // 本地总线没有 emit，once 退化为 on；宿主提供真实总线时才有「只触发一次」语义。
      return this.on(name, handler);
    },
    off(name, handler) {
      off(name, handler as unknown as (payload: never) => void);
    },
  };
}

export function createWailsBridge(): CryHubBridge {
  const raw = readRawBridge();
  if (raw === null) {
    throw new BridgeError('INTERNAL', '未检测到 __CRYHUB_BRIDGE__，Wails 绑定尚未注入');
  }

  const app = groupOf(raw, ['App', 'app']);
  const vault = groupOf(raw, ['Vault', 'vault']);
  const channels = groupOf(raw, ['Channels', 'channels']);
  const messages = groupOf(raw, ['Messages', 'messages']);
  const transfers = groupOf(raw, ['Transfers', 'transfers']);
  const relay = groupOf(raw, ['Relay', 'relay']);
  const system = groupOf(raw, ['System', 'system']);
  const personalFiles = groupOf(raw, ['PersonalFiles', 'personalFiles']);

  async function invoke<T>(path: string, group: RawGroup | null, candidates: readonly string[], args: unknown[]): Promise<T> {
    const fn = methodOf(group, candidates);
    if (fn === null) {
      throw new BridgeError('INTERNAL', `Wails 绑定缺失：${path}`, { retryable: false });
    }
    try {
      return (await fn(...args)) as T;
    } catch (error) {
      const parsed = parseAppError(error);
      throw new BridgeError(parsed.code, parsed.message, {
        retryable: parsed.retryable,
        retryAfterMs: parsed.retryAfterMs,
      });
    }
  }

  const appApi: AppApi = {
    info: () => invoke<AppInfo>('app.info', app, ['Info', 'info'], []),
    bootstrap: () => invoke<Bootstrap>('app.bootstrap', app, ['Bootstrap', 'bootstrap'], []),
  };

  const vaultApi: VaultApi = {
    status: () => invoke<VaultState>('vault.status', vault, ['Status', 'status'], []),
    create: (password, hint) =>
      invoke<VaultState>('vault.create', vault, ['Create', 'create'], [password, hint]),
    createWithOptions: (password, hint, options: VaultCreateOptions) =>
      invoke<VaultState>('vault.createWithOptions', vault, ['CreateWithOptions', 'createWithOptions'], [
        password,
        hint,
        options,
      ]),
    setupDefaults: () =>
      invoke<VaultSetupDefaults>('vault.setupDefaults', vault, ['SetupDefaults', 'setupDefaults'], []),
    storageSettings: () =>
      invoke<StorageSettings>('vault.storageSettings', vault, ['StorageSettings', 'storageSettings'], []),
    migrateStorage: (request: StorageMigrationRequest) =>
      invoke<StorageMigrationResult>('vault.migrateStorage', vault, ['MigrateStorage', 'migrateStorage'], [
        request,
      ]),
    unlock: (password) => invoke<VaultState>('vault.unlock', vault, ['Unlock', 'unlock'], [password]),
    lock: () => invoke<void>('vault.lock', vault, ['Lock', 'lock'], []),
    changePassword: (oldPassword, newPassword) =>
      invoke<void>('vault.changePassword', vault, ['ChangePassword', 'changePassword'], [
        oldPassword,
        newPassword,
      ]),
    setAutoLock: (minutes: AutoLockMinutes) =>
      invoke<VaultState>('vault.setAutoLock', vault, ['SetAutoLock', 'setAutoLock'], [minutes]),
    exportBackup: (destPath) =>
      invoke<BackupInfo>('vault.exportBackup', vault, ['ExportBackup', 'exportBackup'], [destPath]),
    importBackup: (path, password) =>
      invoke<VaultState>('vault.importBackup', vault, ['ImportBackup', 'importBackup'], [path, password]),
    listSpaces: () => invoke<SpaceInfo[]>('vault.listSpaces', vault, ['ListSpaces', 'listSpaces'], []),
    createSpace: (name) =>
      invoke<VaultState>('vault.createSpace', vault, ['CreateSpace', 'createSpace'], [name]),
    switchSpace: (id) =>
      invoke<VaultState>('vault.switchSpace', vault, ['SwitchSpace', 'switchSpace'], [id]),
  };

  const channelApi: ChannelApi = {
    list: () => invoke<Channel[]>('channels.list', channels, ['List', 'list'], []),
    create: (name, networkId) =>
      invoke<Channel>('channels.create', channels, ['CreateWithNetwork', 'createWithNetwork'], [name, networkId]),
    createWithOptions: (name, networkId, chatPrivatePem, chatPublicPem, watermarkEnabled) =>
      invoke<Channel>('channels.createWithOptions', channels, ['CreateWithOptions', 'createWithOptions'], [
        name,
        networkId,
        chatPrivatePem,
        chatPublicPem,
        watermarkEnabled,
      ]),
    generateRSAKeys: () =>
      invoke<ChannelRSAKeys>('channels.generateRSAKeys', channels, [
        'generateRSAKeys',
        'GenerateChatRSAKeys',
        'generateChatRSAKeys',
      ], []),
    importInvite: (invite) =>
      invoke<Channel>('channels.importInvite', channels, ['ImportInvite', 'importInvite'], [invite]),
    leave: (channelId) => invoke<void>('channels.leave', channels, ['Leave', 'leave'], [channelId]),
    members: (channelId) =>
      invoke<Member[]>('channels.members', channels, ['Members', 'members'], [channelId]),
    rotateKey: (channelId) =>
      invoke<Channel>('channels.rotateKey', channels, ['RotateKey', 'rotateKey'], [channelId]),
    removeMember: (channelId, memberId) =>
      invoke<Channel>('channels.removeMember', channels, ['RemoveMember', 'removeMember'], [
        channelId,
        memberId,
      ]),
    sas: (channelId) =>
      invoke<ChannelSAS>('channels.sas', channels, ['SAS', 'sas'], [channelId]),
    verifySas: (channelId, code) =>
      invoke<ChannelSAS>('channels.verifySas', channels, ['VerifySAS', 'verifySas'], [channelId, code]),
    rename: (channelId, name) =>
      invoke<Channel>('channels.rename', channels, ['Rename', 'rename'], [channelId, name]),
    exportInvite: (channelId) =>
      invoke<InviteExport>('channels.exportInvite', channels, ['ExportInvite', 'exportInvite'], [channelId]),
    exportInviteFile: (channelId, destPath) =>
      invoke<InviteExport>('channels.exportInviteFile', channels, ['ExportInviteFile', 'exportInviteFile'], [
        channelId,
        destPath,
      ]),
    setWatermark: (channelId, enabled) =>
      invoke<Channel>('channels.setWatermark', channels, ['SetWatermark', 'setWatermark'], [
        channelId,
        enabled,
      ]),
  };

  const messageApi: MessageApi = {
    history: (channelId, before, limit) =>
      invoke<MessagePage>('messages.history', messages, ['History', 'history'], [channelId, before, limit]),
    send: (channelId, text, replyTo) =>
      invoke<Message>('messages.send', messages, ['Send', 'send'], [channelId, text, replyTo]),
    sendEphemeral: (channelId, text, replyTo, ttlSec) =>
      invoke<Message>('messages.sendEphemeral', messages, ['SendEphemeral', 'sendEphemeral'], [
        channelId,
        text,
        replyTo,
        ttlSec,
      ]),
    recall: (channelId, messageId) =>
      invoke<void>('messages.recall', messages, ['Recall', 'recall'], [channelId, messageId]),
    markRead: (channelId, messageId) =>
      invoke<void>('messages.markRead', messages, ['MarkRead', 'markRead'], [channelId, messageId]),
    search: (query, limit) =>
      invoke<MessageHit[]>('messages.search', messages, ['Search', 'search'], [query, limit]),
    searchInConversation: (channelId, peerId, query, limit) =>
      invoke<MessageHit[]>('messages.searchInConversation', messages, ['SearchInConversation', 'searchInConversation'], [
        channelId,
        peerId,
        query,
        limit,
      ]),
    dmHistory: (channelId, peerId, before, limit) =>
      invoke<MessagePage>('messages.dmHistory', messages, ['DmHistory', 'DMHistory', 'dmHistory'], [
        channelId,
        peerId,
        before,
        limit,
      ]),
    sendDirect: (channelId, targetId, text, replyTo) =>
      invoke<Message>('messages.sendDirect', messages, ['SendDirect', 'sendDirect'], [
        channelId,
        targetId,
        text,
        replyTo,
      ]),
    sendDirectEphemeral: (channelId, targetId, text, replyTo, ttlSec) =>
      invoke<Message>('messages.sendDirectEphemeral', messages, ['SendDirectEphemeral', 'sendDirectEphemeral'], [
        channelId,
        targetId,
        text,
        replyTo,
        ttlSec,
      ]),
    failed: () => invoke<FailedMessage[]>('messages.failed', messages, ['Failed', 'failed'], []),
    deleteFailed: (channelId, messageId) =>
      invoke<void>('messages.deleteFailed', messages, ['DeleteFailed', 'deleteFailed'], [channelId, messageId]),
    clearFailed: () => invoke<void>('messages.clearFailed', messages, ['ClearFailed', 'clearFailed'], []),
  };

  const transferApi: TransferApi = {
    send: (channelId, paths) =>
      invoke<Transfer[]>('transfers.send', transfers, ['Send', 'send'], [channelId, paths]),
    list: (channelId) => invoke<Transfer[]>('transfers.list', transfers, ['List', 'list'], [channelId]),
    accept: (transferId) =>
      invoke<void>('transfers.accept', transfers, ['Accept', 'accept'], [transferId]),
    reject: (transferId) =>
      invoke<void>('transfers.reject', transfers, ['Reject', 'reject'], [transferId]),
    cancel: (transferId) =>
      invoke<void>('transfers.cancel', transfers, ['Cancel', 'cancel'], [transferId]),
    saveAs: (transferId, destPath) =>
      invoke<string>('transfers.saveAs', transfers, ['SaveAs', 'saveAs'], [transferId, destPath]),
    forward: (transferId, targetChannelId) =>
      invoke<Transfer>('transfers.forward', transfers, ['Forward', 'forward'], [transferId, targetChannelId]),
    sendDirect: (channelId, peerId, paths) =>
      invoke<Transfer[]>('transfers.sendDirect', transfers, ['SendDirect', 'sendDirect'], [
        channelId,
        peerId,
        paths,
      ]),
    attachments: (channelId, peerId) =>
      invoke<Attachment[]>('transfers.attachments', transfers, ['Attachments', 'attachments'], [
        channelId,
        peerId,
      ]),
    allAttachments: () =>
      invoke<GlobalAttachment[]>('transfers.allAttachments', transfers, ['AllAttachments', 'allAttachments'], []),
    previewContent: (transferId) =>
      invoke<PreviewContent>('transfers.previewContent', transfers, ['PreviewContent', 'previewContent'], [
        transferId,
      ]),
    openLocal: (transferId) =>
      invoke<OpenLocalResult>('transfers.openLocal', transfers, ['OpenLocal', 'openLocal'], [transferId]),
    cleanupPreviewCache: (olderThanMs) =>
      invoke<PreviewCacheCleanup>(
        'transfers.cleanupPreviewCache',
        transfers,
        ['CleanupPreviewCache', 'cleanupPreviewCache'],
        [olderThanMs ?? null],
      ),
  };

  const systemApi: SystemApi = {
    clipboardCopy: (text, sensitive) =>
      invoke<ClipboardState>('system.clipboardCopy', system, ['ClipboardCopy', 'clipboardCopy'], [text, sensitive]),
    clipboardCancel: () =>
      invoke<ClipboardState>('system.clipboardCancel', system, ['ClipboardCancel', 'clipboardCancel'], []),
    clipboardState: () =>
      invoke<ClipboardState>('system.clipboardState', system, ['ClipboardState', 'clipboardState'], []),
    screenshotProtection: () =>
      invoke<ScreenshotProtectionState>('system.screenshotProtection', system, ['ScreenshotProtection', 'screenshotProtection'], []),
    setScreenshotProtection: (enabled) =>
      invoke<ScreenshotProtectionState>('system.setScreenshotProtection', system, ['SetScreenshotProtection', 'setScreenshotProtection'], [enabled]),
    savePastedImage: (dataBase64, mime, name) =>
      invoke<PickedFile>('system.savePastedImage', system, ['SavePastedImage', 'savePastedImage'], [dataBase64, mime, name]),
    notify: (request) =>
      invoke<NotifyResult>('system.notify', system, ['Notify', 'notify'], [request]),
    setAttention: (active, unread) =>
      invoke<void>('system.setAttention', system, ['SetAttention', 'setAttention'], [
        active,
        unread,
      ]),
    notifications: () =>
      invoke<NotificationSettings>('system.notifications', system, ['Notifications', 'notifications'], []),
    setNotificationsEnabled: (enabled) =>
      invoke<NotificationSettings>('system.setNotificationsEnabled', system, ['SetNotificationsEnabled', 'setNotificationsEnabled'], [enabled]),
    language: () => invoke<LanguageState>('system.language', system, ['Language', 'language'], []),
    setLanguage: (value: Language) =>
      invoke<LanguageState>('system.setLanguage', system, ['SetLanguage', 'setLanguage'], [value]),
    pickFiles: () => invoke<PickedFile[]>('system.pickFiles', system, ['PickFiles', 'pickFiles'], []),
    pickSaveFile: (defaultName) =>
      invoke<string | null>('system.pickSaveFile', system, ['PickSaveFile', 'pickSaveFile'], [
        defaultName,
      ]),
    pickDirectory: (initialDir) =>
      invoke<string | null>('system.pickDirectory', system, ['PickDirectory', 'pickDirectory'], [
        initialDir,
      ]),
    profile: () => invoke<ProfileSettings>('system.profile', system, ['Profile', 'profile'], []),
    setProfile: (nickname) =>
      invoke<ProfileSettings>('system.setProfile', system, ['SetProfile', 'setProfile'], [nickname]),
    setChannelNickname: (channelId, nickname) =>
      invoke<ProfileSettings>('system.setChannelNickname', system, ['SetChannelNickname', 'setChannelNickname'], [
        channelId,
        nickname,
      ]),
    checkUpdate: () => invoke<UpdateInfo>('system.checkUpdate', system, ['CheckUpdate', 'checkUpdate'], []),
    downloadUpdate: () =>
      invoke<void>('system.downloadUpdate', system, ['DownloadUpdate', 'downloadUpdate'], []),
    debugCiphertext: () =>
      invoke<CiphertextDebugState>('system.debugCiphertext', system, ['DebugCiphertext', 'debugCiphertext'], []),
    setDebugCiphertext: (enabled) =>
      invoke<CiphertextDebugState>('system.setDebugCiphertext', system, ['SetDebugCiphertext', 'setDebugCiphertext'], [
        enabled,
      ]),
    autoReceiveLimit: () =>
      invoke<AutoReceiveSettings>('system.autoReceiveLimit', system, ['AutoReceiveLimit', 'autoReceiveLimit'], []),
    setAutoReceiveLimit: (maxBytes) =>
      invoke<AutoReceiveSettings>('system.setAutoReceiveLimit', system, ['SetAutoReceiveLimit', 'setAutoReceiveLimit'], [maxBytes]),
  };

  const personalFilesApi: PersonalFilesApi = {
    dirs: () => invoke<PersonalDir[]>('personalFiles.dirs', personalFiles, ['Dirs', 'dirs'], []),
    createDir: (name, parentId) =>
      invoke<PersonalDir>('personalFiles.createDir', personalFiles, ['CreateDir', 'createDir'], [
        name,
        parentId,
      ]),
    renameDir: (dirId, name) =>
      invoke<PersonalDir>('personalFiles.renameDir', personalFiles, ['RenameDir', 'renameDir'], [
        dirId,
        name,
      ]),
    moveDir: (dirId, parentId) =>
      invoke<PersonalDir>('personalFiles.moveDir', personalFiles, ['MoveDir', 'moveDir'], [
        dirId,
        parentId,
      ]),
    deleteDir: (dirId, recursive) =>
      invoke<void>('personalFiles.deleteDir', personalFiles, ['DeleteDir', 'deleteDir'], [
        dirId,
        recursive,
      ]),
    listFiles: (dirId) =>
      invoke<PersonalFile[]>('personalFiles.listFiles', personalFiles, ['ListFiles', 'listFiles'], [dirId]),
    uploadFiles: (dirId, paths) =>
      invoke<PersonalFile[]>('personalFiles.uploadFiles', personalFiles, ['UploadFiles', 'uploadFiles'], [
        dirId,
        paths,
      ]),
    renameFile: (fileId, name) =>
      invoke<PersonalFile>('personalFiles.renameFile', personalFiles, ['RenameFile', 'renameFile'], [
        fileId,
        name,
      ]),
    moveFile: (fileId, dirId) =>
      invoke<PersonalFile>('personalFiles.moveFile', personalFiles, ['MoveFile', 'moveFile'], [
        fileId,
        dirId,
      ]),
    deleteFile: (fileId) =>
      invoke<void>('personalFiles.deleteFile', personalFiles, ['DeleteFile', 'deleteFile'], [fileId]),
    previewFile: (fileId) =>
      invoke<PersonalPreview>('personalFiles.previewFile', personalFiles, ['PreviewFile', 'previewFile'], [
        fileId,
      ]),
    importAttachment: (transferId, dirId) =>
      invoke<PersonalFile>(
        'personalFiles.importAttachment',
        personalFiles,
        ['ImportAttachment', 'importAttachment'],
        [transferId, dirId],
      ),
  };

  const relayApi: RelayApi = {
    status: () => invoke<RelayState>('relay.status', relay, ['Status', 'status'], []),
    reconnect: () => invoke<void>('relay.reconnect', relay, ['Reconnect', 'reconnect'], []),
    networks: () => invoke<NetworkProfile[]>('relay.networks', relay, ['Networks', 'networks'], []),
    upsertNetwork: (profile: NetworkProfileInput) =>
      invoke<NetworkProfile>('relay.upsertNetwork', relay, ['UpsertNetwork', 'upsertNetwork'], [profile]),
    removeNetwork: (id) =>
      invoke<void>('relay.removeNetwork', relay, ['RemoveNetwork', 'removeNetwork'], [id]),
    switchNetwork: (id) =>
      invoke<RelaySwitchResult>('relay.switchNetwork', relay, ['SwitchNetwork', 'switchNetwork'], [id]),
    testNetwork: (profile) =>
      invoke<NetworkTestResult>('relay.testNetwork', relay, ['TestNetwork', 'testNetwork'], [profile]),
  };

  const rawEvents = raw['Events'] ?? raw['events'];
  let events: EventBus;
  if (typeof rawEvents === 'object' && rawEvents !== null) {
    events = rawEvents as EventBus;
  } else {
    warnOnce('宿主未提供 events 总线，事件推送降级为本地空实现（首屏可渲染，实时更新不可用）。');
    events = createLocalEventBus();
  }

  return {
    app: appApi,
    vault: vaultApi,
    channels: channelApi,
    messages: messageApi,
    transfers: transferApi,
    relay: relayApi,
    system: systemApi,
    personalFiles: personalFilesApi,
    events,
  };
}
