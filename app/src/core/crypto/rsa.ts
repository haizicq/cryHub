/**
 * RSA 原始大整数信封（对齐 shared/crypto/rsa_envelope.go）。
 *
 * Go 侧使用 crypto/rsa 的原始私钥/公钥变换（无随机填充、无 OAEP），
 * 因此 WebCrypto RSA 不能直接互通；这里用 BigInt 实现模幂 + 极简 PEM/DER。
 */
import {
  CryptoError,
  base64Encode,
  base64Decode,
  base64UrlDecode,
  base64UrlEncode,
  bytesToBigintBE,
  bigintToBytesBE,
  concatBytes,
  randomBytes,
  readU16be,
  seal,
  open,
  u16be,
  u32be,
  utf8,
} from './index';

/* ------------------------------------------------------------------ */
/* 固定软件 RSA 密钥对（与 shared/crypto/rsa_envelope.go 完全一致）        */
/* ------------------------------------------------------------------ */

export const SOFTWARE_RSA_PRIVATE_PEM = `-----BEGIN RSA PRIVATE KEY-----
MIIEowIBAAKCAQEAox5hJq2/bQI4wcWyIl1rjSPkFz+FemGGjG9ekBE7iGkbJinD
DukEwUmD6G6IwMWV+fnUmOqTD4AN4UZ7bMUaluZ6kC2xgmyJmEkxelTAnkOsY2jo
BeoS4NVLRQKWxF/UpjEZ5/7VufGnDLtZVZyFf+Hap76M+JrkUc3lcy2ii5ib6SmN
Qv4OhS7U8mHYdYR/rvwMvfKsNS+niR8K289Z0GI6TO5PsZtY61/wn5aEyjqYWxiw
ZB8BybEOppA2OAMsyp0h0tXj+DdgWTInjv798zjBQH0wEcx2DdrnMqs1lzDLNEzl
Wc7OUG8ROLSuOgsgYw40yTwJ95f/OFGXh7/iMQIDAQABAoIBAACZPXEHZTLwtaWc
ZJ10q07eyVj+fi5nSjectwOfVJEZFaTrtVAKMd7Ftsq1ESJn9zduH8YZ4kVFyoc/
m3dYN9NC8EM0L7kTTeP1rM1On1BVXj4VJfjTlZMmpTqRGl2JHn4novkzebRPezX0
QA0s4F6KRSOlct38r4bPUx67laOef71Ia403IM0B9iS+vF1BPQGT1T5NxXWoeEGS
ACZhFhobHbpTPkXxyRDXGL4Ri6JtBHjziR/kQ3hY7OweFNXBpxjVx/xyQy8wqjuC
0mBuWFWzkuR7aYNeKqiV7czuR0a+LRw+GJWDIxNx0Xtix3phfAlNOVrNvtkgeJ82
uzEAnzkCgYEA5j+mqwZjM/20pKswsjdTOZH9ZOQQaVlT8a2t3WM0deDgT36FzO/G
cCw7OXJmdzCiyxSegs0MP152XLKnQ6cNDqs2+CnyzKIJGKrCUp1qq7YFV+pG5Nie
iEAwvikMr6/SiC+KI8J6AS9VVxhHdh9/u6DT0X6mwm4zuFC80OnIXLUCgYEAtVyz
fgjJrBTFEkDvCYNFwLiTVkZxJjGfIMqrfOaGJ1LNI0jZxRXcWXHMRzvIleFIE4/q
ZY0UgNZRSzAMH/pa3TRJFKknm+k8M0T/puc7KCTQ2ZOgNismcx+IwFa1MDFl3oO+
Jpk5kF5rPE3rgFDfCoIVf3g/bf4kJS11ebpfmQ0CgYEAmzSS07xViMlfSJUBGVED
783CIo09ptYJKONrTM2/oio46j0eUlvaxuh576p2+ac2RXCbvQ4dUGYLoUboS0lD
Gv0866HTQi+DtDX/EZN9QUxMY8vPiBmhG7UxZi3jmFYLs7NgCeThOwU+IJyEJ1Lq
Vn796bzXCj8g7AC4lpbQcfUCgYAtXsp8biBdjziZz2q9O3zYsJQTUj3+Kw2++1SZ
Q2YuMjWlbRUli8l7Cs/qxhbw/9GzKx6dVwTZEkR2BcgSu+O9UNYzd/mztE5eGRXH
oDMZYNRqidbblkHhLPNeApMDQmhUmSqZp11SM3yqMmgGyrRxgYd1QxTDJH/QWSX5
VNmThQKBgASGCyDZqj3TlQQJRRzxNq9xlAZnKMJuURzag5CXGl7XJYJT29iTKWt/
grNOwpIQ5YY/4je2QmRvK72CvaQZTzF8sK88I5d0JPGdBhsBM1+BexWR68VpjA6r
Hc918pzx+hfM9trJPogWibdnA1h4eBOBH7msxAOiURU7E6SNS4c4
-----END RSA PRIVATE KEY-----`;

