/**
 * 中继会话状态机（一条 WS 连接 = 一个协议会话）。
 *
 * 流程：HelloRequest → Challenge → Hello → Joined →
 *       5s RosterRequest 轮询 + 25s Ping；Data 发送后等待 Ack（10s × 最多重发 3 次）；
 *       断线指数退避 1/2/4…30s ±50%；SESSION_REPLACED 不自动重连；
 *       SERVER_SHUTDOWN 退避重连；锁定/切网络先发 Leave 再关闭。
 */
import {
  MOBILE_CAPABILITIES,
  PROTO_VERSION,
  PROTO_VERSION as PROTO_VERSION_CONST,
  KindMax,
  KindMin,
  MAX_FRAME_BYTES,
  signData,
  signHello,
  joinProof,
  verifierSeed,
  msgKey,
  newDataHeader,
  uuidV7Bytes,
  uuidString,
  hexToBytes,
  bytesToHex,
  randomBytes,
  seal,
  dataAAD,
  type Identity,
} from '../crypto/index';
import { decodeServerFrame, encodeClientFrame } from '../protocol/codec';
import { WireError, WIRE_CODE } from '../protocol/errors';
import { validateTarget } from '../protocol/frames';
import type { ClientFrame, DataFrame, JoinedFrame, RosterMemberFrame, ServerFrame, AckFrame } from '../protocol/relayProto';
import { binaryPayload, WS_CLOSE_GOING_AWAY, WS_CLOSE_PROTOCOL_ERROR, type SocketFactory, type SocketLike } from './wsClient';

export type RelayConnState = 'disconnected' | 'connecting' | 'handshaking' | 'active' | 'backoff';

export interface RelaySessionHandlers {
  onState?: (state: RelayConnState, info: { attempt: number; nextRetryMs: number; error: WireError | null }) => void;
  onJoined?: (joined: JoinedFrame) => void;
  onRoster?: (roster: RosterMemberFrame[], serverTime: number) => void;
  onPresence?: (memberId: string, status: number, ts: number) => void;
  onData?: (data: DataFrame) => void;
  onAck?: (msgId: string, status: number, detail: string) => void;
  onError?: (error: WireError) => void;
  onClose?: (code: number, reason: string) => void;
}

export interface RelaySessionConfig {
  channelId: string;
  channelKey: Uint8Array;
  /** 初始 joinKey（轮换后仍用初始密钥派生 verifier_seed；缺省同 channelKey）。 */
  joinKey?: Uint8Array;
  keyId: number;
  identity: Identity;
  deviceId: Uint8Array;
  memberId: Uint8Array;
  url: string;
  socketFactory: SocketFactory;
  clientVersion?: string;
  /** 本端展示昵称（Hello 上报，随 Roster 分发给其他成员）。 */
  nickname?: string;
  now?: () => number;
  random?: () => number;
  handshakeTimeoutMs?: number;
  pingIntervalMs?: number;
  rosterIntervalMs?: number;
  idleTimeoutMs?: number;
  ackTimeoutMs?: number;
  ackMaxRetries?: number;
  reconnectBaseMs?: number;
  reconnectMaxMs?: number;
}

interface PendingAck {
  msgId: Uint8Array;
  frame: DataFrame;
  seqBuilder: () => ClientFrame;
  attempts: number;
  timer: ReturnType<typeof setTimeout> | null;
  createdAt: number;
}

const FATAL_WIRE_CODES = new Set<number>([
  WIRE_CODE.CHANNEL_INVALID,
  WIRE_CODE.VERIFIER_REJECT,
  WIRE_CODE.SESSION_REPLACED,
  WIRE_CODE.VERSION_UNSUPPORTED,
  WIRE_CODE.IDENTITY_MISMATCH,
  WIRE_CODE.TOO_MANY_DEVICES,
  WIRE_CODE.ALREADY_JOINED,
]);

function isFatal(code: number): boolean {
  return FATAL_WIRE_CODES.has(code);
}

