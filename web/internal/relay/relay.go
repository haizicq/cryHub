package relay

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	"cryhub/server/internal/hub"
	"cryhub/shared/crypto"
	"cryhub/shared/wire"
	wirepb "cryhub/shared/wire/gen"
)

const (
	// challengeTTL 是挑战有效期的兜底值（docs/03:183）；实际取 limits.ChallengeTTL。
	challengeTTL = 60 * time.Second
	// handshakeTimeout 是握手总时限的兜底值（docs/07 §8：10s）；实际取 limits.HandshakeTimeout。
	handshakeTimeout = 10 * time.Second
	// helloTimeSkew 是 Hello.ts 允许的时钟偏移（§4.2）。
	helloTimeSkew = 5 * time.Minute
	// nonceLen 是挑战 nonce 长度。
	nonceLen = 32
	// targetForbiddenInterval 是同一连接回 2006 的最小间隔（§4.2：10s 内最多 1 条）。
	targetForbiddenInterval = 10 * time.Second
	// nonceRetention 是已用 nonce 的保留时长，用于识别重放。
	nonceRetention = 10 * time.Minute
	// writerDrainWait 是关流前等待 writer 把控制帧写出的上限。
	writerDrainWait = 2 * time.Second
)

// errHandshakeTimeout 表示握手未在 handshake_timeout 内完成（不发帧，直接关流）。
var errHandshakeTimeout = errors.New("relay: handshake timeout")

// Relay 实现 cryhub.v1.Relay.Session。
type Relay struct {
	wirepb.UnimplementedRelayServer

	hub    *hub.Hub
	log    *slog.Logger
	limits hub.Limits
	now    func() time.Time
	ips    *ipLimiter

	nonceMu    sync.Mutex
	usedNonces map[string]time.Time

	// ws 跟踪活动 WebSocket 连接，供停机时强制关闭（net/http 不关闭已 Hijack 的连接）。
	ws *wsTracker
}

// New 创建 Relay。log 为 nil 时丢弃日志。
func New(h *hub.Hub, log *slog.Logger, l hub.Limits) *Relay {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &Relay{
		hub:        h,
		log:        log,
		limits:     l,
		now:        time.Now,
		ips:        newIPLimiter(l.MaxConnsPerIP),
		usedNonces: make(map[string]time.Time),
		ws:         newWSTracker(),
	}
}

// Register 把 Relay 注册到 gRPC Server。
func Register(reg grpc.ServiceRegistrar, r *Relay) { wirepb.RegisterRelayServer(reg, r) }

// SetClock 仅供测试注入时钟。
func (r *Relay) SetClock(now func() time.Time) {
	if now == nil {
		return
	}
	r.nonceMu.Lock()
	r.now = now
	r.nonceMu.Unlock()
}

func (r *Relay) nowFn() time.Time {
	r.nonceMu.Lock()
	fn := r.now
	r.nonceMu.Unlock()
	return fn()
}

// challengeTTL 返回本进程的挑战有效期（未配置时用兜底值）。
func (r *Relay) challengeTTL() time.Duration {
	if r.limits.ChallengeTTL > 0 {
		return r.limits.ChallengeTTL
	}
	return challengeTTL
}

// handshakeTimeout 返回握手总时限（未配置时用兜底值）。
func (r *Relay) handshakeTimeout() time.Duration {
	if r.limits.HandshakeTimeout > 0 {
		return r.limits.HandshakeTimeout
	}
	return handshakeTimeout
}

// nonceUsed 报告 nonce 是否已被使用过（重放检测）。
func (r *Relay) nonceUsed(nonce []byte) bool {
	if len(nonce) == 0 {
		return false
	}
	key := string(nonce)
	r.nonceMu.Lock()
	defer r.nonceMu.Unlock()
	_, ok := r.usedNonces[key]
	return ok
}

