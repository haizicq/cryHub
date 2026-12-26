// Package relayclient 实现 CryHub 客户端的 gRPC 会话与消息收发。
package relayclient

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"

	"cryhub/client/internal/security"
	"cryhub/client/internal/transfer"
	"cryhub/shared/crypto"
	"cryhub/shared/ids"
	"cryhub/shared/wire"
	wiredpb "cryhub/shared/wire/gen"
)

const (
	// heartbeatInterval 对应 docs/03 §8：客户端 25s 发送 Ping，防止服务端 60s 空闲驱逐。
	heartbeatInterval = 25 * time.Second
	// 待验签帧缓冲上限（未知发送者公钥时先发 RosterRequest，拿到公钥后按序回放）。
	maxPendingFrames = 128
	maxPendingBytes  = 32 << 20
)

// wireError 保留服务端错误码，避免依赖错误字符串判断（例如重试 1001）。
type wireError struct {
	Code uint32
	Msg  string
}

func (e *wireError) Error() string { return fmt.Sprintf("relayclient: %s (%d)", e.Msg, e.Code) }

func isVerifierReject(err error) bool {
	var we *wireError
	return errors.As(err, &we) && we.Code == wireCodeVerifierReject
}

// 与服务端错误码表（docs/03 §6）保持一致的本地常量，仅用于握手重试判断。
const wireCodeVerifierReject uint32 = 1001

// Config 是连接参数。
type Config struct {
	Addr       string
	Insecure   bool
	TLSCAFile  string
	ServerName string
	ChannelID  string
	ChannelKey []byte
	// JoinKey 是首建信道时的原始信道密钥（仅用于派生 join verifier；轮换后仍指初始钥）。
	// 为空时退回 ChannelKey。
	JoinKey  []byte
	Identity *crypto.Identity
	KeyID    uint32
	// TerminalType 标识本端终端类型（desktop / mobile）；空值按 desktop。
	TerminalType string
	// Nickname 是本端展示昵称（随 Hello 上报，服务端随 Roster 分发给其他成员）。
	Nickname     string
	Logger       *slog.Logger

	OnMessage  func(senderID string, keyID uint32, msgID []byte, ts int64, body []byte)
	OnPresence func(memberID []byte, status uint32)
	OnError    func(code uint32, msg string)
	// OnRoster 在 Joined 与每次 Roster 响应时回调当前在线成员快照。
	OnRoster func([]RosterMember)
	// OnAck 在收到服务端对 Data 的 Ack 时回调；detail 为逗号分隔的已入队接收成员 memberID hex（群聊回执）。
	OnAck func(msgID []byte, status uint32, detail string)
	// OnData 是 OnMessage 的扩展版本：额外携带 kind（docs/03 §4）与 targetID，
	// 用于区分 RECALL/READ/ROTATE 与单聊 DIRECT_TEXT。设置后优先于 OnMessage。
	OnData func(senderID string, keyID, kind uint32, msgID []byte, ts int64, targetID, body []byte)
	// KeyLookup 返回指定 keyID 的信道密钥（轮换后历史版本）。
	// 返回 32 字节才会被用于解密；nil 时只认当前 KeyID。
	KeyLookup func(keyID uint32) []byte
}

// RosterMember 是服务端在线成员快照中的一项（只含公开身份与在线状态）。
type RosterMember struct {
	MemberID     []byte
	Ed25519Pub   []byte
	X25519Pub    []byte
	Status       uint32
	JoinedAt     int64
	TerminalType string
	DisplayName  string
}

// Client 是一条已注册的信道会话。
type Client struct {
	cfg      Config
	conn     *grpc.ClientConn
	stream   wiredpb.Relay_SessionClient
	seq      atomic.Uint32
	memberID []byte
	deviceID [16]byte
	pubs     map[string][]byte
	pubsX    map[string][]byte
	mu       sync.RWMutex
	closed   chan struct{}
	closeOne sync.Once
	log      *slog.Logger
	// sessionCtx 只属于本会话流：调用方 Dial 的 ctx 仅用于握手超时，
	// 握手完成后取消 Dial ctx 不会中断已建立的流。
	sessionCtx    context.Context
	sessionCancel context.CancelFunc
	// 待验签帧（发送者公钥尚未从 Roster 学到）。
	pending      []*wiredpb.Data
	pendingBytes int
	rosterAsked  map[string]bool
	// onFileData 由 SetInboundFileDataHandler 注入（transfer 状态机），受 mu 保护。
	onFileData func(transfer.Inbound)
	// 文件管理器尚未创建时先缓存入站文件帧（如 FILE_OFFER），注册后按序回放。
	pendingFile []transfer.Inbound
	fileMu      sync.Mutex
}