export class RelaySession {
  private readonly cfg: Required<
    Pick<
      RelaySessionConfig,
      | 'clientVersion'
      | 'now'
      | 'random'
      | 'handshakeTimeoutMs'
      | 'pingIntervalMs'
      | 'rosterIntervalMs'
      | 'idleTimeoutMs'
      | 'ackTimeoutMs'
      | 'ackMaxRetries'
      | 'reconnectBaseMs'
      | 'reconnectMaxMs'
    >
  > &
    RelaySessionConfig;

  handlers: RelaySessionHandlers = {};

  private socket: SocketLike | null = null;
  private state: RelayConnState = 'disconnected';
  private seq = 0;
  private stopped = false;
  private joinedOnce = false;
  private fatal = false;
  /** 握手时是否携带 verifierSeed（首建信道需 seed；已存在信道需空值）。 */
  private joinWithSeed = true;
  /** 握手阶段 1001 交替重试次数。 */
  private handshakeFallbacks = 0;
  private retryHandshake: (() => void) | null = null;
  private attempt = 0;
  private nextRetryMs = 0;
  private lastError: WireError | null = null;
  private challengeNonce: Uint8Array | null = null;
  private handshakeTimer: ReturnType<typeof setTimeout> | null = null;
  private pingTimer: ReturnType<typeof setInterval> | null = null;
  private rosterTimer: ReturnType<typeof setInterval> | null = null;
  private idleTimer: ReturnType<typeof setTimeout> | null = null;
  private reconnectTimer: ReturnType<typeof setTimeout> | null = null;
  private pendingAcks = new Map<string, PendingAck>();
  private ackWaiters = new Map<string, (status: number, detail: string) => void>();
  private connectWaiter: { resolve: (j: JoinedFrame) => void; reject: (e: Error) => void } | null = null;

  constructor(config: RelaySessionConfig) {
    if (config.channelId.length !== 16) throw new Error('invalid channel id');
    if (config.channelKey.length !== 32) throw new Error('invalid channel key');
    if (config.identity.ed25519Priv.length !== 64) throw new Error('invalid identity');
    if (config.deviceId.length !== 16) throw new Error('invalid device id');
    if (config.memberId.length !== 8) throw new Error('invalid member id');
    this.cfg = {
      ...config,
      channelId: config.channelId.toUpperCase(),
      clientVersion: config.clientVersion ?? 'cryhub-mobile/0.1',
      now: config.now ?? (() => Date.now()),
      random: config.random ?? (() => Math.random()),
      handshakeTimeoutMs: config.handshakeTimeoutMs ?? 10_000,
      pingIntervalMs: config.pingIntervalMs ?? 25_000,
      rosterIntervalMs: config.rosterIntervalMs ?? 5_000,
      idleTimeoutMs: config.idleTimeoutMs ?? 60_000,
      ackTimeoutMs: config.ackTimeoutMs ?? 10_000,
      ackMaxRetries: config.ackMaxRetries ?? 3,
      reconnectBaseMs: config.reconnectBaseMs ?? 1_000,
      reconnectMaxMs: config.reconnectMaxMs ?? 30_000,
    };
  }

  getState(): RelayConnState {
    return this.state;
  }

  getLastError(): WireError | null {
    return this.lastError;
  }

  getAttempt(): number {
    return this.attempt;
  }

  getNextRetryMs(): number {
    return this.nextRetryMs;
  }

  /** 是否处于可发送帧的状态。 */
  isActive(): boolean {
    return this.state === 'active' && this.socket !== null;
  }

  /** 建立连接并完成握手；成功返回 Joined 帧。 */
  async start(): Promise<JoinedFrame> {
    this.stopped = false;
    this.fatal = false;
    this.attempt = 0;
    this.lastError = null;
    this.handshakeFallbacks = 0;
    this.joinWithSeed = !this.joinedOnce;
    return this.connectAndHandshake();
  }