// markNonceUsed 记录 nonce 并顺带清理过期条目。
func (r *Relay) markNonceUsed(nonce []byte) {
	if len(nonce) == 0 {
		return
	}
	key := string(nonce)
	now := r.nowFn()
	r.nonceMu.Lock()
	defer r.nonceMu.Unlock()
	if len(r.usedNonces) > 0 {
		for k, t := range r.usedNonces {
			if now.Sub(t) > nonceRetention {
				delete(r.usedNonces, k)
			}
		}
	}
	r.usedNonces[key] = now
}

// frameStream 是一条承载 ClientFrame/ServerFrame 的双向帧流抽象。
// gRPC 双向流（grpc.BidiStreamingServer）与 WebSocket 二进制消息流（wsStream）
// 都实现它，使握手/准入/ACTIVE/限流等逻辑只有一份实现，避免两套行为漂移。
type frameStream interface {
	Send(*wirepb.ServerFrame) error
	Recv() (*wirepb.ClientFrame, error)
	Context() context.Context
}

// Session 实现 cryhub.v1.Relay.Session（gRPC 双向流）；行为与重构前完全一致。
func (r *Relay) Session(stream grpc.BidiStreamingServer[wirepb.ClientFrame, wirepb.ServerFrame]) error {
	return r.serve(stream, streamIP(stream.Context()))
}

// serve 是 gRPC 与 WebSocket 共享的会话入口：一条双向流的完整状态机
// STREAM_OPEN → CHALLENGE_SENT → ACTIVE → CLOSING，校验顺序严格按契约 §4.2 表。
// ipKey 由各传输层从源地址提取（gRPC peer / HTTP RemoteAddr），两侧共用同一每 IP 限额。
func (r *Relay) serve(stream frameStream, ipKey string) error {
	// docs/03 §9：每 IP 并发连接上限（默认 20）。
	// §6 没有连接级错误码，因此与全局连接数超限同路径：
	// 不发任何帧，直接返回 gRPC ResourceExhausted（§4.2），并记 WARN 日志。
	// WebSocket 入口把该错误映射为 WebSocket 关闭码 1013（同样不发任何帧）。
	ok, inUse, addrs := r.ips.acquire(ipKey)
	r.hub.Metrics().SetIPUsage(r.ips.usage())
	if !ok {
		r.hub.Metrics().IncConnReject(hub.ConnRejectIPLimit)
		r.log.Warn("per-ip connection limit reached",
			"ip", ipKey, "limit", r.limits.MaxConnsPerIP, "in_use", inUse, "addrs", addrs)
		return status.Error(codes.ResourceExhausted, "per-ip connection limit reached")
	}
	defer func() {
		r.ips.release(ipKey)
		r.hub.Metrics().SetIPUsage(r.ips.usage())
	}()

	s := &session{relay: r, stream: stream, log: r.log, started: time.Now()}
	defer func() {
		if s.connOpened {
			r.hub.CloseConn()
		}
	}()

	// --- STREAM_OPEN ---
	f, err := s.recvHandshake()
	if err != nil {
		if errors.Is(err, errHandshakeTimeout) {
			s.drop(hub.DropHandshakeTimeout)
			s.log.Debug("handshake timeout", "channel", s.channelID)
		}
		return nil // 客户端在发任何帧前断开 / 超时关流
	}
	if !s.checkSize(f) {
		s.drop(hub.DropFrameTooLarge)
		_ = s.sendError(wire.CodeFrameTooLarge, "frame too large")
		return nil
	}
	s.countIn(f)
	hr, ok := f.GetBody().(*wirepb.ClientFrame_HelloRequest)
	if !ok {
		if _, isData := f.GetBody().(*wirepb.ClientFrame_Data); isData {
			// docs/03:206：未 Hello 就发 Data → NOT_REGISTERED（3001）
			_ = s.sendError(wire.CodeNotRegistered, "hello required before data")
		} else {
			_ = s.sendError(wire.CodeChallengeRequired, "hello_request required")
		}
		return nil
	}
	if !wire.ValidChannelID(strings.ToUpper(hr.HelloRequest.GetChannelId())) {
		_ = s.sendError(wire.CodeChannelInvalid, "invalid channel id")
		return nil
	}
	if !wire.SupportedProtoVersion(hr.HelloRequest.GetProtoVersion()) {
		_ = s.sendError(wire.CodeVersionUnsupported, "unsupported proto version")
		return nil
	}
	if !r.hub.OpenConn() {
		// 全局连接数/内存预算超限：不发帧，直接 ResourceExhausted（§4.2）
		r.hub.Metrics().IncConnReject(hub.ConnRejectGlobalLimit)
		return status.Error(codes.ResourceExhausted, "connection limit reached")
	}
	s.connOpened = true
	s.channelID = strings.ToUpper(hr.HelloRequest.GetChannelId())
	if err := s.sendChallenge(); err != nil {
		return nil
	}

	// --- CHALLENGE_SENT ---
	for {
		f, err := s.recvHandshake()
		if err != nil {
			if errors.Is(err, errHandshakeTimeout) {
				s.drop(hub.DropHandshakeTimeout)
				s.log.Debug("handshake timeout", "channel", s.channelID)
			}
			return nil
		}
		if !s.checkSize(f) {
			s.drop(hub.DropFrameTooLarge)
			_ = s.sendError(wire.CodeFrameTooLarge, "frame too large")
			return nil
		}
		s.countIn(f)
		switch b := f.GetBody().(type) {
		case *wirepb.ClientFrame_HelloRequest:
			// 重复 HelloRequest：发新 nonce，旧 nonce 立即作废（§4.1）
			if err := s.sendChallenge(); err != nil {
				return nil
			}
		case *wirepb.ClientFrame_Data:
			_ = s.sendError(wire.CodeNotRegistered, "hello required before data")
			return nil
		case *wirepb.ClientFrame_Hello:
			if !s.verifyHello(f, b.Hello) {
				return nil
			}
			return s.runActive()
		default:
			_ = s.sendError(wire.CodeChallengeRequired, "hello required")
			return nil
		}
	}
}