export const SOFTWARE_RSA_PUBLIC_PEM = `-----BEGIN PUBLIC KEY-----
MIIBIjANBgkqhkiG9w0BAQEFAAOCAQ8AMIIBCgKCAQEAox5hJq2/bQI4wcWyIl1r
jSPkFz+FemGGjG9ekBE7iGkbJinDDukEwUmD6G6IwMWV+fnUmOqTD4AN4UZ7bMUa
luZ6kC2xgmyJmEkxelTAnkOsY2joBeoS4NVLRQKWxF/UpjEZ5/7VufGnDLtZVZyF
f+Hap76M+JrkUc3lcy2ii5ib6SmNQv4OhS7U8mHYdYR/rvwMvfKsNS+niR8K289Z
0GI6TO5PsZtY61/wn5aEyjqYWxiwZB8BybEOppA2OAMsyp0h0tXj+DdgWTInjv79
8zjBQH0wEcx2DdrnMqs1lzDLNEzlWc7OUG8ROLSuOgsgYw40yTwJ95f/OFGXh7/i
MQIDAQAB
-----END PUBLIC KEY-----`;

const RSA_TRANSFORM_BLOCK_BYTES = 245;
const RSA_KEY_BYTES = 256;
const CHAT_ENVELOPE_MAGIC = 'CRYR1';
const CHAT_ENVELOPE_AAD = 'cryhub/v1/rsa-chat';

export interface RsaPrivateKey {
  n: bigint;
  e: bigint;
  d: bigint;
  size: number;
}

export interface RsaPublicKey {
  n: bigint;
  e: bigint;
  size: number;
}

/* ------------------------------------------------------------------ */
/* BigInt 模幂与工具                                                    */
/* ------------------------------------------------------------------ */

export function modPow(base: bigint, exponent: bigint, modulus: bigint): bigint {
  if (modulus <= 0n) throw new CryptoError('INVALID_INPUT', 'bad modulus');
  if (modulus === 1n) return 0n;
  let result = 1n;
  let b = ((base % modulus) + modulus) % modulus;
  let e = exponent;
  while (e > 0n) {
    if (e & 1n) result = (result * b) % modulus;
    e >>= 1n;
    if (e > 0n) b = (b * b) % modulus;
  }
  return result;
}

function bigintBitLength(value: bigint): number {
  return value <= 0n ? 0 : value.toString(2).length;
}

function gcd(a: bigint, b: bigint): bigint {
  let x = a < 0n ? -a : a;
  let y = b < 0n ? -b : b;
  while (y !== 0n) {
    const t = x % y;
    x = y;
    y = t;
  }
  return x;
}

function modInverse(a: bigint, m: bigint): bigint {
  let [oldR, r] = [((a % m) + m) % m, m];
  let [oldS, s] = [1n, 0n];
  while (r !== 0n) {
    const q = oldR / r;
    [oldR, r] = [r, oldR - q * r];
    [oldS, s] = [s, oldS - q * s];
  }
  if (oldR !== 1n) throw new CryptoError('INVALID_INPUT', 'not invertible');
  return ((oldS % m) + m) % m;
}

/* ------------------------------------------------------------------ */
/* 极简 PEM / DER                                                       */
/* ------------------------------------------------------------------ */

interface PemBlock {
  label: string;
  der: Uint8Array;
}

