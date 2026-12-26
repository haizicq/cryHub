/**
 * 平台适配器（uni-app H5 / App 壳 / Node 测试环境）。
 * 页面与组件禁止直接调用 uni/plus/WebSocket/IndexedDB，只通过 bridge 与 stores。
 */
import type { PickedFile, UpdateProgress } from '@/api/types';

export type MobilePlatform = 'android' | 'ios' | 'h5' | 'node';

/** Android 原生壳通知/点击路由的 payload 形状（与契约 §4.2 一致）。 */
export interface AndroidNotificationPayload {
  channelId?: string | null;
  peerId?: string | null;
  messageId?: string | null;
}

/**
 * WebView 壳注入的 `window.CryHubAndroid` 桥（旧 APK 可能缺少部分方法）。
 * 所有方法均为同步调用，异步结果通过 `window.__CRYHUB_ANDROID_EVENT__` 回传。
 */
export interface AndroidBridge {
  platform?: () => string;
  saveBase64File?: (name: string, base64: string, mime: string) => void;
  openExternal?: (url: string) => void;
  isNotificationPermissionGranted?: () => boolean;
  requestNotificationPermission?: () => void;
  startForegroundService?: () => boolean;
  stopForegroundService?: () => void;
  isForegroundServiceRunning?: () => boolean;
  showNotification?: (title: string, body: string, payloadJson: string) => boolean;
  cancelNotifications?: () => void;
  setBadge?: (count: number) => boolean;
  setNotificationSound?: (sound: string) => boolean;
  consumeNotificationIntent?: () => string | null;
  /** 可选扩展（原生壳已实现）：应用是否处于后台（onPause 后 true）。 */
  isAppInBackground?: () => boolean;
}

export interface PlatformAdapter {
  platform: MobilePlatform;
  appVersion: string;
  pickFiles(): Promise<PickedFile[]>;
  /** 仅选择图片（多选）。旧环境未实现时由 bridge 降级为 pickFiles 后过滤。 */
  pickImages?(): Promise<PickedFile[]>;
  pickSaveFile(defaultName: string): Promise<string | null>;
  pickDirectory(initialDir: string): Promise<string | null>;
  saveTextFile(name: string, text: string, mime?: string): Promise<string>;
  saveBinaryFile(name: string, bytes: Uint8Array, mime?: string): Promise<string>;
  clipboardWrite(text: string): Promise<boolean>;
  clipboardRead(): Promise<string | null>;
  notifyNative(title: string, body: string, payload?: AndroidNotificationPayload): Promise<boolean>;
  screenshotSupported(): boolean;
  setScreenshotProtection(enabled: boolean): boolean;
  openUrl(url: string): void;
  downloadUpdate(
    url: string,
    fileName: string,
    onProgress: (p: UpdateProgress) => void,
  ): Promise<{ localPath: string }>;
  installUpdate(localPath: string): Promise<void>;
  preferredLanguage(): 'zh-CN' | 'en';
  /**
   * 以下为 Android 壳原生能力（可选接口，避免破坏既有测试 stub）；
   * H5 / Node / 旧 APK 自动降级为无操作。
   */
  isNotificationPermissionGranted?(): boolean;
  requestNotificationPermission?(): void;
  startForegroundService?(): boolean;
  stopForegroundService?(): void;
  isForegroundServiceRunning?(): boolean;
  showNotification?(title: string, body: string, payload?: AndroidNotificationPayload): boolean;
  cancelNotifications?(): void;
  setBadge?(count: number): boolean;
  setNotificationSound?(sound: string): boolean;
  consumeNotificationIntent?(): AndroidNotificationPayload | null;
}

/** 默认适配器完整实现 Android 可选能力（供调用方获得非可选类型）。 */
export interface DefaultPlatformAdapter extends PlatformAdapter {
  isNotificationPermissionGranted(): boolean;
  requestNotificationPermission(): void;
  startForegroundService(): boolean;
  stopForegroundService(): void;
  isForegroundServiceRunning(): boolean;
  showNotification(title: string, body: string, payload?: AndroidNotificationPayload): boolean;
  cancelNotifications(): void;
  setBadge(count: number): boolean;
  setNotificationSound(sound: string): boolean;
  consumeNotificationIntent(): AndroidNotificationPayload | null;
}