// session 承载一条流的可变状态。除 writer 之外的字段只在握手/reader 协程内使用。
type session struct {
	relay  *Relay
	stream frameStream
	log    *slog.Logger

	connOpened bool
	channelID  string
	nonce      []byte
	expiresAt  time.Time
	started    time.Time // Session 入口时间，用于握手延迟直方图

	peer *hub.Peer

	// ctrl 是 reader 请求 writer 发送的控制帧（Error）。只有 writer 调用 Send。
	ctrl chan ctrlMsg

	lastTargetErr time.Time
	dropped       atomic.Int64
}

func (s *session) now() time.Time { return s.relay.nowFn() }

// send 只在 writer 尚未启动的握手阶段调用（此时本协程是唯一写者）。
func (s *session) send(f *wirepb.ServerFrame) error {
	if err := s.stream.Send(f); err != nil {
		return err
	}
	s.countOut(f)
	return nil
}

// sendError 发送错误帧并计入 cryhub_rejects_total{code}（不新增任何错误码）。
func (s *session) sendError(code uint32, message string) error {
	s.relay.hub.Metrics().IncReject(code)
	return s.send(errorFrame(code, message))
}

// countIn 计入入向帧/字节（kind 取 Data.kind，控制帧取固定名字）。
func (s *session) countIn(f *wirepb.ClientFrame) {
	m := s.relay.hub.Metrics()
	m.AddBytesIn(int64(proto.Size(f)))
	switch b := f.GetBody().(type) {
	case *wirepb.ClientFrame_Data:
		m.AddFrameInKind(b.Data.GetKind())
	case *wirepb.ClientFrame_HelloRequest:
		m.AddFrameInControl(hub.FrameHelloRequest)
	case *wirepb.ClientFrame_Hello:
		m.AddFrameInControl(hub.FrameHello)
	case *wirepb.ClientFrame_Ping:
		m.AddFrameInControl(hub.FramePing)
	case *wirepb.ClientFrame_Leave:
		m.AddFrameInControl(hub.FrameLeave)
	case *wirepb.ClientFrame_Ack:
		m.AddFrameInControl(hub.FrameAck)
	case *wirepb.ClientFrame_RosterRequest:
		m.AddFrameInControl(hub.FrameRoster)
	}
}

