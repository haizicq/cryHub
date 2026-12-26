/**
 * 错误码归一化（与 docs/03 §6 及 client/frontend/src/bridge/errors.ts 逐条一致）。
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

export const LOCAL_ERROR_CODES = ['SAS_NOT_READY', 'TARGET_OFFLINE'] as const;

const ERROR_NAME_SET: ReadonlySet<string> = new Set<string>([
  ...Object.values(ERROR_CODES),
  ...LOCAL_ERROR_CODES,
]);

const RETRYABLE: ReadonlySet<ErrorCode> = new Set<ErrorCode>([
  'CHANNEL_LOCKED',
  'RATE_LIMITED',
  'INTERNAL',
  'CHALLENGE_EXPIRED',
  'CHALLENGE_REQUIRED',
  'SERVER_SHUTDOWN',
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

/** 把任意错误来源归一化为 AppError。 */
export function parseAppError(value: unknown): AppError {
  if (value instanceof BridgeError) return value.toJSON();

  if (typeof value === 'string') {
    const text = value.trim();
    if (text.startsWith('{')) {
      try {
        return parseAppError(JSON.parse(text) as unknown);
      } catch {
        // fallthrough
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
        : typeof rawCode === 'string' && ERROR_NAME_SET.has(rawCode)
          ? (rawCode as ErrorCode)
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

/** 把任意异常包装/归一化为 BridgeError 抛出。 */
export function toBridgeError(value: unknown): BridgeError {
  if (value instanceof BridgeError) return value;
  const normalized = parseAppError(value);
  return new BridgeError(normalized.code, normalized.message, {
    retryable: normalized.retryable,
    retryAfterMs: normalized.retryAfterMs,
  });
}
