import { describe, expect, it, beforeAll } from 'vitest';
import golden from './fixtures/golden.json';
import {
  initCrypto,
  bytesToHex,
  concatBytes,
  hexToBytes,
  utf8,
  MAX_FRAME_BYTES,
  KindDirectText,
  KindFileCtrl,
  KindFileChunk,
  KindFileOffer,
  KindFileEnd,
  KindText,
  CtrlAccept,
  DEKModeChannelRSA,
  DEKModeChannelFileKey,
} from '@/core/crypto';
import {
  encodeClientFrame,
  decodeClientFrame,
  encodeServerFrame,
  decodeServerFrame,
  WireError,
  WIRE_CODE,
  validateTarget,
  encodeTextBody,
  decodeTextBody,
  marshalOffer,
  parseOffer,
  validateOffer,
  marshalChunk,
  parseChunk,
  marshalEnd,
  parseFileId,
  marshalCtrl,
  parseCtrl,
  marshalReceipt,
  parseReceipt,
  packEnvelope,
  packEnvelopeDirect,
  unpackEnvelope,
  type ClientFrame,
  type ServerFrame,
} from '@/core/protocol';

beforeAll(async () => {
  await initCrypto();
});

describe('protobuf 帧编解码（与 Go wire.Marshal* 字节一致）', () => {
  it('ClientFrame HelloRequest golden', () => {
    const frame: ClientFrame = {
      seq: 3,
      hello_request: { channel_id: 'ABCDEFGH12345678', proto_version: 1, capabilities: 3 },
    };
    const bytes = encodeClientFrame(frame);
    expect(bytesToHex(bytes)).toBe(golden.wireClientHelloRequest);
    const decoded = decodeClientFrame(bytes);
    expect(decoded.seq).toBe(3);
    expect(decoded.hello_request).toEqual({ channel_id: 'ABCDEFGH12345678', proto_version: 1, capabilities: 3 });
    expect(decoded.data).toBeUndefined();
  });

  it('ClientFrame Data golden（含 target_id 与 bytes）', () => {
    const frame: ClientFrame = {
      seq: 9,
      data: {
        channel_id: 'ABCDEFGH12345678',
        sender_id: hexToBytes('0102030405060708'),
        msg_id: hexToBytes('101112131415161718191a1b1c1d1e1f'),
        key_id: 0x11223344,
        kind: 12,
        ts: 1700000000123,
        ciphertext: Uint8Array.from({ length: 20 }, (_, i) => (0xaa + i) & 0xff),
        sig: Uint8Array.from({ length: 64 }, (_, i) => (0x02 + i) & 0xff),
        target_id: hexToBytes('8a8b8c8d8e8f9091'),
      },
    };
    const bytes = encodeClientFrame(frame);
    expect(bytesToHex(bytes)).toBe(golden.wireClientData);
    const decoded = decodeClientFrame(bytes);
    expect(decoded.data?.ts).toBe(1700000000123);
    expect(typeof decoded.data?.ts).toBe('number');
    expect(decoded.data?.key_id).toBe(0x11223344);
    expect(decoded.data?.target_id).toEqual(hexToBytes('8a8b8c8d8e8f9091'));
    expect(decoded.data?.ciphertext).toEqual(Uint8Array.from({ length: 20 }, (_, i) => (0xaa + i) & 0xff));
  });

  it('ServerFrame Joined golden（roster / terminal_type / int64）', () => {
    const frame: ServerFrame = {
      seq: 4,
      joined: {
        channel_id: 'ABCDEFGH12345678',
        self_member_id: hexToBytes('05060708090a0b0c'),
        roster: [
          {
            member_id: hexToBytes('05060708090a0b0c'),
            ed25519_pub: Uint8Array.from({ length: 32 }, (_, i) => (0x33 + i) & 0xff),
            x25519_pub: Uint8Array.from({ length: 32 }, (_, i) => (0x44 + i) & 0xff),
            status: 1,
            joined_at: 1700000000000,
            terminal_type: 'mobile',
          },
        ],
        channel_created: true,
        server_time: 1700000000001,
        max_frame_bytes: 320 * 1024,
        capabilities: 0,
      },
    };
    const bytes = encodeServerFrame(frame);
    expect(bytesToHex(bytes)).toBe(golden.wireServerJoined);
    const decoded = decodeServerFrame(bytes);
    expect(decoded.joined?.channel_created).toBe(true);
    expect(decoded.joined?.max_frame_bytes).toBe(320 * 1024);
    expect(decoded.joined?.roster?.[0]?.terminal_type).toBe('mobile');
    expect(decoded.joined?.roster?.[0]?.joined_at).toBe(1700000000000);
  });

  it('Hello.terminal_type=14 与 RosterMember.terminal_type=6 字段保留', () => {
    const frame: ClientFrame = {
      seq: 2,
      hello: {
        channel_id: 'ABCDEFGH12345678',
        member_id: hexToBytes('0101010101010101'),
        device_id: new Uint8Array(16).fill(1),
        ed25519_pub: new Uint8Array(32).fill(2),
        x25519_pub: new Uint8Array(32).fill(3),
        join_verifier: new Uint8Array(32).fill(4),
        ts: 1700000000999,
        proto_version: 1,
        client_version: 'cryhub-mobile/0.1',
        capabilities: 9,
        nonce_echo: new Uint8Array(32).fill(5),
        proof: new Uint8Array(32).fill(6),
        sig: new Uint8Array(64).fill(7),
        terminal_type: 'mobile',
      },
    };
    const decoded = decodeClientFrame(encodeClientFrame(frame));
    expect(decoded.hello?.terminal_type).toBe('mobile');
    expect(decoded.hello?.client_version).toBe('cryhub-mobile/0.1');
    expect(decoded.hello?.capabilities).toBe(9);
  });

  it('空 body / 超大帧拒绝', () => {
    expect(() => encodeClientFrame({ seq: 1 })).toThrowError(WireError);
    try {
      encodeClientFrame({ seq: 1 });
    } catch (err) {
      expect((err as WireError).code).toBe(WIRE_CODE.EMPTY_BODY);
    }
    expect(() => decodeClientFrame(new Uint8Array(0))).toThrowError(WireError);
    const huge: ClientFrame = {
      seq: 1,
      data: {
        channel_id: 'ABCDEFGH12345678',
        sender_id: new Uint8Array(8),
        msg_id: new Uint8Array(16),
        key_id: 1,
        kind: KindText,
        ts: 1,
        ciphertext: new Uint8Array(MAX_FRAME_BYTES + 1024),
        sig: new Uint8Array(64),
      },
    };
    try {
      encodeClientFrame(huge);
      throw new Error('should fail');
    } catch (err) {
      expect(err).toBeInstanceOf(WireError);
      expect((err as WireError).code).toBe(WIRE_CODE.FRAME_TOO_LARGE);
    }
    // 解码同样校验长度上限
    try {
      decodeServerFrame(new Uint8Array(MAX_FRAME_BYTES + 1));
      throw new Error('should fail');
    } catch (err) {
      expect((err as WireError).code).toBe(WIRE_CODE.FRAME_TOO_LARGE);
    }
  });
});

