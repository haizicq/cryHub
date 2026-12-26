import 'fake-indexeddb/auto';
import { afterEach, beforeAll, describe, expect, it, vi } from 'vitest';
import {
  createMockBridge,
  createRealBridge,
  MockBridge,
  type CryHubBridge,
  type Message,
} from '@/api';
import {
  initCrypto,
  randomBytes,
  bytesToHex,
  newChannelKey,
  channelId as deriveChannelId,
  keyId as deriveKeyId,
  memberId,
  verifierSeed,
  joinProof,
  verifyJoinProof,
  verifyHello,
  verifyData,
  newDataHeader,
  msgKey,
  dataAAD,
  open,
  seal,
  signData,
  ed25519KeyFromSeed,
  x25519Base,
  type Identity,
} from '@/core/crypto';
import { encryptChatText } from '@/core/crypto/rsa';
import { openChannelBundle } from '@/core/crypto/invite';
import { encodeTextBody } from '@/core/protocol/frames';
import { encodeServerFrame, decodeClientFrame, type ClientFrame, type DataFrame, type ServerFrame } from '@/core/protocol';
import type { SocketLike, SocketFactory } from '@/core/net';

beforeAll(async () => {
  await initCrypto();
});

afterEach(() => {
  vi.useRealTimers();
});

const NET_INPUT = {
  id: '',
  name: '测试网络',
  host: '127.0.0.1',
  port: 18080,
  wsPort: 18081,
  channelId: '',
  insecure: true,
  serverName: '',
  tlsCaFile: '',
};

const LOW_ARGON = { memoryKiB: 512, time: 1, threads: 1 };

function uniquePrefix(tag: string): string {
  return `ep-${tag}-${bytesToHex(randomBytes(6))}`;
}

async function setupMock(now: () => number): Promise<{ bridge: MockBridge; channelId: string; peerId: string }> {
  const bridge = createMockBridge({ now, autoAckMs: 0, autoTransferMs: 0 }) as MockBridge;
  await bridge.vault.createWithOptions('pw', 'hint', { nickname: '我', chatDir: '', filesDir: '' });
  const net = await bridge.relay.upsertNetwork(NET_INPUT);
  const ch = await bridge.channels.create('焚后即忘群', net.id);
  const peer = (await bridge.channels.members(ch.id)).find((m) => !m.isSelf)!;
  return { bridge, channelId: ch.id, peerId: peer.id };
}

