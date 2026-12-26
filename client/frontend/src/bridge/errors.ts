/**
 * 错误归一化：网上/桥上的错误一律收敛为 AppError。
 *
 * ERROR_CODES 与 docs/03-protocol.md §6「错误码」表逐条一致（20 个，1000→4001），
 * 数字码是线上 wire 码，字符串名是 TS/日志/UI 使用的稳定标识。
 * 任何新增/改名都必须先改 docs/03 §6 与 docs/09 §5，再改这里。
 */

import type { AppError, ErrorCode } from './types';

export const ERROR_CODES = {
  1000: 'CHANNEL_INVALID',
  1001: 'VERIFIER_REJECT',
  1002: 'MEMBER_CONFLICT',
  1003: 'SESSION_REPLACED',
  1004: 'VERSION_UNSUPPORTED',
  1005: 'IDENTITY_MISMATCH',
  1006: 'CHANNEL_LOCKED',
  1007: 'TOO_MANY_DEVICES',
  2001: 'FRAME_TOO_LARGE',
  2002: 'RATE_LIMITED',
  2003: 'QUEUE_FULL',
  2004: 'CHANNEL_FULL',
  2005: 'EMPTY_BODY',
  2006: 'TARGET_FORBIDDEN',
  3001: 'NOT_REGISTERED',
  3002: 'INTERNAL',
  3003: 'ALREADY_JOINED',
  3004: 'CHALLENGE_EXPIRED',
  3005: 'CHALLENGE_REQUIRED',
  4001: 'SERVER_SHUTDOWN',
} as const satisfies Record<number, ErrorCode>;

export type WireErrorCode = keyof typeof ERROR_CODES;

/** 2.1 增补：仅本地 DTO 使用的错误码名（无对应线上 wire 码）。 */
export const LOCAL_ERROR_CODES = ['SAS_NOT_READY', 'TARGET_OFFLINE'] as const;

const ERROR_NAME_SET: ReadonlySet<string> = new Set<string>([
  ...Object.values(ERROR_CODES),
  ...LOCAL_ERROR_CODES,
]);

/**
 * 客户端行为 → 是否值得原地重试（仅表达「同一操作重试是否有意义」）。
 * 重连语义由 relay:state 事件独立表达，不靠 retryable 推导。
 */
const RETRYABLE: ReadonlySet<ErrorCode> = new Set<ErrorCode>([
  'CHANNEL_LOCKED', // 退避重试
  'RATE_LIMITED', // 按 retry_after_ms
  'INTERNAL', // 退避重连
  'CHALLENGE_EXPIRED', // 重新 HelloRequest
  'CHALLENGE_REQUIRED', // 重新握手
  'SERVER_SHUTDOWN', // 退避重连
]);

export function codeNameOf(wireCode: number): ErrorCode | null {
  return (ERROR_CODES as Record<number, ErrorCode | undefined>)[wireCode] ?? null;
}

export function wireCodeOf(name: ErrorCode): number | null {
  for (const [code, label] of Object.entries(ERROR_CODES)) {
    if (label === name) return Number(code);
  }
  return null;
}

export function isRetryable(code: ErrorCode): boolean {
  return RETRYABLE.has(code);
}

/** 前端与 mock 抛出的错误类型；实现 AppError 形状，可直接被 UI 消费。 */
export class BridgeError extends Error implements AppError {
  readonly code: ErrorCode;
  readonly retryable: boolean;
  readonly retryAfterMs: number | null;

  constructor(
    code: ErrorCode,
    message: string,
    options: { retryable?: boolean; retryAfterMs?: number | null } = {},
  ) {
    super(message);
    this.name = 'BridgeError';
    this.code = code;
    this.retryable = options.retryable ?? isRetryable(code);
    this.retryAfterMs = options.retryAfterMs ?? null;
  }

  toJSON(): AppError {
    return {
      code: this.code,
      message: this.message,
      retryable: this.retryable,
      retryAfterMs: this.retryAfterMs,
    };
  }
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null;
}

function normalizeMessage(raw: string): string {
  return raw.trim() === '' ? '未知错误' : raw;
}

/**
 * 把任意错误来源归一化为 AppError。
 * 支持：BridgeError / AppError 形状对象 / JSON 字符串（Go 侧 error.Error() 即 JSON）/
 * 普通 Error / string / 其它未知值。无法识别时降级为 INTERNAL（含原始文案，便于支持定位）。
 */
export function parseAppError(value: unknown): AppError {
  if (value instanceof BridgeError) return value.toJSON();

  if (typeof value === 'string') {
    const text = value.trim();
    if (text.startsWith('{')) {
      try {
        return parseAppError(JSON.parse(text) as unknown);
      } catch {
        // 落到下方降级分支
      }
    }
    return {
      code: 'INTERNAL',
      message: normalizeMessage(text),
      retryable: isRetryable('INTERNAL'),
      retryAfterMs: null,
    };
  }

  if (isRecord(value)) {
    const rawCode = value['code'];
    const name =
      typeof rawCode === 'number'
        ? codeNameOf(rawCode)
        : typeof rawCode === 'string' && isErrorName(rawCode)
          ? rawCode
          : null;

    const rawMessage = value['message'];
    const message =
      typeof rawMessage === 'string' && rawMessage.trim() !== ''
        ? rawMessage
        : name === null
          ? '未知错误'
          : name;

    if (name === null) {
      return {
        code: 'INTERNAL',
        message: normalizeMessage(message),
        retryable: isRetryable('INTERNAL'),
        retryAfterMs: null,
      };
    }

    const retryAfter = value['retryAfterMs'];
    return {
      code: name,
      message: normalizeMessage(message),
      retryable: typeof value['retryable'] === 'boolean' ? value['retryable'] : isRetryable(name),
      retryAfterMs: typeof retryAfter === 'number' ? retryAfter : null,
    };
  }

  if (value instanceof Error) {
    return {
      code: 'INTERNAL',
      message: normalizeMessage(value.message),
      retryable: isRetryable('INTERNAL'),
      retryAfterMs: null,
    };
  }

  return {
    code: 'INTERNAL',
    message: '未知错误',
    retryable: isRetryable('INTERNAL'),
    retryAfterMs: null,
  };
}

function isErrorName(value: string): value is ErrorCode {
  return ERROR_NAME_SET.has(value);
}
