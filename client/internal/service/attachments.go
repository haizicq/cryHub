package service

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"cryhub/client/internal/store"
	"cryhub/client/internal/transfer"
	"cryhub/shared/crypto"
	"cryhub/shared/wire"
)

// 附件预览/本地打开（docs/09 增补）：
//   - 附件元数据 + 加密状态查询（Attachment）；
//   - 图片/文本/CSV/Markdown 内联预览数据（内存读取，不落明文临时文件）；
//   - 其他格式/本地打开：入站解密到系统临时目录再调用本地软件，出站直接打开源文件；
//   - 临时明文缓存 TTL 默认 30 分钟，手动/次日/锁定/退出清理。

const (
	// previewMaxBytes 是内联预览/本地打开的上限（20 MiB，与前端 PREVIEW_MAX_BYTES 一致）。
	previewMaxBytes = 20 << 20
	// previewTextLimit 是文本类内联预览读取上限（1 MiB）。
	previewTextLimit = 1 << 20
)

// 预览类型取值。
const (
	PreviewKindImage       = "image"
	PreviewKindText        = "text"
	PreviewKindCSV         = "csv"
	PreviewKindMarkdown    = "markdown"
	PreviewKindUnsupported = "unsupported"
)

// EncryptionState 明确说明附件的加密/解密状态（不含密钥）。
type EncryptionState struct {
	Transport string `json:"transport"` // 固定 "e2ee"：传输全程端到端加密
	AtRest    string `json:"atRest"`    // encrypted（入站密文 blob）| plaintext-source（出站源文件）
	Preview   string `json:"preview"`   // plaintext-temp（入站解密临时副本）| plaintext-source（出站源文件）
}

// Attachment 是会话附件元数据 + 加密状态 + 预览能力。
type Attachment struct {
	ID          string          `json:"id"`
	ChannelID   string          `json:"channelId"`
	PeerID      *string         `json:"peerId"`
	MessageID   string          `json:"messageId"`
	SenderID    string          `json:"senderId"`
	Direction   string          `json:"direction"`
	State       string          `json:"state"`
	File        FileInfo        `json:"file"`
	CreatedAt   int64           `json:"createdAt"`
	PreviewKind string          `json:"previewKind"`
	Previewable bool            `json:"previewable"`
	Openable    bool            `json:"openable"`
	Encryption  EncryptionState `json:"encryption"`
}

// PreviewContent 是内联预览数据（不落盘）。
type PreviewContent struct {
	TransferID     string          `json:"transferId"`
	Kind           string          `json:"kind"`
	FileName       string          `json:"fileName"`
	MIME           *string         `json:"mime"`
	Size           int64           `json:"size"`
	Text           *string         `json:"text"`
	DataURL        *string         `json:"dataUrl"`
	Truncated      bool            `json:"truncated"`
	Encryption     EncryptionState `json:"encryption"`
	CacheExpiresAt *int64          `json:"cacheExpiresAt"`
}

// OpenLocalResult 是「调用本地软件打开」的结果。
type OpenLocalResult struct {
	TransferID string          `json:"transferId"`
	Opened     bool            `json:"opened"`
	TempPath   string          `json:"tempPath"`
	ExpiresAt  *int64          `json:"expiresAt"`
	Encryption EncryptionState `json:"encryption"`
}

// PreviewCacheCleanup 是预览临时缓存清理结果。
type PreviewCacheCleanup struct {
	RemovedFiles   int   `json:"removedFiles"`
	FreedBytes     int64 `json:"freedBytes"`
	RemainingFiles int   `json:"remainingFiles"`
	RemainingBytes int64 `json:"remainingBytes"`
	TTLMs          int64 `json:"ttlMs"`
	CleanedAt      int64 `json:"cleanedAt"`
}

// attachmentBackend 是 Transfers 访问 Core 附件能力的可选接口（不修改 TransferBackend）。
type attachmentBackend interface {
	AttachmentList(channelID string, peerID *string) ([]Attachment, error)
	PreviewTransfer(transferID string) (PreviewContent, error)
	OpenTransferLocal(transferID string) (OpenLocalResult, error)
	CleanupPreviewCache(olderThanMs *int64) (PreviewCacheCleanup, error)
}