describe('阅后即焚 × MockBridge（TTL 边界 / 到期销毁 / 事件 / 搜索）', () => {
  it('sendEphemeral：校验、倒计时、到期清除正文并保留销毁标记', async () => {
    vi.useFakeTimers();
    let now = 1_700_000_000_000;
    const { bridge, channelId, peerId } = await setupMock(() => now);
    const burned: Array<{ channelId: string; messageId: string; peerId: string | null }> = [];
    bridge.events.on('message:burned', (p) => burned.push(p));

    // TTL 非法 → INTERNAL；其余校验与 send 一致
    for (const bad of [0, 31, 255, -1, 1.5, Number.NaN]) {
      await expect(bridge.messages.sendEphemeral(channelId, 'x', null, bad)).rejects.toMatchObject({ code: 'INTERNAL' });
    }
    await expect(bridge.messages.sendEphemeral(channelId, '   ', null, 5)).rejects.toMatchObject({ code: 'EMPTY_BODY' });
    await expect(bridge.messages.sendEphemeral(channelId, 'a'.repeat(64 * 1024 + 1), null, 5)).rejects.toMatchObject({
      code: 'FRAME_TOO_LARGE',
    });
    // 普通 send 不产生 TTL 元数据
    const normal = await bridge.messages.send(channelId, '普通消息', null);
    expect(normal.ttlSec ?? 0).toBe(0);
    expect(normal.burnState ?? 'none').toBe('none');
    expect(normal.burnAt ?? null).toBeNull();

    // 群聊 3 秒焚毁（推进时钟使它是最后一条消息）
    now += 5;
    const msg = await bridge.messages.sendEphemeral(channelId, '机密群消息', null, 3);
    expect(msg.ttlSec).toBe(3);
    expect(msg.burnState).toBe('counting');
    expect(msg.burnAt).toBe(now + 3000);
    expect(msg.text).toBe('机密群消息');
    expect((await bridge.messages.search('机密', 10)).length).toBe(1);

    // 到点前 1ms 仍可见
    now += 2999;
    await vi.advanceTimersByTimeAsync(2999);
    let hist = await bridge.messages.history(channelId, null, 20);
    expect(hist.items.find((m) => m.id === msg.id)?.text).toBe('机密群消息');
    expect(burned.length).toBe(0);

    // 到期销毁
    now += 1;
    await vi.advanceTimersByTimeAsync(1);
    await vi.advanceTimersByTimeAsync(0);
    expect(burned).toEqual([{ channelId, messageId: msg.id, peerId: null }]);
    hist = await bridge.messages.history(channelId, null, 20);
    const burnedItem = hist.items.find((m) => m.id === msg.id)!;
    expect(burnedItem.text).toBeNull();
    expect(burnedItem.burnState).toBe('burned');
    expect(burnedItem.burnAt).toBeNull();
    expect(burnedItem.ttlSec).toBe(3);
    expect((await bridge.messages.search('机密', 10)).length).toBe(0);
    expect((await bridge.messages.search('普通', 10)).length).toBe(1);
    const ch = (await bridge.channels.list()).find((c) => c.id === channelId)!;
    expect(ch.lastMessage?.text).toBeNull();
    const snap = bridge.snapshot();
    expect(snap.messages.find((m) => m.id === msg.id)?.text).toBeNull();
    expect(snap.messages.find((m) => m.id === msg.id)?.burnState).toBe('burned');

    // 单聊 1 秒焚毁（事件携带 peerId）
    now += 10_000;
    const dm = await bridge.messages.sendDirectEphemeral(channelId, peerId, '机密单聊', null, 1);
    expect(dm.kind).toBe(12);
    expect(dm.burnState).toBe('counting');
    expect(dm.burnAt).toBe(now + 1000);
    now += 1000;
    await vi.advanceTimersByTimeAsync(1000);
    expect(burned[1]).toEqual({ channelId, messageId: dm.id, peerId });
    const dmHist = await bridge.messages.dmHistory(channelId, peerId, null, 20);
    expect(dmHist.items.find((m) => m.id === dm.id)?.text).toBeNull();
    expect(dmHist.items.find((m) => m.id === dm.id)?.burnState).toBe('burned');
    expect((await bridge.messages.searchInConversation(channelId, peerId, '机密单聊', 10)).length).toBe(0);

    // 单聊 TTL 非法/空文本校验
    await expect(bridge.messages.sendDirectEphemeral(channelId, peerId, 'x', null, 0)).rejects.toMatchObject({
      code: 'INTERNAL',
    });
    await expect(bridge.messages.sendDirectEphemeral(channelId, peerId, '', null, 5)).rejects.toMatchObject({
      code: 'EMPTY_BODY',
    });
  });
});