// Dial 建立连接并完成 Challenge→Hello 准入。
func Dial(ctx context.Context, cfg Config) (*Client, error) {
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	if len(cfg.ChannelKey) != 32 || cfg.Identity == nil {
		return nil, errors.New("relayclient: missing channel key or identity")
	}
	var creds credentials.TransportCredentials
	if cfg.Insecure {
		creds = insecure.NewCredentials()
	} else {
		if cfg.TLSCAFile == "" {
			return nil, errors.New("relayclient: tls_ca_file required when insecure=false")
		}
		pem, err := os.ReadFile(cfg.TLSCAFile)
		if err != nil {
			return nil, fmt.Errorf("relayclient: read ca: %w", err)
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(pem) {
			return nil, errors.New("relayclient: invalid CA pem")
		}
		creds = credentials.NewTLS(&tls.Config{RootCAs: pool, ServerName: cfg.ServerName, MinVersion: tls.VersionTLS13})
	}
	conn, err := grpc.NewClient(cfg.Addr, grpc.WithTransportCredentials(creds))
	if err != nil {
		return nil, err
	}
	sessionCtx, sessionCancel := context.WithCancel(context.Background())
	c := &Client{
		cfg: cfg, conn: conn, pubs: map[string][]byte{}, pubsX: map[string][]byte{}, closed: make(chan struct{}), log: cfg.Logger,
		sessionCtx: sessionCtx, sessionCancel: sessionCancel, rosterAsked: map[string]bool{},
	}
	c.memberID = crypto.MemberID(cfg.Identity.Ed25519Pub)
	c.cfg.TerminalType = wire.NormalizeTerminalType(cfg.TerminalType)
	if _, err := rand.Read(c.deviceID[:]); err != nil {
		sessionCancel()
		conn.Close()
		return nil, err
	}
	if err := c.joinGuarded(ctx, true); err != nil {
		// 已存在的信道要求 join_verifier 置空（docs/03 §3.1）；首建者才提交 seed。
		if isVerifierReject(err) {
			if err2 := c.joinGuarded(ctx, false); err2 == nil {
				go c.recvLoop()
				go c.heartbeat()
				return c, nil
			} else {
				sessionCancel()
				conn.Close()
				return nil, err2
			}
		}
		sessionCancel()
		conn.Close()
		return nil, err
	}
	go c.recvLoop()
	go c.heartbeat()
	return c, nil
}

// joinGuarded 在调用方 ctx 期限内完成握手；超时只取消握手，不影响成功后的会话。
func (c *Client) joinGuarded(ctx context.Context, withSeed bool) error {
	if ctx == nil {
		ctx = context.Background()
	}
	res := make(chan error, 1)
	go func() { res <- c.join(withSeed) }()
	select {
	case err := <-res:
		return err
	case <-ctx.Done():
		c.sessionCancel()
		_ = c.conn.Close()
		return ctx.Err()
	}
}

func (c *Client) join(withSeed bool) error {
	stream, err := wiredpb.NewRelayClient(c.conn).Session(c.sessionCtx)
	if err != nil {
		return err
	}
	c.mu.Lock()
	c.stream = stream
	c.mu.Unlock()
	if err := c.send(&wiredpb.ClientFrame{Seq: c.nextSeq(), Body: &wiredpb.ClientFrame_HelloRequest{HelloRequest: &wiredpb.HelloRequest{
		ChannelId: c.cfg.ChannelID, ProtoVersion: wire.ProtoVersion,
	}}}); err != nil {
		return err
	}
	frame, err := stream.Recv()
	if err != nil {
		return err
	}
	ch := frame.GetChallenge()
	if ch == nil {
		if e := frame.GetError(); e != nil {
			return &wireError{Code: e.Code, Msg: e.Message}
		}
		return errors.New("relayclient: expected challenge")
	}
	seed := crypto.VerifierSeed(c.joinKey())
	var joinVerifier []byte
	if withSeed {
		joinVerifier = seed
	}
	ts := time.Now().UnixMilli()
	helloSeq := c.nextSeq()
	sig := crypto.SignHello(c.cfg.Identity.Ed25519Priv, helloSeq, c.cfg.ChannelID, c.memberID, c.deviceID[:], c.cfg.Identity.Ed25519Pub, c.cfg.Identity.X25519Pub, ch.Nonce, ts)
	if err := c.send(&wiredpb.ClientFrame{Seq: helloSeq, Body: &wiredpb.ClientFrame_Hello{Hello: &wiredpb.Hello{
		ChannelId:     c.cfg.ChannelID,
		MemberId:      c.memberID,
		DeviceId:      c.deviceID[:],
		Ed25519Pub:    c.cfg.Identity.Ed25519Pub,
		X25519Pub:     c.cfg.Identity.X25519Pub,
		JoinVerifier:  joinVerifier,
		Ts:            ts,
		ProtoVersion:  wire.ProtoVersion,
		ClientVersion: "cryhub-client/0.1",
		TerminalType:  c.cfg.TerminalType,
		Nickname:      c.cfg.Nickname,
		NonceEcho:     ch.Nonce,
		Proof:         crypto.JoinProof(seed, c.cfg.ChannelID, c.memberID, ch.Nonce),
		Sig:           sig,
	}}}); err != nil {
		return err
	}
	for {
		frame, err := stream.Recv()
		if err != nil {
			return err
		}
		if e := frame.GetError(); e != nil {
			return &wireError{Code: e.Code, Msg: e.Message}
		}
		if j := frame.GetJoined(); j != nil {
			c.applyRoster(j.Roster)
			c.emitRoster(j.Roster)
			return nil
		}
	}
}

// joinKey 返回用于派生 join verifier 的初始密钥（轮换不改变中继上的 verifier_seed）。
func (c *Client) joinKey() []byte {
	if len(c.cfg.JoinKey) == 32 {
		return c.cfg.JoinKey
	}
	return c.cfg.ChannelKey
}

func (c *Client) nextSeq() uint32 { return c.seq.Add(1) }

// RequestRoster 主动请求服务端返回当前在线成员快照。
func (c *Client) RequestRoster() error {
	return c.send(&wiredpb.ClientFrame{Seq: c.nextSeq(), Body: &wiredpb.ClientFrame_RosterRequest{RosterRequest: &wiredpb.RosterRequest{}}})
}

// applyRoster 用快照更新已知成员公钥（签名验证与 DM 密钥派生依赖它）。
// 只接受 MemberID == BLAKE3(Ed25519Pub)[:8] 的有效绑定，防止伪造公钥覆盖。
func (c *Client) applyRoster(roster []*wiredpb.RosterMember) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, m := range roster {
		if m == nil || len(m.MemberId) != 8 || len(m.Ed25519Pub) != 32 {
			continue
		}
		if !bytes.Equal(crypto.MemberID(m.Ed25519Pub), m.MemberId) {
			continue
		}
		c.pubs[string(m.MemberId)] = append([]byte(nil), m.Ed25519Pub...)
		if len(m.X25519Pub) == 32 {
			c.pubsX[string(m.MemberId)] = append([]byte(nil), m.X25519Pub...)
		}
	}
}

