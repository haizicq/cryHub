import { describe, expect, it, beforeAll } from 'vitest';
import golden from './fixtures/golden.json';
import {
  initCrypto,
  blake3Hex,
  hkdf,
  deriveKEK,
  deriveIdentity,
  memberId,
  channelId,
  keyId,
  verifierSeed,
  msgKey,
  fileKey,
  dmKey,
  x25519Base,
  bytesToHex,
  hexToBytes,
  base64Encode,
  concatBytes,
  ed25519KeyFromSeed,
  utf8,
  dataAAD,
  dataSignInput,
  signData,
  verifyData,
  newDataHeader,
  helloSignInput,
  signHello,
  verifyHello,
  joinProof,
  verifyJoinProof,
  sealWithNonce,
  openWithNonce,
  seal,
  open,
  wrapMasterKey,
  unwrapMasterKey,
  sas,
  sasDigest,
  wrapDEK,
  unwrapDEK,
  chunkNonce,
  chunkAAD,
  blobChunkAAD,
  marshalBlobHeader,
  parseBlobHeader,
  randomBytes,
} from '@/core/crypto';
import {
  sealChannelExport,
  openChannelExport,
  wrapDEKWithPrivateKey,
  unwrapDEKWithPublicKey,
  encryptChatText,
  decryptChatText,
  isChatEnvelope,
  generateChatRSAKeyPair,
  parseRsaPrivateKeyPem,
  parseRsaPublicKeyPem,
} from '@/core/crypto/rsa';
import {
  encodeInviteLink,
  decodeInviteLink,
  marshalInviteFile,
  parseInviteFile,
  buildInvite,
  sealChannelBundle,
  openChannelBundle,
  type ChannelExportBundle,
} from '@/core/crypto/invite';

beforeAll(async () => {
  await initCrypto();
});

