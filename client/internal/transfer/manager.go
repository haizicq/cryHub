package transfer

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"lukechampine.com/blake3"

	"cryhub/client/internal/store"
	"cryhub/shared/crypto"
	"cryhub/shared/ids"
	"cryhub/shared/wire"
)

// Store 是 transfer 需要的持久化能力（*store.Store 直接满足）。
type Store interface {
	UpsertFile(store.FileRecord) error
	GetFile(senderID string, fileID []byte) (*store.FileRecord, error)
	ListFiles(channelPK int64) ([]store.FileRecord, error)
	UpdateFileProgress(senderID string, fileID []byte, bitmap []byte, state int) error
	DeleteFile(senderID string, fileID []byte) error
}

// Transport 是 Data 帧收发能力（*relayclient.Client 通过适配满足）。
// 实现方负责加密/签名/路由；transfer 只提供明文载荷。
type Transport interface {
	SendFileData(kind uint32, payload []byte, targetID []byte) error
	SelfMemberID() []byte
}

// AppError 与 docs/09 §5 的 AppError 同形（由 service 层直接透传）。
type AppError struct {
	Code         string `json:"code"`
	Message      string `json:"message"`
	Retryable    bool   `json:"retryable"`
	RetryAfterMs *int64 `json:"retryAfterMs"`
}

// FileInfo 对应 docs/09 DTO。
type FileInfo struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Size        int64  `json:"size"`
	MIME        string `json:"mime"`
	BLAKE3      string `json:"blake3"`
	TotalChunks uint32 `json:"totalChunks"`
}

// Transfer 对应 docs/09 DTO（字段名与 types.ts 一致）。
type Transfer struct {
	ID          string    `json:"id"`
	ChannelID   string    `json:"channelId"`
	MessageID   string    `json:"messageId"`
	File        FileInfo  `json:"file"`
	Direction   string    `json:"direction"`
	State       string    `json:"state"`
	BytesDone   int64     `json:"bytesDone"`
	BytesTotal  int64     `json:"bytesTotal"`
	ChunksDone  uint32    `json:"chunksDone"`
	ChunksTotal uint32    `json:"chunksTotal"`
	Error       *AppError `json:"error"`
	// PeerID 是单聊归属对端 memberID（16 hex）；群聊为 nil（JSON null）。
	PeerID *string `json:"peerId"`
	// Thumbnail 是可选图片缩略图 data URL（大图未完成前快速展示）。
	Thumbnail string `json:"thumbnail,omitempty"`
	// CreatedAt 是创建时间（Unix 毫秒；FileRecord.CreatedAt 秒 * 1000）。
	CreatedAt int64 `json:"createdAt"`
	// SenderID 是发送者 memberID（16 hex；出站为自己）。
	SenderID string `json:"senderId"`
}

// Config 是 Manager 的构造参数。
type Config struct {
	ChannelID string
	ChannelPK int64
	Store     Store
	Transport Transport
	FilesDir  string
	// BlobKey 是本地 blob 包裹密钥（32B，由 Vault MasterKey 派生）。
	BlobKey []byte
	// ChannelKey 是当前信道密钥（用于旧版对称 DEK 解包）。
	ChannelKey []byte
	KeyID      uint32
	// ChatPrivateKeyPEM / ChatPublicKeyPEM 是信道独立聊天 RSA 密钥：
	// 发送方用私钥加密 DEK，接收方用公钥解密。
	ChatPrivateKeyPEM string
	ChatPublicKeyPEM  string
	// MaxFileBytes 单文件上限，默认 2 GiB。
	MaxFileBytes int64
	// RequireManualAccept 为 true 时收到 OFFER 先入队，等 UI Accept；默认 false 自动接收。
	RequireManualAccept bool
	// PeerAvailable 返回目标当前是否可投递（nil 表示不限制）。
	// 目标离线时文件传输保持 queued，待成员上线/连接恢复后自动重发 OFFER。
	PeerAvailable func(peerID string) bool
	// AutoReceiveMaxBytes 返回自动接收的图片/文件单文件大小上限（字节）；再由 RequireManualAccept 全局强制手动。
	// nil 时默认 10 MiB（向后兼容）。
	AutoReceiveMaxBytes func() int64
	// CtrlTimeout 是等待对端 FILE_CTRL 的上限（默认 30s）。
	CtrlTimeout time.Duration
	// StalledAfter 是接收方无新块多久标记 stalled（默认 90s）。
	StalledAfter time.Duration
	// BusyRetry 是收到 FILE_CTRL(busy) 后的重试间隔（默认 2s）。
	BusyRetry time.Duration
	// EndRetryInterval 是未收到 CTRL 时重发 FILE_END 的间隔（默认 3s，应对丢包/限流）。
	EndRetryInterval time.Duration
	Now              func() time.Time
	Emit             func(Transfer)
	// EmitState 仅在 state 变化时回调（对应 transfer:state）；payload 为同一完整 DTO。
	EmitState func(Transfer)
}

type outgoing struct {
	rec      store.FileRecord
	offer    *Offer
	dek      []byte
	path     string
	src      source
	sent     Bitmap
	state    string
	lastCtrl time.Time
	accepted bool
	endTries int
	err      *AppError
}

// finish 清理发送方密钥与内容源（终态时调用，可重复）。
func (o *outgoing) finish() {
	crypto.Zero(o.dek)
	if o.src != nil {
		_ = o.src.Close()
		o.src = nil
	}
}

type incoming struct {
	rec       store.FileRecord
	offer     *Offer
	blob      *Blob
	bm        Bitmap
	state     string
	accepted  bool
	lastChunk time.Time
	sinceSync int
	bytesSync int64
	retries   int
	err       *AppError
}

// Manager 是单信道的文件传输状态机（发送 + 接收）。
type Manager struct {
	cfg Config

	mu        sync.Mutex
	out       map[string]*outgoing
	in        map[string]*incoming
	lastState map[string]string
	wg        sync.WaitGroup
	closed    bool
}