// emitRoster 把 proto 快照转成 relayclient 公共类型后回调（不把生成物暴露给上层）。
func (c *Client) emitRoster(roster []*wiredpb.RosterMember) {
	if c.cfg.OnRoster == nil {
		return
	}
	out := make([]RosterMember, 0, len(roster))
	for _, m := range roster {
		if m == nil {
			continue
		}
		out = append(out, RosterMember{
			MemberID:     append([]byte(nil), m.GetMemberId()...),
			Ed25519Pub:   append([]byte(nil), m.GetEd25519Pub()...),
			X25519Pub:    append([]byte(nil), m.GetX25519Pub()...),
			Status:       m.GetStatus(),
			JoinedAt:     m.GetJoinedAt(),
			TerminalType: wire.NormalizeTerminalType(m.GetTerminalType()),
			DisplayName:  m.GetDisplayName(),
		})
	}
	c.cfg.OnRoster(out)
}

func (c *Client) send(f *wiredpb.ClientFrame) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.stream == nil {
		return errors.New("relayclient: stream not open")
	}
	return c.stream.Send(f)
}

// heartbeat 每 25s 发一次 Ping，保持连接不被服务端空闲驱逐（docs/03 §8）。
func (c *Client) heartbeat() {
	t := time.NewTicker(heartbeatInterval)
	defer t.Stop()
	for {
		select {
		case <-c.closed:
			return
		case <-t.C:
			frame := &wiredpb.ClientFrame{Seq: c.nextSeq(), Body: &wiredpb.ClientFrame_Ping{Ping: &wiredpb.Ping{Ts: time.Now().UnixMilli()}}}
			if err := c.send(frame); err != nil {
				return
			}
		}
	}
}