describe('crypto golden（与 Go shared/crypto 字节级对齐）', () => {
  it('Argon2id / BLAKE3 / HKDF', async () => {
    const kek = await deriveKEK('cryhub-test-pass', hexToBytes('000102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f'), {
      memoryKiB: 64 * 1024,
      time: 3,
      threads: 2,
    });
    expect(bytesToHex(kek)).toBe(golden.argonKek);
    expect(blake3Hex(utf8('hello cryhub'))).toBe(golden.blake3Hello);
    expect(bytesToHex(hkdf(hexToBytes('000102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f'), undefined, 'cryhub/v1/test', 32))).toBe(
      golden.hkdfTest,
    );
  });

  it('身份派生与 memberId', () => {
    const id = deriveIdentity(hexToBytes('000102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f'));
    expect(bytesToHex(id.ed25519Pub)).toBe(golden.idEdPub);
    expect(bytesToHex(id.ed25519Priv)).toBe(golden.idEdPriv);
    expect(bytesToHex(id.x25519Pub)).toBe(golden.idXPub);
    expect(bytesToHex(id.x25519Priv)).toBe(golden.idXPriv);
    expect(bytesToHex(memberId(id.ed25519Pub))).toBe(golden.selfMemberId);
  });

  it('信道派生 channelId / keyId / verifierSeed / msgKey / fileKey / dmKey', () => {
    const channelKey = hexToBytes('202122232425262728292a2b2c2d2e2f303132333435363738393a3b3c3d3e3f');
    expect(channelId(channelKey)).toBe(golden.channelId);
    expect(keyId(channelKey)).toBe(golden.keyId);
    expect(bytesToHex(verifierSeed(channelKey))).toBe(golden.verifierSeed);
    expect(bytesToHex(msgKey(channelKey, keyId(channelKey)))).toBe(golden.msgKey);
    expect(bytesToHex(fileKey(channelKey, keyId(channelKey)))).toBe(golden.fileKey);

    const id = deriveIdentity(hexToBytes('000102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f'));
    const peerXPriv = hexToBytes('404142434445464748494a4b4c4d4e4f505152535455565758595a5b5c5d5e5f');
    const peerXPub = x25519Base(peerXPriv);
    const targetId = hexToBytes('8a8b8c8d8e8f9091');
    const dm = dmKey(id.x25519Priv, peerXPub, channelKey, golden.channelId, golden.keyId, memberId(id.ed25519Pub), targetId);
    expect(bytesToHex(dm)).toBe(golden.dmKey);
  });

  it('Data AAD / 签名原文 / Ed25519 签名与校验', () => {
    const id = deriveIdentity(hexToBytes('000102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f'));
    const header = newDataHeader(
      golden.channelId,
      hexToBytes(golden.selfMemberId),
      hexToBytes('101112131415161718191a1b1c1d1e1f'),
      golden.keyId,
      12,
      1700000000123,
      hexToBytes('8a8b8c8d8e8f9091'),
    );
    const ct = hexToBytes('0102030405060708090a0b0c0d0e0f');
    expect(bytesToHex(dataAAD(header))).toBe(golden.dataAAD);
    expect(bytesToHex(dataSignInput(header, ct))).toBe(golden.dataSignInput);
    const sig = signData(id.ed25519Priv, header, ct);
    expect(bytesToHex(sig)).toBe(golden.dataSig);
    expect(verifyData(id.ed25519Pub, header, ct, sig)).toBe(true);
    expect(verifyData(id.ed25519Pub, header, concatBytes(ct, new Uint8Array([0])), sig)).toBe(false);
  });

  it('Hello 签名与 Join proof', () => {
    const id = deriveIdentity(hexToBytes('000102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f'));
    const channelKey = hexToBytes('202122232425262728292a2b2c2d2e2f303132333435363738393a3b3c3d3e3f');
    const deviceId = hexToBytes('606162636465666768696a6b6c6d6e6f');
    const nonce = hexToBytes('707172737475767778797a7b7c7d7e7f808182838485868788898a8b8c8d8e8f');
    const member = memberId(id.ed25519Pub);
    expect(bytesToHex(helloSignInput(7, golden.channelId, member, deviceId, id.ed25519Pub, id.x25519Pub, nonce, 1700000000456))).toBe(
      golden.helloSignInput,
    );
    const sig = signHello(id.ed25519Priv, 7, golden.channelId, member, deviceId, id.ed25519Pub, id.x25519Pub, nonce, 1700000000456);
    expect(bytesToHex(sig)).toBe(golden.helloSig);
    expect(verifyHello(id.ed25519Pub, 7, golden.channelId, member, deviceId, id.ed25519Pub, id.x25519Pub, nonce, 1700000000456, sig)).toBe(
      true,
    );
    const proof = joinProof(verifierSeed(channelKey), golden.channelId, member, nonce);
    expect(bytesToHex(proof)).toBe(golden.joinProof);
    expect(verifyJoinProof(verifierSeed(channelKey), golden.channelId, member, nonce, proof)).toBe(true);
  });

  it('XChaCha20-Poly1305 固定 nonce 向量与加解密', () => {
    const channelKey = hexToBytes('202122232425262728292a2b2c2d2e2f303132333435363738393a3b3c3d3e3f');
    const nonce = hexToBytes('909192939495969798999a9b9c9d9e9fa0a1a2a3a4a5a6a7');
    const sealed = sealWithNonce(channelKey, nonce, utf8('xchacha-golden'), utf8('cryhub/v1/test'));
    expect(bytesToHex(sealed)).toBe(golden.xchachaSealed);
    expect(new TextDecoder().decode(openWithNonce(channelKey, nonce, sealed, utf8('cryhub/v1/test')))).toBe('xchacha-golden');
    expect(() => openWithNonce(channelKey, nonce, sealed, utf8('wrong-aad'))).toThrow();

    const box = seal(channelKey, utf8('random-sealed'), utf8('aad'));
    expect(box.length).toBe(24 + 13 + 16);
    expect(new TextDecoder().decode(open(channelKey, box, utf8('aad')))).toBe('random-sealed');
    expect(() => open(channelKey, box.subarray(1), utf8('aad'))).toThrow();

    const master = randomBytes(32);
    const wrapped = wrapMasterKey(channelKey, master, utf8('wrap-aad'));
    expect(unwrapMasterKey(channelKey, wrapped.nonce, wrapped.wrapped, utf8('wrap-aad'))).toEqual(master);
  });

  it('SAS 与块格式向量', () => {
    const id = deriveIdentity(hexToBytes('000102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f'));
    const peerSeed = hexToBytes('4142434445464748494a4b4c4d4e4f505152535455565758595a5b5c5d5e5f60');
    // 与 Go 生成器一致：peerSeed = 0x41..0x60（32 字节）
    const peerEd = ed25519KeyFromSeed(peerSeed);
    const members = [
      { memberId: memberId(id.ed25519Pub), ed25519Pub: id.ed25519Pub },
      { memberId: memberId(peerEd.publicKey), ed25519Pub: peerEd.publicKey },
    ];
    expect(sas(golden.channelId, golden.keyId, members)).toBe(golden.sasCode);
    expect(bytesToHex(sasDigest(golden.channelId, golden.keyId, members))).toBe(golden.sasDigest);
    // 成员顺序不影响结果
    expect(sas(golden.channelId, golden.keyId, [...members].reverse())).toBe(golden.sasCode);

    const fileID = hexToBytes('808182838485868788898a8b8c8d8e8f');
    const dek = hexToBytes('b0b1b2b3b4b5b6b7b8b9babbbcbdbebfc0c1c2c3c4c5c6c7c8c9cacbcccdcecf');
    const channelKey = hexToBytes('202122232425262728292a2b2c2d2e2f303132333435363738393a3b3c3d3e3f');
    const wrapped = wrapDEK(fileKey(channelKey, golden.keyId), dek, fileID);
    expect(bytesToHex(wrapped)).toBe(golden.wrapDek);
    expect(bytesToHex(unwrapDEK(fileKey(channelKey, golden.keyId), wrapped, fileID))).toBe(bytesToHex(dek));
    expect(bytesToHex(chunkNonce(dek.subarray(0, 16), 3))).toBe(golden.chunkNonce);
    expect(bytesToHex(chunkAAD(golden.channelId, hexToBytes(golden.selfMemberId), fileID, 3, 9))).toBe(golden.chunkAAD);
    expect(bytesToHex(blobChunkAAD(fileID, 3, 9))).toBe(golden.blobChunkAAD);
    const chunkSealed = sealWithNonce(dek, chunkNonce(dek.subarray(0, 16), 3), utf8('chunk-plain'), chunkAAD(golden.channelId, hexToBytes(golden.selfMemberId), fileID, 3, 9));
    expect(bytesToHex(chunkSealed)).toBe(golden.chunkSealed);

    const header = marshalBlobHeader({
      version: 1,
      alg: 1,
      chunkSize: 256 * 1024,
      fileId: fileID,
      noncePrefix: dek.subarray(0, 16),
      wrappedDEK: wrapped,
      plainSize: 1500000n,
      blake3: new Uint8Array(32).fill(7),
    });
    expect(header.length).toBe(135);
    const parsed = parseBlobHeader(header);
    expect(parsed.fileId).toEqual(fileID);
    expect(parsed.plainSize).toBe(1500000n);
  });
});

