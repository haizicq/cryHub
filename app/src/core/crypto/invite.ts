/**
 * 信道邀请/导出包与信道 bundle（对齐 client/internal/service/channel_crypto.go
 * 与 shared/crypto/box.go 的 Invite 结构）。
 */
import {
  base64Decode,
  base64Encode,
  base64UrlDecode,
  base64UrlEncode,
  channelId as deriveChannelId,
  isValidChannelId,
  utf8,
  fromUtf8,
} from './index';
import { openChannelExport, parseRsaPrivateKeyPem, parseRsaPublicKeyPem, sealChannelExport } from './rsa';

export const INVITE_LINK_PREFIX = 'cryhub://invite/';
export const INVITE_FILE_MAGIC = 'CRYHUB-INVITE\n';
export const CHANNEL_BUNDLE_VERSION = 1;

export interface InviteNetwork {
  name?: string;
  host: string;
  port: number;
  insecure: boolean;
  server_name?: string;
  tls_ca_file?: string;
}

export interface Invite {
  relay: string;
  channel_id: string;
  /** JSON 中为 Go []byte 的标准 base64 字符串。 */
  channel_key: string;
  expires_at: number;
  owner_fp: string;
  network?: InviteNetwork;
}

/** 与 NetworkProfile（api/types.ts）JSON 字段一致；wsPort 为移动端 WebSocket 网关端口（导出端可选附加）。 */
export interface BundleNetwork {
  id: string;
  name: string;
  host: string;
  port: number;
  wsPort?: number;
  channelId: string;
  insecure: boolean;
  serverName: string;
  tlsCaFile: string;
  createdAt: number;
  updatedAt: number;
  /** 私密连接：仅创建者可看地址/端口并在其下新建信道。 */
  private?: boolean;
  ownerFingerprint?: string;
}

export interface ChannelExportBundle {
  version: number;
  expiresAt: number;
  relayAddr: string;
  network: BundleNetwork;
  channel: {
    id: string;
    name: string;
    keyId: string;
    /** Go []byte → 标准 base64。 */
    channelKey: string;
    ownerFingerprint: string;
    /** 可选：信道水印开关（缺省 true；旧包无此字段）。 */
    watermark?: { enabled: boolean };
  };
  chatKeys: {
    privateKey: string;
    publicKey: string;
  };
}

export interface OpenedChannelBundle {
  version: number;
  expiresAt: number;
  relayAddr: string;
  network: BundleNetwork;
  channel: {
    id: string;
    name: string;
    keyId: string;
    channelKey: Uint8Array;
    ownerFingerprint: string;
  };
  chatKeys: {
    privateKey: string;
    publicKey: string;
  };
  /** 信道水印开关（旧包/缺失/null → true）。 */
  watermarkEnabled: boolean;
}

function validateInvite(inv: Invite): void {
  if (!inv.relay) throw new Error('invite missing relay address');
  let key: Uint8Array;
  try {
    key = base64Decode(inv.channel_key);
  } catch {
    throw new Error('invite channel key invalid');
  }
  if (key.length !== 32) throw new Error('invite channel key must be 32 bytes');
  if (!inv.channel_id) inv.channel_id = deriveChannelId(key);
  if (deriveChannelId(key) !== inv.channel_id.toUpperCase()) throw new Error('invite channel id does not match key');
  if (!isValidChannelId(inv.channel_id)) throw new Error('invite channel id invalid');
  const nowSec = Math.floor(Date.now() / 1000);
  if (inv.expires_at > 0 && nowSec > inv.expires_at) throw new Error('invite expired');
  if (inv.network) {
    const n = inv.network;
    if (!n.host || !n.host.trim() || n.port < 1 || n.port > 65535) throw new Error('invite network address invalid');
    if (!n.insecure && !n.tls_ca_file) throw new Error('invite network requires CA file');
  }
}

export function encodeInviteLink(inv: Invite): string {
  validateInvite(inv);
  return INVITE_LINK_PREFIX + base64UrlEncode(utf8(JSON.stringify(inv)));
}

export function decodeInviteLink(link: string): Invite {
  const trimmed = link.trim();
  if (!trimmed.startsWith(INVITE_LINK_PREFIX)) throw new Error('invalid invite link');
  const raw = base64UrlDecode(trimmed.slice(INVITE_LINK_PREFIX.length));
  const inv = JSON.parse(fromUtf8(raw)) as Invite;
  validateInvite(inv);
  return inv;
}

export function marshalInviteFile(inv: Invite): string {
  validateInvite(inv);
  return INVITE_FILE_MAGIC + JSON.stringify(inv);
}