function decodePem(text: string): PemBlock {
  const trimmed = text.trim();
  const match = /^-----BEGIN ([A-Z0-9 ]+)-----([\s\S]*?)-----END \1-----$/.exec(trimmed);
  if (!match) throw new CryptoError('INVALID_INPUT', 'invalid pem');
  const body = (match[2] ?? '').replace(/\s+/g, '');
  return { label: match[1] ?? '', der: base64Decode(body) };
}

function encodePem(label: string, der: Uint8Array): string {
  const b64 = base64Encode(der);
  const lines: string[] = [];
  for (let i = 0; i < b64.length; i += 64) lines.push(b64.slice(i, i + 64));
  return `-----BEGIN ${label}-----\n${lines.join('\n')}\n-----END ${label}-----\n`;
}

interface DerNode {
  tag: number;
  value: Uint8Array;
  raw: Uint8Array;
}

function parseDerNodes(bytes: Uint8Array): DerNode[] {
  const out: DerNode[] = [];
  let pos = 0;
  while (pos < bytes.length) {
    const tag = bytes[pos]!;
    pos += 1;
    if (pos >= bytes.length) throw new CryptoError('INVALID_INPUT', 'der truncated');
    let len = bytes[pos]!;
    pos += 1;
    if (len & 0x80) {
      const count = len & 0x7f;
      if (count === 0 || count > 4 || pos + count > bytes.length) throw new CryptoError('INVALID_INPUT', 'der bad length');
      len = 0;
      for (let i = 0; i < count; i += 1) len = (len << 8) | bytes[pos]!;
      pos += count;
    }
    if (pos + len > bytes.length) throw new CryptoError('INVALID_INPUT', 'der overrun');
    const value = bytes.slice(pos, pos + len);
    out.push({ tag, value, raw: bytes.slice(pos - 1 - (bytes[pos - 1]! & 0x80 ? bytes[pos - 2 - (bytes[pos - 1]! & 0x80 ? 1 : 0)]! & 0x7f : 0), pos + len) });
    pos += len;
  }
  return out;
}

function parseSingleDer(bytes: Uint8Array): DerNode {
  const first = derReadOne(bytes, 0);
  if (first.next !== bytes.length) throw new CryptoError('INVALID_INPUT', 'der trailing bytes');
  return first;
}

function derReadOne(bytes: Uint8Array, offset: number): DerNode & { next: number } {
  if (offset + 2 > bytes.length) throw new CryptoError('INVALID_INPUT', 'der truncated');
  const tag = bytes[offset]!;
  let pos = offset + 1;
  let len = bytes[pos]!;
  pos += 1;
  if (len & 0x80) {
    const count = len & 0x7f;
    if (count === 0 || count > 4 || pos + count > bytes.length) throw new CryptoError('INVALID_INPUT', 'der bad length');
    len = 0;
    for (let i = 0; i < count; i += 1) len = (len << 8) | bytes[pos + i]!;
    pos += count;
  }
  if (pos + len > bytes.length) throw new CryptoError('INVALID_INPUT', 'der overrun');
  return { tag, value: bytes.slice(pos, pos + len), raw: bytes.slice(offset, pos + len), next: pos + len };
}

function derChildren(node: DerNode): DerNode[] {
  const out: DerNode[] = [];
  let offset = 0;
  while (offset < node.value.length) {
    const child = derReadOne(node.value, offset);
    out.push({ tag: child.tag, value: child.value, raw: child.raw });
    offset = child.next;
  }
  return out;
}

function derIntValue(node: DerNode): bigint {
  if (node.tag !== 0x02) throw new CryptoError('INVALID_INPUT', 'der expected integer');
  if (node.value.length === 0) throw new CryptoError('INVALID_INPUT', 'der empty integer');
  return bytesToBigintBE(node.value);
}

function derLengthBytes(length: number): Uint8Array {
  if (length < 0x80) return new Uint8Array([length]);
  const bytes: number[] = [];
  let n = length;
  while (n > 0) {
    bytes.unshift(n & 0xff);
    n >>= 8;
  }
  return new Uint8Array([0x80 | bytes.length, ...bytes]);
}

function derTlv(tag: number, content: Uint8Array): Uint8Array {
  return concatBytes(new Uint8Array([tag]), derLengthBytes(content.length), content);
}