// Attachments 对应 Transfers.Attachments(channelId, peerId)：当前会话附件列表（createdAt 降序）。
// peerId=null 表示群聊（peer_id=”），非 null 按对端 16 hex memberID 过滤。
func (t *Transfers) Attachments(channelID string, peerID *string) ([]Attachment, error) {
	b, ok := t.core.(attachmentBackend)
	if !ok {
		return nil, t.wrapErr(errNoManager)
	}
	out, err := b.AttachmentList(channelID, peerID)
	return out, t.wrapErr(err)
}

// PreviewContent 对应 Transfers.PreviewContent(transferId)：图片/文本/CSV/Markdown 内联预览。
func (t *Transfers) PreviewContent(transferID string) (PreviewContent, error) {
	b, ok := t.core.(attachmentBackend)
	if !ok {
		return PreviewContent{}, t.wrapErr(errNoManager)
	}
	out, err := b.PreviewTransfer(transferID)
	return out, t.wrapErr(err)
}

// OpenLocal 对应 Transfers.OpenLocal(transferId)：解密到临时目录（入站）或直接打开源文件（出站）并调用本地软件。
func (t *Transfers) OpenLocal(transferID string) (OpenLocalResult, error) {
	b, ok := t.core.(attachmentBackend)
	if !ok {
		return OpenLocalResult{}, t.wrapErr(errNoManager)
	}
	out, err := b.OpenTransferLocal(transferID)
	return out, t.wrapErr(err)
}

// CleanupPreviewCache 对应 Transfers.CleanupPreviewCache(olderThanMs)：清理过期/指定的预览临时明文文件。
func (t *Transfers) CleanupPreviewCache(olderThanMs *int64) (PreviewCacheCleanup, error) {
	b, ok := t.core.(attachmentBackend)
	if !ok {
		return PreviewCacheCleanup{}, t.wrapErr(errNoManager)
	}
	out, err := b.CleanupPreviewCache(olderThanMs)
	return out, t.wrapErr(err)
}

// AttachmentList 实现 attachmentBackend：读取当前空间库中该信道的附件记录。
func (c *Core) AttachmentList(channelID string, peerID *string) ([]Attachment, error) {
	c.Touch()
	if !wire.ValidChannelID(channelID) {
		return nil, NewAppError(CodeChannelInvalid, "信道 ID 无效")
	}
	st, selfID, _, err := c.attachmentStore()
	if err != nil {
		return nil, err
	}
	var wantPeer string
	groupOnly := true
	if peerID != nil {
		norm, perr := parseMemberID(*peerID)
		if perr != nil {
			return nil, NewAppError(CodeInternal, "成员 ID 无效")
		}
		wantPeer = norm
		groupOnly = false
	}
	ch, err := st.GetChannel(channelID)
	if err != nil {
		return nil, NewAppError(CodeInternal, "信道不存在")
	}
	recs, err := st.ListFiles(ch.PK)
	if err != nil {
		return nil, WrapError(err)
	}
	out := make([]Attachment, 0, len(recs))
	for _, rec := range recs {
		if groupOnly {
			if rec.PeerID != "" {
				continue
			}
		} else if !strings.EqualFold(rec.PeerID, wantPeer) {
			continue
		}
		out = append(out, attachmentFromRecord(rec, channelID, selfID))
	}
	return out, nil
}

func (c *Core) attachmentStore() (st *store.Store, selfID string, blobKey []byte, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.state != StateUnlocked || c.st == nil || c.vault == nil {
		return nil, "", nil, NewAppError(CodeInternal, "保险库已锁定")
	}
	return c.st, c.selfID, append([]byte(nil), c.vault.BlobKey...), nil
}

