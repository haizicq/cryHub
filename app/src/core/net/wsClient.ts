/** WebSocket 传输适配（对齐中继 /ws/relay 移动网关：单条二进制消息 = 一个序列化帧）。 */

export interface SocketLike {
  binaryType: string;
  readyState: number;
  onopen: ((ev: unknown) => void) | null;
  onmessage: ((ev: { data: unknown }) => void) | null;
  onclose: ((ev: { code: number; reason: string }) => void) | null;
  onerror: ((ev: unknown) => void) | null;
  send(data: ArrayBuffer | Uint8Array): void;
  close(code?: number, reason?: string): void;
}

export type SocketFactory = (url: string) => SocketLike;

export function defaultSocketFactory(url: string): SocketLike {
  if (typeof WebSocket === 'undefined') {
    throw new Error('当前环境不支持 WebSocket');
  }
  return new WebSocket(url) as unknown as SocketLike;
}

/** 解析中继 WS 地址：ws/wss 由 insecure（开发/自签调试）决定；host 可含协议前缀会被剥离。 */
export function relayWsUrl(hostInput: string, portInput: number, insecure: boolean): string {
  let host = (hostInput ?? '').trim();
  const schemeMatch = /^(wss?|https?):\/\//i.exec(host);
  let scheme = insecure ? 'ws' : 'wss';
  if (schemeMatch) {
    const rawScheme = schemeMatch[1]!.toLowerCase();
    if (rawScheme === 'https' || rawScheme === 'wss') scheme = 'wss';
    host = host.slice(schemeMatch[0].length);
  }
  host = host.replace(/\/+$/, '');
  // 如果 host 里已带端口，以显式 port 优先（除非 port 非正）。
  let hostPart = host;
  let portPart = Number.isFinite(portInput) && portInput > 0 ? String(Math.trunc(portInput)) : '';
  if (!portPart && host.includes(':')) {
    const idx = host.lastIndexOf(':');
    const maybePort = host.slice(idx + 1);
    if (/^\d+$/.test(maybePort) && !host.endsWith(']')) {
      hostPart = host.slice(0, idx);
      portPart = maybePort;
    }
  }
  if (hostPart.startsWith('[') && hostPart.endsWith(']')) hostPart = hostPart.slice(1, -1);
  const authority = hostPart.includes(':') && !hostPart.startsWith('[') ? `[${hostPart}]` : hostPart;
  return `${scheme}://${authority}${portPart ? `:${portPart}` : ''}/ws/relay`;
}

/** 把 onmessage 的 data 归一化为二进制（仅允许 ArrayBuffer / ArrayBufferView；文本返回 null）。 */
export function binaryPayload(data: unknown): Uint8Array | null {
  if (data instanceof ArrayBuffer) return new Uint8Array(data);
  if (ArrayBuffer.isView(data)) return new Uint8Array(data.buffer, data.byteOffset, data.byteLength);
  return null;
}

/** 安全生成 WebSocket 关闭码常量（避免依赖全局 WebSocket 常量）。 */
export const WS_CLOSE_NORMAL = 1000;
export const WS_CLOSE_GOING_AWAY = 1001;
export const WS_CLOSE_PROTOCOL_ERROR = 1003;
export const WS_CLOSE_POLICY = 1008;
export const WS_CLOSE_TOO_BIG = 1009;
