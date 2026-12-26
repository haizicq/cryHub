// Package transfer 实现 CryHub 文件传输子协议（docs/03 §7）。
//
// 职责边界：
//   - 只处理明文载荷（OFFER/CHUNK/END/CTRL）的编解码、分块、位图续传、落盘重加密；
//   - Data 帧的加密/签名/路由由 relayclient 负责（transfer 只依赖 Transport 接口）；
//   - 元数据持久化通过 Store 接口（*store.Store 满足），blob 落盘用本地 BlobKey 重加密。
//
// 安全不变量：
//   - 不产生明文临时文件；接收块解密后仅在内存停留一个块，立即用本地 BlobKey 重加密写入 .part；
//   - 文件名/MIME 只在加密载荷与加密列中出现；日志不打印明文或密钥。
package transfer

import "cryhub/shared/wire"

// 分块参数（docs/03 §7：固定 256 KiB 明文，密文 +16B tag）。
const (
	// ChunkSize 是明文块大小。
	ChunkSize = wire.ChunkSize
	// ChunkOverhead 是 XChaCha20-Poly1305 tag 长度。
	ChunkOverhead = 16
	// ChunkStride 是 blob 中固定块步长（满块 + tag），保证随机写入与断点续传。
	ChunkStride = ChunkSize + ChunkOverhead
	// MaxFileBytes 是单文件默认上限（2 GiB）。
	MaxFileBytes = wire.MaxFileBytes
	// MaxConcurrentIncoming 是同时接收的文件数（docs/03 §7）。
	MaxConcurrentIncoming = 4
	// SyncEveryChunks 是每 N 块 fsync 一次 blob 后再更新位图（docs/04 §5）。
	SyncEveryChunks = 16
	// SyncEveryBytes 是 fsync 的字节阈值（4 MiB）。
	SyncEveryBytes = 4 << 20
	// MaxNameBytes 是文件名长度上限（载荷 nameLen 为 u16）。
	MaxNameBytes = 512
	// MaxVerifyRetries 是 FILE_END 校验失败后的全量重传次数上限。
	MaxVerifyRetries = 2
)

// FILE_CTRL action（docs/03 §4 kind=5）。
const (
	CtrlAccept   byte = 1
	CtrlReject   byte = 2
	CtrlCancel   byte = 3
	CtrlBitmap   byte = 4
	CtrlDone     byte = 5
	CtrlBusy     byte = 6
	CtrlDiskFull byte = 7
	CtrlRetryAll byte = 8
)

// DEK 分发模式（OFFER.dekMode）。
const (
	DEKModeChannelFileKey byte = 0 // wrappedDEK = AEAD(channelFileKey)（旧版对称模式）
	DEKModeChannelRSA     byte = 1 // rsaWrappedDEK = RSA私钥加密(DEK)，接收方用信道RSA公钥解密
)

// 传输状态（与 docs/09 TransferState 一致）。
const (
	StateQueued       = "queued"
	StateOffering     = "offering"
	StateTransferring = "transferring"
	StatePaused       = "paused"
	StateVerifying    = "verifying"
	StateDone         = "done"
	StateFailed       = "failed"
	StateCanceled     = "canceled"
)