function derSeq(...children: Uint8Array[]): Uint8Array {
  return derTlv(0x30, concatBytes(...children));
}

function derInt(value: bigint): Uint8Array {
  if (value < 0n) throw new CryptoError('INVALID_INPUT', 'negative integer');
  let bytes: Uint8Array;
  if (value === 0n) bytes = new Uint8Array([0]);
  else {
    const hex = value.toString(16);
    const padded = hex.length % 2 === 0 ? hex : `0${hex}`;
    bytes = new Uint8Array(padded.length / 2);
    for (let i = 0; i < bytes.length; i += 1) bytes[i] = Number.parseInt(padded.slice(i * 2, i * 2 + 2), 16);
  }
  if (bytes[0]! & 0x80) bytes = concatBytes(new Uint8Array([0]), bytes);
  return derTlv(0x02, bytes);
}

const RSA_OID_DER = new Uint8Array([0x06, 0x09, 0x2a, 0x86, 0x48, 0x86, 0xf7, 0x0d, 0x01, 0x01, 0x01]);
const NULL_DER = new Uint8Array([0x05, 0x00]);

/* ------------------------------------------------------------------ */
/* 密钥解析与导出                                                       */
/* ------------------------------------------------------------------ */

function parsePkcs1Private(der: Uint8Array, size: number): RsaPrivateKey {
  const root = parseSingleDer(der);
  if (root.tag !== 0x30) throw new CryptoError('INVALID_INPUT', 'bad rsa private key');
  const parts = derChildren(root);
  if (parts.length < 4) throw new CryptoError('INVALID_INPUT', 'bad rsa private key');
  return {
    n: derIntValue(parts[1]!),
    e: derIntValue(parts[2]!),
    d: derIntValue(parts[3]!),
    size,
  };
}

export function parseRsaPrivateKeyPem(text: string): RsaPrivateKey {
  const pem = decodePem(text);
  if (pem.label === 'RSA PRIVATE KEY') {
    return parsePkcs1Private(pem.der, RSA_KEY_BYTES);
  }
  if (pem.label === 'PRIVATE KEY') {
    const root = parseSingleDer(pem.der);
    if (root.tag !== 0x30) throw new CryptoError('INVALID_INPUT', 'bad pkcs8');
    const parts = derChildren(root);
    if (parts.length < 3 || parts[2]!.tag !== 0x04) throw new CryptoError('INVALID_INPUT', 'bad pkcs8');
    return parsePkcs1Private(parts[2]!.value, RSA_KEY_BYTES);
  }
  throw new CryptoError('INVALID_INPUT', 'unsupported rsa private pem');
}

export function parseRsaPublicKeyPem(text: string): RsaPublicKey {
  const pem = decodePem(text);
  if (pem.label === 'PUBLIC KEY') {
    const root = parseSingleDer(pem.der);
    if (root.tag !== 0x30) throw new CryptoError('INVALID_INPUT', 'bad pkix');
    const parts = derChildren(root);
    if (parts.length < 2 || parts[1]!.tag !== 0x03) throw new CryptoError('INVALID_INPUT', 'bad pkix');
    const bits = parts[1]!.value;
    if (bits.length < 2 || bits[0] !== 0) throw new CryptoError('INVALID_INPUT', 'bad pkix bitstring');
    const inner = parseSingleDer(bits.slice(1));
    const seq = derChildren(inner);
    if (seq.length < 2) throw new CryptoError('INVALID_INPUT', 'bad rsa public key');
    return { n: derIntValue(seq[0]!), e: derIntValue(seq[1]!), size: RSA_KEY_BYTES };
  }
  if (pem.label === 'RSA PUBLIC KEY') {
    const root = parseSingleDer(pem.der);
    const seq = derChildren(root);
    if (seq.length < 2) throw new CryptoError('INVALID_INPUT', 'bad rsa public key');
    return { n: derIntValue(seq[0]!), e: derIntValue(seq[1]!), size: RSA_KEY_BYTES };
  }
  throw new CryptoError('INVALID_INPUT', 'unsupported rsa public pem');
}

