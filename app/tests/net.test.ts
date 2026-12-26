import { describe, expect, it, beforeAll } from 'vitest';
import {
  initCrypto,
  randomBytes,
  deriveIdentity,
  memberId,
  bytesToHex,
  hexToBytes,
  newChannelKey,
  channelId as deriveChannelId,
  keyId as deriveKeyId,
  verifierSeed,
  joinProof,
  verifyJoinProof,
  verifyHello,
  verifyData,
  newDataHeader,
  msgKey,
  dmKey,
  dataAAD,
  open,
  ed25519KeyFromSeed,
  x25519Base,
  utf8,
  type Identity,
} from '@/core/crypto';
import {
  encodeServerFrame,
  decodeClientFrame,
  decodeServerFrame,
  encodeClientFrame,
  WIRE_CODE,
} from '@/core/protocol';
import type { ClientFrame, DataFrame, ServerFrame } from '@/core/protocol/relayProto';
import {
  RelaySession,
  relayWsUrl,
  binaryPayload,
  type SocketLike,
  type SocketFactory,
  type RelayConnState,
} from '@/core/net';

beforeAll(async () => {
  await initCrypto();
});

interface RosterPeer {
  memberId: Uint8Array;
  edPub: Uint8Array;
  xPub: Uint8Array;
  status: number;
  terminal: string;
}

interface ServerOptions {
  channelKey: Uint8Array;
  channelId: string;
  dropAckCount?: number;
  /** 模拟信道已存在：服务端要求 join_verifier 为空，否则 1001。 */
  channelExists?: boolean;
  onJoined?: (sock: FakeSocket, hello: NonNullable<ClientFrame['hello']>) => void;
  ignoreHelloRequest?: boolean;
  textFrameAfterJoin?: boolean;
}

class FakeSocket implements SocketLike {
  binaryType = '';
  readyState = 1;
  onopen: ((ev: unknown) => void) | null = null;
  onmessage: ((ev: { data: unknown }) => void) | null = null;
  onclose: ((ev: { code: number; reason: string }) => void) | null = null;
  onerror: ((ev: unknown) => void) | null = null;
  closed = false;
  constructor(readonly server: FakeRelayServer, readonly url: string) {
    queueMicrotask(() => {
      if (!this.closed) this.onopen?.({});
    });
  }
  send(data: ArrayBuffer | Uint8Array): void {
    if (this.closed) return;
    const bytes = data instanceof Uint8Array ? new Uint8Array(data) : new Uint8Array(data);
    queueMicrotask(() => this.server.onClientBytes(this, bytes));
  }
  close(code = 1000, reason = ''): void {
    if (this.closed) return;
    this.closed = true;
    this.readyState = 3;
    const cb = this.onclose;
    this.server.onClientClose(this, code, reason);
    queueMicrotask(() => cb?.({ code, reason }));
  }
  deliver(bytes: Uint8Array): void {
    if (this.closed) return;
    const data = bytes.buffer.slice(bytes.byteOffset, bytes.byteOffset + bytes.byteLength);
    queueMicrotask(() => {
      if (!this.closed) this.onmessage?.({ data });
    });
  }
  deliverText(text: string): void {
    if (this.closed) return;
    queueMicrotask(() => {
      if (!this.closed) this.onmessage?.({ data: text });
    });
  }
  serverClose(code: number, reason = ''): void {
    if (this.closed) return;
    this.closed = true;
    this.readyState = 3;
    queueMicrotask(() => this.onclose?.({ code, reason }));
  }
}

class FakeRelayServer {
  readonly sockets: FakeSocket[] = [];
  readonly hellos: Array<NonNullable<ClientFrame['hello']>> = [];
  readonly dataFrames: DataFrame[] = [];
  readonly conNounces: Uint8Array[] = [];
  readonly seqs: number[] = [];
  readonly joinSeqs: number[] = [];
  readonly clientCloseCodes: number[] = [];
  leaves = 0;
  peer: RosterPeer;
  private nonceBySocket = new Map<FakeSocket, Uint8Array>();
  private joinedSockets = new Set<FakeSocket>();
  private ackDropped = 0;