func attachmentFromRecord(rec store.FileRecord, channelID, selfID string) Attachment {
	peerID := ""
	if rec.PeerID != "" {
		peerID = strings.ToLower(rec.PeerID)
	}
	var peerPtr *string
	if peerID != "" {
		p := peerID
		peerPtr = &p
	}
	senderID := rec.SenderID
	if senderID == "" && rec.Dir == store.DirOut {
		senderID = selfID
	}
	direction := "in"
	if rec.Dir == store.DirOut {
		direction = "out"
	}
	state := recordStateName(rec.State)
	kind := classifyPreviewKind(rec.Name)
	previewable := state == transfer.StateDone && rec.Size <= previewMaxBytes && kind != PreviewKindUnsupported
	msgID := ""
	if len(rec.MessageID) == 16 {
		msgID = hex.EncodeToString(rec.MessageID)
	}
	var mimePtr *string
	if rec.MIME != "" {
		m := rec.MIME
		mimePtr = &m
	}
	return Attachment{
		ID:          hex.EncodeToString(rec.FileID[:]),
		ChannelID:   channelID,
		PeerID:      peerPtr,
		MessageID:   msgID,
		SenderID:    senderID,
		Direction:   direction,
		State:       state,
		File:        FileInfo{ID: hex.EncodeToString(rec.FileID[:]), Name: rec.Name, Size: rec.Size, Mime: mimePtr, Blake3: hex.EncodeToString(rec.BLAKE3), TotalChunks: int(rec.Chunks)},
		CreatedAt:   rec.CreatedAt * 1000,
		PreviewKind: kind,
		Previewable: previewable,
		Openable:    state == transfer.StateDone,
		Encryption:  encryptionStateFor(rec.Dir),
	}
}

func encryptionStateFor(dir int) EncryptionState {
	if dir == store.DirOut {
		return EncryptionState{Transport: "e2ee", AtRest: "plaintext-source", Preview: "plaintext-source"}
	}
	return EncryptionState{Transport: "e2ee", AtRest: "encrypted", Preview: "plaintext-temp"}
}

func recordStateName(state int) string {
	switch state {
	case store.FileStateDone:
		return transfer.StateDone
	case store.FileStateFailed:
		return transfer.StateFailed
	case store.FileStateCanceled:
		return transfer.StateCanceled
	case store.FileStateSending:
		return transfer.StateOffering
	default:
		return transfer.StateQueued
	}
}

func classifyPreviewKind(name string) string {
	ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(name), "."))
	switch ext {
	case "png", "jpg", "jpeg", "gif", "webp", "bmp", "avif", "svg":
		return PreviewKindImage
	case "csv":
		return PreviewKindCSV
	case "md", "markdown":
		return PreviewKindMarkdown
	case "txt", "log", "json", "ts", "tsx", "js", "jsx", "go", "css", "html", "htm", "xml", "yml", "yaml", "toml", "ini", "cfg", "conf", "sh", "bat", "ps1":
		return PreviewKindText
	default:
		return PreviewKindUnsupported
	}
}

func imageMIMEFor(name, recordMIME string) string {
	if strings.HasPrefix(strings.ToLower(recordMIME), "image/") {
		return strings.ToLower(recordMIME)
	}
	switch strings.ToLower(strings.TrimPrefix(filepath.Ext(name), ".")) {
	case "png":
		return "image/png"
	case "jpg", "jpeg":
		return "image/jpeg"
	case "gif":
		return "image/gif"
	case "webp":
		return "image/webp"
	case "bmp":
		return "image/bmp"
	case "avif":
		return "image/avif"
	case "svg":
		return "image/svg+xml"
	default:
		return "application/octet-stream"
	}
}