export interface RsaKeyMaterial {
  n: bigint;
  e: bigint;
  d: bigint;
  p: bigint;
  q: bigint;
  dp: bigint;
  dq: bigint;
  qi: bigint;
}

export function encodePkcs1PrivatePem(k: RsaKeyMaterial): string {
  const der = derSeq(
    derInt(0n),
    derInt(k.n),
    derInt(k.e),
    derInt(k.d),
    derInt(k.p),
    derInt(k.q),
    derInt(k.dp),
    derInt(k.dq),
    derInt(k.qi),
  );
  return encodePem('RSA PRIVATE KEY', der);
}

export function encodePkixPublicPem(n: bigint, e: bigint): string {
  const pubSeq = derSeq(derInt(n), derInt(e));
  const algoSeq = derSeq(RSA_OID_DER, NULL_DER);
  const bitString = derTlv(0x03, concatBytes(new Uint8Array([0]), pubSeq));
  return encodePem('PUBLIC KEY', derSeq(algoSeq, bitString));
}

/** 由 n/e/d/p/q 构造 PKCS#1 私钥与 PKIX 公钥 PEM（PKCS#1 需要的 CRT 参数自动计算）。 */
export function encodeRsaKeyPairPems(n: bigint, e: bigint, d: bigint, p: bigint, q: bigint): { privatePem: string; publicPem: string } {
  const dp = d % (p - 1n);
  const dq = d % (q - 1n);
  const qi = modInverse(q, p);
  return {
    privatePem: encodePkcs1PrivatePem({ n, e, d, p, q, dp, dq, qi }),
    publicPem: encodePkixPublicPem(n, e),
  };
}

/* ------------------------------------------------------------------ */
/* 密钥生成（2048 位）                                                   */
/* ------------------------------------------------------------------ */

function bytesFromBase64Url(text: string): Uint8Array {
  return base64UrlDecode(text);
}

async function generateViaSubtle(): Promise<{ privatePem: string; publicPem: string } | null> {
  const subtle = globalThis.crypto?.subtle;
  if (!subtle) return null;
  try {
    const pair = await subtle.generateKey(
      {
        name: 'RSASSA-PKCS1-v1_5',
        modulusLength: 2048,
        publicExponent: new Uint8Array([1, 0, 1]),
        hash: 'SHA-256',
      },
      true,
      ['sign', 'verify'],
    );
    const jwk = await subtle.exportKey('jwk', pair.privateKey);
    if (!jwk.n || !jwk.e || !jwk.d || !jwk.p || !jwk.q) return null;
    const n = bytesToBigintBE(bytesFromBase64Url(jwk.n));
    const e = bytesToBigintBE(bytesFromBase64Url(jwk.e));
    const d = bytesToBigintBE(bytesFromBase64Url(jwk.d));
    const p = bytesToBigintBE(bytesFromBase64Url(jwk.p));
    const q = bytesFromBase64Url(jwk.q) ? bytesToBigintBE(bytesFromBase64Url(jwk.q)) : 0n;
    if (n <= 0n || d <= 0n || p <= 0n || q <= 0n) return null;
    return encodeRsaKeyPairPems(n, e, d, p, q);
  } catch {
    return null;
  }
}

function millerRabin(n: bigint, rounds: number): boolean {
  if (n < 2n) return false;
  const smallPrimes = [2n, 3n, 5n, 7n, 11n, 13n, 17n, 19n, 23n, 29n, 31n, 37n];
  for (const p of smallPrimes) {
    if (n === p) return true;
    if (n % p === 0n) return false;
  }
  let d = n - 1n;
  let s = 0;
  while ((d & 1n) === 0n) {
    d >>= 1n;
    s += 1;
  }
  const nMinus3 = n - 3n;
  for (let i = 0; i < rounds; i += 1) {
    const rand = bytesToBigintBE(randomBytes(128));
    const a = (rand % nMinus3) + 2n;
    let x = modPow(a, d, n);
    if (x === 1n || x === n - 1n) continue;
    let composite = true;
    for (let r = 1; r < s; r += 1) {
      x = (x * x) % n;
      if (x === n - 1n) {
        composite = false;
        break;
      }
      if (x === 1n) return false;
    }
    if (composite) return false;
  }
  return true;
}