// SendText 加密并发送一条文本消息，返回 msgID。
func (c *Client) SendText(text string) ([]byte, error) {
	if len([]byte(text)) > wire.MaxMessageBytes {
		return nil, errors.New("relayclient: message too large")
	}
	msgID, err := ids.UUIDv7()
	if err != nil {
		return nil, err
	}
	ts := time.Now().UnixMilli()
	h := crypto.DataHeader{
		ChannelID: c.cfg.ChannelID,
		SenderID:  c.memberID,
		MsgID:     msgID[:],
		KeyID:     c.cfg.KeyID,
		Kind:      wire.KindText,
		TS:        ts,
	}
	key := crypto.MsgKey(c.cfg.ChannelKey, c.cfg.KeyID)
	ct, err := crypto.Seal(key, []byte(text), crypto.DataAAD(h))
	if err != nil {
		return nil, err
	}
	sig := crypto.SignData(c.cfg.Identity.Ed25519Priv, h, ct)
	if err := c.send(&wiredpb.ClientFrame{Seq: c.nextSeq(), Body: &wiredpb.ClientFrame_Data{Data: &wiredpb.Data{
		ChannelId:  c.cfg.ChannelID,
		SenderId:   c.memberID,
		MsgId:      msgID[:],
		KeyId:      c.cfg.KeyID,
		Kind:       wire.KindText,
		Ts:         ts,
		Ciphertext: ct,
		Sig:        sig,
	}}}); err != nil {
		return nil, err
	}
	return msgID[:], nil
}

func (c *Client) recvLoop() {
	defer func() {
		c.closeOne.Do(func() { close(c.closed) })
		if c.sessionCancel != nil {
			c.sessionCancel()
		}
	}()
	for {
		frame, err := c.stream.Recv()
		if err != nil {
			return
		}
		switch body := frame.Body.(type) {
		case *wiredpb.ServerFrame_Data:
			c.deliverData(body.Data, true)
		case *wiredpb.ServerFrame_Presence:
			c.handlePresenceFrame(body.Presence)
		case *wiredpb.ServerFrame_Roster:
			c.applyRoster(body.Roster.GetRoster())
			c.emitRoster(body.Roster.GetRoster())
			c.flushPending()
		case *wiredpb.ServerFrame_Ack:
			if c.cfg.OnAck != nil && body.Ack != nil {
				c.cfg.OnAck(append([]byte(nil), body.Ack.GetMsgId()...), body.Ack.GetStatus(), body.Ack.GetDetail())
			}
		case *wiredpb.ServerFrame_Error:
			if c.cfg.OnError != nil {
				c.cfg.OnError(body.Error.Code, body.Error.Message)
			}
		}
	}
}

func (c *Client) handlePresenceFrame(p *wiredpb.Presence) {
	if p == nil {
		return
	}
	if c.cfg.OnPresence != nil {
		c.cfg.OnPresence(p.MemberId, p.Status)
	}
	// 新成员上线时若尚无其 Ed25519/X25519 公钥，主动拉一次 Roster，
	// 避免首条消息进入待验签缓冲或单聊无法派生密钥。
	if len(p.MemberId) == 8 && p.Status == wire.PresenceOnline {
		c.mu.RLock()
		key := string(p.MemberId)
		_, knownEd := c.pubs[key]
		_, knownX := c.pubsX[key]
		c.mu.RUnlock()
		if !knownEd || !knownX {
			c.requestRosterOnce(key)
		}
	}
}

func (c *Client) requestRosterOnce(senderKey string) {
	if len(c.rosterAsked) > 4096 {
		c.rosterAsked = map[string]bool{}
	}
	if c.rosterAsked[senderKey] {
		return
	}
	c.rosterAsked[senderKey] = true
	go func() { _ = c.RequestRoster() }()
}

// kindRequiresSig 对应 docs/03 §3.3：FILE_CHUNK / TYPING 可空，其余 kind 必须签名。
func kindRequiresSig(kind uint32) bool {
	return kind != wire.KindFileChunk && kind != wire.KindTyping
}

func dataHeader(d *wiredpb.Data) crypto.DataHeader {
	return crypto.DataHeader{
		ChannelID: d.ChannelId,
		SenderID:  d.SenderId,
		MsgID:     d.MsgId,
		KeyID:     d.KeyId,
		Kind:      d.Kind,
		TS:        d.Ts,
		TargetID:  d.TargetId,
	}
}

