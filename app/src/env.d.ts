/// <reference types="vite/client" />

declare module '*.vue' {
  import type { DefineComponent } from 'vue';
  const component: DefineComponent<Record<string, unknown>, Record<string, unknown>, unknown>;
  export default component;
}

interface ImportMetaEnv {
  readonly VITE_CRYHUB_MOCK?: string;
  readonly VITE_CRYHUB_UPDATE_REPO?: string;
  readonly VITE_CRYHUB_UPDATE_TOKEN?: string;
  readonly VITE_CRYHUB_UPDATE_ANDROID_REPO?: string;
  readonly VITE_CRYHUB_UPDATE_ANDROID_TOKEN?: string;
}

interface ImportMeta {
  readonly env: ImportMetaEnv;
}

interface Window {
  /** Android 自定义 WebView 壳注入的 JS 桥（见 net/platform.ts AndroidBridge）。 */
  CryHubAndroid?: import('./net/platform').AndroidBridge;
  /** Android 原生 → Web 事件入口（permission / foreground / notificationClick）。 */
  __CRYHUB_ANDROID_EVENT__?: (name: string, payload: unknown) => void;
}
