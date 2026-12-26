/** ClientFrame / ServerFrame 编解码，与 Go `wire.Marshal*`/`wire.Unmarshal*` 字节一致。 */
import { MAX_FRAME_BYTES } from '../crypto/constants';
import { WIRE_CODE, WireError } from './errors';
import {
  ClientFrameType,
  ServerFrameType,
  type ClientFrame,
  type ServerFrame,
} from './relayProto';

const CLIENT_BODY_KEYS = [
  'hello_request',
  'hello',
  'data',
  'ack',
  'ping',
  'leave',
  'roster_request',
] as const;

const SERVER_BODY_KEYS = ['challenge', 'joined', 'presence', 'data', 'ack', 'pong', 'error', 'roster'] as const;

function hasBody(frame: Record<string, unknown>, keys: readonly string[]): boolean {
  let count = 0;
  for (const key of keys) {
    if (frame[key] !== undefined && frame[key] !== null) count += 1;
  }
  return count === 1;
}

/** 去掉 proto3 默认值（0/false/''/空 bytes），使编码结果与 Go proto.Marshal 一致。 */
function stripProtoDefaults(value: unknown): unknown {
  if (value instanceof Uint8Array) return value.length === 0 ? undefined : value;
  if (Array.isArray(value)) {
    const arr = value.map((v) => stripProtoDefaults(v)).filter((v) => v !== undefined);
    return arr;
  }
  if (value !== null && typeof value === 'object') {
    const out: Record<string, unknown> = {};
    for (const [k, v] of Object.entries(value as Record<string, unknown>)) {
      const cleaned = stripProtoDefaults(v);
      if (cleaned === undefined) continue;
      if (cleaned === 0 || cleaned === false || cleaned === '') continue;
      out[k] = cleaned;
    }
    return out;
  }
  if (value === 0 || value === false || value === '' || value === null) return undefined;
  return value;
}

function encodeWithSizeCheck(
  type: typeof ClientFrameType | typeof ServerFrameType,
  frame: Record<string, unknown>,
  bodyKeys: readonly string[],
): Uint8Array {
  if (!hasBody(frame, bodyKeys)) {
    // oneof 必须且只能设置一个；空 body 与 Go ErrEmptyBody 对齐。
    throw new WireError(WIRE_CODE.EMPTY_BODY, 'wire: empty frame body');
  }
  const message = type.fromObject(stripProtoDefaults(frame) as Record<string, unknown>);
  const bytes = type.encode(message).finish() as Uint8Array;
  if (bytes.length > MAX_FRAME_BYTES) {
    throw new WireError(WIRE_CODE.FRAME_TOO_LARGE, `wire: frame too large: ${bytes.length} > ${MAX_FRAME_BYTES}`);
  }
  return new Uint8Array(bytes);
}

function decodeWithSizeCheck(
  type: typeof ClientFrameType | typeof ServerFrameType,
  bytes: Uint8Array,
  bodyKeys: readonly string[],
): Record<string, unknown> {
  if (bytes.length > MAX_FRAME_BYTES) {
    throw new WireError(WIRE_CODE.FRAME_TOO_LARGE, `wire: frame too large: ${bytes.length} > ${MAX_FRAME_BYTES}`);
  }
  let message: Record<string, unknown>;
  try {
    message = type.decode(bytes) as unknown as Record<string, unknown>;
  } catch (err) {
    throw new WireError(WIRE_CODE.EMPTY_BODY, `wire: unmarshal failed: ${(err as Error).message}`);
  }
  const toObject = type.toObject.bind(type) as unknown as (
    m: unknown,
    opts: Record<string, unknown>,
  ) => Record<string, unknown>;
  const obj = toObject(message, {
    longs: Number,
    bytes: Uint8Array,
    defaults: false,
    arrays: true,
    objects: true,
    oneofs: true,
  });
  delete obj['body'];
  if (!hasBody(obj, bodyKeys)) {
    throw new WireError(WIRE_CODE.EMPTY_BODY, 'wire: empty frame body');
  }
  return obj;
}

export function encodeClientFrame(frame: ClientFrame): Uint8Array {
  return encodeWithSizeCheck(ClientFrameType, frame as Record<string, unknown>, CLIENT_BODY_KEYS);
}

export function decodeClientFrame(bytes: Uint8Array): ClientFrame {
  return decodeWithSizeCheck(ClientFrameType, bytes, CLIENT_BODY_KEYS) as unknown as ClientFrame;
}

export function encodeServerFrame(frame: ServerFrame): Uint8Array {
  return encodeWithSizeCheck(ServerFrameType, frame as Record<string, unknown>, SERVER_BODY_KEYS);
}

export function decodeServerFrame(bytes: Uint8Array): ServerFrame {
  return decodeWithSizeCheck(ServerFrameType, bytes, SERVER_BODY_KEYS) as unknown as ServerFrame;
}