// New 构造 Manager。
func New(cfg Config) (*Manager, error) {
	if cfg.Store == nil || cfg.Transport == nil {
		return nil, errors.New("transfer: store and transport required")
	}
	if len(cfg.BlobKey) != 32 || len(cfg.ChannelKey) != 32 {
		return nil, errors.New("transfer: blob key and channel key must be 32 bytes")
	}
	if cfg.FilesDir == "" {
		return nil, errors.New("transfer: files dir required")
	}
	if cfg.MaxFileBytes <= 0 {
		cfg.MaxFileBytes = MaxFileBytes
	}
	if cfg.CtrlTimeout <= 0 {
		cfg.CtrlTimeout = 30 * time.Second
	}
	if cfg.StalledAfter <= 0 {
		cfg.StalledAfter = 90 * time.Second
	}
	if cfg.BusyRetry <= 0 {
		cfg.BusyRetry = 2 * time.Second
	}
	if cfg.EndRetryInterval <= 0 {
		cfg.EndRetryInterval = 3 * time.Second
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	m := &Manager{cfg: cfg, out: map[string]*outgoing{}, in: map[string]*incoming{}, lastState: map[string]string{}}
	m.restorePendingOutgoing()
	return m, nil
}

// Inbound 是 relayclient 解密后交给 transfer 的一条文件类 Data 帧。
type Inbound struct {
	SenderID []byte
	KeyID    uint32
	MsgID    []byte
	Kind     uint32
	TS       int64
	TargetID []byte
	Payload  []byte
}

func transferID(fileID [16]byte) string { return hex.EncodeToString(fileID[:]) }

func selfIDHex(id []byte) string { return hex.EncodeToString(id) }

func (m *Manager) emit(t Transfer) {
	if m.cfg.Emit != nil {
		m.cfg.Emit(t)
	}
	if m.cfg.EmitState == nil {
		return
	}
	m.mu.Lock()
	prev, seen := m.lastState[t.ID]
	changed := !seen || prev != t.State
	if changed {
		m.lastState[t.ID] = t.State
	}
	m.mu.Unlock()
	if changed {
		m.cfg.EmitState(t)
	}
}

func (m *Manager) fail(msg string) *AppError {
	return &AppError{Code: "INTERNAL", Message: msg, Retryable: false}
}

// Send 发送一批本地文件（群聊），返回已入队的传输 DTO。不复制明文：发送时按块读取源文件。
func (m *Manager) Send(paths []string) ([]Transfer, error) {
	return m.sendPaths(paths, "")
}

// SendDirect 发送一批单聊本地文件到对端 peerID（8B memberID hex）。
// OFFER 尾部携带目标 peerID，非目标成员客户端静默忽略。
func (m *Manager) SendDirect(peerID string, paths []string) ([]Transfer, error) {
	peerID = strings.ToLower(strings.TrimSpace(peerID))
	if len(mustHex(peerID)) != 8 {
		return nil, errors.New("transfer: invalid peer id")
	}
	return m.sendPaths(paths, peerID)
}

func (m *Manager) sendPaths(paths []string, peerID string) ([]Transfer, error) {
	if len(paths) == 0 {
		return nil, errors.New("transfer: no paths")
	}
	var created []Transfer
	for _, p := range paths {
		abs, err := filepath.Abs(p)
		if err != nil {
			return created, err
		}
		st, err := os.Stat(abs)
		if err != nil {
			return created, err
		}
		if !st.Mode().IsRegular() {
			return created, fmt.Errorf("transfer: %s is not a regular file", filepath.Base(abs))
		}
		if st.Size() > m.cfg.MaxFileBytes {
			return created, fmt.Errorf("transfer: file exceeds %d bytes", m.cfg.MaxFileBytes)
		}
		sum, err := hashFile(abs)
		if err != nil {
			return created, err
		}
		f, err := os.Open(abs)
		if err != nil {
			return created, err
		}
		var h [32]byte
		copy(h[:], sum)
		c := &Content{Name: filepath.Base(abs), Size: st.Size(), BLAKE3: h, Thumbnail: makeImageThumbnail(abs), src: &fileSource{f: f}}
		tr, err := m.sendContent(c, abs, peerID)
		if err != nil {
			c.Close()
			return created, err
		}
		created = append(created, tr)
	}
	return created, nil
}

// SendContent 把一份已完成内容（如 OpenContent 得到的入站文件）重新加密发到本信道。
// 用于 F3「转发到其他信道」：源 Manager.OpenContent → 目标 Manager.SendContent，全程无明文临时文件。
func (m *Manager) SendContent(c *Content) (Transfer, error) {
	if c == nil || c.src == nil {
		return Transfer{}, errors.New("transfer: empty content")
	}
	if c.Size < 0 || c.Size > m.cfg.MaxFileBytes {
		c.Close()
		return Transfer{}, fmt.Errorf("transfer: content exceeds %d bytes", m.cfg.MaxFileBytes)
	}
	tr, err := m.sendContent(c, "", "")
	if err != nil {
		c.Close()
		return Transfer{}, err
	}
	return tr, nil
}

// SendDirectContent 把一份已完成内容重新加密发到单聊（peerID 为目标 memberID）。
func (m *Manager) SendDirectContent(peerID string, c *Content) (Transfer, error) {
	peerID = strings.ToLower(strings.TrimSpace(peerID))
	if len(mustHex(peerID)) != 8 {
		return Transfer{}, errors.New("transfer: invalid peer id")
	}
	if c == nil || c.src == nil {
		return Transfer{}, errors.New("transfer: empty content")
	}
	if c.Size < 0 || c.Size > m.cfg.MaxFileBytes {
		c.Close()
		return Transfer{}, fmt.Errorf("transfer: content exceeds %d bytes", m.cfg.MaxFileBytes)
	}
	tr, err := m.sendContent(c, "", peerID)
	if err != nil {
		c.Close()
		return Transfer{}, err
	}
	return tr, nil
}

func (m *Manager) sendContent(c *Content, path, peerID string) (Transfer, error) {
	var fileID [16]byte
	if _, err := rand.Read(fileID[:]); err != nil {
		return Transfer{}, err
	}
	dek := make([]byte, 32)
	if _, err := rand.Read(dek[:]); err != nil {
		return Transfer{}, err
	}
	chunks := uint32(0)
	if c.Size > 0 {
		chunks = uint32((c.Size + ChunkSize - 1) / ChunkSize)
	}
	fileKey := crypto.FileKey(m.cfg.ChannelKey, m.cfg.KeyID)
	offer := &Offer{
		FileID: fileID, Name: c.Name, Size: uint64(c.Size),
		TotalChunks: chunks,
	}
	if m.cfg.ChatPrivateKeyPEM != "" && m.cfg.ChatPublicKeyPEM != "" {
		wrapped, werr := crypto.WrapDEKWithPrivateKey(m.cfg.ChatPrivateKeyPEM, dek)
		crypto.Zero(fileKey)
		if werr != nil {
			crypto.Zero(dek)
			return Transfer{}, werr
		}
		offer.DEKMode = DEKModeChannelRSA
		offer.RSAWrappedDEK = wrapped
	} else {
		wrapped, werr := crypto.WrapDEK(fileKey, dek, fileID[:])
		crypto.Zero(fileKey)
		if werr != nil {
			crypto.Zero(dek)
			return Transfer{}, werr
		}
		offer.DEKMode = DEKModeChannelFileKey
		offer.WrappedDEK = wrapped
	}
	offer.BLAKE3 = c.BLAKE3
	if len(c.Thumbnail) > 0 && len(c.Thumbnail) <= MaxThumbnailBytes {
		offer.Thumbnail = append([]byte(nil), c.Thumbnail...)
	}
	if peerID != "" {
		offer.PeerID = append([]byte(nil), mustHex(peerID)...)
	}
	rec := store.FileRecord{
		FileID: fileID, SenderID: selfIDHex(m.cfg.Transport.SelfMemberID()), PeerID: peerID,
		ChannelPK: m.cfg.ChannelPK, BlobPath: path, Size: c.Size, Chunks: chunks,
		Bitmap: NewBitmap(chunks), State: store.FileStateSending, Dir: store.DirOut,
		Name: c.Name, MIME: "application/octet-stream", BLAKE3: append([]byte(nil), c.BLAKE3[:]...),
		CreatedAt: m.cfg.Now().Unix(),
	}
	if err := m.cfg.Store.UpsertFile(rec); err != nil {
		crypto.Zero(dek)
		return Transfer{}, err
	}
	o := &outgoing{rec: rec, offer: offer, dek: dek, path: path, src: c.src, sent: NewBitmap(chunks), state: StateOffering, lastCtrl: m.cfg.Now()}
	if !m.canDeliver(peerID) {
		o.state = StateQueued
		o.rec.State = store.FileStateQueued
	}
	m.mu.Lock()
	id := transferID(fileID)
	m.out[id] = o
	m.mu.Unlock()
	if o.state == StateQueued {
		_ = m.cfg.Store.UpsertFile(o.rec)
		m.mu.Lock()
		snapshot := m.snapshotOutLocked(o)
		m.mu.Unlock()
		m.emit(snapshot)
		return snapshot, nil
	}
	if err := m.sendOffer(id); err != nil {
		// 会话不可用/对方离线：保持待发送（queued），上线后自动重发 OFFER，不直接判失败。
		m.mu.Lock()
		o.state = StateQueued
		o.rec.State = store.FileStateQueued
		o.lastCtrl = m.cfg.Now()
		snapshot := m.snapshotOutLocked(o)
		recQueued := o.rec
		m.mu.Unlock()
		_ = m.cfg.Store.UpsertFile(recQueued)
		m.emit(snapshot)
		return snapshot, nil
	}
	m.mu.Lock()
	rec = o.rec
	snapshot := m.transferOf(rec, StateOffering, 0, 0, nil)
	m.mu.Unlock()
	m.emit(snapshot)
	return snapshot, nil
}

// canDeliver 判断目标当前是否可投递（未配置判定函数时默认可投递）。
func (m *Manager) canDeliver(peerID string) bool {
	if m.cfg.PeerAvailable == nil {
		return true
	}
	return m.cfg.PeerAvailable(peerID)
}

// FlushQueued 在成员上线/连接恢复时重发排队中的 OFFER。
func (m *Manager) FlushQueued() {
	m.mu.Lock()
	ids := make([]string, 0)
	for id, o := range m.out {
		if o.state != StateQueued || !m.canDeliver(o.rec.PeerID) {
			continue
		}
		o.state = StateOffering
		o.lastCtrl = m.cfg.Now()
		ids = append(ids, id)
	}
	m.mu.Unlock()
	for _, id := range ids {
		m.mu.Lock()
		o := m.out[id]
		if o == nil {
			m.mu.Unlock()
			continue
		}
		snapshot := m.snapshotOutLocked(o)
		m.mu.Unlock()
		m.emit(snapshot)
		if err := m.sendOffer(id); err != nil {
			m.mu.Lock()
			if cur := m.out[id]; cur != nil && cur.state == StateOffering {
				cur.state = StateQueued
				cur.rec.State = store.FileStateQueued
				snap := m.snapshotOutLocked(cur)
				rec := cur.rec
				m.mu.Unlock()
				_ = m.cfg.Store.UpsertFile(rec)
				m.emit(snap)
				continue
			}
			m.mu.Unlock()
		}
	}
}

// restorePendingOutgoing 从持久化记录恢复未完成的出站文件（重启/重连后续传）。
func (m *Manager) restorePendingOutgoing() {
	recs, err := m.cfg.Store.ListFiles(m.cfg.ChannelPK)
	if err != nil {
		return
	}
	for _, rec := range recs {
		if rec.Dir != store.DirOut || (rec.State != store.FileStateSending && rec.State != store.FileStateQueued) {
			continue
		}
		if rec.BlobPath == "" {
			continue
		}
		st, serr := os.Stat(rec.BlobPath)
		if serr != nil || !st.Mode().IsRegular() || st.Size() != rec.Size {
			continue
		}
		f, oerr := os.Open(rec.BlobPath)
		if oerr != nil {
			continue
		}
		dek := make([]byte, 32)
		if _, rerr := rand.Read(dek); rerr != nil {
			_ = f.Close()
			continue
		}
		offer := &Offer{FileID: rec.FileID, Name: rec.Name, Size: uint64(rec.Size), TotalChunks: rec.Chunks}
		copy(offer.BLAKE3[:], rec.BLAKE3)
		offer.Thumbnail = makeImageThumbnail(rec.BlobPath)
		ok := true
		if m.cfg.ChatPrivateKeyPEM != "" && m.cfg.ChatPublicKeyPEM != "" {
			wrapped, werr := crypto.WrapDEKWithPrivateKey(m.cfg.ChatPrivateKeyPEM, dek)
			if werr != nil {
				ok = false
			} else {
				offer.DEKMode = DEKModeChannelRSA
				offer.RSAWrappedDEK = wrapped
			}
		} else {
			fileKey := crypto.FileKey(m.cfg.ChannelKey, m.cfg.KeyID)
			wrapped, werr := crypto.WrapDEK(fileKey, dek, rec.FileID[:])
			crypto.Zero(fileKey)
			if werr != nil {
				ok = false
			} else {
				offer.DEKMode = DEKModeChannelFileKey
				offer.WrappedDEK = wrapped
			}
		}
		if !ok {
			crypto.Zero(dek)
			_ = f.Close()
			continue
		}
		if rec.PeerID != "" {
			offer.PeerID = append([]byte(nil), mustHex(rec.PeerID)...)
		}
		id := transferID(rec.FileID)
		rec.State = store.FileStateQueued
		m.out[id] = &outgoing{rec: rec, offer: offer, dek: dek, path: rec.BlobPath, src: &fileSource{f: f}, sent: NewBitmap(rec.Chunks), state: StateQueued, lastCtrl: m.cfg.Now()}
	}
}

func hashFile(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	h := blake3.New(32, nil)
	buf := make([]byte, ChunkSize)
	for {
		n, err := f.Read(buf)
		if n > 0 {
			_, _ = h.Write(buf[:n])
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
	}
	return h.Sum(nil), nil
}

// transportMsgID 是可选能力：发送方生成稳定 msgID（OFFER 与消息表关联）。
type transportMsgID interface {
	SendFileDataWithID(kind uint32, payload, target, msgID []byte) error
}

func (m *Manager) sendFileData(kind uint32, payload, target, msgID []byte) error {
	if t, ok := m.cfg.Transport.(transportMsgID); ok && len(msgID) == 16 {
		return t.SendFileDataWithID(kind, payload, target, msgID)
	}
	return m.cfg.Transport.SendFileData(kind, payload, target)
}

func (m *Manager) sendOffer(id string) error {
	m.mu.Lock()
	o := m.out[id]
	if o == nil || o.state == StateCanceled || o.state == StateFailed {
		m.mu.Unlock()
		return errors.New("transfer: no such transfer")
	}
	payload, err := o.offer.Marshal()
	if err != nil {
		m.mu.Unlock()
		return err
	}
	if len(o.rec.MessageID) != 16 {
		msgID, ierr := ids.UUIDv7()
		if ierr != nil {
			m.mu.Unlock()
			return ierr
		}
		o.rec.MessageID = append([]byte(nil), msgID[:]...)
	}
	msgID := append([]byte(nil), o.rec.MessageID...)
	rec := o.rec
	target := []byte(nil)
	m.mu.Unlock()
	// 先落库再发：前端可能在 OFFER 到达前就收到 transfer:progress。
	_ = m.cfg.Store.UpsertFile(rec)
	return m.sendFileData(wire.KindFileOffer, payload, target, msgID)
}

// HandleInbound 处理对端文件帧（由 relayclient 解密后调用，必须非阻塞）。
func (m *Manager) HandleInbound(in Inbound) {
	switch in.Kind {
	case wire.KindFileOffer:
		m.handleOffer(in)
	case wire.KindFileChunk:
		m.handleChunk(in)
	case wire.KindFileEnd:
		m.handleEnd(in)
	case wire.KindFileCtrl:
		m.handleCtrl(in)
	}
}

// unwrapOfferDEK 按 OFFER.dekMode 解包文件 DEK：RSA 模式用信道公钥解，旧模式用信道 fileKey 解。
func (m *Manager) unwrapOfferDEK(offer *Offer, keyID uint32) ([]byte, error) {
	if offer.DEKMode == DEKModeChannelRSA {
		if m.cfg.ChatPublicKeyPEM == "" {
			return nil, errors.New("transfer: missing chat public key")
		}
		return crypto.UnwrapDEKWithPublicKey(m.cfg.ChatPublicKeyPEM, offer.RSAWrappedDEK)
	}
	fileKey := crypto.FileKey(m.cfg.ChannelKey, keyID)
	defer crypto.Zero(fileKey)
	return crypto.UnwrapDEK(fileKey, offer.WrappedDEK, offer.FileID[:])
}

func (m *Manager) handleOffer(in Inbound) {
	offer, err := ParseOffer(in.Payload)
	if err != nil {
		return
	}
	if len(in.SenderID) != 8 {
		return
	}
	senderHex := selfIDHex(in.SenderID)
	// 单聊归属：OFFER 携带 8B 目标 memberID 时，只有目标成员处理并归属到与发送者的单聊。
	peer := ""
	if len(offer.PeerID) == 8 {
		if selfIDHex(offer.PeerID) != selfIDHex(m.cfg.Transport.SelfMemberID()) {
			return
		}
		peer = senderHex
	}
	if err := offer.Validate(m.cfg.MaxFileBytes); err != nil {
		_ = m.cfg.Transport.SendFileData(wire.KindFileCtrl, MarshalCtrl(offer.FileID, CtrlReject, nil), in.SenderID)
		return
	}
	dek, err := m.unwrapOfferDEK(offer, in.KeyID)
	if err != nil {
		_ = m.cfg.Transport.SendFileData(wire.KindFileCtrl, MarshalCtrl(offer.FileID, CtrlReject, nil), in.SenderID)
		return
	}
	defer crypto.Zero(dek)

	id := transferID(offer.FileID)
	m.mu.Lock()
	if ex := m.in[id]; ex != nil {
		if ex.rec.SenderID != senderHex {
			m.mu.Unlock()
			_ = m.cfg.Transport.SendFileData(wire.KindFileCtrl, MarshalCtrl(offer.FileID, CtrlBusy, nil), in.SenderID)
			return
		}
		if ex.state == StateDone {
			m.mu.Unlock()
			_ = m.cfg.Transport.SendFileData(wire.KindFileCtrl, MarshalCtrl(offer.FileID, CtrlDone, nil), in.SenderID)
			return
		}
		if ex.state == StateFailed {
			// 校验失败后的新 OFFER：丢弃旧状态，按全新传输重建。
			delete(m.in, id)
			oldBlob := ex.blob
			m.mu.Unlock()
			if oldBlob != nil {
				_ = oldBlob.Discard()
			}
			m.discardIncomingRecord(senderHex, offer.FileID)
			m.mu.Lock()
		} else if ex.accepted {
			// 重复 OFFER（如 stalled 后对端重试）：按当前位图回应缺失块续传，
			// 不能回 busy，否则发送方与接收方会互相等待（docs/03 §7）。
			ex.state = StateTransferring
			ex.lastChunk = m.cfg.Now()
			ex.err = nil
			missing := ex.bm.Missing(ex.offer.TotalChunks)
			snapshot := m.snapshotInLocked(ex)
			m.mu.Unlock()
			m.emit(snapshot)
			_ = m.cfg.Transport.SendFileData(wire.KindFileCtrl, MarshalCtrl(offer.FileID, CtrlAccept, missing), in.SenderID)
			return
		} else {
			// 等待手动确认期间重复 OFFER：保持排队，等 UI Accept。
			m.mu.Unlock()
			_ = m.cfg.Transport.SendFileData(wire.KindFileCtrl, MarshalCtrl(offer.FileID, CtrlBusy, nil), in.SenderID)
			return
		}
	}
	rec, err := m.cfg.Store.GetFile(senderHex, offer.FileID[:])
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		m.mu.Unlock()
		return
	}
	resume := false
	if rec != nil {
		switch rec.State {
		case store.FileStateDone:
			m.mu.Unlock()
			_ = m.cfg.Transport.SendFileData(wire.KindFileCtrl, MarshalCtrl(offer.FileID, CtrlDone, nil), in.SenderID)
			return
		case store.FileStateReceiving:
			if rec.Size == int64(offer.Size) && rec.Chunks == offer.TotalChunks && string(rec.BLAKE3) == string(offer.BLAKE3[:]) {
				resume = true
			}
		}
	}
	active := 0
	for _, it := range m.in {
		if it.accepted {
			active++
		}
	}
	if !resume && active >= MaxConcurrentIncoming {
		m.mu.Unlock()
		_ = m.cfg.Transport.SendFileData(wire.KindFileCtrl, MarshalCtrl(offer.FileID, CtrlBusy, nil), in.SenderID)
		return
	}
	// 新传输或元数据不匹配的残留：清空重来。
	if rec != nil && !resume {
		m.mu.Unlock()
		m.discardIncomingRecord(senderHex, offer.FileID)
		m.mu.Lock()
	}
	var bm Bitmap
	if resume {
		bm = Bitmap(append([]byte(nil), rec.Bitmap...))
		if len(bm) < len(NewBitmap(offer.TotalChunks)) {
			grown := NewBitmap(offer.TotalChunks)
			copy(grown, bm)
			bm = grown
		}
	} else {
		bm = NewBitmap(offer.TotalChunks)
	}
	blob, err := CreateBlob(BlobOptions{
		Dir: m.cfg.FilesDir, FileID: offer.FileID, PlainSize: int64(offer.Size),
		BLAKE3: offer.BLAKE3, BlobKey: m.cfg.BlobKey, DEK: dek, Resume: resume,
	})
	if err != nil {
		m.mu.Unlock()
		_ = m.cfg.Transport.SendFileData(wire.KindFileCtrl, MarshalCtrl(offer.FileID, CtrlReject, nil), in.SenderID)
		return
	}
	if resume && !blob.Resumed() {
		// .part 已丢失/损坏：位图不可信，从零开始（docs/04 §5）。
		bm = NewBitmap(offer.TotalChunks)
	}
	rec = &store.FileRecord{
		FileID: offer.FileID, SenderID: senderHex, PeerID: peer, ChannelPK: m.cfg.ChannelPK,
		BlobPath: blob.part, Size: int64(offer.Size), Chunks: offer.TotalChunks,
		Bitmap: bm, State: store.FileStateReceiving, Dir: store.DirIn,
		Name: offer.Name, MIME: "application/octet-stream", BLAKE3: append([]byte(nil), offer.BLAKE3[:]...),
		CreatedAt: m.cfg.Now().Unix(),
	}
	if len(in.MsgID) == 16 {
		rec.MessageID = append([]byte(nil), in.MsgID...)
	}
	if err := m.cfg.Store.UpsertFile(*rec); err != nil {
		blob.Discard()
		m.mu.Unlock()
		return
	}
	it := &incoming{rec: *rec, offer: offer, blob: blob, bm: bm, state: StateQueued, lastChunk: m.cfg.Now()}
	m.in[id] = it
	accept := !m.cfg.RequireManualAccept
	if accept && m.cfg.AutoReceiveMaxBytes != nil {
		if limit := m.cfg.AutoReceiveMaxBytes(); limit > 0 && int64(offer.Size) > limit {
			accept = false
		}
	}
	if accept {
		it.accepted = true
		it.state = StateTransferring
	}
	snapshot := m.snapshotInLocked(it)
	m.mu.Unlock()
	m.emit(snapshot)
	if accept {
		_ = m.cfg.Transport.SendFileData(wire.KindFileCtrl, MarshalCtrl(offer.FileID, CtrlAccept, bm.Missing(offer.TotalChunks)), in.SenderID)
	}
}

func (m *Manager) discardIncomingRecord(senderHex string, fileID [16]byte) {
	part, _ := BlobPaths(m.cfg.FilesDir, fileID)
	_ = os.Remove(part)
	_ = m.cfg.Store.DeleteFile(senderHex, fileID[:])
}

func (m *Manager) handleChunk(in Inbound) {
	fileID, index, total, cipher, err := ParseChunk(in.Payload)
	if err != nil {
		return
	}
	id := transferID(fileID)
	m.mu.Lock()
	it := m.in[id]
	if it == nil || !it.accepted || selfIDHex(in.SenderID) != it.rec.SenderID {
		m.mu.Unlock()
		return
	}
	if total != it.offer.TotalChunks || index >= total {
		m.mu.Unlock()
		return
	}
	if it.bm.Has(index) {
		m.mu.Unlock()
		return // 重复块直接丢弃（幂等）
	}
	offer := it.offer
	blob := it.blob
	bm := it.bm
	m.mu.Unlock()

	dek, err := m.unwrapOfferDEK(offer, in.KeyID)
	if err != nil {
		return
	}
	defer crypto.Zero(dek)
	nonce := crypto.ChunkNonce(dek[:16], uint64(index))
	aad := crypto.ChunkAAD(m.cfg.ChannelID, in.SenderID, fileID[:], uint64(index), total)
	plain, err := crypto.OpenWithNonce(dek, nonce, cipher, aad)
	if err != nil {
		return // 篡改/串信道块：丢弃，位图保持未收，由对端续传
	}
	defer crypto.Zero(plain)
	if err := blob.WriteChunk(index, plain); err != nil {
		m.mu.Lock()
		it.state = StateFailed
		it.err = m.fail("写入本地文件失败")
		snapshot := m.snapshotInLocked(it)
		m.mu.Unlock()
		m.emit(snapshot)
		return
	}
	m.mu.Lock()
	bm.Set(index)
	it.sinceSync++
	it.bytesSync += int64(len(plain))
	it.lastChunk = m.cfg.Now()
	needSync := it.sinceSync >= SyncEveryChunks || it.bytesSync >= SyncEveryBytes
	snapshot := Transfer{}
	var bmCopy Bitmap
	if needSync {
		it.sinceSync = 0
		it.bytesSync = 0
		snapshot = m.snapshotInLocked(it)
		bmCopy = bm.Clone()
	}
	m.mu.Unlock()
	if needSync {
		// 关键顺序（docs/04 §5）：先 fsync(blob)，成功后才更新位图。
		if err := blob.Sync(); err != nil {
			return
		}
		_ = m.cfg.Store.UpdateFileProgress(it.rec.SenderID, fileID[:], bmCopy, store.FileStateReceiving)
		m.emit(snapshot)
	}
}

func (m *Manager) handleEnd(in Inbound) {
	fileID, err := ParseFileID(in.Payload)
	if err != nil {
		return
	}
	id := transferID(fileID)
	m.mu.Lock()
	it := m.in[id]
	if it == nil || selfIDHex(in.SenderID) != it.rec.SenderID {
		m.mu.Unlock()
		return
	}
	offer := it.offer
	blob := it.blob
	bm := it.bm.Clone()
	m.mu.Unlock()

	if err := blob.Sync(); err != nil {
		return
	}
	_ = m.cfg.Store.UpdateFileProgress(it.rec.SenderID, fileID[:], bm.Clone(), store.FileStateReceiving)
	if !bm.Complete(offer.TotalChunks) {
		_ = m.cfg.Transport.SendFileData(wire.KindFileCtrl, MarshalCtrl(fileID, CtrlBitmap, bm.Missing(offer.TotalChunks)), in.SenderID)
		return
	}
	total, sum, err := blob.Verify(nil)
	if err != nil || total != int64(offer.Size) || string(sum[:]) != string(offer.BLAKE3[:]) {
		m.mu.Lock()
		it.retries++
		retries := it.retries
		if retries <= MaxVerifyRetries {
			it.bm = NewBitmap(offer.TotalChunks)
			it.rec.Bitmap = it.bm
			it.state = StateTransferring
		} else {
			it.state = StateFailed
			it.err = m.fail("文件校验失败")
		}
		snapshot := m.snapshotInLocked(it)
		m.mu.Unlock()
		_ = blob.Discard()
		if retries <= MaxVerifyRetries {
			newBlob, berr := CreateBlob(BlobOptions{
				Dir: m.cfg.FilesDir, FileID: offer.FileID, PlainSize: int64(offer.Size),
				BLAKE3: offer.BLAKE3, BlobKey: m.cfg.BlobKey,
			})
			if berr == nil {
				m.mu.Lock()
				it.blob = newBlob
				it.rec.BlobPath = newBlob.part
				_ = m.cfg.Store.UpsertFile(it.rec)
				m.mu.Unlock()
			}
			_ = m.cfg.Transport.SendFileData(wire.KindFileCtrl, MarshalCtrl(fileID, CtrlRetryAll, nil), in.SenderID)
		}
		m.emit(snapshot)
		return
	}
	final, err := blob.Finish()
	if err != nil {
		m.mu.Lock()
		it.state = StateFailed
		it.err = m.fail("保存文件失败")
		snapshot := m.snapshotInLocked(it)
		m.mu.Unlock()
		m.emit(snapshot)
		return
	}
	m.mu.Lock()
	it.rec.BlobPath = final
	it.rec.State = store.FileStateDone
	it.rec.Bitmap = NewBitmap(offer.TotalChunks)
	bmDone := Bitmap(it.rec.Bitmap)
	for i := uint32(0); i < offer.TotalChunks; i++ {
		bmDone.Set(i)
	}
	it.state = StateDone
	snapshot := m.snapshotInLocked(it)
	m.mu.Unlock()
	_ = m.cfg.Store.UpsertFile(it.rec)
	m.emit(snapshot)
	_ = m.cfg.Transport.SendFileData(wire.KindFileCtrl, MarshalCtrl(fileID, CtrlDone, nil), in.SenderID)
}

func (m *Manager) handleCtrl(in Inbound) {
	c, err := ParseCtrl(in.Payload)
	if err != nil {
		return
	}
	id := transferID(c.FileID)
	m.mu.Lock()
	o := m.out[id]
	it := m.in[id]
	m.mu.Unlock()
	switch c.Action {
	case CtrlAccept, CtrlBitmap, CtrlRetryAll:
		if o == nil || o.state == StateCanceled || o.state == StateFailed {
			return
		}
		var ranges []Range
		switch c.Action {
		case CtrlAccept:
			ranges = c.Ranges
			if len(ranges) == 0 {
				ranges = []Range{{Start: 0, End: o.offer.TotalChunks}}
			}
		case CtrlBitmap:
			ranges = c.Ranges
		case CtrlRetryAll:
			ranges = []Range{{Start: 0, End: o.offer.TotalChunks}}
		}
		m.mu.Lock()
		o.accepted = true
		o.state = StateTransferring
		o.sent = complementBitmap(ranges, o.offer.TotalChunks)
		snapshot := m.snapshotOutLocked(o)
		m.mu.Unlock()
		m.emit(snapshot)
		m.goSend(id, ranges)
	case CtrlDone:
		if o == nil {
			return
		}
		m.mu.Lock()
		o.accepted = true
		o.state = StateDone
		o.rec.State = store.FileStateDone
		o.finish()
		snapshot := m.snapshotOutLocked(o)
		rec := o.rec
		m.mu.Unlock()
		_ = m.cfg.Store.UpsertFile(rec)
		m.emit(snapshot)
	case CtrlReject, CtrlCancel:
		if o != nil {
			m.mu.Lock()
			o.state = StateCanceled
			o.rec.State = store.FileStateCanceled
			o.finish()
			snapshot := m.snapshotOutLocked(o)
			rec := o.rec
			m.mu.Unlock()
			_ = m.cfg.Store.UpsertFile(rec)
			m.emit(snapshot)
		}
		if it != nil && selfIDHex(in.SenderID) == it.rec.SenderID {
			m.cancelIncoming(it, c.FileID, in.SenderID, false)
		}
	case CtrlBusy:
		if o == nil {
			return
		}
		m.mu.Lock()
		o.state = StatePaused
		snapshot := m.snapshotOutLocked(o)
		m.mu.Unlock()
		m.emit(snapshot)
		time.AfterFunc(m.cfg.BusyRetry, func() {
			_ = m.sendOffer(id)
			m.mu.Lock()
			if o2 := m.out[id]; o2 != nil && o2.state == StatePaused {
				o2.state = StateOffering
				o2.lastCtrl = m.cfg.Now()
			}
			m.mu.Unlock()
		})
	case CtrlDiskFull:
		if o == nil {
			return
		}
		m.mu.Lock()
		o.state = StateFailed
		o.rec.State = store.FileStateFailed
		o.err = m.fail("接收方磁盘空间不足")
		o.finish()
		snapshot := m.snapshotOutLocked(o)
		rec := o.rec
		m.mu.Unlock()
		_ = m.cfg.Store.UpsertFile(rec)
		m.emit(snapshot)
	}
}

func (m *Manager) goSend(id string, ranges []Range) {
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		m.sendRanges(id, ranges)
	}()
}