interface UniLike {
  setClipboardData?: (opts: { data: string; success?: () => void; fail?: () => void }) => void;
  getClipboardData?: (opts: { success?: (res: { data: string }) => void; fail?: () => void }) => void;
  getFileSystemManager?: () => unknown;
  chooseFile?: (opts: Record<string, unknown>) => void;
}

type AndroidWindow = Window & {
  CryHubAndroid?: AndroidBridge;
  __CRYHUB_ANDROID_EVENT__?: (name: string, payload: unknown) => void;
};

function uniGlobal(): UniLike | undefined {
  return (globalThis as unknown as { uni?: UniLike }).uni;
}

function plusGlobal(): Record<string, any> | undefined {
  return (globalThis as unknown as { plus?: Record<string, any> }).plus;
}

/** 读取 WebView 壳注入的 CryHubAndroid 桥；H5 / Node / 旧环境返回 null。 */
export function androidBridge(): AndroidBridge | null {
  try {
    if (typeof window !== 'undefined') {
      const b = (window as AndroidWindow).CryHubAndroid;
      if (b && typeof b === 'object') return b;
    }
    const g = globalThis as unknown as { CryHubAndroid?: AndroidBridge };
    if (g.CryHubAndroid && typeof g.CryHubAndroid === 'object') return g.CryHubAndroid;
  } catch {
    // ignore
  }
  return null;
}

export function hasAndroidBridge(): boolean {
  return androidBridge() !== null;
}

type AndroidEventHandler = (name: string, payload: unknown) => void;
const androidEventHandlers = new Set<AndroidEventHandler>();
let androidEventBridgeInstalled = false;

/** 分发原生 → Web 事件（permission / foreground / notificationClick）。 */
export function dispatchAndroidEvent(name: string, payload: unknown): void {
  for (const handler of Array.from(androidEventHandlers)) {
    try {
      handler(String(name ?? ''), payload);
    } catch {
      // 单个订阅者异常不影响其他订阅者
    }
  }
}

/** 在 window 上注册 `__CRYHUB_ANDROID_EVENT__`（幂等；由 platform 初始化与通知层调用）。 */
export function installAndroidEventBridge(): void {
  if (typeof window === 'undefined') return;
  try {
    const w = window as AndroidWindow;
    if (androidEventBridgeInstalled && typeof w.__CRYHUB_ANDROID_EVENT__ === 'function') return;
    w.__CRYHUB_ANDROID_EVENT__ = (name: string, payload: unknown) => {
      dispatchAndroidEvent(name, payload);
    };
    androidEventBridgeInstalled = true;
  } catch {
    // ignore
  }
}

export function onAndroidEvent(handler: AndroidEventHandler): () => void {
  installAndroidEventBridge();
  androidEventHandlers.add(handler);
  return () => {
    androidEventHandlers.delete(handler);
  };
}

/** 解析原生返回的 payload（JSON 字符串或对象）；无有效字段返回 null。 */
export function parseAndroidNotificationPayload(input: unknown): AndroidNotificationPayload | null {
  let raw: unknown = input;
  if (typeof raw === 'string') {
    const text = raw.trim();
    if (!text || text === 'null') return null;
    try {
      raw = JSON.parse(text);
    } catch {
      return null;
    }
  }
  if (!raw || typeof raw !== 'object') return null;
  const obj = raw as Record<string, unknown>;
  const channelId = typeof obj.channelId === 'string' && obj.channelId.trim() ? obj.channelId.trim() : null;
  const peerId = typeof obj.peerId === 'string' && obj.peerId.trim() ? obj.peerId.trim().toLowerCase() : null;
  const messageId = typeof obj.messageId === 'string' && obj.messageId.trim() ? obj.messageId.trim() : null;
  if (!channelId && !peerId && !messageId) return null;
  return { channelId, peerId, messageId };
}

export function androidIsNotificationPermissionGranted(): boolean {
  const b = androidBridge();
  if (!b) return true;
  try {
    if (typeof b.isNotificationPermissionGranted === 'function') return !!b.isNotificationPermissionGranted();
  } catch {
    // ignore
  }
  return true;
}

