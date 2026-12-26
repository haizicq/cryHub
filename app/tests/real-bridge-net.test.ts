import 'fake-indexeddb/auto';
import { describe, expect, it, beforeAll } from 'vitest';
import { createRealBridge } from '@/api';
import {
  initCrypto,
  randomBytes,
  bytesToHex,
  hexToBytes,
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
  dmKey,
  dataAAD,
  open,
  seal,
  signData,
  ed25519KeyFromSeed,
  x25519Base,
} from '@/core/crypto';
import { encryptChatText } from '@/core/crypto/rsa';
import { openChannelBundle } from '@/core/crypto/invite';
import { encodeTextBody } from '@/core/protocol/frames';
import { encodeServerFrame, decodeClientFrame, type ClientFrame, type DataFrame, type ServerFrame } from '@/core/protocol';
import type { SocketLike, SocketFactory } from '@/core/net';

beforeAll(async () => {
  await initCrypto();
});

/** 最小中继：完成握手 / Ack / Ping / Roster / Leave，并可向指定客户端推送 Data。 */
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
      expect(h.channel_id).toBe(this.channelId);
      expect(verifyJoinProof(verifierSeed(this.channelKey!), this.channelId, h.member_id!, nonce, h.proof!)).toBe(true);
      expect(
        verifyHello(h.ed25519_pub!, frame.seq!, this.channelId, h.member_id!, h.device_id!, h.ed25519_pub!, h.x25519_pub!, nonce, h.ts!, h.sig!),
      ).toBe(true);
      expect(h.terminal_type).toBe('mobile');
      this.hellos.push(h);
      const roster = [
        { member_id: h.member_id!, ed25519_pub: h.ed25519_pub!, x25519_pub: h.x25519_pub!, status: 1, joined_at: Date.now(), terminal_type: 'mobile' },
        { member_id: this.peerMember, ed25519_pub: this.peerEd.publicKey, x25519_pub: x25519Base(this.peerXPriv), status: 1, joined_at: 1700000000000, terminal_type: 'desktop' },
      ];
      this.send(sock, {
        seq: 2,
        joined: {
          channel_id: this.channelId,
          self_member_id: h.member_id!,
          roster,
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
      return;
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

describe('RealBridge × WS 中继会话（真实协议栈端到端）', () => {
  it('建连握手 → 群聊发送/接收 → 单聊发送/接收 → 已读回执', async () => {
    const relay = new SimpleRelay();
    const prefix = `rbn-${bytesToHex(randomBytes(6))}`;
    const bridge = createRealBridge({
      dbPrefix: prefix,
      autoConnect: false,
      argon: { memoryKiB: 512, time: 1, threads: 1 },
      socketFactory: relay.factory,
    });
    await bridge.vault.createWithOptions('pw-net', '提示', { nickname: '手机端', chatDir: '', filesDir: '' });
    await bridge.relay.upsertNetwork({
      id: 'net-ws',
      name: '测试中继',
      host: '127.0.0.1',
      port: 18080,
      wsPort: 18081,
      channelId: '',
      insecure: true,
      serverName: '',
      tlsCaFile: '',
    });
    const ch = await bridge.channels.create('联调群', 'net-ws');
    // 从导出的邀请中获得信道密钥与聊天 RSA 密钥（测试侧模拟同信道对端）
    const inv = await bridge.channels.exportInvite(ch.id);
    const bundle = openChannelBundle(inv.link);
    relay.channelKey = bundle.channel.channelKey;
    relay.channelId = ch.id;
    const keyIdNum = deriveKeyId(bundle.channel.channelKey);
    expect(keyIdNum).toBe(parseInt(ch.keyId, 16));

    // 触发连接（autoConnect=false，由 reconnect 主动建连）
    await bridge.relay.reconnect();
    await relay.waitJoined();
    await waitFor(() => relay.sockets.length === 1);
    const hello = relay.hellos[0]!;
    const selfMember = hello.member_id!;
    const selfXPub = hello.x25519_pub!;
    const st = await bridge.relay.status();
    expect(st.state).toBe('active');
    expect(st.channelId).toBe(ch.id);
    // 成员表应有自己 + 对端（均在线）
    const members = await bridge.channels.members(ch.id);
    expect(members.length).toBe(2);
    expect(members.every((m) => m.status === 'online')).toBe(true);
    expect(members.some((m) => m.id === bytesToHex(relay.peerMember))).toBe(true);

    // 订阅入站事件
    const newMessages: string[] = [];
    const stateEvents: Array<{ id: string; state: string }> = [];
    bridge.events.on('message:new', (m) => newMessages.push(`${m.senderId}:${m.text}`));
    bridge.events.on('message:state', (e) => stateEvents.push({ id: e.messageId, state: e.state }));

    // ---- 发送群聊文本 ----
    const sent = await bridge.messages.send(ch.id, '你好，来自手机端', null);
    expect(sent.state).toBe('sending');
    expect(sent.mine).toBe(true);
    expect(sent.senderName).toBe('手机端');
    await waitFor(() => relay.dataFrames.length >= 1);
    const dataFrame = relay.dataFrames[0]!;
    expect(dataFrame.channel_id).toBe(ch.id);
    expect(dataFrame.kind).toBe(1);
    expect(bytesToHex(dataFrame.sender_id!)).toBe(bytesToHex(selfMember));
    // 校验签名并解外层，再确认内层为 CRYR1 信封
    const hdr = newDataHeader(ch.id, dataFrame.sender_id!, dataFrame.msg_id!, dataFrame.key_id!, dataFrame.kind!, dataFrame.ts!, dataFrame.target_id ?? new Uint8Array());
    expect(verifyData(hello.ed25519_pub!, hdr, dataFrame.ciphertext!, dataFrame.sig!)).toBe(true);
    const innerEnvelope = open(msgKey(bundle.channel.channelKey, keyIdNum), dataFrame.ciphertext!, dataAAD(hdr));
    expect(new TextDecoder().decode(innerEnvelope.subarray(0, 5))).toBe('CRYR1');
    // Ack 后本地消息状态变为 sent
    await waitFor(() => stateEvents.some((e) => e.id === sent.id && e.state === 'sent'));
    const history = await bridge.messages.history(ch.id, null, 20);
    expect(history.items.length).toBe(1);
    expect(history.items[0]?.state).toBe('sent');
    expect(history.items[0]?.text).toBe('你好，来自手机端');

    // ---- 接收对端群聊文本 ----
    const peerEdPriv = relay.peerEd.privateKey;
    const peerMsgId = randomBytes(16);
    const peerPlainBody = encodeTextBody('来自桌面端', null);
    const peerWireBody = encryptChatText(bundle.chatKeys.privateKey, peerPlainBody);
    const peerTs = Date.now() + 1000;
    const peerHdr = newDataHeader(ch.id, relay.peerMember, peerMsgId, keyIdNum, 1, peerTs);
    const peerCt = seal(msgKey(bundle.channel.channelKey, keyIdNum), peerWireBody, dataAAD(peerHdr));
    const peerSig = signData(peerEdPriv, peerHdr, peerCt);
    relay.send(relay.sockets[0]!, {
      seq: 10,
      data: {
        channel_id: ch.id,
        sender_id: relay.peerMember,
        msg_id: peerMsgId,
        key_id: keyIdNum,
        kind: 1,
        ts: peerTs,
        ciphertext: peerCt,
        sig: peerSig,
      },
    });
    await waitFor(() => newMessages.some((m) => m.endsWith(':来自桌面端')));
    const hist2 = await bridge.messages.history(ch.id, null, 20);
    expect(hist2.items.map((m) => m.text)).toEqual(['你好，来自手机端', '来自桌面端']);
    expect(hist2.items[1]?.mine).toBe(false);
    const peerIdHex = bytesToHex(relay.peerMember);

    // ---- 发送单聊（kind=12，target_id=peer）----
    const dmSent = await bridge.messages.sendDirect(ch.id, peerIdHex, '单聊你好', null);
    expect(dmSent.kind).toBe(12);
    expect(dmSent.targetId).toBe(peerIdHex);
    await waitFor(() => relay.dataFrames.length >= 2);
    const dmFrame = relay.dataFrames[1]!;
    expect(dmFrame.kind).toBe(12);
    expect(bytesToHex(dmFrame.target_id!)).toBe(peerIdHex);
    const dmHdr = newDataHeader(ch.id, dmFrame.sender_id!, dmFrame.msg_id!, dmFrame.key_id!, dmFrame.kind!, dmFrame.ts!, dmFrame.target_id!);
    expect(verifyData(hello.ed25519_pub!, dmHdr, dmFrame.ciphertext!, dmFrame.sig!)).toBe(true);
    // 用 DMKey 解外层（peer 视角：peer 私钥 + 手机端 X25519 公钥）
    const dmKeyPeer = dmKey(relay.peerXPriv, selfXPub, bundle.channel.channelKey, ch.id, keyIdNum, selfMember, relay.peerMember);
    const dmInner = open(dmKeyPeer, dmFrame.ciphertext!, dataAAD(dmHdr));
    expect(new TextDecoder().decode(dmInner.subarray(0, 5))).toBe('CRYR1');

    // ---- 接收入站单聊（对端 → 手机端）----
    const incomingDmId = randomBytes(16);
    const incomingDmTs = Date.now() + 2000;
    const incomingInner = encryptChatText(bundle.chatKeys.privateKey, encodeTextBody('桌面端单聊', null));
    const incomingDmKey = dmKey(relay.peerXPriv, selfXPub, bundle.channel.channelKey, ch.id, keyIdNum, relay.peerMember, selfMember);
    const incomingDmHdr = newDataHeader(ch.id, relay.peerMember, incomingDmId, keyIdNum, 12, incomingDmTs, selfMember);
    const incomingDmCt = seal(incomingDmKey, incomingInner, dataAAD(incomingDmHdr));
    const incomingDmSig = signData(peerEdPriv, incomingDmHdr, incomingDmCt);
    relay.send(relay.sockets[0]!, {
      seq: 11,
      data: {
        channel_id: ch.id,
        sender_id: relay.peerMember,
        msg_id: incomingDmId,
        key_id: keyIdNum,
        kind: 12,
        ts: incomingDmTs,
        ciphertext: incomingDmCt,
        sig: incomingDmSig,
        target_id: selfMember,
      },
    });
    await waitFor(() => newMessages.some((m) => m.endsWith(':桌面端单聊')));
    const dmHist = await bridge.messages.dmHistory(ch.id, peerIdHex, null, 20);
    expect(dmHist.items.map((m) => m.text)).toEqual(['单聊你好', '桌面端单聊']);
    expect(dmHist.items[1]?.mine).toBe(false);
    expect(dmHist.items[1]?.senderId).toBe(peerIdHex);

    // ---- 已读回执：手机端 markRead 入站单聊 → 服务器收到 kind=8 定向帧 ----
    await bridge.messages.markRead(ch.id, dmHist.items[1]!.id);
    await waitFor(() => relay.dataFrames.some((d) => d.kind === 8));
    const readFrame = relay.dataFrames.find((d) => d.kind === 8)!;
    expect(bytesToHex(readFrame.target_id!)).toBe(peerIdHex);

    // ---- 草稿以外的安全边界：非白名单预览/不存在信道 ----
    await expect(bridge.messages.send('IIIIIIIIIIIIIIII', 'x', null)).rejects.toMatchObject({ code: 'CHANNEL_INVALID' });

    await bridge.vault.lock();
    await new Promise((r) => setTimeout(r, 20));
  });
});