// sendRanges 读取内容源、按最多 4 块并发送（协议 §7），最后发 FILE_END。
func (m *Manager) sendRanges(id string, ranges []Range) {
	m.mu.Lock()
	o := m.out[id]
	if o == nil || o.state == StateCanceled || o.state == StateFailed {
		m.mu.Unlock()
		return
	}
	offer := o.offer
	src := o.src
	dek := append([]byte(nil), o.dek...)
	m.mu.Unlock()
	defer crypto.Zero(dek)
	if src == nil {
		m.setOutFailed(id, "读取本地文件失败")
		return
	}

	var idx []uint32
	for _, r := range ranges {
		start, end := r.Start, r.End
		if end > offer.TotalChunks {
			end = offer.TotalChunks
		}
		for i := start; i < end; i++ {
			m.mu.Lock()
			o2 := m.out[id]
			if o2 == nil || o2.state == StateCanceled || o2.state == StateFailed {
				m.mu.Unlock()
				return
			}
			skip := o2.sent.Has(i)
			m.mu.Unlock()
			if !skip {
				idx = append(idx, i)
			}
		}
	}

	jobs := make(chan uint32)
	var sendErr atomic.Value
	setErr := func(msg string) {
		if sendErr.Load() == nil {
			sendErr.Store(msg)
		}
	}
	// 持续发送节流：中继默认入向限流 5 MiB/s/50 fps、单连接出向 5 MiB/s；
	// 前 10 块（~2.5MiB）走突发，之后每块至少间隔 60ms（≈ 4.2MiB/s），避免被限流丢块或接收方慢消费者断连。
	const paceBurst = 10
	const paceInterval = 65 * time.Millisecond
	startPaced := time.Now()
	var pacedSent atomic.Int64
	var wg sync.WaitGroup
	workers := 4 // 协议 §7：每个文件最多 4 个在途块
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			buf := make([]byte, ChunkSize)
			for i := range jobs {
				if sendErr.Load() != nil {
					continue
				}
				m.mu.Lock()
				o2 := m.out[id]
				if o2 == nil || o2.state == StateCanceled || o2.state == StateFailed {
					m.mu.Unlock()
					continue
				}
				m.mu.Unlock()
				n := ChunkSize
				if remain := offer.Size - uint64(i)*ChunkSize; remain < uint64(n) {
					n = int(remain)
				}
				if n < 0 {
					n = 0
				}
				if _, err := src.ReadChunk(i, buf[:n]); err != nil {
					setErr("读取本地文件失败")
					continue
				}
				nonce := crypto.ChunkNonce(dek[:16], uint64(i))
				aad := crypto.ChunkAAD(m.cfg.ChannelID, m.cfg.Transport.SelfMemberID(), offer.FileID[:], uint64(i), offer.TotalChunks)
				ct, err := crypto.SealWithNonce(dek, nonce, buf[:n], aad)
				if err != nil {
					setErr("加密文件块失败")
					continue
				}
				payload := MarshalChunk(offer.FileID, i, offer.TotalChunks, ct)
				if n := pacedSent.Add(1); n > paceBurst {
					if wait := time.Duration(n-paceBurst)*paceInterval - time.Since(startPaced); wait > 0 {
						time.Sleep(wait)
					}
				}
				if err := m.cfg.Transport.SendFileData(wire.KindFileChunk, payload, nil); err != nil {
					setErr("发送文件块失败")
					continue
				}
				m.mu.Lock()
				o2 = m.out[id]
				if o2 != nil {
					o2.sent.Set(i)
					o2.rec.Bitmap = o2.sent.Clone()
					o2.lastCtrl = m.cfg.Now()
					if o2.sent.Count()%16 == 0 {
						snapshot := m.snapshotOutLocked(o2)
						m.mu.Unlock()
						m.emit(snapshot)
						continue
					}
				}
				m.mu.Unlock()
			}
		}()
	}
	for _, i := range idx {
		jobs <- i
	}
	close(jobs)
	wg.Wait()
	if msg, _ := sendErr.Load().(string); msg != "" {
		m.setOutFailed(id, msg)
		return
	}
	if err := m.cfg.Transport.SendFileData(wire.KindFileEnd, MarshalEnd(offer.FileID), nil); err != nil {
		m.setOutFailed(id, "发送文件结束帧失败")
		return
	}
	m.mu.Lock()
	o2 := m.out[id]
	if o2 != nil {
		o2.state = StateVerifying
		o2.lastCtrl = m.cfg.Now()
		snapshot := m.snapshotOutLocked(o2)
		m.mu.Unlock()
		m.emit(snapshot)
		return
	}
	m.mu.Unlock()
}