  /** 主动停止：先发 Leave，再关闭连接并清理定时器（锁定/切网络/切信道）。 */
  stop(options: { leave?: boolean } = {}): void {
    this.stopped = true;
    if (this.reconnectTimer) {
      clearTimeout(this.reconnectTimer);
      this.reconnectTimer = null;
    }
    const sock = this.socket;
    if (sock && options.leave !== false && this.state === 'active') {
      try {
        this.sendFrame({ seq: this.nextSeq(), leave: { reason: 0 } });
      } catch {
        // 忽略 Leave 发送失败
      }
    }
    this.clearTimers();
    this.retryHandshake = null;
    this.rejectPendingAcks(new WireError(WIRE_CODE.INTERNAL, 'relay session stopped'));
    this.socket = null;
    if (sock) {
      sock.onopen = null;
      sock.onmessage = null;
      sock.onclose = null;
      sock.onerror = null;
      try {
        sock.close(WS_CLOSE_GOING_AWAY, 'leave');
      } catch {
        // ignore
      }
    }
    this.setState('disconnected');
    if (this.connectWaiter) {
      this.connectWaiter.reject(new WireError(WIRE_CODE.INTERNAL, 'relay session stopped'));
      this.connectWaiter = null;
    }
  }

  /** 销毁：清零内部密钥副本（锁定后调用）。 */
  destroy(): void {
    this.stop({ leave: false });
    this.cfg.channelKey.fill(0);
    this.cfg.identity.ed25519Priv.fill(0);
    this.cfg.identity.x25519Priv.fill(0);
    this.handlers = {};
  }

  /** 重连（用户手动）。 */
  async reconnect(): Promise<JoinedFrame> {
    this.stop({ leave: false });
    return this.start();
  }

  private setState(state: RelayConnState): void {
    this.state = state;
    this.handlers.onState?.(state, {
      attempt: this.attempt,
      nextRetryMs: this.nextRetryMs,
      error: this.lastError,
    });
  }

  private nextSeq(): number {
    this.seq = (this.seq + 1) >>> 0;
    if (this.seq === 0) this.seq = 1;
    return this.seq;
  }

  private sendFrame(frame: ClientFrame): void {
    const sock = this.socket;
    if (!sock) throw new WireError(WIRE_CODE.NOT_REGISTERED, 'relay not connected');
    const bytes = encodeClientFrame(frame);
    try {
      sock.send(bytes);
    } catch (err) {
      throw new WireError(WIRE_CODE.INTERNAL, `send failed: ${(err as Error).message}`);
    }
  }

