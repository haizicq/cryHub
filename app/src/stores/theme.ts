/**
 * 主题 store（system / light / dark / guixu）
 *
 * 用法：
 *   import { useThemeStore } from '@/stores';
 *   const theme = useThemeStore();
 *   theme.init();                 // App.vue setup 阶段同步调用：读取持久化 + 立即应用 + 监听系统变化
 *   theme.mode;                   // 'system' | 'light' | 'dark' | 'guixu'（用户选择，已持久化）
 *   theme.resolved;               // 'light' | 'dark' | 'guixu'（当前实际生效）
 *   theme.isDark;                 // boolean（深色与归墟秘境均为深色基底）
 *   theme.isGuixu;                // boolean（当前是否归墟秘境皮肤）
 *   theme.colors.accent;          // 与 tokens.css 对齐的少量 JS 色值（原生 switch 等无法用 CSS 变量处使用）
 *   theme.setMode('guixu');       // 切换 → 持久化 → 立即应用
 *
 * 非组件环境（如启动引导、测试）可直接使用：
 *   applyTheme(resolved) / resolveTheme(mode, systemTheme) / readStoredThemeMode()
 *
 * 应用方式：
 *   - H5 与 App(vue webview)：给 document.documentElement 设置 data-theme="light|dark|guixu"
 *     （tokens.css 以 :root[data-theme='light'|'dark'|'guixu'] 提供完整三套变量）。
 *   - 归墟秘境：额外在根节点写入 --guixu-bg-image（移动端 static/bg/m1-m5 之一），页面 CSS 再按页轮换。
 *   - App 端额外同步状态栏文字颜色与 webview 背景色（存在 plus / uni 能力时）。
 */
import { defineStore } from 'pinia';
import { computed, ref } from 'vue';

export type ThemeMode = 'system' | 'light' | 'dark' | 'guixu';
export type SystemTheme = 'light' | 'dark';
export type ResolvedTheme = SystemTheme | 'guixu';

/** 本地持久化 key（uni storage 与 H5 localStorage 共用同一 key）。 */
export const THEME_STORAGE_KEY = 'cryhub.theme.mode';

export interface ThemeColors {
  base: string;
  panel: string;
  accent: string;
  onAccent: string;
}

/** 与 tokens.css 对齐的少量 JS 侧色值：用于原生组件属性（switch color）、meta theme-color、App 背景。 */
export const THEME_COLORS: Record<ResolvedTheme, ThemeColors> = {
  dark: { base: '#0f1013', panel: '#15171b', accent: '#2f6fe0', onAccent: '#ffffff' },
  light: { base: '#f3f4f6', panel: '#ffffff', accent: '#2563d9', onAccent: '#ffffff' },
  // 归墟秘境：墨蓝底 + 鎏金强调（青金 / 墨蓝 + 鎏金，与 tokens.css guixu 块保持一致）
  guixu: { base: '#07131f', panel: '#0b1d2e', accent: '#c9a24b', onAccent: '#17120a' },
};

/** 归墟秘境移动端背景底图池（app/src/static/bg/m1-m5.webp）。 */
export const GUIXU_BG_FILES = ['m1', 'm2', 'm3', 'm4', 'm5'] as const;

/** 旧值 / 非法值兼容回退 system；保留 system/light/dark 既有语义并新增 guixu。 */
export function normalizeThemeMode(value: unknown): ThemeMode {
  return value === 'light' || value === 'dark' || value === 'guixu' || value === 'system' ? value : 'system';
}

export function resolveTheme(mode: ThemeMode, systemTheme: SystemTheme): ResolvedTheme {
  return mode === 'system' ? systemTheme : mode;
}

function readRouteKey(): string {
  try {
    if (typeof window !== 'undefined' && window.location) {
      const loc = window.location;
      return `${loc.pathname || ''}${loc.search || ''}${loc.hash || ''}`;
    }
  } catch {
    // ignore
  }
  return '';
}