export function androidRequestNotificationPermission(): void {
  const b = androidBridge();
  if (!b) return;
  try {
    if (typeof b.requestNotificationPermission === 'function') b.requestNotificationPermission();
  } catch {
    // ignore
  }
}

export function androidStartForegroundService(): boolean {
  const b = androidBridge();
  if (!b) return false;
  try {
    if (typeof b.startForegroundService === 'function') return !!b.startForegroundService();
  } catch {
    // ignore
  }
  return false;
}

export function androidStopForegroundService(): void {
  const b = androidBridge();
  if (!b) return;
  try {
    if (typeof b.stopForegroundService === 'function') b.stopForegroundService();
  } catch {
    // ignore
  }
}

export function androidIsForegroundServiceRunning(): boolean {
  const b = androidBridge();
  if (!b) return false;
  try {
    if (typeof b.isForegroundServiceRunning === 'function') return !!b.isForegroundServiceRunning();
  } catch {
    // ignore
  }
  return false;
}

export function androidShowNotification(title: string, body: string, payload: AndroidNotificationPayload): boolean {
  const b = androidBridge();
  if (!b) return false;
  try {
    if (typeof b.showNotification !== 'function') return false;
    const normalized: AndroidNotificationPayload = {
      channelId: payload.channelId ?? null,
      peerId: payload.peerId ?? null,
      messageId: payload.messageId ?? null,
    };
    return !!b.showNotification(title, body, JSON.stringify(normalized));
  } catch {
    return false;
  }
}

export function androidCancelNotifications(): void {
  const b = androidBridge();
  if (!b) return;
  try {
    if (typeof b.cancelNotifications === 'function') b.cancelNotifications();
  } catch {
    // ignore
  }
}

export function androidSetBadge(count: number): boolean {
  const b = androidBridge();
  if (!b) return false;
  try {
    if (typeof b.setBadge !== 'function') return false;
    const safe = Number.isFinite(count) ? Math.max(0, Math.trunc(count)) : 0;
    return !!b.setBadge(safe);
  } catch {
    return false;
  }
}

/** 同步内置消息提示音样式到原生通知渠道（旧 APK 无此方法时静默忽略）。 */
export function androidSetNotificationSound(sound: string): boolean {
  const b = androidBridge();
  if (!b) return false;
  try {
    if (typeof b.setNotificationSound !== 'function') return false;
    return !!b.setNotificationSound(String(sound || 'chime'));
  } catch {
    return false;
  }
}

export function androidConsumeNotificationIntent(): AndroidNotificationPayload | null {
  const b = androidBridge();
  if (!b) return null;
  try {
    if (typeof b.consumeNotificationIntent !== 'function') return null;
    return parseAndroidNotificationPayload(b.consumeNotificationIntent());
  } catch {
    return null;
  }
}

/** 可选能力：查询原生 Activity 是否在后台（旧 APK 无此方法时返回 false）。 */
export function androidIsAppInBackground(): boolean {
  const b = androidBridge();
  if (!b) return false;
  try {
    if (typeof b.isAppInBackground === 'function') return !!b.isAppInBackground();
  } catch {
    // ignore
  }
  return false;
}

export function detectPlatform(): MobilePlatform {
  if (androidBridge()) return 'android';
  if (typeof navigator !== 'undefined' && typeof window !== 'undefined') {
    const plus = plusGlobal();
    if (plus) {
      const os = String(plus.os?.name ?? '').toLowerCase();
      if (os === 'android') return 'android';
      if (os === 'ios') return 'ios';
    }
    return 'h5';
  }
  return 'node';
}

function randomToken(): string {
  const bytes = new Uint8Array(8);
  if (typeof crypto !== 'undefined' && typeof crypto.getRandomValues === 'function') crypto.getRandomValues(bytes);
  else for (let i = 0; i < 8; i += 1) bytes[i] = Math.floor(Math.random() * 256);
  return Array.from(bytes, (b) => b.toString(16).padStart(2, '0')).join('');
}