// resolveAttachmentRecord 按 transferID（32 hex）反查文件记录（无需联网/不解锁传输管理器）。
func (c *Core) resolveAttachmentRecord(transferID string) (store.FileRecord, []byte, error) {
	st, _, blobKey, err := c.attachmentStore()
	if err != nil {
		return store.FileRecord{}, nil, err
	}
	id := strings.ToLower(strings.TrimSpace(transferID))
	raw, derr := hex.DecodeString(id)
	if derr != nil || len(raw) != 16 {
		return store.FileRecord{}, nil, NewAppError(CodeInternal, "传输不存在")
	}
	_, senderID, ferr := st.FindFileChannel(raw)
	if ferr != nil {
		return store.FileRecord{}, nil, NewAppError(CodeInternal, "传输不存在")
	}
	rec, gerr := st.GetFile(senderID, raw)
	if gerr != nil {
		return store.FileRecord{}, nil, NewAppError(CodeInternal, "传输不存在")
	}
	return *rec, blobKey, nil
}

// PreviewTransfer 实现 attachmentBackend：内联预览图片/文本/CSV/Markdown。
func (c *Core) PreviewTransfer(transferID string) (PreviewContent, error) {
	c.Touch()
	rec, blobKey, err := c.resolveAttachmentRecord(transferID)
	if err != nil {
		return PreviewContent{}, err
	}
	defer crypto.Zero(blobKey)
	if rec.State != store.FileStateDone {
		return PreviewContent{}, NewAppError(CodeInternal, "传输未完成，无法预览")
	}
	if rec.Size > previewMaxBytes {
		return PreviewContent{}, NewAppError(CodeInternal, "文件超过 20 MiB，仅支持另存为或本地打开")
	}
	kind := classifyPreviewKind(rec.Name)
	if kind == PreviewKindUnsupported {
		return PreviewContent{}, NewAppError(CodeInternal, "该文件类型不支持内联预览，请使用本地软件打开")
	}
	var mimePtr *string
	if rec.MIME != "" {
		m := rec.MIME
		mimePtr = &m
	}
	out := PreviewContent{
		TransferID: strings.ToLower(strings.TrimSpace(transferID)),
		Kind:       kind,
		FileName:   rec.Name,
		MIME:       mimePtr,
		Size:       rec.Size,
		Encryption: encryptionStateFor(rec.Dir),
	}
	switch kind {
	case PreviewKindImage:
		data, rerr := readRecordPrefix(rec, blobKey, 0)
		if rerr != nil {
			return PreviewContent{}, rerr
		}
		dataURL := "data:" + imageMIMEFor(rec.Name, rec.MIME) + ";base64," + base64.StdEncoding.EncodeToString(data)
		out.DataURL = &dataURL
	default:
		data, rerr := readRecordPrefix(rec, blobKey, previewTextLimit)
		if rerr != nil {
			return PreviewContent{}, rerr
		}
		truncated := rec.Size > previewTextLimit
		text := strings.ToValidUTF8(string(data), "\uFFFD")
		if truncated && strings.HasSuffix(text, "\uFFFD") {
			text = strings.TrimSuffix(text, "\uFFFD")
		}
		text = strings.TrimPrefix(text, "\uFEFF")
		out.Text = &text
		out.Truncated = truncated
	}
	return out, nil
}

