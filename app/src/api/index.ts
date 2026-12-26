/**
 * API 门面与运行模式选择：
 *  - `VITE_CRYHUB_MOCK=1` / `globalThis.__CRYHUB_MOCK__ === true` / URL `?mock=1` → MockBridge；
 *  - 否则 RealBridge（本地加密 IndexedDB + /ws/relay 中继）。
 * 页面/组件/Store 只 import `@/api`，不得直接使用 WebSocket/IndexedDB/uni 存储。
 */
export * from './types';
export * from './errors';
export * from './events';
import type { CryHubBridge } from './types';
import { RealBridge, createRealBridge, resolveMobileImportPort, resolveMobileImportPorts, effectiveWsPort, type RealBridgeOptions } from './bridge';
import { MockBridge, createMockBridge, type MockBridgeOptions } from './mock';

export type BridgeMode = 'mock' | 'real';

export function detectBridgeMode(): BridgeMode {
  try {
    const env = (import.meta as unknown as { env?: Record<string, string | undefined> }).env;
    if (env?.VITE_CRYHUB_MOCK === '1') return 'mock';
  } catch {
    // ignore
  }
  const g = globalThis as unknown as { __CRYHUB_MOCK__?: boolean; __CRYHUB_BRIDGE__?: CryHubBridge; location?: { search?: string } };
  if (g.__CRYHUB_MOCK__ === true) return 'mock';
  if (g.__CRYHUB_BRIDGE__) return 'real';
  if (typeof g.location?.search === 'string' && /[?&]mock=1(?:&|$)/.test(g.location.search)) return 'mock';
  return 'real';
}

let current: CryHubBridge | null = null;
let currentMode: BridgeMode | null = null;

export function createBridge(mode: BridgeMode = detectBridgeMode(), options: RealBridgeOptions & MockBridgeOptions = {}): CryHubBridge {
  return mode === 'mock' ? createMockBridge(options) : createRealBridge(options);
}

export function getBridge(): CryHubBridge {
  if (!current) {
    currentMode = detectBridgeMode();
    current = createBridge(currentMode);
  }
  return current;
}

export function getBridgeMode(): BridgeMode {
  if (!currentMode) currentMode = detectBridgeMode();
  return currentMode;
}

/** 注入/切换 bridge 实例（stores 测试或运行时切换模式后需重置 stores）。 */
export function setBridge(instance: CryHubBridge | null, mode: BridgeMode | null = null): void {
  current = instance;
  currentMode = mode ?? (instance ? (instance instanceof MockBridge ? 'mock' : 'real') : null);
}

export function resetBridge(): void {
  current = null;
  currentMode = null;
}

export { RealBridge, MockBridge, createRealBridge, createMockBridge, resolveMobileImportPort, resolveMobileImportPorts, effectiveWsPort };
export type { RealBridgeOptions, MockBridgeOptions };

/** 全局事件总线（页面/组件可订阅；与 bridge.events 同一实例）。 */
export function onEvent<K extends keyof import('./types').EventMap>(
  name: K,
  handler: (payload: import('./types').EventMap[K]) => void,
): () => void {
  return getBridge().events.on(name, handler);
}