// countOut 计入出向帧/字节（不含内容）。
func (s *session) countOut(f *wirepb.ServerFrame) {
	m := s.relay.hub.Metrics()
	m.AddFrameOut()
	m.AddBytesOut(int64(proto.Size(f)))
}

// drop 计入一次丢弃（保留原有的每 session 计数用于退出日志）。
func (s *session) drop(r hub.DropReason) {
	s.dropped.Add(1)
	s.relay.hub.Metrics().IncDrop(r)
}

func (s *session) sendChallenge() error {
	nonce := make([]byte, nonceLen)
	if _, err := rand.Read(nonce); err != nil {
		return err
	}
	s.nonce = nonce
	s.expiresAt = s.now().Add(s.relay.challengeTTL())
	return s.send(&wirepb.ServerFrame{Body: &wirepb.ServerFrame_Challenge{Challenge: &wirepb.Challenge{
		Nonce:     nonce,
		ExpiresAt: s.expiresAt.UnixMilli(),
	}}})
}

// ctrlMsg 是 reader 交给 writer 的控制帧。fatal=true 表示发出后立即关流。
type ctrlMsg struct {
	frame *wirepb.ServerFrame
	fatal bool
}

// ctrlSend 把控制帧交给 writer。writer 正忙时丢弃（返回 false）。
func (s *session) ctrlSend(f *wirepb.ServerFrame, fatal bool) bool {
	if s.ctrl == nil {
		return false
	}
	select {
	case s.ctrl <- ctrlMsg{frame: f, fatal: fatal}:
		return true
	default:
		return false
	}
}

// recvHandshake 在握手时限内等待客户端下一帧。
//
// grpc-go 不提供服务端单流读超时，这里用一次性 goroutine + buffered chan：
// 超时后 handler 返回、流关闭，挂起的 Recv 随之返回，不会有永久泄漏。
func (s *session) recvHandshake() (*wirepb.ClientFrame, error) {
	d := s.relay.handshakeTimeout()
	if d <= 0 {
		return s.stream.Recv()
	}
	if left := d - time.Since(s.started); left <= 0 {
		return nil, errHandshakeTimeout
	} else {
		d = left
	}
	type result struct {
		f   *wirepb.ClientFrame
		err error
	}
	ch := make(chan result, 1)
	go func() {
		f, err := s.stream.Recv()
		ch <- result{f: f, err: err}
	}()
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case r := <-ch:
		return r.f, r.err
	case <-t.C:
		return nil, errHandshakeTimeout
	}
}

// checkSize 强制单帧上限（320 KiB）。
func (s *session) checkSize(f *wirepb.ClientFrame) bool {
	if f == nil || f.GetBody() == nil {
		return false
	}
	return proto.Size(f) <= wire.MaxFrameBytes
}