  private async connectAndHandshake(): Promise<JoinedFrame> {
    this.setState('connecting');
    let socket: SocketLike;
    try {
      socket = this.cfg.socketFactory(this.cfg.url);
    } catch (err) {
      const error = new WireError(WIRE_CODE.INTERNAL, (err as Error).message);
      this.lastError = error;
      this.handlers.onError?.(error);
      this.scheduleReconnect();
      throw error;
    }
    this.socket = socket;
    socket.binaryType = 'arraybuffer';

    return new Promise<JoinedFrame>((resolve, reject) => {
      let settled = false;
      const finishOk = (joined: JoinedFrame): void => {
        if (settled) return;
        settled = true;
        this.connectWaiter = null;
        resolve(joined);
      };
      const finishErr = (err: Error): void => {
        if (settled) return;
        settled = true;
        this.connectWaiter = null;
        reject(err);
      };
      this.connectWaiter = { resolve: finishOk, reject: finishErr };

      const armHandshakeTimer = (): void => {
        if (this.handshakeTimer) clearTimeout(this.handshakeTimer);
        this.handshakeTimer = setTimeout(() => {
          const err = new WireError(WIRE_CODE.CHALLENGE_EXPIRED, 'handshake timeout');
          this.failCurrent(err);
        }, this.cfg.handshakeTimeoutMs);
      };

      socket.onopen = () => {
        if (this.socket !== socket) return;
        this.setState('handshaking');
        armHandshakeTimer();
        try {
          this.sendFrame({
            seq: this.nextSeq(),
            hello_request: {
              channel_id: this.cfg.channelId,
              proto_version: PROTO_VERSION_CONST,
              capabilities: MOBILE_CAPABILITIES,
            },
          });
        } catch (err) {
          this.failCurrent(err instanceof WireError ? err : new WireError(WIRE_CODE.INTERNAL, (err as Error).message));
        }
      };

      socket.onerror = () => {
        if (this.socket !== socket) return;
        const err = new WireError(WIRE_CODE.INTERNAL, 'websocket error');
        this.lastError = err;
        // onclose 通常随后触发；若尚未进入 active 也须收敛。
        if (this.state !== 'active') this.failCurrent(err);
      };

      socket.onmessage = (ev) => {
        if (this.socket !== socket) return;
        const bytes = binaryPayload(ev.data);
        if (!bytes) {
          // 文本帧违反协议：直接 1003 关闭。
          this.lastError = new WireError(WIRE_CODE.EMPTY_BODY, 'text frame not allowed');
          try {
            socket.close(WS_CLOSE_PROTOCOL_ERROR, 'binary frames only');
          } catch {
            // ignore
          }
          this.handlers.onClose?.(WS_CLOSE_PROTOCOL_ERROR, 'binary frames only');
          this.failCurrent(this.lastError);
          return;
        }
        this.touchIdleTimer();
        let frame: ServerFrame;
        try {
          frame = decodeServerFrame(bytes);
        } catch (err) {
          const werr = err instanceof WireError ? err : new WireError(WIRE_CODE.EMPTY_BODY, (err as Error).message);
          this.lastError = werr;
          this.handlers.onError?.(werr);
          return;
        }
        this.handleServerFrame(frame, armHandshakeTimer);
      };

      socket.onclose = (ev) => {
        if (this.socket !== socket) return;
        this.socket = null;
        this.clearTimers();
        this.handlers.onClose?.(ev.code, ev.reason);
        if (this.state === 'active' || this.state === 'handshaking' || this.state === 'connecting') {
          const err = this.lastError ?? new WireError(WIRE_CODE.INTERNAL, `connection closed (${ev.code})`);
          if (this.connectWaiter) {
            const waiter = this.connectWaiter;
            this.connectWaiter = null;
            waiter.reject(err);
          }
          if (this.stopped || this.fatal) {
            this.setState('disconnected');
            return;
          }
          this.rejectPendingAcks(err);
          this.scheduleReconnect();
        }
      };
    });
  }

  /**
   * 握手阶段收到 1001 VERIFIER_REJECT：信道已存在时服务端要求 join_verifier 为空，
   * 首建信道（或信道已过期）则要求携带 seed。与桌面端一致，在**同一次 start() 调用内**
   * 立即交替 JoinVerifier 模式并重建握手（上限 3 次），避免首轮带 seed 被拒时直接
   * reject 导致 switchNetwork 误判失败并回滚；仅当两种模式均失败（如密钥/proof 不匹配）
   * 才拒绝本次握手并按退避重连。
   */
  private handleVerifierRejectDuringHandshake(err: WireError): void {
    this.lastError = null;
    this.fatal = false;
    const sock = this.socket;
    this.socket = null;
    this.clearTimers();
    if (sock) {
      sock.onopen = null;
      sock.onmessage = null;
      sock.onclose = null;
      sock.onerror = null;
      try {
        sock.close(WS_CLOSE_GOING_AWAY, 'verifier retry');
      } catch {
        // ignore
      }
    }
    if (!this.stopped && this.handshakeFallbacks < 3) {
      this.handshakeFallbacks += 1;
      this.joinWithSeed = !this.joinWithSeed;
      const outer = this.connectWaiter;
      this.connectWaiter = null;
      this.connectAndHandshake().then(
        (joined) => {
          outer?.resolve(joined);
        },
        (innerErr: unknown) => {
          outer?.reject(innerErr instanceof Error ? innerErr : new Error(String(innerErr)));
        },
      );
      return;
    }
    this.handshakeFallbacks = 0;
    this.joinWithSeed = !this.joinWithSeed;
    if (this.connectWaiter) {
      const waiter = this.connectWaiter;
      this.connectWaiter = null;
      waiter.reject(err);
    }
    this.attempt = 0;
    this.scheduleReconnect();
  }

