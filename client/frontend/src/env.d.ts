/// <reference types="vite/client" />

interface ImportMetaEnv {
  /** "1" 时强制使用内存 mock bridge（不依赖 Wails 生成物） */
  readonly VITE_CRYHUB_MOCK?: string;
}

interface ImportMeta {
  readonly env: ImportMetaEnv;
}