// verifyHello 按 §4.2 的行序校验 Hello；每个失败分支自己发错误帧。
func (s *session) verifyHello(frame *wirepb.ClientFrame, h *wirepb.Hello) bool {
	now := s.now()

	// 挑战过期
	if now.After(s.expiresAt) {
		_ = s.sendError(wire.CodeChallengeExpired, "challenge expired")
		return false
	}
	// nonce 重放（用过的 nonce 一律视为过期，docs/03:335）
	if s.relay.nonceUsed(h.GetNonceEcho()) {
		_ = s.sendError(wire.CodeChallengeExpired, "challenge already used")
		return false
	}
	// nonce_echo ≠ 当前 nonce（含旧 nonce、空）
	if len(h.GetNonceEcho()) != nonceLen || subtle.ConstantTimeCompare(h.GetNonceEcho(), s.nonce) != 1 {
		_ = s.sendError(wire.CodeChallengeRequired, "nonce mismatch")
		return false
	}
	// hello.channel_id 必须与已绑定值一致（归一化后）
	if strings.ToUpper(h.GetChannelId()) != s.channelID {
		_ = s.sendError(wire.CodeChannelInvalid, "channel id mismatch")
		return false
	}
	// 长度：member 8 / device 16 / pub 32 / sig 64 / proof 32
	if len(h.GetMemberId()) != 8 || len(h.GetDeviceId()) != 16 ||
		len(h.GetEd25519Pub()) != 32 || len(h.GetX25519Pub()) != 32 ||
		len(h.GetSig()) != 64 || len(h.GetProof()) != 32 {
		_ = s.sendError(wire.CodeIdentityMismatch, "invalid field length")
		return false
	}
	// member_id == BLAKE3(ed25519_pub)[:8]
	if !bytes.Equal(h.GetMemberId(), crypto.MemberID(h.GetEd25519Pub())) {
		_ = s.sendError(wire.CodeIdentityMismatch, "member id does not match public key")
		return false
	}
	// Hello 自签名（hello_input 里的 channel_id 用客户端声明的原文）
	if !crypto.VerifyHello(h.GetEd25519Pub(), frame.GetSeq(), h.GetChannelId(), h.GetMemberId(),
		h.GetDeviceId(), h.GetEd25519Pub(), h.GetX25519Pub(), s.nonce, h.GetTs(), h.GetSig()) {
		_ = s.sendError(wire.CodeIdentityMismatch, "hello signature invalid")
		return false
	}
	// |ts - now| > 5min
	skew := now.UnixMilli() - h.GetTs()
	if skew > helloTimeSkew.Milliseconds() || skew < -helloTimeSkew.Milliseconds() {
		_ = s.sendError(wire.CodeIdentityMismatch, "hello timestamp out of window")
		return false
	}

	res, err := s.relay.hub.Join(hub.JoinRequest{
		ChannelID:    s.channelID,
		MemberID:     hex.EncodeToString(h.GetMemberId()),
		DeviceID:     hex.EncodeToString(h.GetDeviceId()),
		TerminalType: h.GetTerminalType(),
		Nickname:     h.GetNickname(),
		Ed25519Pub:   h.GetEd25519Pub(),
		X25519Pub:    h.GetX25519Pub(),
		VerifierSeed: h.GetJoinVerifier(),
		Nonce:        s.nonce,
		Proof:        h.GetProof(),
	})
	if err != nil {
		code, okCode := codeForError(err)
		if !okCode {
			code = wire.CodeInternal
		}
		_ = s.sendError(code, err.Error())
		return false
	}

	if res.Peer == nil {
		_ = s.sendError(wire.CodeInternal, "hub returned no peer")
		return false
	}
	s.relay.markNonceUsed(s.nonce)
	s.peer = res.Peer

	joined := &wirepb.ServerFrame{Body: &wirepb.ServerFrame_Joined{Joined: &wirepb.Joined{
		ChannelId:      s.channelID,
		SelfMemberId:   h.GetMemberId(),
		Roster:         res.Roster,
		ChannelCreated: res.Created,
		ServerTime:     now.UnixMilli(),
		MaxFrameBytes:  wire.MaxFrameBytes,
		Capabilities:   0, // v1 服务端不声明任何能力（§4.3）
	}}}
	// 仍是单写者阶段：Joined 直接写，保证它是本连接的第一个 ACTIVE 帧。
	if err := s.send(joined); err != nil {
		s.relay.hub.Leave(s.peer)
		return false
	}
	s.relay.hub.Metrics().ObserveHandshake(time.Since(s.started))
	// 向其他 peer 广播 Presence(online)（入队，由各自的 writer 写出）
	s.relay.hub.BroadcastPresence(s.channelID, h.GetMemberId(), wire.PresenceOnline, s.peer)
	return true
}