describe('target_id 校验（wire.ValidateTarget）', () => {
  const sender = hexToBytes('0102030405060708');
  const target = hexToBytes('8a8b8c8d8e8f9091');
  it('单聊必填且不得等于 sender', () => {
    expect(() => validateTarget(KindDirectText, sender, new Uint8Array(0))).toThrow();
    expect(() => validateTarget(KindDirectText, sender, sender)).toThrow();
    expect(() => validateTarget(KindDirectText, sender, target)).not.toThrow();
    expect(() => validateTarget(KindDirectText, sender, new Uint8Array(7))).toThrow();
  });
  it('白名单 kind 才允许 target_id（5/6/8/9/12）', () => {
    expect(() => validateTarget(KindFileCtrl, sender, target)).not.toThrow();
    expect(() => validateTarget(KindText, sender, target)).toThrow();
    expect(() => validateTarget(KindFileChunk, sender, target)).toThrow();
    expect(() => validateTarget(KindText, sender, new Uint8Array(0))).not.toThrow();
  });
});

describe('业务载荷编解码', () => {
  it('TEXT 内层（含 NUL 引用）', () => {
    expect(new TextDecoder().decode(encodeTextBody('hello'))).toBe('hello');
    const reply = hexToBytes('a0a1a2a3a4a5a6a7a8a9aaabacadaeaf');
    const body = encodeTextBody('hello world', reply);
    const decoded = decodeTextBody(body);
    expect(decoded.text).toBe('hello world');
    expect(decoded.reply).toEqual(reply);
    expect(decoded.ttlSec).toBe(0);
    expect(decodeTextBody(utf8('legacy plain')).reply).toBeNull();
    expect(decodeTextBody(utf8('legacy plain')).ttlSec).toBe(0);
    expect(() => encodeTextBody('bad\u0000text')).toThrow();
  });

  it('TEXT 内层 v2（CHX1 阅后即焚后缀）：布局 / 往返 / 钳制 / 旧数据兼容', () => {
    const reply = hexToBytes('00112233445566778899aabbccddeeff');
    // 固定字节布局：text [+ 0x00 reply] + 0x00 'CHX1' 0x01 ttl 0x00
    const body = encodeTextBody('hi', reply, 7);
    expect(bytesToHex(body)).toBe(
      bytesToHex(utf8('hi')) +
        '00' +
        bytesToHex(reply) +
        '00' +
        bytesToHex(utf8('CHX1')) +
        '01' +
        '07' +
        '00',
    );
    const decoded = decodeTextBody(body);
    expect(decoded.text).toBe('hi');
    expect(decoded.reply).toEqual(reply);
    expect(decoded.ttlSec).toBe(7);

    // 无引用带 TTL
    const noReply = encodeTextBody('hello', null, 1);
    expect(bytesToHex(noReply)).toBe(bytesToHex(utf8('hello')) + '0043485831010100');
    expect(decodeTextBody(noReply)).toMatchObject({ text: 'hello', reply: null, ttlSec: 1 });

    // 无后缀旧数据保持兼容
    const legacy = encodeTextBody('legacy', reply);
    const legacyDecoded = decodeTextBody(legacy);
    expect(legacyDecoded.text).toBe('legacy');
    expect(legacyDecoded.reply).toEqual(reply);
    expect(legacyDecoded.ttlSec).toBe(0);

    // 边界：1 与 30 合法；0 / 31 / 非整数 / 负数拒绝
    expect(decodeTextBody(encodeTextBody('edge', null, 30)).ttlSec).toBe(30);
    expect(decodeTextBody(encodeTextBody('edge', null, 1)).ttlSec).toBe(1);
    for (const bad of [31, 255, -1, 1.5, Number.NaN]) {
      expect(() => encodeTextBody('x', null, bad)).toThrowError(WireError);
    }
    // ttl=0 等价于缺省（普通消息，不追加后缀）
    expect(decodeTextBody(encodeTextBody('plain', null, 0))).toMatchObject({ text: 'plain', ttlSec: 0 });

    // 接收端钳制：ttl=0 → 1，ttl>30 → 30；未知 flags 位忽略
    const craft = (ttlByte: number, flags = 0): Uint8Array =>
      concatBytes(utf8('msg'), new Uint8Array([0, 0x43, 0x48, 0x58, 0x31, 0x01, ttlByte, flags]));
    expect(decodeTextBody(craft(0)).ttlSec).toBe(1);
    expect(decodeTextBody(craft(0)).text).toBe('msg');
    expect(decodeTextBody(craft(31)).ttlSec).toBe(30);
    expect(decodeTextBody(craft(255)).ttlSec).toBe(30);
    expect(decodeTextBody(craft(5, 0xff))).toMatchObject({ text: 'msg', ttlSec: 5 });

    // 长度边界：带 TTL 时 UTF-8 长度 + 8 不得超过 MAX_MESSAGE_BYTES
    const fit = 'a'.repeat(MAX_FRAME_BYTES > 0 ? 64 * 1024 - 8 : 0);
    expect(() => encodeTextBody(fit, null, 5)).not.toThrow();
    expect(decodeTextBody(encodeTextBody(fit, null, 5)).text.length).toBe(64 * 1024 - 8);
    expect(() => encodeTextBody('a'.repeat(64 * 1024 - 7), null, 5)).toThrowError(WireError);
    expect(() => encodeTextBody('a'.repeat(64 * 1024), reply, 5)).toThrowError(WireError);
  });

  it('OFFER 群聊 / 单聊 / RSA 模式往返与校验', () => {
    const fileId = new Uint8Array(16).fill(0x11);
    const blake3 = new Uint8Array(32).fill(0x22);
    const base = {
      fileId,
      name: '报告-2026.pdf',
      size: 300 * 1024,
      blake3,
      totalChunks: 2,
      dekMode: DEKModeChannelRSA,
      wrappedDEK: new Uint8Array(48),
      rsaWrappedDEK: new Uint8Array(256).fill(0x33),
      peerId: null,
    };
    const group = marshalOffer(base);
    expect(group.length).toBe(16 + 2 + utf8('报告-2026.pdf').length + 8 + 32 + 4 + 1 + 48 + 1 + 2 + 256);
    const parsedGroup = parseOffer(group);
    expect(parsedGroup.name).toBe('报告-2026.pdf');
    expect(parsedGroup.size).toBe(300 * 1024);
    expect(parsedGroup.peerId).toBeUndefined();
    expect(parsedGroup.rsaWrappedDEK).toEqual(base.rsaWrappedDEK);
    expect(() => validateOffer(parsedGroup)).not.toThrow();

    const peer = hexToBytes('0a0b0c0d0e0f1011');
    const direct = marshalOffer({ ...base, peerId: peer });
    const parsedDirect = parseOffer(direct);
    expect(parsedDirect.peerId).toEqual(peer);

    // 旧版 fileKey 模式：尾 8B peerID（无 length 前缀）
    const legacy = marshalOffer({ ...base, dekMode: DEKModeChannelFileKey, rsaWrappedDEK: undefined, wrappedDEK: new Uint8Array(48).fill(4), peerId: peer });
    const parsedLegacy = parseOffer(legacy);
    expect(parsedLegacy.dekMode).toBe(DEKModeChannelFileKey);
    expect(parsedLegacy.peerId).toEqual(peer);

    // 校验失败：块数不符 / 超限 / RSA 模式缺 DEK
    expect(() => validateOffer({ ...parsedGroup, totalChunks: 9 })).toThrow();
    expect(() => validateOffer({ ...parsedGroup, size: 2 ** 40, totalChunks: 1 }, 1024)).toThrow();
    expect(() => validateOffer({ ...parsedGroup, rsaWrappedDEK: undefined })).toThrow();
  });

  it('CHUNK / END / CTRL / READ 回执', () => {
    const fileId = new Uint8Array(16).fill(0x55);
    const cipher = new Uint8Array(64).fill(0x66);
    const chunk = marshalChunk(fileId, 8, 10, cipher);
    const parsed = parseChunk(chunk);
    expect(parsed.fileId).toEqual(fileId);
    expect(parsed.index).toBe(8);
    expect(parsed.total).toBe(10);
    expect(parsed.cipher).toEqual(cipher);
    expect(parseFileId(marshalEnd(fileId))).toEqual(fileId);
    const ctrl = marshalCtrl(fileId, CtrlAccept, [
      { start: 0, end: 2 },
      { start: 5, end: 10 },
    ]);
    const parsedCtrl = parseCtrl(ctrl);
    expect(parsedCtrl.action).toBe(CtrlAccept);
    expect(parsedCtrl.ranges).toEqual([
      { start: 0, end: 2 },
      { start: 5, end: 10 },
    ]);
    expect(() => parseCtrl(marshalCtrl(fileId, CtrlAccept, [{ start: 3, end: 3 }]))).toThrow();
    const target = new Uint8Array(16).fill(0x77);
    const receipt = parseReceipt(marshalReceipt(target, 1700000000123));
    expect(receipt?.targetMsgId).toEqual(target);
    expect(receipt?.ts).toBe(1700000000123);
  });

  it('outbox 信封兼容 CHOB1/CHOB2/旧格式', () => {
    const msgId = new Uint8Array(16).fill(0x88);
    const ct = new Uint8Array([1, 2, 3, 4]);
    const e1 = unpackEnvelope(packEnvelope(0x11223344, msgId, ct), 0);
    expect(e1.keyId).toBe(0x11223344);
    expect(e1.msgId).toEqual(msgId);
    expect(e1.targetId).toBeNull();
    expect(e1.ciphertext).toEqual(ct);
    const target = new Uint8Array(8).fill(0x99);
    const e2 = unpackEnvelope(packEnvelopeDirect(0x55667788, msgId, target, ct), 0);
    expect(e2.keyId).toBe(0x55667788);
    expect(e2.targetId).toEqual(target);
    expect(e2.ciphertext).toEqual(ct);
    const legacy = new Uint8Array([...msgId, ...ct]);
    const e3 = unpackEnvelope(legacy, 7);
    expect(e3.keyId).toBe(7);
    expect(e3.msgId).toEqual(msgId);
    expect(() => unpackEnvelope(new Uint8Array(4), 0)).toThrow();
    void KindFileOffer;
    void KindFileEnd;
  });
});