function pickFilesViaDom(accept = ''): Promise<PickedFile[]> {
  if (typeof document === 'undefined') return Promise.resolve([]);
  return new Promise((resolve) => {
    const input = document.createElement('input');
    input.type = 'file';
    input.multiple = true;
    if (accept) input.accept = accept;
    input.style.position = 'fixed';
    input.style.left = '-9999px';
    input.style.opacity = '0';
    document.body.appendChild(input);
    let done = false;
    const cleanup = (): void => {
      try {
        input.remove();
      } catch {
        // ignore
      }
    };
    const finish = (files: PickedFile[]): void => {
      if (done) return;
      done = true;
      cleanup();
      resolve(files);
    };
    input.onchange = async () => {
      const selected = Array.from(input.files ?? []);
      const out: PickedFile[] = [];
      for (const f of selected) {
        try {
          const buf = await f.arrayBuffer();
          out.push({
            path: `picked:${randomToken()}`,
            name: f.name || 'file',
            size: f.size,
            bytes: new Uint8Array(buf),
            mime: f.type || null,
          });
        } catch {
          // 单个文件读取失败则跳过，全部失败返回 []
        }
      }
      finish(out);
    };
    input.oncancel = () => finish([]);
    // 用户取消时 change 不触发；窗口重新聚焦后 300ms 若无结果则视为取消。
    if (typeof window !== 'undefined') {
      window.addEventListener(
        'focus',
        () => {
          setTimeout(() => {
            if (!done && (input.files?.length ?? 0) === 0) finish([]);
          }, 400);
        },
        { once: true },
      );
    }
    input.click();
  });
}

function triggerDownload(name: string, blob: Blob): string {
  if (typeof document === 'undefined' || typeof URL === 'undefined' || typeof URL.createObjectURL !== 'function') {
    throw new Error('当前平台不支持文件下载');
  }
  const url = URL.createObjectURL(blob);
  const a = document.createElement('a');
  a.href = url;
  a.download = name;
  a.style.display = 'none';
  document.body.appendChild(a);
  a.click();
  try {
    a.remove();
  } catch {
    // ignore
  }
  setTimeout(() => {
    try {
      URL.revokeObjectURL(url);
    } catch {
      // ignore
    }
  }, 1000);
  return name;
}