describe('阅后即焚 × RealBridge（持久化 / 定时器 / 锁定重启恢复 / 入站 TTL）', () => {
  it('发送方锚点=localTs，到期清除正文/outbox，不可搜索，刷新预览', async () => {
    const now = 1_700_000_000_000;
    const bridge = createRealBridge({
      dbPrefix: uniquePrefix('send'),
      autoConnect: false,
      argon: LOW_ARGON,
      now: () => now,
    });
    await bridge.vault.createWithOptions('pw', 'hint', { nickname: '我', chatDir: '', filesDir: '' });
    const net = await bridge.relay.upsertNetwork(NET_INPUT);
    const ch = await bridge.channels.create('真实焚毁群', net.id);

    const burned: Array<{ channelId: string; messageId: string; peerId: string | null }> = [];
    bridge.events.on('message:burned', (p) => burned.push(p));

    for (const bad of [0, 31, 1.5]) {
      await expect(bridge.messages.sendEphemeral(ch.id, 'x', null, bad)).rejects.toMatchObject({ code: 'INTERNAL' });
    }
    await expect(bridge.messages.sendEphemeral(ch.id, '', null, 5)).rejects.toMatchObject({ code: 'EMPTY_BODY' });

    const msg = await bridge.messages.sendEphemeral(ch.id, '真实机密内容', null, 1);
    expect(msg.ttlSec).toBe(1);
    expect(msg.burnState).toBe('counting');
    expect(msg.burnAt).toBe(now + 1000);
    expect(msg.text).toBe('真实机密内容');
    expect((await bridge.messages.search('真实机密', 10)).length).toBe(1);

    // 到点前仍可见
    await new Promise((r) => setTimeout(r, 80));
    let hist = await bridge.messages.history(ch.id, null, 20);
    expect(hist.items.find((m) => m.id === msg.id)?.text).toBe('真实机密内容');

    // 到期销毁（真实定时器，最长等待 4s）
    let item = hist.items.find((m) => m.id === msg.id);
    const deadline = Date.now() + 4000;
    while (item?.burnState !== 'burned' && Date.now() < deadline) {
      await new Promise((r) => setTimeout(r, 30));
      hist = await bridge.messages.history(ch.id, null, 20);
      item = hist.items.find((m) => m.id === msg.id);
    }
    expect(item?.burnState).toBe('burned');
    await waitFor(() => burned.some((b) => b.messageId === msg.id && b.channelId === ch.id && b.peerId === null));
    expect(burned.some((b) => b.messageId === msg.id && b.channelId === ch.id && b.peerId === null)).toBe(true);
    expect(item?.text).toBeNull();
    expect(item?.burnAt).toBeNull();
    expect((await bridge.messages.search('真实机密', 10)).length).toBe(0);
    expect((await bridge.channels.list()).find((c) => c.id === ch.id)?.lastMessage?.text).toBeNull();
    await bridge.vault.lock();
  });

  it('锁定后跨过 burnAt 再解锁：立即按 tombstone 销毁，不残留正文', async () => {
    let now = 1_700_000_000_000;
    const bridge = createRealBridge({
      dbPrefix: uniquePrefix('resume'),
      autoConnect: false,
      argon: LOW_ARGON,
      now: () => now,
    });
    await bridge.vault.createWithOptions('pw', 'hint', { nickname: '我', chatDir: '', filesDir: '' });
    const net = await bridge.relay.upsertNetwork(NET_INPUT);
    const ch = await bridge.channels.create('重启恢复群', net.id);
    const msg = await bridge.messages.sendEphemeral(ch.id, '重启前机密', null, 30);
    expect(msg.burnAt).toBe(now + 30_000);

    await bridge.vault.lock();
    now += 31_000;
    const burned: string[] = [];
    bridge.events.on('message:burned', (p) => burned.push(p.messageId));
    await bridge.vault.unlock('pw');
    expect(burned).toContain(msg.id);
    const hist = await bridge.messages.history(ch.id, null, 20);
    const item = hist.items.find((m) => m.id === msg.id)!;
    expect(item.text).toBeNull();
    expect(item.burnState).toBe('burned');
    expect(item.burnAt).toBeNull();
    expect((await bridge.messages.search('重启前机密', 10)).length).toBe(0);
    await bridge.vault.lock();
    await expect(bridge.messages.search('重启前机密', 10)).resolves.toEqual([]);
  });

  it('入站 TTL：接收方锚点=本地接收时间，ttl=0 钳制为 1 并到期销毁', async () => {
    const relay = new SimpleRelay();
    const bridge2 = createRealBridge({
      dbPrefix: uniquePrefix('recv2'),
      autoConnect: false,
      argon: LOW_ARGON,
      socketFactory: relay.factory,
    });
    await bridge2.vault.createWithOptions('pw', 'hint', { nickname: '手机端', chatDir: '', filesDir: '' });
    const net = await bridge2.relay.upsertNetwork(NET_INPUT);
    const ch = await bridge2.channels.create('入站焚毁群', net.id);
    const inv = await bridge2.channels.exportInvite(ch.id);
    const bundle = openChannelBundle(inv.link);
    relay.channelKey = bundle.channel.channelKey;
    relay.channelId = ch.id;
    const keyIdNum = deriveKeyId(bundle.channel.channelKey);

    const newMsgs: Message[] = [];
    const burned: Array<{ messageId: string; peerId: string | null }> = [];
    bridge2.events.on('message:new', (m) => newMsgs.push(m));
    bridge2.events.on('message:burned', (p) => burned.push({ messageId: p.messageId, peerId: p.peerId }));

    await bridge2.relay.reconnect();
    await relay.waitJoined();
    await waitFor(() => relay.sockets.length >= 1);

    // 对端发送 TTL=0（接收端应钳制为 1 秒）的群聊焚毁消息
    const peerMsgId = randomBytes(16);
    const inner = encodeTextBody('入站即焚', null, 1);
    inner[inner.length - 2] = 0; // 非法 TTL 0 → 接收端钳制为 1
    const wireBody = encryptChatText(bundle.chatKeys.privateKey, inner);
    const ts = Date.now();
    const hdr = newDataHeader(ch.id, relay.peerMember, peerMsgId, keyIdNum, 1, ts);
    const ct = seal(msgKey(bundle.channel.channelKey, keyIdNum), wireBody, dataAAD(hdr));
    const sig = signData(relay.peerEd.privateKey, hdr, ct);
    relay.send(relay.sockets[0]!, {
      seq: 100,
      data: {
        channel_id: ch.id,
        sender_id: relay.peerMember,
        msg_id: peerMsgId,
        key_id: keyIdNum,
        kind: 1,
        ts,
        ciphertext: ct,
        sig,
      },
    });

    await waitFor(() => newMsgs.length >= 1);
    const received = newMsgs[0]!;
    expect(received.text).toBe('入站即焚');
    expect(received.ttlSec).toBe(1);
    expect(received.burnState).toBe('counting');
    // 锚点=本地接收时间（localTs），burnAt = localTs + 1000
    expect(received.localTs).toBeTruthy();
    expect(received.burnAt).toBe(received.localTs! + 1000);

    await waitFor(() => burned.some((b) => b.messageId === received.id), 4000);
    const hist = await bridge2.messages.history(ch.id, null, 20);
    const item = hist.items.find((m) => m.id === received.id)!;
    expect(item.text).toBeNull();
    expect(item.burnState).toBe('burned');
    expect(item.burnAt).toBeNull();
    expect((await bridge2.messages.search('入站即焚', 10)).length).toBe(0);
    expect((await bridge2.channels.list()).find((c) => c.id === ch.id)?.lastMessage?.text).toBeNull();
    await bridge2.vault.lock();
  }, 15000);
});