export function parseInviteFile(content: string): Invite {
  if (!content.startsWith(INVITE_FILE_MAGIC)) throw new Error('invalid invite file');
  const inv = JSON.parse(content.slice(INVITE_FILE_MAGIC.length)) as Invite;
  validateInvite(inv);
  return inv;
}

/** 序列化信道导出包为加密字符串（不含 cryhub://invite/ 前缀）。 */
export function sealChannelBundle(bundle: ChannelExportBundle): string {
  return sealChannelExport(utf8(JSON.stringify(bundle)));
}

/** 还原并校验信道导出包；接受带或不带 cryhub://invite/ 前缀。 */
export function openChannelBundle(text: string, nowSec = Math.floor(Date.now() / 1000)): OpenedChannelBundle {
  let value = text.trim();
  if (value.startsWith(INVITE_LINK_PREFIX)) value = value.slice(INVITE_LINK_PREFIX.length);
  if (!value) throw new Error('邀请内容为空');
  let raw: Uint8Array;
  try {
    raw = openChannelExport(value);
  } catch {
    throw new Error('邀请无效或已过期');
  }
  let bundle: ChannelExportBundle;
  try {
    bundle = JSON.parse(fromUtf8(raw)) as ChannelExportBundle;
  } catch {
    throw new Error('邀请无效或已过期');
  }
  if (!bundle || bundle.version !== CHANNEL_BUNDLE_VERSION) throw new Error('邀请版本不支持');
  if (bundle.expiresAt > 0 && nowSec > bundle.expiresAt) throw new Error('邀请无效或已过期');
  if (!bundle.channel || !bundle.channel.id || typeof bundle.channel.channelKey !== 'string') {
    throw new Error('邀请无效或已过期');
  }
  let key: Uint8Array;
  try {
    key = base64Decode(bundle.channel.channelKey);
  } catch {
    throw new Error('邀请无效或已过期');
  }
  if (key.length !== 32) throw new Error('邀请无效或已过期');
  const normalizedId = bundle.channel.id.toUpperCase();
  if (!isValidChannelId(normalizedId) || deriveChannelId(key) !== normalizedId) {
    throw new Error('邀请无效或已过期');
  }
  const net = bundle.network;
  if (!net || !net.host || !net.host.trim() || !(net.port >= 1 && net.port <= 65535)) {
    throw new Error('邀请中的网络配置无效');
  }
  try {
    parseRsaPrivateKeyPem(bundle.chatKeys?.privateKey ?? '');
    parseRsaPublicKeyPem(bundle.chatKeys?.publicKey ?? '');
  } catch {
    throw new Error('邀请中的聊天密钥无效');
  }
  // 水印开关：缺失或 null 按 true；对象且 enabled 为 boolean → 采用；其他类型非法（CHANNEL_INVALID）。
  let watermarkEnabled = true;
  const wmRaw = (bundle.channel as { watermark?: unknown }).watermark;
  if (wmRaw !== undefined && wmRaw !== null) {
    if (
      typeof wmRaw !== 'object' ||
      Array.isArray(wmRaw) ||
      typeof (wmRaw as { enabled?: unknown }).enabled !== 'boolean'
    ) {
      throw new Error('邀请中的水印设置无效');
    }
    watermarkEnabled = (wmRaw as { enabled: boolean }).enabled;
  }
  return {
    version: bundle.version,
    expiresAt: bundle.expiresAt ?? 0,
    relayAddr: bundle.relayAddr ?? '',
    network: net,
    channel: {
      id: normalizedId,
      name: bundle.channel.name ?? '',
      keyId: bundle.channel.keyId ?? '',
      channelKey: key,
      ownerFingerprint: bundle.channel.ownerFingerprint ?? '',
    },
    chatKeys: {
      privateKey: bundle.chatKeys.privateKey,
      publicKey: bundle.chatKeys.publicKey,
    },
    watermarkEnabled,
  };
}

/** 把邀请 channel_key 的 base64 转回字节。 */
export function inviteChannelKey(inv: Invite): Uint8Array {
  const key = base64Decode(inv.channel_key);
  if (key.length !== 32) throw new Error('invite channel key invalid');
  return key;
}

/** 构造标准 invite（channelKey 转 base64）。 */
export function buildInvite(params: {
  relay: string;
  channelId: string;
  channelKey: Uint8Array;
  expiresAt?: number;
  ownerFingerprint: string;
  network?: InviteNetwork;
}): Invite {
  return {
    relay: params.relay,
    channel_id: params.channelId,
    channel_key: base64Encode(params.channelKey),
    expires_at: params.expiresAt ?? 0,
    owner_fp: params.ownerFingerprint,
    ...(params.network ? { network: params.network } : {}),
  };
}