// runActive 进入 ACTIVE：唯一 writer goroutine + reader。
func (s *session) runActive() error {
	p := s.peer
	s.ctrl = make(chan ctrlMsg, 8)
	stop := make(chan struct{})
	writerDone := make(chan struct{})
	go s.writer(p, stop, writerDone)

	recvDone := make(chan struct{})
	go func() {
		defer close(recvDone)
		s.reader(p)
	}()

	select {
	case <-recvDone:
		// 客户端断开 / Leave / 致命错误：让 writer 把 ctrl 里的错误帧刷出去后退出
		close(stop)
		<-writerDone
	case <-p.Closed():
		// hub 侧关闭（替换 / 慢消费者 / 空闲）：给 writer 一点时间把关闭原因发出去
		select {
		case <-writerDone:
		case <-time.After(writerDrainWait):
		}
	case <-writerDone:
	case <-s.stream.Context().Done():
	}

	// 统一退出路径：Leave + 广播 Presence(offline)
	s.relay.hub.Leave(p)
	s.relay.hub.BroadcastPresence(p.ChannelID, mustHex(p.MemberID), wire.PresenceOffline, p)
	s.log.Debug("session closed", "channel", p.ChannelID, "member", p.MemberID,
		"device", p.DeviceID, "dropped", s.dropped.Load())
	return nil
}

// writer 是 ACTIVE 阶段**唯一**调用 stream.Send 的 goroutine（docs/05:41）。
func (s *session) writer(p *hub.Peer, stop <-chan struct{}, done chan<- struct{}) {
	defer close(done)
	for {
		select {
		case m := <-s.ctrl:
			if err := s.stream.Send(m.frame); err != nil {
				return
			}
			s.countOut(m.frame)
			if m.fatal {
				// 致命错误帧之后立即结束（关流）
				return
			}
		case f := <-p.Frames():
			if err := s.stream.Send(f); err != nil {
				p.Release(f)
				return
			}
			s.countOut(f)
			p.Release(f)
		case <-p.Closed():
			s.flush(p)
			if code := p.CloseCode(); code != 0 {
				f := errorFrame(code, closeMessage(code))
				if err := s.stream.Send(f); err == nil {
					s.countOut(f)
				}
			}
			return
		case <-stop:
			s.flush(p)
			return
		case <-s.stream.Context().Done():
			return
		}
	}
}

// flush 在退出前把 ctrl 控制帧与已入队业务帧尽力写完（非阻塞）。
func (s *session) flush(p *hub.Peer) {
	for {
		select {
		case m := <-s.ctrl:
			if err := s.stream.Send(m.frame); err != nil {
				return
			}
			s.countOut(m.frame)
			if m.fatal {
				return
			}
		case f := <-p.Frames():
			if err := s.stream.Send(f); err != nil {
				p.Release(f)
				return
			}
			s.countOut(f)
			p.Release(f)
		default:
			return
		}
	}
}

