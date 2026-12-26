/** 线上错误码与 WireError（对齐 shared/wire/wire.go 与 docs/03 §6）。 */

export const WIRE_CODE_NAMES = {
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
} as const;

export type WireErrorName = (typeof WIRE_CODE_NAMES)[keyof typeof WIRE_CODE_NAMES];

export const WIRE_CODE = {
  CHANNEL_INVALID: 1000,
  VERIFIER_REJECT: 1001,
  MEMBER_CONFLICT: 1002,
  SESSION_REPLACED: 1003,
  VERSION_UNSUPPORTED: 1004,
  IDENTITY_MISMATCH: 1005,
  CHANNEL_LOCKED: 1006,
  TOO_MANY_DEVICES: 1007,
  FRAME_TOO_LARGE: 2001,
  RATE_LIMITED: 2002,
  QUEUE_FULL: 2003,
  CHANNEL_FULL: 2004,
  EMPTY_BODY: 2005,
  TARGET_FORBIDDEN: 2006,
  NOT_REGISTERED: 3001,
  INTERNAL: 3002,
  ALREADY_JOINED: 3003,
  CHALLENGE_EXPIRED: 3004,
  CHALLENGE_REQUIRED: 3005,
  SERVER_SHUTDOWN: 4001,
} as const;

export function wireCodeName(code: number): WireErrorName | null {
  return (WIRE_CODE_NAMES as Record<number, WireErrorName | undefined>)[code] ?? null;
}

export function wireCodeOf(name: WireErrorName): number {
  return WIRE_CODE[name];
}

/** 协议/线上错误（携带数字 wire 码）。 */
export class WireError extends Error {
  readonly code: number;
  readonly retryAfterMs: number;
  constructor(code: number, message: string, retryAfterMs = 0) {
    super(message || (WIRE_CODE_NAMES as Record<number, string>)[code] || 'wire error');
    this.name = 'WireError';
    this.code = code;
    this.retryAfterMs = retryAfterMs;
  }
}