  private failCurrent(err: WireError): void {
    this.lastError = err;
    this.handlers.onError?.(err);
    if (isFatal(err.code)) {
      this.fatal = true;
      this.stopped = true;
    }
    const sock = this.socket;
    this.socket = null;
    this.clearTimers();
    this.rejectPendingAcks(err);
    if (sock) {
      sock.onopen = null;
      sock.onmessage = null;
      sock.onclose = null;
      sock.onerror = null;
      try {
        sock.close(WS_CLOSE_GOING_AWAY, 'error');
      } catch {
        // ignore
      }
    }
    if (this.connectWaiter) {
      const waiter = this.connectWaiter;
      this.connectWaiter = null;
      waiter.reject(err);
    }
    if (this.stopped || this.fatal) {
      this.setState('disconnected');
    } else {
      this.scheduleReconnect();
    }
  }

  private handleServerFrame(frame: ServerFrame, armHandshakeTimer: () => void): void {
    if (frame.error) {
      const err = new WireError(
        frame.error.code ?? WIRE_CODE.INTERNAL,
        frame.error.message ?? 'relay error',
        frame.error.retry_after_ms ?? 0,
      );
      if (err.code === WIRE_CODE.VERIFIER_REJECT && this.state !== 'active' && !this.stopped && !this.fatal) {
        this.handleVerifierRejectDuringHandshake(err);
        return;
      }
      this.lastError = err;
      if (this.state !== 'active' || isFatal(err.code) || err.code === WIRE_CODE.SERVER_SHUTDOWN) {
        this.failCurrent(err);
      } else {
        this.handlers.onError?.(err);
      }
      return;
    }
    if (frame.challenge) {
      if (this.state !== 'handshaking') return;
      const nonce = frame.challenge.nonce ?? new Uint8Array(0);
      if (nonce.length !== 32) {
        this.failCurrent(new WireError(WIRE_CODE.CHALLENGE_REQUIRED, 'bad challenge nonce'));
        return;
      }
      this.challengeNonce = nonce;
      const ts = this.cfg.now();
      const helloSeq = this.nextSeq();
      const seed = verifierSeed(this.cfg.joinKey ?? this.cfg.channelKey);
      const joinVerifier = this.joinWithSeed ? seed : new Uint8Array(0);
      const proof = joinProof(seed, this.cfg.channelId, this.cfg.memberId, nonce);
      const sig = signHello(
        this.cfg.identity.ed25519Priv,
        helloSeq,
        this.cfg.channelId,
        this.cfg.memberId,
        this.cfg.deviceId,
        this.cfg.identity.ed25519Pub,
        this.cfg.identity.x25519Pub,
        nonce,
        ts,
      );
      try {
        this.sendFrame({
          seq: helloSeq,
          hello: {
            channel_id: this.cfg.channelId,
            member_id: this.cfg.memberId,
            device_id: this.cfg.deviceId,
            ed25519_pub: this.cfg.identity.ed25519Pub,
            x25519_pub: this.cfg.identity.x25519Pub,
            join_verifier: joinVerifier,
            ts,
            proto_version: PROTO_VERSION,
            client_version: this.cfg.clientVersion,
            capabilities: MOBILE_CAPABILITIES,
            nonce_echo: nonce,
            proof,
            sig,
            terminal_type: 'mobile',
            nickname: this.cfg.nickname ?? '',
          },
        });
      } catch (err) {
        this.failCurrent(err instanceof WireError ? err : new WireError(WIRE_CODE.INTERNAL, (err as Error).message));
        return;
      }
      // Challenge 有效期上限（60s）由服务端控制；握手计时器继续生效。
      armHandshakeTimer();
      return;
    }
    if (frame.joined) {
      if (this.state !== 'handshaking') return;
      if (this.handshakeTimer) {
        clearTimeout(this.handshakeTimer);
        this.handshakeTimer = null;
      }
      this.challengeNonce = null;
      this.attempt = 0;
      this.nextRetryMs = 0;
      this.lastError = null;
      this.setState('active');
      this.startLoops();
      const joined = frame.joined;
      this.handlers.onJoined?.(joined);
      this.handlers.onRoster?.(joined.roster ?? [], joined.server_time ?? 0);
      if (this.connectWaiter) {
        const waiter = this.connectWaiter;
        this.connectWaiter = null;
        waiter.resolve(joined);
      }
      this.joinedOnce = true;
      this.joinWithSeed = false;
      this.handshakeFallbacks = 0;
      return;
    }
    if (this.state !== 'active') {
      // 未完成 Joined 前忽略非握手帧（Data/Ack 等）。
      return;
    }
    if (frame.roster) {
      this.handlers.onRoster?.(frame.roster.roster ?? [], frame.roster.server_time ?? 0);
      return;
    }
    if (frame.presence) {
      const id = frame.presence.member_id ? bytesToHex(frame.presence.member_id) : '';
      this.handlers.onPresence?.(id, frame.presence.status ?? 0, frame.presence.ts ?? 0);
      return;
    }
    if (frame.data) {
      this.handlers.onData?.(frame.data);
      return;
    }
    if (frame.ack) {
      this.handleAck(frame.ack);
      return;
    }
    if (frame.pong) {
      // pong 仅用于空闲计时（onmessage 已 touch）。
      return;
    }
  }