// deliverData 校验并分发一条入站 Data；allowQueue=true 时未知公钥的必签帧先缓冲。
func (c *Client) deliverData(d *wiredpb.Data, allowQueue bool) {
	if d == nil || len(d.Ciphertext) == 0 {
		return
	}
	if !strings.EqualFold(d.ChannelId, c.cfg.ChannelID) || len(d.SenderId) != 8 || len(d.MsgId) != 16 {
		return
	}
	if len(d.TargetId) > 0 && !bytes.Equal(d.TargetId, c.memberID) {
		return // 定向帧只处理发给本机的
	}
	if d.Kind < wire.KindText || d.Kind > kindMax {
		return
	}
	direct := d.Kind == kindDirectText
	if direct {
		if len(d.TargetId) != 8 || !bytes.Equal(d.TargetId, c.memberID) || bytes.Equal(d.SenderId, d.TargetId) {
			return
		}
	}
	// 仅白名单 kind 允许携带 target_id（含单聊 DIRECT_TEXT、局部 READ/RECALL）。
	if len(d.TargetId) > 0 && !targetAllowed(d.Kind) {
		return
	}
	isTargeted := direct || ((d.Kind == wire.KindRead || d.Kind == wire.KindRecall) && len(d.TargetId) == 8)
	fileKind := isFileKind(d.Kind)
	c.mu.RLock()
	keyStr := string(d.SenderId)
	pub := c.pubs[keyStr]
	pubX := c.pubsX[keyStr]
	c.mu.RUnlock()
	if len(pub) == 0 && kindRequiresSig(d.Kind) {
		if allowQueue {
			c.queuePending(d)
			c.requestRosterOnce(keyStr)
		} else {
			c.log.Warn("drop unsigned/unverified frame from unknown sender", "sender", fmt.Sprintf("%x", d.SenderId), "kind", d.Kind)
		}
		return
	}
	if len(pub) > 0 {
		if !bytes.Equal(crypto.MemberID(pub), d.SenderId) {
			c.log.Warn("sender id does not match public key", "sender", fmt.Sprintf("%x", d.SenderId), "kind", d.Kind)
			return
		}
		if kindRequiresSig(d.Kind) && len(d.Sig) == 0 {
			c.log.Warn("drop frame with missing signature", "sender", fmt.Sprintf("%x", d.SenderId), "kind", d.Kind)
			return
		}
		if len(d.Sig) > 0 && !crypto.VerifyData(pub, dataHeader(d), d.Ciphertext, d.Sig) {
			c.log.Warn("message signature verification failed", "sender", fmt.Sprintf("%x", d.SenderId), "kind", d.Kind)
			return
		}
	}
	if isTargeted && len(pubX) != 32 {
		// 缺少对端 X25519 公钥：缓冲并拉 roster，拿到后回放。
		if allowQueue {
			c.queuePending(d)
			c.requestRosterOnce(keyStr)
		} else {
			c.log.Warn("drop targeted frame with unknown peer x25519 key", "sender", fmt.Sprintf("%x", d.SenderId), "kind", d.Kind)
		}
		return
	}
	var key []byte
	if isTargeted {
		key = c.dmKeyFor(d.SenderId, d.TargetId, d.KeyId, pubX)
	} else {
		key = c.keyFor(d.KeyId)
	}
	if key == nil {
		return
	}
	pt, err := crypto.Open(key, d.Ciphertext, crypto.DataAAD(dataHeader(d)))
	if isTargeted {
		crypto.Zero(key)
	}
	if err != nil {
		if fileKind {
			c.log.Warn("file frame decrypt failed", "sender", fmt.Sprintf("%x", d.SenderId), "kind", d.Kind)
		} else {
			c.log.Warn("message decrypt failed", "sender", fmt.Sprintf("%x", d.SenderId))
		}
		return
	}
	if fileKind {
		in := transfer.Inbound{
			SenderID: d.SenderId,
			KeyID:    d.KeyId,
			MsgID:    d.MsgId,
			Kind:     d.Kind,
			TS:       d.Ts,
			TargetID: d.TargetId,
			Payload:  pt,
		}
		c.mu.Lock()
		fn := c.onFileData
		if fn == nil {
			if len(c.pendingFile) < 32 {
				in.SenderID = append([]byte(nil), in.SenderID...)
				in.MsgID = append([]byte(nil), in.MsgID...)
				in.TargetID = append([]byte(nil), in.TargetID...)
				c.pendingFile = append(c.pendingFile, in)
			}
			c.mu.Unlock()
			return
		}
		c.mu.Unlock()
		c.fileMu.Lock()
		fn(in)
		c.fileMu.Unlock()
		return
	}
	var targetID []byte
	if isTargeted {
		targetID = append([]byte(nil), d.TargetId...)
	}
	if c.cfg.OnData != nil {
		c.cfg.OnData(fmt.Sprintf("%x", d.SenderId), d.KeyId, d.Kind, d.MsgId, d.Ts, targetID, pt)
		return
	}
	if c.cfg.OnMessage != nil && !isTargeted {
		c.cfg.OnMessage(fmt.Sprintf("%x", d.SenderId), d.KeyId, d.MsgId, d.Ts, pt)
	}
}