function randomPrime(bits: number): bigint {
  const bytes = bits / 8;
  const e = 65537n;
  for (;;) {
    const buf = randomBytes(bytes);
    buf[0] = (buf[0]! | 0xc0) & 0xff;
    buf[bytes - 1] = (buf[bytes - 1]! | 1) & 0xff;
    const candidate = bytesToBigintBE(buf);
    if (candidate % e === 1n) continue;
    if (millerRabin(candidate, 24)) return candidate;
  }
}

function generateViaBigInt(): { privatePem: string; publicPem: string } {
  const e = 65537n;
  for (;;) {
    let p = randomPrime(1024);
    let q = randomPrime(1024);
    if (p === q) continue;
    if (p < q) [p, q] = [q, p];
    const n = p * q;
    if (bigintBitLength(n) !== 2048) continue;
    if (gcd(e, (p - 1n) * (q - 1n)) !== 1n) continue;
    const d = modInverse(e, (p - 1n) * (q - 1n));
    return encodeRsaKeyPairPems(n, e, d, p, q);
  }
}

/** 生成每信道独立聊天 RSA 密钥对（2048 位，PKCS#1 私钥 PEM / PKIX 公钥 PEM）。 */
export async function generateChatRSAKeyPair(): Promise<{ privatePem: string; publicPem: string }> {
  const viaSubtle = await generateViaSubtle();
  if (viaSubtle) return viaSubtle;
  return generateViaBigInt();
}

/* ------------------------------------------------------------------ */
/* 原始 RSA 变换                                                        */
/* ------------------------------------------------------------------ */

function privateTransform(priv: RsaPrivateKey, block: Uint8Array): Uint8Array {
  const m = bytesToBigintBE(block);
  const c = modPow(m, priv.d, priv.n);
  return bigintToBytesBE(c, priv.size);
}

function publicTransform(pub: RsaPublicKey, block: Uint8Array): Uint8Array {
  const c = bytesToBigintBE(block);
  return bigintToBytesBE(modPow(c, pub.e, pub.n), pub.size);
}

function rsaPrivateBlocks(priv: RsaPrivateKey, payload: Uint8Array): Uint8Array {
  const buf = concatBytes(u32be(payload.length), payload);
  const rem = buf.length % RSA_TRANSFORM_BLOCK_BYTES;
  const plain = rem === 0 ? buf : concatBytes(buf, new Uint8Array(RSA_TRANSFORM_BLOCK_BYTES - rem));
  const blocks = plain.length / RSA_TRANSFORM_BLOCK_BYTES;
  const out = new Uint8Array(blocks * priv.size);
  for (let i = 0; i < blocks; i += 1) {
    const block = plain.subarray(i * RSA_TRANSFORM_BLOCK_BYTES, (i + 1) * RSA_TRANSFORM_BLOCK_BYTES);
    out.set(privateTransform(priv, block), i * priv.size);
  }
  return out;
}

function rsaPublicBlocks(pub: RsaPublicKey, ciphertext: Uint8Array): Uint8Array {
  const k = pub.size;
  if (ciphertext.length === 0 || ciphertext.length % k !== 0) throw new CryptoError('DECRYPT_FAILED');
  const blocks = ciphertext.length / k;
  const plain = new Uint8Array(blocks * RSA_TRANSFORM_BLOCK_BYTES);
  for (let i = 0; i < blocks; i += 1) {
    const block = ciphertext.subarray(i * k, (i + 1) * k);
    const m = modPow(bytesToBigintBE(block), pub.e, pub.n);
    if (bigintBitLength(m) > RSA_TRANSFORM_BLOCK_BYTES * 8) throw new CryptoError('DECRYPT_FAILED');
    plain.set(bigintToBytesBE(m, RSA_TRANSFORM_BLOCK_BYTES), i * RSA_TRANSFORM_BLOCK_BYTES);
  }
  if (plain.length < 4) throw new CryptoError('DECRYPT_FAILED');
  const n = ((plain[0]! << 24) | (plain[1]! << 16) | (plain[2]! << 8) | plain[3]!) >>> 0;
  if (4 + n > plain.length) throw new CryptoError('DECRYPT_FAILED');
  return plain.slice(4, 4 + n);
}