  private handleAck(ack: AckFrame): void {
    const msgIdBytes = ack.msg_id ?? new Uint8Array(0);
    if (msgIdBytes.length !== 16) return;
    const key = bytesToHex(msgIdBytes);
    const pending = this.pendingAcks.get(key);
    if (pending) {
      if (pending.timer) clearTimeout(pending.timer);
      this.pendingAcks.delete(key);
    }
    const status = ack.status ?? 0;
    const detail = ack.detail ?? '';
    this.resolveAckWaiter(key, status, detail);
    this.handlers.onAck?.(uuidString(msgIdBytes), status, detail);
  }

  private startLoops(): void {
    if (this.pingTimer) clearInterval(this.pingTimer);
    if (this.rosterTimer) clearInterval(this.rosterTimer);
    this.pingTimer = setInterval(() => {
      if (!this.isActive()) return;
      try {
        this.sendFrame({ seq: this.nextSeq(), ping: { ts: this.cfg.now() } });
      } catch (err) {
        this.handlers.onError?.(err instanceof WireError ? err : new WireError(WIRE_CODE.INTERNAL, (err as Error).message));
      }
    }, this.cfg.pingIntervalMs);
    this.rosterTimer = setInterval(() => {
      if (!this.isActive()) return;
      try {
        this.sendFrame({ seq: this.nextSeq(), roster_request: {} });
      } catch {
        // 忽略：连接关闭会触发重连
      }
    }, this.cfg.rosterIntervalMs);
    this.touchIdleTimer();
  }

  private touchIdleTimer(): void {
    if (this.idleTimer) clearTimeout(this.idleTimer);
    if (this.state !== 'active') return;
    this.idleTimer = setTimeout(() => {
      if (this.state !== 'active') return;
      this.lastError = new WireError(WIRE_CODE.INTERNAL, 'relay idle timeout');
      const sock = this.socket;
      if (sock) {
        try {
          sock.close(WS_CLOSE_GOING_AWAY, 'idle timeout');
        } catch {
          // ignore
        }
      }
      if (this.socket === sock) {
        this.socket = null;
        this.clearTimers();
        if (!this.stopped && !this.fatal) this.scheduleReconnect();
      }
    }, this.cfg.idleTimeoutMs);
  }