// OpenTransferLocal 实现 attachmentBackend：入站解密到临时目录后调用本地软件；出站直接打开源文件。
func (c *Core) OpenTransferLocal(transferID string) (OpenLocalResult, error) {
	c.Touch()
	rec, blobKey, err := c.resolveAttachmentRecord(transferID)
	if err != nil {
		return OpenLocalResult{}, err
	}
	defer crypto.Zero(blobKey)
	if rec.State != store.FileStateDone {
		return OpenLocalResult{}, NewAppError(CodeInternal, "传输未完成，无法打开")
	}
	if c.opts.OpenLocalFile == nil {
		return OpenLocalResult{}, NewAppError(CodeInternal, "当前环境不支持调用本地软件打开")
	}
	id := strings.ToLower(strings.TrimSpace(transferID))
	enc := encryptionStateFor(rec.Dir)
	if rec.Dir == store.DirOut {
		info, statErr := os.Stat(rec.BlobPath)
		if statErr != nil || !info.Mode().IsRegular() {
			return OpenLocalResult{}, NewAppError(CodeInternal, "文件不存在或已被移动")
		}
		if openErr := c.opts.OpenLocalFile(rec.BlobPath); openErr != nil {
			return OpenLocalResult{}, NewAppError(CodeInternal, "无法调用本地软件打开文件")
		}
		return OpenLocalResult{TransferID: id, Opened: true, TempPath: rec.BlobPath, ExpiresAt: nil, Encryption: enc}, nil
	}

	c.mu.Lock()
	spaceID := c.spaceID
	c.mu.Unlock()
	now := c.opts.Now()
	// 先清理已过期的临时明文（TTL）。
	c.preview.purgeBefore(spaceID, now.Add(-c.preview.TTL()), false)

	ext := filepath.Ext(rec.Name)
	f, tempPath, cerr := c.preview.createTemp(spaceID, id, ext)
	if cerr != nil {
		return OpenLocalResult{}, NewAppError(CodeInternal, "无法创建临时预览文件")
	}
	cleanupOnFail := true
	defer func() {
		if cleanupOnFail {
			_ = f.Close()
			_ = os.Remove(tempPath)
		}
	}()
	if werr := writeRecordPlain(f, rec, blobKey); werr != nil {
		return OpenLocalResult{}, werr
	}
	if serr := f.Sync(); serr != nil {
		return OpenLocalResult{}, NewAppError(CodeInternal, "无法写入临时预览文件")
	}
	if cerr := f.Close(); cerr != nil {
		return OpenLocalResult{}, NewAppError(CodeInternal, "无法写入临时预览文件")
	}
	if openErr := c.opts.OpenLocalFile(tempPath); openErr != nil {
		return OpenLocalResult{}, NewAppError(CodeInternal, "无法调用本地软件打开文件")
	}
	cleanupOnFail = false
	expiresAt := now.Add(c.preview.TTL()).UnixMilli()
	return OpenLocalResult{TransferID: id, Opened: true, TempPath: tempPath, ExpiresAt: &expiresAt, Encryption: enc}, nil
}

// CleanupPreviewCache 实现 attachmentBackend：清理预览临时明文文件。
// olderThanMs 为 nil/负数 → 按默认 TTL（30 分钟）；0 → 清空全部；否则按给定毫秒阈值。
func (c *Core) CleanupPreviewCache(olderThanMs *int64) (PreviewCacheCleanup, error) {
	c.Touch()
	now := c.opts.Now()
	c.mu.Lock()
	spaceID := c.spaceID
	c.mu.Unlock()
	ttl := c.preview.TTL()
	var removed int
	var freed int64
	var remaining int
	var remainingBytes int64
	switch {
	case olderThanMs != nil && *olderThanMs == 0:
		removed, freed, remaining, remainingBytes = c.preview.purgeBefore(spaceID, now, true)
	case olderThanMs != nil && *olderThanMs > 0:
		cutoff := now.Add(-time.Duration(*olderThanMs) * time.Millisecond)
		removed, freed, remaining, remainingBytes = c.preview.purgeBefore(spaceID, cutoff, false)
	default:
		removed, freed, remaining, remainingBytes = c.preview.purgeBefore(spaceID, now.Add(-ttl), false)
	}
	return PreviewCacheCleanup{
		RemovedFiles:   removed,
		FreedBytes:     freed,
		RemainingFiles: remaining,
		RemainingBytes: remainingBytes,
		TTLMs:          ttl.Milliseconds(),
		CleanedAt:      now.UnixMilli(),
	}, nil
}