/** 软件固定私钥加密导出内容，返回 base64url（无填充）。 */
export function sealChannelExport(plaintext: Uint8Array): string {
  const priv = parseRsaPrivateKeyPem(SOFTWARE_RSA_PRIVATE_PEM);
  return base64UrlEncode(rsaPrivateBlocks(priv, plaintext));
}

/** 软件固定公钥还原导出内容。 */
export function openChannelExport(text: string): Uint8Array {
  const pub = parseRsaPublicKeyPem(SOFTWARE_RSA_PUBLIC_PEM);
  const raw = base64UrlDecode(text.trim());
  return rsaPublicBlocks(pub, raw);
}

function wrap32WithPrivate(priv: RsaPrivateKey, key: Uint8Array): Uint8Array {
  if (key.length !== 32) throw new CryptoError('INVALID_KEY');
  const c = modPow(bytesToBigintBE(key), priv.d, priv.n);
  return bigintToBytesBE(c, priv.size);
}

function unwrap32WithPublic(pub: RsaPublicKey, wrapped: Uint8Array): Uint8Array {
  if (wrapped.length !== pub.size) throw new CryptoError('DECRYPT_FAILED');
  const m = modPow(bytesToBigintBE(wrapped), pub.e, pub.n);
  if (bigintBitLength(m) > 256) throw new CryptoError('DECRYPT_FAILED');
  return bigintToBytesBE(m, 32);
}

/** 用信道 RSA 私钥包裹文件 DEK（32B -> 256B）。 */
export function wrapDEKWithPrivateKey(privatePem: string, dek: Uint8Array): Uint8Array {
  if (dek.length !== 32) throw new CryptoError('INVALID_INPUT', 'dek must be 32 bytes');
  const priv = parseRsaPrivateKeyPem(privatePem);
  return wrap32WithPrivate(priv, dek);
}

/** 用信道 RSA 公钥解包文件 DEK（256B -> 32B）。 */
export function unwrapDEKWithPublicKey(publicPem: string, wrapped: Uint8Array): Uint8Array {
  const pub = parseRsaPublicKeyPem(publicPem);
  return unwrap32WithPublic(pub, wrapped);
}

/** 判断正文是否已采用 CRYR1 信道 RSA 聊天信封。 */
export function isChatEnvelope(body: Uint8Array): boolean {
  if (body.length < CHAT_ENVELOPE_MAGIC.length) return false;
  for (let i = 0; i < CHAT_ENVELOPE_MAGIC.length; i += 1) {
    if (body[i] !== CHAT_ENVELOPE_MAGIC.charCodeAt(i)) return false;
  }
  return true;
}

/** 聊天包：CRYR1 || u16BE(wrappedLen) || wrapped(256) || Seal(key, plain, aad)。 */
export function encryptChatText(privatePem: string, plaintext: Uint8Array): Uint8Array {
  const priv = parseRsaPrivateKeyPem(privatePem);
  const key = randomBytes(32);
  const wrapped = wrap32WithPrivate(priv, key);
  const sealed = seal(key, plaintext, utf8(CHAT_ENVELOPE_AAD));
  key.fill(0);
  return concatBytes(utf8(CHAT_ENVELOPE_MAGIC), u16be(wrapped.length), wrapped, sealed);
}

export function decryptChatText(publicPem: string, envelope: Uint8Array): Uint8Array {
  if (!isChatEnvelope(envelope)) throw new CryptoError('DECRYPT_FAILED');
  const afterMagic = envelope.subarray(CHAT_ENVELOPE_MAGIC.length);
  if (afterMagic.length < 2) throw new CryptoError('DECRYPT_FAILED');
  const wrappedLen = readU16be(afterMagic, 0);
  const rest = afterMagic.subarray(2);
  if (wrappedLen <= 0 || wrappedLen > rest.length) throw new CryptoError('DECRYPT_FAILED');
  const pub = parseRsaPublicKeyPem(publicPem);
  const key = unwrap32WithPublic(pub, rest.subarray(0, wrappedLen));
  try {
    return open(key, rest.subarray(wrappedLen), utf8(CHAT_ENVELOPE_AAD));
  } finally {
    key.fill(0);
  }
}