  private clearTimers(): void {
    if (this.handshakeTimer) {
      clearTimeout(this.handshakeTimer);
      this.handshakeTimer = null;
    }
    if (this.pingTimer) {
      clearInterval(this.pingTimer);
      this.pingTimer = null;
    }
    if (this.rosterTimer) {
      clearInterval(this.rosterTimer);
      this.rosterTimer = null;
    }
    if (this.idleTimer) {
      clearTimeout(this.idleTimer);
      this.idleTimer = null;
    }
  }

  private scheduleReconnect(): void {
    if (this.stopped || this.fatal) return;
    const base = Math.min(this.cfg.reconnectMaxMs, this.cfg.reconnectBaseMs * 2 ** this.attempt);
    const jitter = base * (this.cfg.random() * 0.5); // ±50% 由 base 调幅实现：实际 [base*0.5, base]
    this.attempt += 1;
    this.nextRetryMs = Math.max(0, Math.round(base - jitter));
    this.setState('backoff');
    if (this.reconnectTimer) clearTimeout(this.reconnectTimer);
    this.reconnectTimer = setTimeout(() => {
      this.reconnectTimer = null;
      if (this.stopped || this.fatal) return;
      this.connectAndHandshake().catch(() => {
        // 失败由 onclose/scheduleReconnect 继续退避
      });
    }, this.nextRetryMs);
  }

  private resolveAckWaiter(key: string, status: number, detail: string): void {
    const waiter = this.ackWaiters.get(key);
    if (!waiter) return;
    this.ackWaiters.delete(key);
    waiter(status, detail);
  }

  private rejectPendingAcks(err: WireError): void {
    for (const [, p] of this.pendingAcks) {
      if (p.timer) clearTimeout(p.timer);
    }
    this.pendingAcks.clear();
    for (const key of Array.from(this.ackWaiters.keys())) {
      this.resolveAckWaiter(key, 1, err.message);
    }
    this.lastError = err;
  }

  /** 立即请求在线成员快照。 */
  requestRoster(): void {
    if (!this.isActive()) return;
    this.sendFrame({ seq: this.nextSeq(), roster_request: {} });
  }

  /**
   * 发送一条加密 Data 帧并登记 Ack 等待。
   * @param key 外层 AEAD 密钥；缺省为 MsgKey(channelKey, keyId)。单聊/定向 READ/RECALL 由调用方传 DMKey。
   */
  sendData(params: {
    kind: number;
    payload: Uint8Array;
    key?: Uint8Array;
    targetId?: Uint8Array | null;
    msgId?: Uint8Array;
    ts?: number;
  }): string {
    if (!this.isActive()) throw new WireError(WIRE_CODE.NOT_REGISTERED, 'relay not active');
    const { kind, payload } = params;
    if (!payload || payload.length === 0) throw new WireError(WIRE_CODE.EMPTY_BODY, 'empty data payload');
    if (!Number.isInteger(kind) || kind < KindMin || kind > KindMax) {
      throw new WireError(WIRE_CODE.INTERNAL, 'unknown data kind');
    }
    const targetId = params.targetId ?? new Uint8Array(0);
    validateTarget(kind, this.cfg.memberId, targetId);
    const msgId = params.msgId ?? uuidV7Bytes((n) => randomBytes(n), this.cfg.now());
    if (msgId.length !== 16) throw new WireError(WIRE_CODE.INTERNAL, 'invalid msg id');
    const ts = params.ts ?? this.cfg.now();
    const header = newDataHeader(this.cfg.channelId, this.cfg.memberId, msgId, this.cfg.keyId, kind, ts, targetId);
    const key = params.key ?? msgKey(this.cfg.channelKey, this.cfg.keyId);
    const ciphertext = seal(key, payload, dataAAD(header));
    const sig = signData(this.cfg.identity.ed25519Priv, header, ciphertext);
    const dataFrame: DataFrame = {
      channel_id: this.cfg.channelId,
      sender_id: this.cfg.memberId,
      msg_id: msgId,
      key_id: this.cfg.keyId,
      kind,
      ts,
      ciphertext,
      sig,
      ...(targetId.length > 0 ? { target_id: targetId } : {}),
    };
    if (ciphertext.length > MAX_FRAME_BYTES) throw new WireError(WIRE_CODE.FRAME_TOO_LARGE, 'data too large');
    const buildFrame = (): ClientFrame => ({ seq: this.nextSeq(), data: dataFrame });
    this.sendFrame(buildFrame());
    this.trackAck(msgId, dataFrame, buildFrame);
    return uuidString(msgId);
  }