// readRecordPrefix 读取记录明文的前 limit 字节（limit<=0 表示读取全部）。
func readRecordPrefix(rec store.FileRecord, blobKey []byte, limit int64) ([]byte, error) {
	var buf bytes.Buffer
	if rec.Dir == store.DirOut {
		f, err := os.Open(rec.BlobPath)
		if err != nil {
			return nil, NewAppError(CodeInternal, "文件不存在或已被移动")
		}
		defer f.Close()
		if limit <= 0 {
			if _, err := buf.ReadFrom(f); err != nil {
				return nil, NewAppError(CodeInternal, "读取文件失败")
			}
			return buf.Bytes(), nil
		}
		tmp := make([]byte, 32*1024)
		for int64(buf.Len()) < limit {
			want := limit - int64(buf.Len())
			if want > int64(len(tmp)) {
				want = int64(len(tmp))
			}
			n, err := f.Read(tmp[:want])
			if n > 0 {
				buf.Write(tmp[:n])
			}
			if err != nil {
				break
			}
		}
		return buf.Bytes(), nil
	}
	blob, err := transfer.OpenBlob(resolveInboundBlobPath(rec), blobKey)
	if err != nil {
		return nil, NewAppError(CodeInternal, "文件不存在或已被移动")
	}
	defer blob.Close()
	for i := uint32(0); i < rec.Chunks; i++ {
		n := chunkPlainLen(rec.Size, i)
		if n <= 0 {
			break
		}
		chunk := make([]byte, n)
		got, rerr := blob.ReadChunkPlain(i, chunk)
		if rerr != nil {
			return nil, NewAppError(CodeInternal, "读取文件失败")
		}
		if got < n {
			chunk = chunk[:got]
		}
		if limit > 0 && int64(buf.Len()+len(chunk)) > limit {
			need := int(limit) - buf.Len()
			if need > 0 {
				buf.Write(chunk[:need])
			}
			break
		}
		buf.Write(chunk)
		if limit > 0 && int64(buf.Len()) >= limit {
			break
		}
	}
	return buf.Bytes(), nil
}

// writeRecordPlain 把记录明文逐块写入 w（不落额外临时状态）。
func writeRecordPlain(w *os.File, rec store.FileRecord, blobKey []byte) error {
	if rec.Dir == store.DirOut {
		in, err := os.Open(rec.BlobPath)
		if err != nil {
			return NewAppError(CodeInternal, "文件不存在或已被移动")
		}
		defer in.Close()
		buf := make([]byte, 64*1024)
		for {
			n, rerr := in.Read(buf)
			if n > 0 {
				if _, werr := w.Write(buf[:n]); werr != nil {
					return NewAppError(CodeInternal, "无法写入临时预览文件")
				}
			}
			if rerr != nil {
				if rerr == io.EOF {
					break
				}
				return NewAppError(CodeInternal, "读取文件失败")
			}
		}
		return nil
	}
	blob, err := transfer.OpenBlob(resolveInboundBlobPath(rec), blobKey)
	if err != nil {
		return NewAppError(CodeInternal, "文件不存在或已被移动")
	}
	defer blob.Close()
	for i := uint32(0); i < rec.Chunks; i++ {
		n := chunkPlainLen(rec.Size, i)
		if n <= 0 {
			break
		}
		chunk := make([]byte, n)
		got, rerr := blob.ReadChunkPlain(i, chunk)
		if rerr != nil {
			return NewAppError(CodeInternal, "解密文件失败")
		}
		if got > 0 {
			if _, werr := w.Write(chunk[:got]); werr != nil {
				return NewAppError(CodeInternal, "无法写入临时预览文件")
			}
		}
	}
	return nil
}

func chunkPlainLen(size int64, index uint32) int {
	off := int64(index) * transfer.ChunkSize
	rest := size - off
	if rest <= 0 {
		return 0
	}
	if rest > transfer.ChunkSize {
		return transfer.ChunkSize
	}
	return int(rest)
}

// resolveInboundBlobPath 按 BlobPaths 定位入站 blob 实际文件（记录可能存 .bin 或 .part）。
func resolveInboundBlobPath(rec store.FileRecord) string {
	if _, err := os.Stat(rec.BlobPath); err == nil {
		return rec.BlobPath
	}
	root := filepath.Dir(filepath.Dir(rec.BlobPath))
	part, final := transfer.BlobPaths(root, rec.FileID)
	if _, err := os.Stat(final); err == nil {
		return final
	}
	if _, err := os.Stat(part); err == nil {
		return part
	}
	return rec.BlobPath
}