/** 依据当前路由稳定选取 m1-m5 之一（无路由信息时回退 m1）；页面级 CSS 可再按页面覆盖。 */
export function pickGuixuBackground(routeKey?: string): string {
  const key = (routeKey ?? readRouteKey()).trim();
  if (!key) return `/static/bg/${GUIXU_BG_FILES[0]}.webp`;
  let hash = 0;
  for (let i = 0; i < key.length; i += 1) hash = (hash * 31 + key.charCodeAt(i)) >>> 0;
  const pick = GUIXU_BG_FILES[hash % GUIXU_BG_FILES.length] ?? GUIXU_BG_FILES[0];
  return `/static/bg/${pick}.webp`;
}

type UniLike = {
  getStorageSync?: (key: string) => unknown;
  setStorageSync?: (key: string, value: unknown) => void;
  getSystemInfoSync?: () => { theme?: string } | undefined;
  onThemeChange?: (cb: (res: { theme?: string }) => void) => void;
  offThemeChange?: (cb: (res: { theme?: string }) => void) => void;
  setBackgroundColor?: (opts: { backgroundColor: string; backgroundColorTop?: string; backgroundColorBottom?: string }) => void;
};

function getUni(): UniLike | null {
  try {
    return typeof uni !== 'undefined' ? (uni as unknown as UniLike) : null;
  } catch {
    return null;
  }
}

/** 读取持久化的主题模式；无有效值时回退 system。 */
export function readStoredThemeMode(): ThemeMode {
  let raw: unknown = '';
  const u = getUni();
  try {
    if (u?.getStorageSync) raw = u.getStorageSync(THEME_STORAGE_KEY);
  } catch {
    // ignore
  }
  if (typeof raw !== 'string' || !raw) {
    try {
      if (typeof localStorage !== 'undefined') raw = localStorage.getItem(THEME_STORAGE_KEY) ?? '';
    } catch {
      // ignore
    }
  }
  return normalizeThemeMode(raw);
}

/** 持久化主题模式。 */
export function persistThemeMode(mode: ThemeMode): void {
  const normalized = normalizeThemeMode(mode);
  const u = getUni();
  try {
    u?.setStorageSync?.(THEME_STORAGE_KEY, normalized);
  } catch {
    // ignore
  }
  try {
    if (typeof localStorage !== 'undefined') localStorage.setItem(THEME_STORAGE_KEY, normalized);
  } catch {
    // ignore
  }
}

/** 读取系统当前明暗偏好（H5 / App webview 优先 matchMedia，其次 uni 系统信息）。 */
export function readSystemTheme(): SystemTheme {
  try {
    if (typeof window !== 'undefined' && typeof window.matchMedia === 'function') {
      if (window.matchMedia('(prefers-color-scheme: dark)').matches) return 'dark';
      // 明确匹配浅色时直接返回；matchMedia 可用即认为结果可信。
      return 'light';
    }
  } catch {
    // ignore
  }
  try {
    const info = getUni()?.getSystemInfoSync?.();
    if (info?.theme === 'dark') return 'dark';
    if (info?.theme === 'light') return 'light';
  } catch {
    // ignore
  }
  return 'dark';
}

/** 把解析后的主题应用到文档根节点与 App 原生外观。可重复调用。 */
export function applyTheme(resolved: ResolvedTheme): void {
  const theme: ResolvedTheme = resolved === 'light' ? 'light' : resolved === 'guixu' ? 'guixu' : 'dark';
  const colors = THEME_COLORS[theme];

  try {
    if (typeof document !== 'undefined' && document.documentElement) {
      const root = document.documentElement;
      root.setAttribute('data-theme', theme);
      root.style.colorScheme = theme === 'light' ? 'light' : 'dark';
      if (theme === 'guixu') {
        const bg = pickGuixuBackground();
        root.style.setProperty('--guixu-bg-image', `url('${bg}')`);
      } else {
        root.style.removeProperty('--guixu-bg-image');
      }
      const meta = document.querySelector?.('meta[name="theme-color"]');
      meta?.setAttribute('content', colors.base);
    }
  } catch {
    // ignore
  }

  try {
    const plus = (globalThis as unknown as { plus?: { navigator?: { setStatusBarStyle?: (style: string) => void } } }).plus;
    // 深色 / 归墟秘境背景使用浅色状态栏文字，浅色主题使用深色文字。
    plus?.navigator?.setStatusBarStyle?.(theme === 'light' ? 'dark' : 'light');
  } catch {
    // ignore
  }

  try {
    getUni()?.setBackgroundColor?.({
      backgroundColor: colors.base,
      backgroundColorTop: colors.base,
      backgroundColorBottom: colors.base,
    });
  } catch {
    // ignore
  }
}