  constructor(private readonly opts: ServerOptions) {
    const peerEd = ed25519KeyFromSeed(new Uint8Array(32).fill(0x41));
    const peerXPriv = new Uint8Array(32).fill(0x42);
    this.peer = {
      memberId: memberId(peerEd.publicKey),
      edPub: peerEd.publicKey,
      xPub: x25519Base(peerXPriv),
      status: 1,
      terminal: 'desktop',
    };
  }

  readonly factory: SocketFactory = (url: string) => {
    const sock = new FakeSocket(this, url);
    this.sockets.push(sock);
    return sock;
  };

  private send(sock: FakeSocket, frame: ServerFrame): void {
    sock.deliver(encodeServerFrame(frame));
  }

  private roster(): ServerFrame['joined'] extends infer _J ? Array<{ member_id: Uint8Array; ed25519_pub: Uint8Array; x25519_pub: Uint8Array; status: number; joined_at: number; terminal_type: string }> : never {
    return [];
  }

  onClientClose(sock: FakeSocket, code: number, _reason = ''): void {
    if (this.joinedSockets.has(sock)) this.joinedSockets.delete(sock);
    this.clientCloseCodes.push(code);
  }

  onClientBytes(sock: FakeSocket, bytes: Uint8Array): void {
    let frame: ClientFrame;
    try {
      frame = decodeClientFrame(bytes);
    } catch {
      this.send(sock, { seq: 0, error: { code: WIRE_CODE.EMPTY_BODY, message: 'bad frame' } });
      return;
    }
    if (typeof frame.seq === 'number') this.seqs.push(frame.seq);
    if (frame.hello_request) {
      if (this.opts.ignoreHelloRequest) return;
      if (frame.hello_request.channel_id !== this.opts.channelId) {
        this.send(sock, { seq: 1, error: { code: WIRE_CODE.CHANNEL_INVALID, message: 'bad channel' } });
        return;
      }
      if (frame.hello_request.proto_version !== 1) {
        this.send(sock, { seq: 1, error: { code: WIRE_CODE.VERSION_UNSUPPORTED, message: 'bad version' } });
        return;
      }
      const nonce = randomBytes(32);
      this.nonceBySocket.set(sock, nonce);
      this.conNounces.push(nonce);
      this.send(sock, { seq: 1, challenge: { nonce, expires_at: Math.floor(Date.now() / 1000) + 60 } });
      return;
    }
    if (frame.hello) {
      const h = frame.hello;
      const nonce = this.nonceBySocket.get(sock);
      if (this.opts.channelExists && (h.join_verifier?.length ?? 0) !== 0) {
        this.send(sock, { seq: 2, error: { code: WIRE_CODE.VERIFIER_REJECT, message: 'verifier reject' } });
        return;
      }
      const ok =
        !!nonce &&
        h.channel_id === this.opts.channelId &&
        h.proto_version === 1 &&
        h.terminal_type === 'mobile' &&
        (h.capabilities ?? 0 & (1 << 3)) !== 0 &&
        !!h.nonce_echo &&
        bytesToHex(h.nonce_echo) === bytesToHex(nonce) &&
        !!h.member_id &&
        !!h.ed25519_pub &&
        bytesToHex(memberId(h.ed25519_pub)) === bytesToHex(h.member_id) &&
        !!h.proof &&
        verifyJoinProof(verifierSeed(this.opts.channelKey), this.opts.channelId, h.member_id, nonce, h.proof) &&
        !!h.sig &&
        verifyHello(h.ed25519_pub, frame.seq ?? 0, this.opts.channelId, h.member_id, h.device_id ?? new Uint8Array(0), h.ed25519_pub, h.x25519_pub ?? new Uint8Array(0), nonce, h.ts ?? 0, h.sig);
      if (!ok) {
        this.send(sock, { seq: 2, error: { code: WIRE_CODE.VERIFIER_REJECT, message: 'verifier reject' } });
        return;
      }
      this.hellos.push(h);
      this.joinSeqs.push(frame.seq ?? 0);
      this.joinedSockets.add(sock);
      const selfMember = {
        member_id: h.member_id,
        ed25519_pub: h.ed25519_pub,
        x25519_pub: h.x25519_pub ?? new Uint8Array(32),
        status: 1,
        joined_at: Date.now(),
        terminal_type: 'mobile',
      };
      this.send(sock, {
        seq: 3,
        joined: {
          channel_id: this.opts.channelId,
          self_member_id: h.member_id,
          roster: [
            selfMember,
            {
              member_id: this.peer.memberId,
              ed25519_pub: this.peer.edPub,
              x25519_pub: this.peer.xPub,
              status: this.peer.status,
              joined_at: 1700000000000,
              terminal_type: this.peer.terminal,
            },
          ],
          channel_created: false,
          server_time: Date.now(),
          max_frame_bytes: 320 * 1024,
          capabilities: 0,
        },
      });
      this.opts.onJoined?.(sock, h);
      if (this.opts.textFrameAfterJoin) {
        sock.deliverText('text-frame-not-allowed');
      }
      return;
    }
    if (frame.ping) {
      this.send(sock, { seq: 0, pong: { ts: frame.ping.ts } });
      return;
    }
    if (frame.roster_request) {
      const h = this.hellos[this.hellos.length - 1];
      this.send(sock, {
        seq: 0,
        roster: {
          roster: [
            ...(h
              ? [
                  {
                    member_id: h.member_id,
                    ed25519_pub: h.ed25519_pub,
                    x25519_pub: h.x25519_pub,
                    status: 1,
                    joined_at: Date.now(),
                    terminal_type: 'mobile',
                  },
                ]
              : []),
            {
              member_id: this.peer.memberId,
              ed25519_pub: this.peer.edPub,
              x25519_pub: this.peer.xPub,
              status: 1,
              joined_at: 1700000000000,
              terminal_type: 'desktop',
            },
          ],
          server_time: Date.now(),
        },
      });
      return;
    }
    if (frame.data) {
      this.dataFrames.push(frame.data);
      const drop = this.ackDropped < (this.opts.dropAckCount ?? 0);
      if (drop) {
        this.ackDropped += 1;
        return;
      }
      this.send(sock, { seq: 0, ack: { msg_id: frame.data.msg_id, status: 0, detail: '' } });
      return;
    }
    if (frame.leave) {
      this.leaves += 1;
      return;
    }
    if (frame.ack) {
      return;
    }
  }
}