// reader 只做校验与入队，绝不调用 Send（fatal 错误经 ctrl 交给 writer）。
func (s *session) reader(p *hub.Peer) {
	for {
		f, err := s.stream.Recv()
		if err != nil {
			return
		}
		if !s.checkSize(f) {
			s.drop(hub.DropFrameTooLarge)
			s.relay.hub.Metrics().IncReject(wire.CodeFrameTooLarge)
			s.ctrlSend(errorFrame(wire.CodeFrameTooLarge, "frame too large"), true)
			return
		}
		s.countIn(f)
		p.Touch()

		switch b := f.GetBody().(type) {
		case *wirepb.ClientFrame_Data:
			if !s.handleData(p, f, b.Data) {
				return
			}
		case *wirepb.ClientFrame_Ping:
			_ = p.Enqueue(pongFrame(b.Ping.GetTs()))
		case *wirepb.ClientFrame_Leave:
			return
		case *wirepb.ClientFrame_Ack:
			s.drop(hub.DropInvalid) // v1 预留：客户端→服务端的 Ack 丢弃并计数
		case *wirepb.ClientFrame_RosterRequest:
			// 仅返回本连接已准入信道的在线快照；不落盘、不跨信道。
			_ = p.Enqueue(&wirepb.ServerFrame{Body: &wirepb.ServerFrame_Roster{Roster: &wirepb.Roster{
				Roster:     s.relay.hub.Roster(p.ChannelID),
				ServerTime: s.now().UnixMilli(),
			}}})
		case *wirepb.ClientFrame_HelloRequest:
			s.drop(hub.DropInvalid) // ACTIVE 下忽略并计数（不回错，防放大）
		case *wirepb.ClientFrame_Hello:
			s.relay.hub.Metrics().IncReject(wire.CodeAlreadyJoined)
			s.ctrlSend(errorFrame(wire.CodeAlreadyJoined, "already joined"), true)
			return
		default:
			s.drop(hub.DropInvalid)
		}
	}
}

// handleData 实现 ACTIVE 阶段的 Data 校验行序。返回 false 表示应关流。
func (s *session) handleData(p *hub.Peer, frame *wirepb.ClientFrame, d *wirepb.Data) bool {
	if strings.ToUpper(d.GetChannelId()) != p.ChannelID ||
		hex.EncodeToString(d.GetSenderId()) != p.MemberID {
		s.relay.hub.Metrics().IncReject(wire.CodeNotRegistered)
		s.ctrlSend(errorFrame(wire.CodeNotRegistered, "channel or sender mismatch"), true)
		return false
	}
	// docs/03 §3.3：msg_id 必须 16B，不符丢弃并计数（不回错误，防放大）。
	if len(d.GetMsgId()) != 16 {
		s.drop(hub.DropInvalid)
		return true
	}
	if d.GetKind() < wire.KindText || d.GetKind() > wire.KindMax {
		s.drop(hub.DropUnknownKind)
		return true
	}
	// docs/03 §3.3：target_id 必须 8B 且仅白名单 kind 可用；DIRECT_TEXT(12) 必填且不得等于 sender。
	// 违规统一映射 2006 TARGET_FORBIDDEN（同连接 10s 内最多一条，不断流）。
	if err := wire.ValidateTarget(d.GetKind(), d.GetSenderId(), d.GetTargetId()); err != nil {
		now := s.now()
		if s.lastTargetErr.IsZero() || now.Sub(s.lastTargetErr) >= targetForbiddenInterval {
			s.lastTargetErr = now
			s.relay.hub.Metrics().IncReject(wire.CodeTargetForbidden)
			s.ctrlSend(errorFrame(wire.CodeTargetForbidden, "target_id not allowed for this kind"), false)
		}
		s.drop(hub.DropInvalid)
		return true
	}
	if len(d.GetCiphertext()) == 0 || len(d.GetCiphertext()) > wire.MaxFrameBytes {
		s.drop(hub.DropInvalid)
		return true
	}
	if !p.AcceptSeq(frame.GetSeq()) {
		s.drop(hub.DropSeqReplay)
		return true
	}
	if !p.Allow() || !p.AllowBytes(int64(proto.Size(d))) {
		_ = p.Enqueue(ackFrame(d.GetMsgId(), wire.AckRateLimited))
		s.drop(hub.DropRateLimited)
		return true
	}

	_, recipients, status := s.relay.hub.FanoutWithRecipients(p, d)
	// Ack 语义：status=0 表示"已入队"，不是"已送达"（§4.2）；
	// detail 为逗号分隔的接收成员 memberID hex（入队成功的在线成员，去重且不含发送者自身）。
	_ = p.Enqueue(ackFrameDetail(d.GetMsgId(), status, strings.Join(recipients, ",")))
	return true
}

func mustHex(s string) []byte {
	b, err := hex.DecodeString(s)
	if err != nil {
		return nil
	}
	return b
}