/** 默认平台适配器（H5/uni-app App 壳/Android WebView 壳通用；Node 仅返回不支持错误）。 */
export function createDefaultPlatform(): DefaultPlatformAdapter {
  installAndroidEventBridge();
  const platform = detectPlatform();
  return {
    platform,
    appVersion: '0.1.0',
    async pickFiles() {
      // App 壳（HBuilderX 打包）/ H5：使用 DOM input 多选，系统选择器仅展示/选择文件。
      return pickFilesViaDom();
    },
    async pickImages() {
      const picked = await pickFilesViaDom('image/*');
      return picked.filter((f) => {
        const mime = (f.mime ?? '').toLowerCase();
        if (mime.startsWith('image/')) return true;
        if (mime && !mime.startsWith('image/')) return false;
        return /\.(png|jpe?g|gif|webp|bmp|heic|heif)$/i.test(f.name);
      });
    },
    async pickSaveFile(defaultName: string) {
      const safe = sanitizeFileName(defaultName);
      if (platform === 'h5' || platform === 'node') return safe;
      return `_downloads/${safe}`;
    },
    async pickDirectory(initialDir: string) {
      return initialDir || 'app://spaces';
    },
    async saveTextFile(name: string, text: string, mime = 'text/plain;charset=utf-8') {
      if (platform === 'android' || platform === 'ios') {
        const plus = plusGlobal();
        if (plus?.io && typeof plus.io.requestFileSystem === 'function') {
          return saveViaPlus(plus, name, text);
        }
      }
      if (typeof Blob === 'undefined') throw new Error('当前平台不支持文件保存');
      return triggerDownload(sanitizeFileName(name), new Blob([text], { type: mime }));
    },
    async saveBinaryFile(name: string, bytes: Uint8Array, mime = 'application/octet-stream') {
      if (platform === 'android' || platform === 'ios') {
        const plus = plusGlobal();
        if (plus?.io && typeof plus.io.requestFileSystem === 'function') {
          return saveBytesViaPlus(plus, name, bytes);
        }
      }
      if (typeof Blob === 'undefined') throw new Error('当前平台不支持文件保存');
      const copy = new Uint8Array(bytes.byteLength);
      copy.set(bytes);
      return triggerDownload(sanitizeFileName(name), new Blob([copy], { type: mime }));
    },
    async clipboardWrite(text: string) {
      try {
        if (typeof navigator !== 'undefined' && navigator.clipboard?.writeText) {
          await navigator.clipboard.writeText(text);
          return true;
        }
      } catch {
        // fall through
      }
      const uni = uniGlobal();
      if (uni?.setClipboardData) {
        return new Promise((resolve) => {
          uni.setClipboardData!({
            data: text,
            success: () => resolve(true),
            fail: () => resolve(false),
          });
        });
      }
      return false;
    },
    async clipboardRead() {
      try {
        if (typeof navigator !== 'undefined' && navigator.clipboard?.readText) {
          return await navigator.clipboard.readText();
        }
      } catch {
        // ignore
      }
      return null;
    },
    async notifyNative(title: string, body: string, payload?: AndroidNotificationPayload) {
      const nativePayload: AndroidNotificationPayload = {
        channelId: payload?.channelId ?? null,
        peerId: payload?.peerId ?? null,
        messageId: payload?.messageId ?? null,
      };
      // Android WebView 壳：走原生通知渠道（cryhub_messages），失败返回 false 由上层降级。
      if (platform === 'android' || hasAndroidBridge()) {
        if (androidShowNotification(title, body, nativePayload)) return true;
      }
      // 纯 H5 浏览器降级：仅在页面不可见时弹系统通知，避免与页面内提示重复。
      try {
        if (typeof Notification !== 'undefined') {
          if (typeof document !== 'undefined' && document.visibilityState === 'visible') return false;
          if (Notification.permission === 'granted') {
            new Notification(title, { body });
            return true;
          }
          if (Notification.permission === 'default') {
            const perm = await Notification.requestPermission();
            if (perm === 'granted') {
              new Notification(title, { body });
              return true;
            }
          }
        }
      } catch {
        // ignore
      }
      return false;
    },
    isNotificationPermissionGranted() {
      return androidIsNotificationPermissionGranted();
    },
    requestNotificationPermission() {
      androidRequestNotificationPermission();
    },
    startForegroundService() {
      return androidStartForegroundService();
    },
    stopForegroundService() {
      androidStopForegroundService();
    },
    isForegroundServiceRunning() {
      return androidIsForegroundServiceRunning();
    },
    showNotification(title: string, body: string, payload?: AndroidNotificationPayload) {
      return androidShowNotification(title, body, payload ?? { channelId: null, peerId: null, messageId: null });
    },
    cancelNotifications() {
      androidCancelNotifications();
    },
    setBadge(count: number) {
      return androidSetBadge(count);
    },
    setNotificationSound(sound: string) {
      return androidSetNotificationSound(sound);
    },
    consumeNotificationIntent() {
      return androidConsumeNotificationIntent();
    },
    screenshotSupported() {
      return false;
    },
    setScreenshotProtection(_enabled: boolean) {
      // H5 与 App webview 均无可靠通用实现，明确不支持（不写“防截屏”）。
      return false;
    },
    openUrl(url: string) {
      const plus = plusGlobal();
      if (plus?.runtime?.openURL) {
        try {
          plus.runtime.openURL(url);
          return;
        } catch {
          // ignore
        }
      }
      if (typeof window !== 'undefined' && typeof window.open === 'function') {
        window.open(url, '_blank', 'noopener,noreferrer');
      }
    },
    async downloadUpdate(url, fileName, onProgress) {
      const plus = plusGlobal();
      if ((platform === 'android' || platform === 'ios') && plus?.downloader && plus?.runtime) {
        return new Promise((resolve, reject) => {
          const safeName = sanitizeFileName(fileName);
          const task = plus.downloader.createDownload(url, { filename: `_downloads/${safeName}` }, (d: any, status: number) => {
            if (status === 200 && d?.filename) {
              onProgress({ phase: 'downloading', downloaded: d.totalSize ?? 0, total: d.totalSize ?? 0, percent: 100 });
              resolve({ localPath: d.filename });
            } else {
              reject(new Error('下载更新失败'));
            }
          });
          if (task) {
            task.addEventListener('statechanged', (t: any) => {
              const total = t.totalSize || 0;
              const done = t.downloadedSize || 0;
              const percent = total > 0 ? Math.min(100, Math.floor((done * 100) / total)) : 0;
              onProgress({ phase: 'downloading', downloaded: done, total, percent });
            });
            task.start();
          } else {
            reject(new Error('无法启动下载'));
          }
        });
      }
      // H5：打开下载/发行页，由用户手动保存安装包。
      onProgress({ phase: 'downloading', downloaded: 0, total: 0, percent: 0 });
      this.openUrl(url);
      return { localPath: url };
    },
    async installUpdate(localPath: string) {
      const plus = plusGlobal();
      if ((platform === 'android' || platform === 'ios') && plus?.runtime && typeof plus.runtime.install === 'function') {
        if (localPath.startsWith('http://') || localPath.startsWith('https://')) {
          throw new Error('仅支持安装已下载的本地安装包');
        }
        plus.runtime.install(localPath, { force: false }, () => undefined, (e: any) => {
          throw new Error(e?.message ?? '启动安装失败');
        });
        return;
      }
      throw new Error('当前平台不支持自动安装，请前往发行页手动下载');
    },
    preferredLanguage() {
      if (typeof navigator !== 'undefined') {
        const lang = (navigator.language ?? '').toLowerCase();
        if (lang.startsWith('zh')) return 'zh-CN';
        if (lang) return 'en';
      }
      return 'zh-CN';
    },
  };
}