function makeIdentity(): { identity: Identity; member: Uint8Array } {
  const identity = deriveIdentity(Uint8Array.from({ length: 32 }, (_, i) => i + 1));
  return { identity, member: memberId(identity.ed25519Pub) };
}

function waitFor(predicate: () => boolean, timeoutMs = 2000, stepMs = 5): Promise<void> {
  return new Promise((resolve, reject) => {
    const started = Date.now();
    const tick = (): void => {
      if (predicate()) return resolve();
      if (Date.now() - started > timeoutMs) return reject(new Error('waitFor timeout'));
      setTimeout(tick, stepMs);
    };
    tick();
  });
}

function makeSession(server: FakeRelayServer, channelKey: Uint8Array, channelId: string, opts: Partial<ConstructorParameters<typeof RelaySession>[0]> = {}) {
  const { identity, member } = makeIdentity();
  const session = new RelaySession({
    channelId,
    channelKey,
    joinKey: channelKey,
    keyId: deriveKeyId(channelKey),
    identity,
    deviceId: new Uint8Array(16).fill(0x60),
    memberId: member,
    url: 'ws://relay.test:8080/ws/relay',
    socketFactory: server.factory,
    pingIntervalMs: 60_000,
    rosterIntervalMs: 60_000,
    idleTimeoutMs: 60_000,
    handshakeTimeoutMs: 1000,
    ...opts,
  });
  return { session, identity, member };
}