func (m *Manager) setOutFailed(id, msg string) {
	m.mu.Lock()
	o := m.out[id]
	if o == nil {
		m.mu.Unlock()
		return
	}
	o.state = StateFailed
	o.rec.State = store.FileStateFailed
	o.err = m.fail(msg)
	o.finish()
	snapshot := m.snapshotOutLocked(o)
	rec := o.rec
	m.mu.Unlock()
	_ = m.cfg.Store.UpsertFile(rec)
	m.emit(snapshot)
}

// Accept 接受一个待确认的入站传输。
func (m *Manager) Accept(id string) error {
	m.mu.Lock()
	it := m.in[id]
	o := m.out[id]
	if it == nil && o == nil {
		m.mu.Unlock()
		return store.ErrNotFound
	}
	if it != nil {
		switch it.state {
		case StateDone, StateCanceled:
			m.mu.Unlock()
			return nil
		case StateFailed:
			// 连续校验失败后的重试：清空位图与 .part，要求对端全量重发。
			offer := it.offer
			blob := it.blob
			bm := NewBitmap(offer.TotalChunks)
			it.bm = bm
			it.rec.Bitmap = bm
			it.state = StateTransferring
			it.accepted = true
			it.retries = 0
			sender := it.rec.SenderID
			snapshot := m.snapshotInLocked(it)
			m.mu.Unlock()
			if blob != nil {
				_ = blob.Discard()
			}
			newBlob, berr := CreateBlob(BlobOptions{
				Dir: m.cfg.FilesDir, FileID: offer.FileID, PlainSize: int64(offer.Size),
				BLAKE3: offer.BLAKE3, BlobKey: m.cfg.BlobKey,
			})
			if berr == nil {
				m.mu.Lock()
				it.blob = newBlob
				it.rec.BlobPath = newBlob.part
				_ = m.cfg.Store.UpsertFile(it.rec)
				m.mu.Unlock()
			}
			m.emit(snapshot)
			return m.cfg.Transport.SendFileData(wire.KindFileCtrl, MarshalCtrl(offer.FileID, CtrlRetryAll, nil), mustHex(sender))
		default:
			it.accepted = true
			it.state = StateTransferring
			missing := it.bm.Missing(it.offer.TotalChunks)
			sender := it.rec.SenderID
			fileID := it.offer.FileID
			snapshot := m.snapshotInLocked(it)
			m.mu.Unlock()
			m.emit(snapshot)
			return m.cfg.Transport.SendFileData(wire.KindFileCtrl, MarshalCtrl(fileID, CtrlAccept, missing), mustHex(sender))
		}
	}
	// 发送方：paused（busy/丢包）或 failed（超时）都用 accept 重新发 OFFER 续传。
	if o.state != StatePaused && o.state != StateFailed {
		m.mu.Unlock()
		return nil
	}
	o.state = StateOffering
	o.endTries = 0
	o.lastCtrl = m.cfg.Now()
	snapshot := m.snapshotOutLocked(o)
	m.mu.Unlock()
	m.emit(snapshot)
	return m.sendOffer(id)
}