  private trackAck(msgId: Uint8Array, dataFrame: DataFrame, buildFrame: () => ClientFrame): void {
    const key = bytesToHex(msgId);
    const pending: PendingAck = {
      msgId,
      frame: dataFrame,
      seqBuilder: buildFrame,
      attempts: 0,
      timer: null,
      createdAt: this.cfg.now(),
    };
    const arm = (): void => {
      pending.timer = setTimeout(() => {
        if (this.pendingAcks.get(key) !== pending) return;
        if (!this.isActive()) return;
        if (pending.attempts >= this.cfg.ackMaxRetries) {
          this.pendingAcks.delete(key);
          const err = new WireError(WIRE_CODE.INTERNAL, 'ack timeout');
          this.lastError = err;
          this.resolveAckWaiter(key, 1, 'ack timeout');
          this.handlers.onAck?.(uuidString(msgId), 1, 'ack timeout');
          this.handlers.onError?.(err);
          return;
        }
        pending.attempts += 1;
        try {
          this.sendFrame(buildFrame());
        } catch (err) {
          this.pendingAcks.delete(key);
          this.resolveAckWaiter(key, 1, (err as Error).message);
          this.handlers.onError?.(err instanceof WireError ? err : new WireError(WIRE_CODE.INTERNAL, (err as Error).message));
          return;
        }
        arm();
      }, this.cfg.ackTimeoutMs);
    };
    this.pendingAcks.set(key, pending);
    arm();
  }

  /** 发送 Data 帧并等待服务端 Ack 结果（用于文件分块流控，避免中继限流/队列溢出）。 */
  sendDataAwait(
    params: {
      kind: number;
      payload: Uint8Array;
      key?: Uint8Array;
      targetId?: Uint8Array | null;
      msgId?: Uint8Array;
      ts?: number;
    },
    timeoutMs = 9000,
  ): Promise<{ status: number; detail: string }> {
    const id = this.sendData(params);
    const key = id.replace(/-/g, '');
    return new Promise((resolve) => {
      const timer = setTimeout(() => {
        if (this.ackWaiters.get(key) === onAck) this.ackWaiters.delete(key);
        resolve({ status: 1, detail: 'ack timeout' });
      }, timeoutMs);
      const onAck = (status: number, detail: string): void => {
        clearTimeout(timer);
        resolve({ status, detail });
      };
      this.ackWaiters.set(key, onAck);
    });
  }

  /** 仅用于测试：等待指定 msgId 的 Ack（超时失败）。 */
  waitForAck(msgId: string, timeoutMs = 5000): Promise<void> {
    return new Promise((resolve, reject) => {
      const prev = this.handlers.onAck;
      const timer = setTimeout(() => {
        this.handlers.onAck = prev;
        reject(new Error('ack wait timeout'));
      }, timeoutMs);
      this.handlers.onAck = (id, status, detail) => {
        prev?.(id, status, detail);
        if (id === msgId) {
          clearTimeout(timer);
          this.handlers.onAck = prev;
          if (status === 0) resolve();
          else reject(new WireError(WIRE_CODE.INTERNAL, detail || `ack status ${status}`));
        }
      };
    });
  }

  /** 测试用辅助：随机设备 ID。 */
  static newDeviceId(): Uint8Array {
    return randomBytes(16);
  }
}