export function sanitizeFileName(name: string): string {
  const base = (name ?? '').split(/[\\/]/).pop() ?? '';
  const cleaned = base.replace(/[\\/:*?"<>|\u0000-\u001f]/g, '_').trim();
  return cleaned || 'file';
}

function saveViaPlus(plus: Record<string, any>, name: string, text: string): Promise<string> {
  const safe = sanitizeFileName(name);
  return new Promise((resolve, reject) => {
    try {
      plus.io.requestFileSystem(plus.io.PRIVATE_DOC, (fs: any) => {
        fs.root.getFile(
          safe,
          { create: true },
          (entry: any) => {
            entry.createWriter((writer: any) => {
              writer.onwrite = () => {
                writer.onwrite = null;
                writer.onerror = null;
                resolve(entry.fullPath);
              };
              writer.onerror = () => reject(new Error('文件写入失败'));
              writer.write(text);
            }, () => reject(new Error('文件写入失败')));
          },
          () => reject(new Error('无法创建文件')),
        );
      }, () => reject(new Error('无法访问应用目录')));
    } catch {
      reject(new Error('当前平台不支持文件保存'));
    }
  });
}

function saveBytesViaPlus(plus: Record<string, any>, name: string, bytes: Uint8Array): Promise<string> {
  const safe = sanitizeFileName(name);
  let binary = '';
  for (let i = 0; i < bytes.length; i += 1) binary += String.fromCharCode(bytes[i]!);
  const b64 = typeof btoa === 'function' ? btoa(binary) : '';
  return new Promise((resolve, reject) => {
    try {
      plus.io.requestFileSystem(plus.io.PRIVATE_DOC, (fs: any) => {
        fs.root.getFile(
          safe,
          { create: true },
          (entry: any) => {
            entry.createWriter((writer: any) => {
              writer.onwrite = () => resolve(entry.fullPath);
              writer.onerror = () => reject(new Error('文件写入失败'));
              if (typeof writer.writeAsBinary === 'function' && b64) writer.writeAsBinary(atob(b64));
              else writer.write(bytes.buffer);
            }, () => reject(new Error('文件写入失败')));
          },
          () => reject(new Error('无法创建文件')),
        );
      }, () => reject(new Error('无法访问应用目录')));
    } catch {
      reject(new Error('当前平台不支持文件保存'));
    }
  });
}