// Reject 拒绝一个入站传输（删除 .part 与位图）。
func (m *Manager) Reject(id string) error {
	m.mu.Lock()
	it := m.in[id]
	if it == nil {
		m.mu.Unlock()
		return store.ErrNotFound
	}
	fileID := it.offer.FileID
	sender := mustHex(it.rec.SenderID)
	m.mu.Unlock()
	m.cancelIncoming(it, fileID, sender, true)
	return nil
}

// Cancel 取消传输：发送方发 FILE_CTRL(cancel) 并停发；接收方删 .part、位图与记录。
func (m *Manager) Cancel(id string) error {
	m.mu.Lock()
	o := m.out[id]
	it := m.in[id]
	m.mu.Unlock()
	if o != nil {
		m.mu.Lock()
		o.state = StateCanceled
		o.rec.State = store.FileStateCanceled
		o.finish()
		snapshot := m.snapshotOutLocked(o)
		rec := o.rec
		m.mu.Unlock()
		_ = m.cfg.Store.UpsertFile(rec)
		m.emit(snapshot)
		_ = m.cfg.Transport.SendFileData(wire.KindFileCtrl, MarshalCtrl(o.offer.FileID, CtrlCancel, nil), nil)
		return nil
	}
	if it != nil {
		m.cancelIncoming(it, it.offer.FileID, mustHex(it.rec.SenderID), true)
		return nil
	}
	return store.ErrNotFound
}

