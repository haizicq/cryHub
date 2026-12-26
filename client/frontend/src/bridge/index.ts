/**
 * bridge 入口：组件只 import `@/bridge`，禁止直接触碰 wails 生成物或 mock 实现。
 *
 * 选择规则（契约 §5 / docs/09 §7）：
 *  1. `VITE_CRYHUB_MOCK=1` 或 `window.__CRYHUB_MOCK__ === true` → 强制 mock。
 *  2. `window.__CRYHUB_BRIDGE__` 存在 → Wails 适配层。
 *  3. 否则 → 内存 mock（本轮 P0-2 的默认路径）。
 */

import { createMockBridge } from './mock';
import type { CryHubBridge } from './types';
import { createWailsBridge, readRawBridge } from './wails';

const forcedMock =
  import.meta.env.VITE_CRYHUB_MOCK === '1' ||
  (globalThis as { __CRYHUB_MOCK__?: unknown }).__CRYHUB_MOCK__ === true;

const hostBridge = readRawBridge();

export const bridgeMode: 'mock' | 'wails' = forcedMock || hostBridge === null ? 'mock' : 'wails';

export const bridge: CryHubBridge = bridgeMode === 'mock' ? createMockBridge() : createWailsBridge();

export { createMockBridge };
export type { MockBridge, MockFailure } from './mock';
export * from './types';
export { BridgeError, ERROR_CODES, codeNameOf, isRetryable, parseAppError, wireCodeOf } from './errors';
export type { WireErrorCode } from './errors';