export const useThemeStore = defineStore('theme', () => {
  const mode = ref<ThemeMode>(readStoredThemeMode());
  const systemTheme = ref<SystemTheme>(readSystemTheme());
  const initialized = ref(false);

  const resolved = computed<ResolvedTheme>(() => resolveTheme(mode.value, systemTheme.value));
  const isDark = computed(() => resolved.value === 'dark' || resolved.value === 'guixu');
  const isGuixu = computed(() => resolved.value === 'guixu');
  const colors = computed(() => THEME_COLORS[resolved.value]);

  let mediaQuery: MediaQueryList | null = null;
  let mediaHandler: ((e: MediaQueryListEvent) => void) | null = null;
  let legacyMediaHandler: ((e: MediaQueryListEvent) => void) | null = null;
  let uniHandler: ((res: { theme?: string }) => void) | null = null;

  function sync(): void {
    applyTheme(resolved.value);
  }

  function setMode(next: ThemeMode): void {
    const normalized = normalizeThemeMode(next);
    mode.value = normalized;
    persistThemeMode(normalized);
    sync();
  }

  function setSystemTheme(next: SystemTheme): void {
    systemTheme.value = next === 'light' ? 'light' : 'dark';
    if (mode.value === 'system') sync();
  }

  /** 初始化：同步应用当前主题（首屏即生效），并监听系统明暗变化。可重复调用（幂等）。 */
  function init(): void {
    mode.value = readStoredThemeMode();
    if (mode.value === 'system') systemTheme.value = readSystemTheme();
    sync();
    if (initialized.value) return;
    initialized.value = true;

    try {
      if (typeof window !== 'undefined' && typeof window.matchMedia === 'function') {
        mediaQuery = window.matchMedia('(prefers-color-scheme: dark)');
        mediaHandler = (e: MediaQueryListEvent) => setSystemTheme(e.matches ? 'dark' : 'light');
        if (typeof mediaQuery.addEventListener === 'function') {
          mediaQuery.addEventListener('change', mediaHandler);
        } else if (typeof mediaQuery.addListener === 'function') {
          legacyMediaHandler = mediaHandler;
          mediaQuery.addListener(mediaHandler);
        }
      }
    } catch {
      // ignore
    }

    try {
      const u = getUni();
      if (u?.onThemeChange) {
        uniHandler = (res: { theme?: string }) => {
          if (res?.theme === 'dark' || res?.theme === 'light') setSystemTheme(res.theme);
        };
        u.onThemeChange(uniHandler);
      }
    } catch {
      // ignore
    }
  }

  /** 解除初始化监听的系统变化（测试 / 热更新清理用）；不改变已应用主题。 */
  function dispose(): void {
    try {
      if (mediaQuery && mediaHandler) {
        if (typeof mediaQuery.removeEventListener === 'function') {
          mediaQuery.removeEventListener('change', mediaHandler);
        } else if (legacyMediaHandler && typeof mediaQuery.removeListener === 'function') {
          mediaQuery.removeListener(legacyMediaHandler);
        }
      }
    } catch {
      // ignore
    }
    mediaQuery = null;
    mediaHandler = null;
    legacyMediaHandler = null;
    try {
      if (uniHandler) getUni()?.offThemeChange?.(uniHandler);
    } catch {
      // ignore
    }
    uniHandler = null;
    initialized.value = false;
  }

  return { mode, systemTheme, resolved, isDark, isGuixu, colors, initialized, init, setMode, dispose };
});