/* ------------------------------------------------------------------ */
/* 最小中继（复用 real-bridge-net.test.ts 思路）                        */
/* ------------------------------------------------------------------ */

class SimpleRelay {
  sockets: SimpleSocket[] = [];
  channelKey: Uint8Array | null = null;
  channelId = '';
  hellos: Array<NonNullable<ClientFrame['hello']>> = [];
  hellosResolved: Array<() => void> = [];
  dataFrames: DataFrame[] = [];
  peerEd = ed25519KeyFromSeed(new Uint8Array(32).fill(0x41));
  peerXPriv = new Uint8Array(32).fill(0x42);
  peerMember = memberId(this.peerEd.publicKey);
  private nonces = new Map<SimpleSocket, Uint8Array>();

  factory: SocketFactory = (url) => {
    const s = new SimpleSocket(this, url);
    this.sockets.push(s);
    return s;
  };

  send(sock: SimpleSocket, frame: ServerFrame): void {
    sock.push(encodeServerFrame(frame));
  }

  onBytes(sock: SimpleSocket, bytes: Uint8Array): void {
    const frame = decodeClientFrame(bytes);
    if (frame.hello_request) {
      const nonce = randomBytes(32);
      this.nonces.set(sock, nonce);
      this.send(sock, { seq: 1, challenge: { nonce, expires_at: Math.floor(Date.now() / 1000) + 60 } });
      return;
    }
    if (frame.hello) {
      const h = frame.hello;
      const nonce = this.nonces.get(sock)!;
      if (!verifyJoinProof(verifierSeed(this.channelKey!), this.channelId, h.member_id!, nonce, h.proof!)) return;
      if (
        !verifyHello(
          h.ed25519_pub!,
          frame.seq!,
          this.channelId,
          h.member_id!,
          h.device_id!,
          h.ed25519_pub!,
          h.x25519_pub!,
          nonce,
          h.ts!,
          h.sig!,
        )
      ) {
        return;
      }
      this.hellos.push(h);
      this.send(sock, {
        seq: 2,
        joined: {
          channel_id: this.channelId,
          self_member_id: h.member_id!,
          roster: [
            { member_id: h.member_id!, ed25519_pub: h.ed25519_pub!, x25519_pub: h.x25519_pub!, status: 1, joined_at: Date.now(), terminal_type: 'mobile' },
            { member_id: this.peerMember, ed25519_pub: this.peerEd.publicKey, x25519_pub: x25519Base(this.peerXPriv), status: 1, joined_at: 1700000000000, terminal_type: 'desktop' },
          ],
          channel_created: false,
          server_time: Date.now(),
          max_frame_bytes: 320 * 1024,
          capabilities: 0,
        },
      });
      for (const fn of this.hellosResolved.splice(0)) fn();
      return;
    }
    if (frame.roster_request) {
      const h = this.hellos[this.hellos.length - 1]!;
      this.send(sock, {
        seq: 0,
        roster: {
          roster: [
            { member_id: h.member_id!, ed25519_pub: h.ed25519_pub!, x25519_pub: h.x25519_pub!, status: 1, joined_at: Date.now(), terminal_type: 'mobile' },
            { member_id: this.peerMember, ed25519_pub: this.peerEd.publicKey, x25519_pub: x25519Base(this.peerXPriv), status: 1, joined_at: 1700000000000, terminal_type: 'desktop' },
          ],
          server_time: Date.now(),
        },
      });
      return;
    }
    if (frame.ping) {
      this.send(sock, { seq: 0, pong: { ts: frame.ping.ts } });
      return;
    }
    if (frame.data) {
      this.dataFrames.push(frame.data);
      this.send(sock, { seq: 0, ack: { msg_id: frame.data.msg_id!, status: 0, detail: '' } });
    }
  }