func (c *Client) queuePending(d *wiredpb.Data) {
	size := len(d.Ciphertext) + len(d.Sig)
	if len(c.pending) >= maxPendingFrames || c.pendingBytes+size > maxPendingBytes {
		c.log.Warn("pending frame buffer full, dropping frame", "sender", fmt.Sprintf("%x", d.SenderId), "kind", d.Kind)
		return
	}
	cp := &wiredpb.Data{
		ChannelId:  d.ChannelId,
		SenderId:   append([]byte(nil), d.SenderId...),
		MsgId:      append([]byte(nil), d.MsgId...),
		KeyId:      d.KeyId,
		Kind:       d.Kind,
		Ts:         d.Ts,
		Ciphertext: append([]byte(nil), d.Ciphertext...),
		Sig:        append([]byte(nil), d.Sig...),
		TargetId:   append([]byte(nil), d.TargetId...),
	}
	c.pending = append(c.pending, cp)
	c.pendingBytes += size
}

// flushPending 在拿到新 Roster 后按原始顺序回放待验签帧。
func (c *Client) flushPending() {
	if len(c.pending) == 0 {
		c.rosterAsked = map[string]bool{}
		return
	}
	q := c.pending
	c.pending = nil
	c.pendingBytes = 0
	c.rosterAsked = map[string]bool{}
	for _, d := range q {
		c.deliverData(d, false)
	}
}

func (c *Client) keyFor(keyID uint32) []byte {
	if key := c.channelKeyFor(keyID); len(key) == 32 {
		return crypto.MsgKey(key, keyID)
	}
	return nil
}

// channelKeyFor 返回指定 keyID 对应的信道密钥（轮换后历史版本由 KeyLookup 提供）。
func (c *Client) channelKeyFor(keyID uint32) []byte {
	if c.cfg.KeyLookup != nil {
		if key := c.cfg.KeyLookup(keyID); len(key) == 32 {
			return key
		}
	}
	if keyID == c.cfg.KeyID {
		return c.cfg.ChannelKey
	}
	return nil
}

// dmKeyFor 用本机 X25519 私钥 + 对端 X25519 公钥 + 当前 keyID 对应信道密钥派生单聊会话密钥。
func (c *Client) dmKeyFor(senderID, targetID []byte, keyID uint32, pubX []byte) []byte {
	if len(pubX) != 32 || len(senderID) != 8 || len(targetID) != 8 || c.cfg.Identity == nil {
		return nil
	}
	ck := c.channelKeyFor(keyID)
	if len(ck) != 32 {
		return nil
	}
	key, err := security.DMKey(c.cfg.Identity.X25519Priv, pubX, ck, c.cfg.ChannelID, keyID, senderID, targetID)
	if err != nil {
		return nil
	}
	return key
}

// MemberID 返回自身成员 ID。
func (c *Client) MemberID() []byte { return c.memberID }

// Alive 报告会话流是否仍存活（供服务层剔除失效缓存会话）。
func (c *Client) Alive() bool {
	select {
	case <-c.closed:
		return false
	default:
		return true
	}
}

// Closed 返回会话关闭信号（接收协程退出或调用 Close 时关闭）。
func (c *Client) Closed() <-chan struct{} { return c.closed }

// Close 关闭会话。
func (c *Client) Close() error {
	c.closeOne.Do(func() { close(c.closed) })
	if c.sessionCancel != nil {
		c.sessionCancel()
	}
	return c.conn.Close()
}

// WaitClosed 阻塞到会话结束。
func (c *Client) WaitClosed() { <-c.closed }