describe('RSA 信封（与 Go rsa_envelope.go 对齐）', () => {
  it('软件固定 RSA 导出/导入', () => {
    const plain = utf8('{"hello":"cryhub","n":42}');
    const sealed = sealChannelExport(plain);
    expect(sealed).toBe(golden.rsaChannelExport);
    expect(new TextDecoder().decode(openChannelExport(sealed))).toBe('{"hello":"cryhub","n":42}');
    expect(sealed).not.toContain('cryhub');
    expect(() => openChannelExport('not-valid-sealed-value!!')).toThrow();
  });

  it('信道聊天 RSA：wrap32 / CRYR1 与 Go 生成物互通', () => {
    const wrapKey = hexToBytes('c0c1c2c3c4c5c6c7c8c9cacbcccdcecfd0d1d2d3d4d5d6d7d8d9dadbdcdddedf');
    const wrapped = wrapDEKWithPrivateKey(golden.rsaPrivatePem, wrapKey);
    expect(bytesToHex(wrapped)).toBe(golden.rsaWrapped32);
    expect(bytesToHex(unwrapDEKWithPublicKey(golden.rsaPublicPem, wrapped))).toBe(golden.rsaUnwrapped32);

    const env = hexToBytes(golden.rsaChatEnvelope);
    expect(isChatEnvelope(env)).toBe(true);
    expect(decryptChatText(golden.rsaPublicPem, env)).toEqual(utf8('rsa-chat-golden'));

    const bigEnv = hexToBytes(golden.rsaChatEnvelopeBig);
    expect(bytesToHex(decryptChatText(golden.rsaPublicPem, bigEnv))).toBe(golden.rsaChatBigPlain);

    const selfEnv = encryptChatText(golden.rsaPrivatePem, utf8('自协商聊天内容'));
    expect(isChatEnvelope(selfEnv)).toBe(true);
    expect(decryptChatText(golden.rsaPublicPem, selfEnv)).toEqual(utf8('自协商聊天内容'));
    expect(() => decryptChatText(golden.rsaPublicPem, utf8('plaintext-legacy'))).toThrow();
  });

  it('生成 2048 位聊天 RSA 密钥对并可往返', async () => {
    const { privatePem, publicPem } = await generateChatRSAKeyPair();
    expect(privatePem).toContain('-----BEGIN RSA PRIVATE KEY-----');
    expect(publicPem).toContain('-----BEGIN PUBLIC KEY-----');
    const priv = parseRsaPrivateKeyPem(privatePem);
    const pub = parseRsaPublicKeyPem(publicPem);
    expect(priv.n).toBe(pub.n);
    expect(priv.e).toBe(65537n);
    const dek = randomBytes(32);
    const wrapped = wrapDEKWithPrivateKey(privatePem, dek);
    expect(wrapped.length).toBe(256);
    expect(unwrapDEKWithPublicKey(publicPem, wrapped)).toEqual(dek);
    const env = encryptChatText(privatePem, utf8('round trip chat'));
    expect(decryptChatText(publicPem, env)).toEqual(utf8('round trip chat'));
  });
});