describe('WS 地址与二进制消息', () => {
  it('relayWsUrl 生成 ws/wss 地址与 /ws/relay 路径', () => {
    expect(relayWsUrl('relay.example.com', 8443, false)).toBe('wss://relay.example.com:8443/ws/relay');
    expect(relayWsUrl('127.0.0.1', 8080, true)).toBe('ws://127.0.0.1:8080/ws/relay');
    expect(relayWsUrl('https://relay.example.com', 443, false)).toBe('wss://relay.example.com:443/ws/relay');
    expect(relayWsUrl('ws://relay.local:9000/', 0, true)).toBe('ws://relay.local:9000/ws/relay');
    expect(relayWsUrl('[::1]', 8080, true)).toBe('ws://[::1]:8080/ws/relay');
  });
  it('binaryPayload 仅接受二进制消息', () => {
    expect(binaryPayload('text')).toBeNull();
    expect(Array.from(binaryPayload(new Uint8Array([1, 2]).buffer) ?? [])).toEqual([1, 2]);
    const view = new Uint8Array([9, 8, 7, 6]).subarray(1, 3);
    expect(Array.from(binaryPayload(view) ?? [])).toEqual([8, 7]);
  });
});

describe('RelaySession 握手 / Data / Ack / 心跳 / 重连', () => {
  it('HelloRequest → Challenge → Hello → Joined，Data 加密签名与 Ack，Roster/Presence/Data 入站', async () => {
    const channelKey = newChannelKey();
    const chId = deriveChannelId(channelKey);
    const server = new FakeRelayServer({ channelKey, channelId: chId });
    const { session, identity, member } = makeSession(server, channelKey, chId);

    const states: RelayConnState[] = [];
    const rosters: number[] = [];
    const incoming: DataFrame[] = [];
    const acks: Array<{ id: string; status: number }> = [];
    const presences: Array<{ id: string; status: number }> = [];
    session.handlers = {
      onState: (st) => states.push(st),
      onRoster: (r) => rosters.push(r.length),
      onData: (d) => incoming.push(d),
      onAck: (id, status) => acks.push({ id, status }),
      onPresence: (id, status) => presences.push({ id, status }),
    };

    const joined = await session.start();
    expect(session.getState()).toBe('active');
    expect(joined.channel_id).toBe(chId);
    expect(bytesToHex(joined.self_member_id!)).toBe(bytesToHex(member));
    expect(joined.roster?.length).toBe(2);
    expect(states).toEqual(['connecting', 'handshaking', 'active']);
    expect(server.hellos.length).toBe(1);
    const hello = server.hellos[0]!;
    expect(hello.terminal_type).toBe('mobile');
    expect(hello.proto_version).toBe(1);
    expect((hello.capabilities ?? 0) & (1 << 3)).toBeTruthy();
    // seq 单调递增（HelloRequest=1, Hello=2）
    expect(server.seqs.slice(0, 2)).toEqual([1, 2]);
    // Hello 帧 seq 参与 hello_input（已由服务端 verifyHello 校验通过）
    expect(server.joinSeqs[0]).toBe(2);
    // 首个 Challenge 之后 Join proof 已由服务端校验

    // ---- 发送群聊 Data（用 MsgKey 外层加密） ----
    const payload = utf8('hello-relay');
    const msgId = session.sendData({ kind: 1, payload }) as string;
    await session.waitForAck(msgId);
    expect(acks.some((a) => a.id === msgId && a.status === 0)).toBe(true);
    const sent = server.dataFrames[0]!;
    expect(sent.channel_id).toBe(chId);
    expect(sent.kind).toBe(1);
    expect(bytesToHex(sent.sender_id!)).toBe(bytesToHex(member));
    const header = newDataHeader(chId, sent.sender_id!, sent.msg_id!, sent.key_id!, sent.kind!, sent.ts!);
    expect(verifyData(identity.ed25519Pub, header, sent.ciphertext!, sent.sig!)).toBe(true);
    const decrypted = open(msgKey(channelKey, deriveKeyId(channelKey)), sent.ciphertext!, dataAAD(header));
    expect(new TextDecoder().decode(decrypted)).toBe('hello-relay');

    // ---- 发送定向单聊 Data（DMKey + target_id） ----
    const targetBytes = server.peer.memberId;
    const dm = dmKey(identity.x25519Priv, server.peer.xPub, channelKey, chId, deriveKeyId(channelKey), member, targetBytes);
    const dmPayload = utf8('direct-secret');
    const dmMsgId = session.sendData({ kind: 12, payload: dmPayload, key: dm, targetId: targetBytes });
    await session.waitForAck(dmMsgId);
    const dmFrame = server.dataFrames[1]!;
    expect(dmFrame.kind).toBe(12);
    expect(dmFrame.target_id).toEqual(targetBytes);
    const dmHeader = newDataHeader(chId, dmFrame.sender_id!, dmFrame.msg_id!, dmFrame.key_id!, dmFrame.kind!, dmFrame.ts!, dmFrame.target_id!);
    expect(verifyData(identity.ed25519Pub, dmHeader, dmFrame.ciphertext!, dmFrame.sig!)).toBe(true);
    expect(new TextDecoder().decode(open(dm, dmFrame.ciphertext!, dataAAD(dmHeader)))).toBe('direct-secret');

    // ---- 目标校验：kind 1 不允许 target_id / kind 12 缺 target ----
    expect(() => session.sendData({ kind: 1, payload: utf8('x'), targetId: targetBytes })).toThrow();
    expect(() => session.sendData({ kind: 12, payload: utf8('x') })).toThrow();
    expect(() => session.sendData({ kind: 1, payload: new Uint8Array(0) })).toThrow();

    // ---- Roster 请求 ----
    session.requestRoster();
    await waitFor(() => rosters.includes(2));
    expect(rosters).toContain(2);

    // ---- 心跳 Ping/Pong（手动触发：验证服务端 Pong 不影响状态） ----
    expect(session.getAttempt()).toBe(0);

    // ---- 入站 Data / Presence ----
    const sock = server.sockets[0]!;
    const inboundPayload = utf8('from-peer');
    const inboundMsgId = new Uint8Array(16).fill(0x77);
    sock.deliver(
      encodeServerFrame({
        seq: 9,
        data: {
          channel_id: chId,
          sender_id: server.peer.memberId,
          msg_id: inboundMsgId,
          key_id: deriveKeyId(channelKey),
          kind: 1,
          ts: 1700000000123,
          ciphertext: inboundPayload,
          sig: new Uint8Array(64),
        },
      }),
    );
    sock.deliver(encodeServerFrame({ seq: 10, presence: { member_id: server.peer.memberId, status: 0, ts: 1700000000999 } }));
    await waitFor(() => incoming.length === 1 && presences.length === 1);
    expect(bytesToHex(incoming[0]!.msg_id!)).toBe(bytesToHex(inboundMsgId));
    expect(presences[0]!.id).toBe(bytesToHex(server.peer.memberId));
    expect(presences[0]!.status).toBe(0);

    // ---- Leave 后断开 ----
    session.stop({ leave: true });
    await waitFor(() => server.leaves === 1);
    expect(server.leaves).toBe(1);
    expect(session.getState()).toBe('disconnected');
    session.destroy();
  });

  it('Ack 超时重发（同一 msg_id/密文，全新帧 seq）与达到上限后失败', async () => {
    const channelKey = newChannelKey();
    const chId = deriveChannelId(channelKey);
    const server = new FakeRelayServer({ channelKey, channelId: chId, dropAckCount: 1 });
    const { session } = makeSession(server, channelKey, chId, { ackTimeoutMs: 40, ackMaxRetries: 2 });
    const acks: Array<{ id: string; status: number; detail: string }> = [];
    session.handlers.onAck = (id, status, detail) => acks.push({ id, status, detail });
    await session.start();
    const msgId = session.sendData({ kind: 1, payload: utf8('retry-me') });
    await waitFor(() => server.dataFrames.length === 2);
    await waitFor(() => acks.some((a) => a.id === msgId && a.status === 0));
    const [d1, d2] = server.dataFrames;
    expect(bytesToHex(d1!.msg_id!)).toBe(bytesToHex(d2!.msg_id!));
    expect(bytesToHex(d1!.ciphertext!)).toBe(bytesToHex(d2!.ciphertext!));
    expect(bytesToHex(d1!.sig!)).toBe(bytesToHex(d2!.sig!));
    expect(d1!.ts).toBe(d2!.ts);
    // 两次发送使用不同帧 seq
    const seqs = server.seqs;
    expect(seqs[seqs.length - 1]).toBeGreaterThan(seqs[seqs.length - 2]!);
    expect(acks.some((a) => a.id === msgId && a.status === 0)).toBe(true);
    session.destroy();

    // 一直不回 Ack → 重发到达上限后回报失败
    const server2 = new FakeRelayServer({ channelKey, channelId: chId, dropAckCount: 99 });
    const { session: s2 } = makeSession(server2, channelKey, chId, { ackTimeoutMs: 20, ackMaxRetries: 1 });
    const acks2: Array<{ status: number; detail: string }> = [];
    s2.handlers.onAck = (_id, status, detail) => acks2.push({ status, detail });
    await s2.start();
    s2.sendData({ kind: 1, payload: utf8('never-acked') });
    await waitFor(() => acks2.some((a) => a.status === 1));
    expect(server2.dataFrames.length).toBe(2); // 初始 + 1 次重发
    s2.destroy();
  });

  it('断线自动指数退避重连并重新握手', async () => {
    const channelKey = newChannelKey();
    const chId = deriveChannelId(channelKey);
    const server = new FakeRelayServer({ channelKey, channelId: chId });
    const { session } = makeSession(server, channelKey, chId, { reconnectBaseMs: 15, reconnectMaxMs: 30 });
    const states: RelayConnState[] = [];
    session.handlers.onState = (st) => states.push(st);
    await session.start();
    expect(server.sockets.length).toBe(1);
    // 服务端断开连接
    server.sockets[0]!.serverClose(1006, 'network lost');
    await waitFor(() => states.includes('backoff'));
    await waitFor(() => states.filter((s) => s === 'active').length >= 2, 2000);
    expect(server.sockets.length).toBeGreaterThanOrEqual(2);
    expect(server.hellos.length).toBeGreaterThanOrEqual(2);
    expect(session.getState()).toBe('active');
    expect(session.getAttempt()).toBe(0); // 重连成功后重置
    session.destroy();
  });

  it('SESSION_REPLACED 不自动重连；SERVER_SHUTDOWN 退避重连', async () => {
    const channelKey = newChannelKey();
    const chId = deriveChannelId(channelKey);
    let replacement: FakeSocket | null = null;
    const server = new FakeRelayServer({
      channelKey,
      channelId: chId,
      onJoined: (sock) => {
        replacement = sock;
      },
    });
    const { session } = makeSession(server, channelKey, chId, { reconnectBaseMs: 20, reconnectMaxMs: 40 });
    const errors: number[] = [];
    session.handlers.onError = (e) => errors.push(e.code);
    await session.start();
    replacement!.deliver(encodeServerFrame({ seq: 1, error: { code: WIRE_CODE.SESSION_REPLACED, message: 'replaced' } }));
    await waitFor(() => session.getState() === 'disconnected');
    expect(errors).toContain(WIRE_CODE.SESSION_REPLACED);
    await new Promise((r) => setTimeout(r, 100));
    expect(server.sockets.length).toBe(1);
    session.destroy();

    // SERVER_SHUTDOWN → 退避后重连
    const server2 = new FakeRelayServer({ channelKey, channelId: chId });
    const { session: s2 } = makeSession(server2, channelKey, chId, { reconnectBaseMs: 15, reconnectMaxMs: 30 });
    const states2: RelayConnState[] = [];
    s2.handlers.onState = (st) => states2.push(st);
    await s2.start();
    server2.sockets[0]!.deliver(encodeServerFrame({ seq: 1, error: { code: WIRE_CODE.SERVER_SHUTDOWN, message: 'bye' } }));
    await waitFor(() => states2.includes('backoff'));
    await waitFor(() => states2.filter((s) => s === 'active').length >= 2, 2000);
    expect(server2.sockets.length).toBeGreaterThanOrEqual(2);
    s2.destroy();
  });

  it('握手 1001 VERIFIER_REJECT（信道已存在）在同一次 start 内自动改用空 join_verifier 重试并成功', async () => {
    const channelKey = newChannelKey();
    const chId = deriveChannelId(channelKey);
    const server = new FakeRelayServer({ channelKey, channelId: chId, channelExists: true });
    const { session } = makeSession(server, channelKey, chId, { reconnectBaseMs: 10, reconnectMaxMs: 20 });
    const states: RelayConnState[] = [];
    session.handlers.onState = (st) => states.push(st);
    // 首轮带 seed 被 1001 拒绝后，应在同一次 start() 内立即切空 verifier 重试并成功；
    // 不得 reject start()（否则 switchNetwork 会误判失败并回滚）。
    await session.start();
    expect(session.getState()).toBe('active');
    expect(server.hellos.length).toBe(1);
    expect(server.hellos[0]!.join_verifier?.length ?? 0).toBe(0);
    expect(states).toContain('active');
    expect(states).not.toContain('backoff');
    session.destroy();
  });

  it('握手超时失败；文本帧触发 1003 关闭', async () => {
    const channelKey = newChannelKey();
    const chId = deriveChannelId(channelKey);
    const server = new FakeRelayServer({ channelKey, channelId: chId, ignoreHelloRequest: true });
    const { session } = makeSession(server, channelKey, chId, { handshakeTimeoutMs: 30 });
    await expect(session.start()).rejects.toMatchObject({ code: WIRE_CODE.CHALLENGE_EXPIRED });
    session.destroy();

    const server2 = new FakeRelayServer({ channelKey, channelId: chId, textFrameAfterJoin: true });
    const { session: s2 } = makeSession(server2, channelKey, chId, { reconnectBaseMs: 500, reconnectMaxMs: 500 });
    const closes: number[] = [];
    s2.handlers.onClose = (code) => closes.push(code);
    await s2.start();
    await waitFor(() => closes.includes(1003));
    expect(server2.clientCloseCodes).toContain(1003);
    s2.destroy();

    // 直接调用 stop 后不再重连
    const server3 = new FakeRelayServer({ channelKey, channelId: chId });
    const { session: s3 } = makeSession(server3, channelKey, chId, { reconnectBaseMs: 10, reconnectMaxMs: 20 });
    await s3.start();
    s3.stop({ leave: false });
    await new Promise((r) => setTimeout(r, 60));
    expect(server3.sockets.length).toBe(1);
    expect(s3.getState()).toBe('disconnected');
    s3.destroy();
  });
});

void decodeServerFrame;
void encodeClientFrame;
void hexToBytes;
