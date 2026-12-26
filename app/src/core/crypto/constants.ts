/** 密码学域分离标签与协议常量（逐字对齐 shared/crypto/crypto.go）。 */

export const DomainStore = 'cryhub/v1/store';
export const DomainBlob = 'cryhub/v1/blob';
export const DomainIdentity = 'cryhub/v1/identity';
export const DomainBox = 'cryhub/v1/box';
export const DomainBackup = 'cryhub/v1/backup';
export const DomainChannelID = 'cryhub/v1/channel-id';
export const DomainJoinVerifier = 'cryhub/v1/join-verifier';
export const DomainKeyID = 'cryhub/v1/key-id';
export const DomainMsg = 'cryhub/v1/msg/';
export const DomainDM = 'cryhub/v1/dm';
export const DomainFile = 'cryhub/v1/file/';
export const DomainJoin = 'cryhub/v1/join';
export const DomainHello = 'cryhub/v1/hello';
export const DomainData = 'cryhub/v1/data';
export const DomainRotate = 'cryhub/v1/rotate';
export const DomainChunk = 'cryhub/v1/chunk';
export const DomainSAS = 'cryhub/v1/sas';
export const DomainWatermark = 'cryhub/v1/watermark';
export const DomainDEKNonce = 'cryhub/v1/dek-nonce';
export const DomainTable = 'cryhub/v1/store/';

/** Vault 头相关域标签（移动端本地存储）。 */
export const DomainVaultHead = 'cryhub/v1/vault-head';

/** 协议常量（对齐 shared/wire/wire.go）。 */
export const PROTO_VERSION = 1;
export const MAX_FRAME_BYTES = 320 * 1024;
export const MAX_MESSAGE_BYTES = 64 * 1024;
export const CHUNK_SIZE = 256 * 1024;
export const CHUNK_OVERHEAD = 16;
export const MAX_FILE_BYTES = 2 * 1024 * 1024 * 1024;
export const MAX_MEMBERS = 128;
export const MAX_DEVICES = 2;
export const MAX_CHUNKS = Math.ceil(MAX_FILE_BYTES / CHUNK_SIZE);
export const MAX_NAME_BYTES = 512;

/** Data.kind 业务类型（1..12）。 */
export const KindText = 1;
export const KindFileOffer = 2;
export const KindFileChunk = 3;
export const KindFileEnd = 4;
export const KindFileCtrl = 5;
export const KindRecall = 6;
export const KindTyping = 7;
export const KindRead = 8;
export const KindRotate = 9;
export const KindPresenceExt = 10;
export const KindChannelMeta = 11;
export const KindDirectText = 12;
export const KindMin = KindText;
export const KindMax = KindDirectText;

/** 定向单播 target_id 白名单 / 必填 kind。 */
export const TARGET_ALLOWED_KINDS: ReadonlySet<number> = new Set([
  KindRotate,
  KindFileCtrl,
  KindRead,
  KindRecall,
  KindDirectText,
]);

export function isValidKind(kind: number): boolean {
  return Number.isInteger(kind) && kind >= KindMin && kind <= KindMax;
}

/** Ack 状态。 */
export const AckAccepted = 0;
export const AckRejected = 1;
export const AckRateLimited = 2;
export const AckNoPeer = 3;

/** Presence 状态。 */
export const PresenceOffline = 0;
export const PresenceOnline = 1;
export const PresenceAway = 2;

/** 终端类型。 */
export const TerminalDesktop = 'desktop';
export const TerminalMobile = 'mobile';

/** 能力位：bit0 续传、bit3 单聊文本。 */
export const CapabilityResume = 1 << 0;
export const CapabilityDirectText = 1 << 3;
export const MOBILE_CAPABILITIES = CapabilityResume | CapabilityDirectText;

/** Argon2id 默认参数（m=64MiB, t=3, p=2, out=32B, salt=32B）。 */
export const SALT_LEN = 32;
export const DEFAULT_ARGON = { memoryKiB: 64 * 1024, time: 3, threads: 2 } as const;

/** 文件传输常量。 */
export const CHUNK_STRIDE = CHUNK_SIZE + CHUNK_OVERHEAD;
export const MAX_CONCURRENT_INCOMING = 4;
export const SYNC_EVERY_CHUNKS = 16;
export const SYNC_EVERY_BYTES = 4 * 1024 * 1024;
export const MAX_VERIFY_RETRIES = 2;

/** FILE_CTRL action。 */
export const CtrlAccept = 1;
export const CtrlReject = 2;
export const CtrlCancel = 3;
export const CtrlBitmap = 4;
export const CtrlDone = 5;
export const CtrlBusy = 6;
export const CtrlDiskFull = 7;
export const CtrlRetryAll = 8;

/** OFFER.dekMode。 */
export const DEKModeChannelFileKey = 0;
export const DEKModeChannelRSA = 1;

/** 预览白名单与限制（附件与个人文件共用）。 */
export const PREVIEW_MAX_BYTES = 20 * 1024 * 1024;
export const PREVIEW_TEXT_MAX_BYTES = 1024 * 1024;
export const PREVIEW_IMAGE_EXTENSIONS = ['png', 'jpg', 'jpeg', 'gif', 'bmp', 'webp'] as const;
export const PREVIEW_TEXT_EXTENSIONS = ['txt'] as const;
export const PREVIEW_CSV_EXTENSIONS = ['csv'] as const;
export const PREVIEW_MARKDOWN_EXTENSIONS = ['md', 'markdown'] as const;