describe('邀请与信道导出包', () => {
  it('Invite link/file 往返与校验', () => {
    const key = randomBytes(32);
    const id = channelId(key);
    const inv = buildInvite({
      relay: 'relay.example.com:8443',
      channelId: id,
      channelKey: key,
      ownerFingerprint: 'ABCD-1234',
      network: { name: '测试网络', host: 'relay.example.com', port: 8443, insecure: false, tls_ca_file: 'ca.pem' },
    });
    const link = encodeInviteLink(inv);
    expect(link.startsWith('cryhub://invite/')).toBe(true);
    expect(decodeInviteLink(link)).toEqual(inv);
    const file = marshalInviteFile(inv);
    expect(file.startsWith('CRYHUB-INVITE\n')).toBe(true);
    expect(parseInviteFile(file)).toEqual(inv);
    expect(() => decodeInviteLink('cryhub://invite/@@@')).toThrow();
    // 过期邀请拒绝
    const expired = buildInvite({ relay: 'x:1', channelId: id, channelKey: key, expiresAt: 1, ownerFingerprint: 'A' });
    expect(() => encodeInviteLink(expired)).toThrow();
  });

  it('channelExportBundle（含 RSA 聊天密钥）封包/解包', async () => {
    const key = randomBytes(32);
    const id = channelId(key);
    const rsa = await generateChatRSAKeyPair();
    const bundle: ChannelExportBundle = {
      version: 1,
      expiresAt: Math.floor(Date.now() / 1000) + 3600,
      relayAddr: 'relay.example.com:8443',
      network: {
        id: 'net-1',
        name: '局域网',
        host: 'relay.example.com',
        port: 8443,
        channelId: '',
        insecure: false,
        serverName: 'relay.example.com',
        tlsCaFile: '',
        createdAt: 1,
        updatedAt: 1,
      },
      channel: {
        id,
        name: '测试信道',
        keyId: (keyId(key) >>> 0).toString(16).padStart(8, '0'),
        channelKey: base64Encode(key),
        ownerFingerprint: 'ABCD-1234',
      },
      chatKeys: { privateKey: rsa.privatePem, publicKey: rsa.publicPem },
    };
    const sealed = sealChannelBundle(bundle);
    expect(sealed).not.toContain('测试信道');
    const opened = openChannelBundle(sealed);
    expect(opened.channel.id).toBe(id);
    expect(opened.channel.channelKey).toEqual(key);
    expect(opened.chatKeys.privateKey).toBe(rsa.privatePem);
    expect(openChannelBundle(`cryhub://invite/${sealed}`).channel.name).toBe('测试信道');
    // 过期拒绝
    const expiredBundle = { ...bundle, expiresAt: 1 };
    const expSealed = sealChannelBundle(expiredBundle);
    expect(() => openChannelBundle(expSealed)).toThrow('邀请无效或已过期');
    // 篡改拒绝
    expect(() => openChannelBundle(sealed.slice(0, -4) + 'AAAA')).toThrow();
  });
});