  waitJoined(): Promise<NonNullable<ClientFrame['hello']>> {
    return new Promise((resolve) => {
      if (this.hellos.length > 0) return resolve(this.hellos[0]!);
      this.hellosResolved.push(() => resolve(this.hellos[0]!));
    });
  }
}

class SimpleSocket implements SocketLike {
  binaryType = '';
  readyState = 1;
  onopen: ((ev: unknown) => void) | null = null;
  onmessage: ((ev: { data: unknown }) => void) | null = null;
  onclose: ((ev: { code: number; reason: string }) => void) | null = null;
  onerror: ((ev: unknown) => void) | null = null;
  closed = false;
  constructor(private readonly relay: SimpleRelay, readonly url: string) {
    queueMicrotask(() => {
      if (!this.closed) this.onopen?.({});
    });
  }
  send(data: ArrayBuffer | Uint8Array): void {
    const bytes = data instanceof Uint8Array ? new Uint8Array(data) : new Uint8Array(data);
    queueMicrotask(() => this.relay.onBytes(this, bytes));
  }
  close(code = 1000, reason = ''): void {
    if (this.closed) return;
    this.closed = true;
    this.readyState = 3;
    queueMicrotask(() => this.onclose?.({ code, reason }));
  }
  push(bytes: Uint8Array): void {
    if (this.closed) return;
    const buf = bytes.buffer.slice(bytes.byteOffset, bytes.byteOffset + bytes.byteLength);
    queueMicrotask(() => {
      if (!this.closed) this.onmessage?.({ data: buf });
    });
  }
}

async function waitFor(predicate: () => boolean, timeoutMs = 3000): Promise<void> {
  const start = Date.now();
  while (!predicate()) {
    if (Date.now() - start > timeoutMs) throw new Error('waitFor timeout');
    await new Promise((r) => setTimeout(r, 5));
  }
}