func (m *Manager) cancelIncoming(it *incoming, fileID [16]byte, target []byte, notify bool) {
	m.mu.Lock()
	it.state = StateCanceled
	it.rec.State = store.FileStateCanceled
	snapshot := m.snapshotInLocked(it)
	blob := it.blob
	delete(m.in, transferID(fileID))
	m.mu.Unlock()
	if blob != nil {
		_ = blob.Discard()
	}
	_ = m.cfg.Store.UpdateFileProgress(it.rec.SenderID, fileID[:], it.bm.Clone(), store.FileStateCanceled)
	m.emit(snapshot)
	if notify {
		_ = m.cfg.Transport.SendFileData(wire.KindFileCtrl, MarshalCtrl(fileID, CtrlCancel, nil), target)
	}
}

// SaveAs 把已完成的入站文件解密导出到 dest（不落明文临时文件）。
func (m *Manager) SaveAs(id, dest string) (string, error) {
	if dest == "" {
		return "", errors.New("transfer: dest required")
	}
	m.mu.Lock()
	it := m.in[id]
	o := m.out[id]
	var blobPath, srcPath string
	if it != nil && it.state == StateDone {
		blobPath = it.rec.BlobPath
	}
	if o != nil && o.state == StateDone {
		srcPath = o.path
	}
	m.mu.Unlock()
	if blobPath == "" && srcPath == "" {
		recs, err := m.cfg.Store.ListFiles(m.cfg.ChannelPK)
		if err != nil {
			return "", err
		}
		want := mustFileID(id)
		for _, rec := range recs {
			if rec.State != store.FileStateDone || string(rec.FileID[:]) != string(want) {
				continue
			}
			if rec.Dir == store.DirOut {
				srcPath = rec.BlobPath
			} else {
				blobPath = rec.BlobPath
			}
			break
		}
	}
	if blobPath == "" && srcPath == "" {
		return "", store.ErrNotFound
	}
	if srcPath != "" {
		// 发送方文件本身就落在磁盘上：直接流式复制到用户选定路径。
		if _, err := copyFile(srcPath, dest); err != nil {
			return "", err
		}
		return dest, nil
	}
	if _, err := Export(blobPath, m.cfg.BlobKey, dest); err != nil {
		return "", err
	}
	return dest, nil
}

func copyFile(src, dest string) (int64, error) {
	in, err := os.Open(src)
	if err != nil {
		return 0, err
	}
	defer in.Close()
	out, err := os.OpenFile(dest, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return 0, err
	}
	n, err := io.Copy(out, in)
	if err != nil {
		out.Close()
		return n, err
	}
	if err := out.Sync(); err != nil {
		out.Close()
		return n, err
	}
	return n, out.Close()
}

// List 返回本信道全部传输记录（新→旧）。
func (m *Manager) List() ([]Transfer, error) {
	recs, err := m.cfg.Store.ListFiles(m.cfg.ChannelPK)
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Transfer, 0, len(recs))
	for _, rec := range recs {
		id := transferID(rec.FileID)
		if rec.Dir == store.DirOut {
			if o := m.out[id]; o != nil {
				out = append(out, m.snapshotOutLocked(o))
				continue
			}
		} else if it := m.in[id]; it != nil {
			out = append(out, m.snapshotInLocked(it))
			continue
		}
		state := stateFromRecord(rec)
		out = append(out, m.transferOf(rec, state, int64(countBits(rec.Bitmap))*ChunkSize, uint32(countBits(rec.Bitmap)), nil))
	}
	return out, nil
}

// Get 返回单条传输。
func (m *Manager) Get(id string) (Transfer, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if o := m.out[id]; o != nil {
		return m.snapshotOutLocked(o), nil
	}
	if it := m.in[id]; it != nil {
		return m.snapshotInLocked(it), nil
	}
	rec, err := m.cfg.Store.GetFile(m.selfHex(), mustFileID(id))
	if err != nil {
		rec = m.findRecord(mustFileID(id))
	}
	if rec == nil {
		return Transfer{}, store.ErrNotFound
	}
	return m.transferOf(*rec, stateFromRecord(*rec), 0, uint32(countBits(rec.Bitmap)), nil), nil
}

// findRecord 按 fileID 在信道内查找记录（接收方记录的主键是 senderID，不是 self）。
func (m *Manager) findRecord(fileID []byte) *store.FileRecord {
	recs, err := m.cfg.Store.ListFiles(m.cfg.ChannelPK)
	if err != nil {
		return nil
	}
	for i := range recs {
		if string(recs[i].FileID[:]) == string(fileID) {
			return &recs[i]
		}
	}
	return nil
}

// Sweep 由 service 定时调用：发送方 30s 无 CTRL 判失败、接收方 90s 无新块标记 stalled。
func (m *Manager) Sweep() {
	now := m.cfg.Now()
	var emit []Transfer
	var persist []store.FileRecord
	var cancel []struct {
		fileID [16]byte
		target []byte
	}
	var retryEnd [][16]byte
	m.mu.Lock()
	for _, o := range m.out {
		if o.state == StateQueued {
			continue
		}
		// 目标离线/信道内无其他在线成员：不消耗超时，回到 queued 等上线后重发。
		if !m.canDeliver(o.rec.PeerID) {
			if o.state == StateOffering {
				o.state = StateQueued
				o.rec.State = store.FileStateQueued
				emit = append(emit, m.snapshotOutLocked(o))
				persist = append(persist, o.rec)
			}
			continue
		}
		if o.state == StateVerifying && now.Sub(o.lastCtrl) > m.cfg.EndRetryInterval {
			if o.endTries >= 10 {
				o.state = StateFailed
				o.rec.State = store.FileStateFailed
				o.err = m.fail("对端无响应，传输超时")
				o.finish()
				emit = append(emit, m.snapshotOutLocked(o))
				persist = append(persist, o.rec)
				continue
			}
			o.endTries++
			o.lastCtrl = now
			retryEnd = append(retryEnd, o.offer.FileID)
			continue
		}
		if o.state != StateOffering && o.state != StateTransferring && o.state != StateVerifying {
			continue
		}
		if now.Sub(o.lastCtrl) <= m.cfg.CtrlTimeout {
			continue
		}
		o.state = StateFailed
		o.rec.State = store.FileStateFailed
		o.err = m.fail("对端无响应，传输超时")
		emit = append(emit, m.snapshotOutLocked(o))
		persist = append(persist, o.rec)
		cancel = append(cancel, struct {
			fileID [16]byte
			target []byte
		}{o.offer.FileID, nil})
	}
	for _, it := range m.in {
		if !it.accepted || it.state != StateTransferring {
			continue
		}
		if now.Sub(it.lastChunk) > m.cfg.StalledAfter {
			it.state = StatePaused
			emit = append(emit, m.snapshotInLocked(it))
		}
	}
	m.mu.Unlock()
	for _, rec := range persist {
		_ = m.cfg.Store.UpsertFile(rec)
	}
	for _, e := range emit {
		m.emit(e)
	}
	for _, c := range cancel {
		_ = m.cfg.Transport.SendFileData(wire.KindFileCtrl, MarshalCtrl(c.fileID, CtrlCancel, nil), c.target)
	}
	for _, fileID := range retryEnd {
		_ = m.cfg.Transport.SendFileData(wire.KindFileEnd, MarshalEnd(fileID), nil)
	}
	m.FlushQueued()
}

func (m *Manager) selfHex() string { return selfIDHex(m.cfg.Transport.SelfMemberID()) }

func (m *Manager) snapshotOutLocked(o *outgoing) Transfer {
	sent := o.sent.Count()
	bytesDone := int64(sent) * ChunkSize
	if bytesDone > o.rec.Size {
		bytesDone = o.rec.Size
	}
	t := m.transferOf(o.rec, o.state, bytesDone, uint32(sent), o.err)
	if o.offer != nil {
		t.Thumbnail = thumbnailDataURL(o.offer.Thumbnail)
	}
	return t
}

func (m *Manager) snapshotInLocked(it *incoming) Transfer {
	done := it.bm.Count()
	bytesDone := int64(done) * ChunkSize
	if bytesDone > it.rec.Size {
		bytesDone = it.rec.Size
	}
	t := m.transferOf(it.rec, it.state, bytesDone, uint32(done), it.err)
	if it.offer != nil {
		t.Thumbnail = thumbnailDataURL(it.offer.Thumbnail)
	}
	return t
}

func thumbnailDataURL(b []byte) string {
	if len(b) == 0 {
		return ""
	}
	return "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(b)
}

func (m *Manager) transferOf(rec store.FileRecord, state string, bytesDone int64, chunksDone uint32, e *AppError) Transfer {
	dir := "in"
	if rec.Dir == store.DirOut {
		dir = "out"
	}
	msgID := ""
	if len(rec.MessageID) == 16 {
		msgID = hex.EncodeToString(rec.MessageID)
	}
	var peerID *string
	if rec.PeerID != "" {
		peer := rec.PeerID
		peerID = &peer
	}
	senderID := rec.SenderID
	if senderID == "" {
		senderID = m.selfHex()
	}
	return Transfer{
		ID: transferID(rec.FileID), ChannelID: m.cfg.ChannelID, MessageID: msgID,
		File: FileInfo{
			ID: transferID(rec.FileID), Name: rec.Name, Size: rec.Size,
			MIME: rec.MIME, BLAKE3: hex.EncodeToString(rec.BLAKE3), TotalChunks: rec.Chunks,
		},
		Direction: dir, State: state, BytesDone: bytesDone, BytesTotal: rec.Size,
		ChunksDone: chunksDone, ChunksTotal: rec.Chunks, Error: e, PeerID: peerID,
		CreatedAt: rec.CreatedAt * 1000, SenderID: senderID,
	}
}

func stateFromRecord(rec store.FileRecord) string {
	switch rec.State {
	case store.FileStateDone:
		return StateDone
	case store.FileStateFailed:
		return StateFailed
	case store.FileStateCanceled:
		return StateCanceled
	case store.FileStateQueued:
		return StateQueued
	case store.FileStateSending:
		return StateOffering
	default:
		return StateQueued
	}
}

func countBits(b []byte) int {
	n := 0
	for _, v := range b {
		for v != 0 {
			n += int(v & 1)
			v >>= 1
		}
	}
	return n
}

func mustHex(s string) []byte {
	b, err := hex.DecodeString(s)
	if err != nil {
		return nil
	}
	return b
}

func mustFileID(id string) []byte {
	b, err := hex.DecodeString(id)
	if err != nil || len(b) != 16 {
		return nil
	}
	return b
}

// WaitSenders 等待所有发送协程结束（测试/关闭时使用）。
func (m *Manager) WaitSenders() { m.wg.Wait() }

// StartSweeper 启动后台超时扫描（默认 1s），返回停止函数。
// service 层可选：已有自己的定时器时直接调 Sweep。
func (m *Manager) StartSweeper(interval time.Duration) func() {
	if interval <= 0 {
		interval = time.Second
	}
	stop := make(chan struct{})
	var once sync.Once
	go func() {
		t := time.NewTicker(interval)
		defer t.Stop()
		for {
			select {
			case <-t.C:
				m.Sweep()
			case <-stop:
				return
			}
		}
	}()
	return func() { once.Do(func() { close(stop) }) }
}

// Close 关闭所有入站 blob 句柄（保留 .part 供下次续传）。
func (m *Manager) Close() error {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil
	}
	m.closed = true
	blobs := make([]*Blob, 0, len(m.in))
	for _, it := range m.in {
		if it.blob != nil {
			blobs = append(blobs, it.blob)
		}
	}
	outs := make([]*outgoing, 0, len(m.out))
	for _, o := range m.out {
		outs = append(outs, o)
	}
	m.mu.Unlock()
	m.wg.Wait()
	for _, b := range blobs {
		_ = b.Close()
	}
	for _, o := range outs {
		o.finish()
	}
	return nil
}

// complementBitmap 返回「未被 ranges 覆盖」的块集合（发送方已确认对端持有的块）。
func complementBitmap(ranges []Range, total uint32) Bitmap {
	covered := NewBitmap(total)
	covered.ApplyRanges(ranges, total)
	out := NewBitmap(total)
	for i := uint32(0); i < total; i++ {
		if !covered.Has(i) {
			out.Set(i)
		}
	}
	return out
}
