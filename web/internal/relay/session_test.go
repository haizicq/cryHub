package relay_test

import (
	"bytes"
	"context"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"

	"cryhub/server/internal/hub"
	"cryhub/server/internal/relay"
	"cryhub/shared/crypto"
	"cryhub/shared/wire"
	wirepb "cryhub/shared/wire/gen"
)

const (
	testChannel  = "ABCDEFGH01234567"
	testChannel2 = "ZZZZZZZZ01234567"
	recvTimeout  = 5 * time.Second
	helloSeq     = uint32(1)
)

// ---------- 测试服务器（bufconn） ----------

type testServer struct {
	h   *hub.Hub
	svc *relay.Relay
	gs  *grpc.Server
	lis *bufconn.Listener
}

func startServer(t *testing.T, l hub.Limits) *testServer {
	t.Helper()
	h := hub.New(l, nil)
	return startServerWith(t, h, relay.New(h, nil, l))
}

// startServerWith 用给定的 hub/relay 启动 bufconn gRPC 服务，便于让手写流与真实客户端共享同一个 hub。
func startServerWith(t *testing.T, h *hub.Hub, svc *relay.Relay) *testServer {
	t.Helper()
	lis := bufconn.Listen(1 << 20)
	gs := grpc.NewServer()
	relay.Register(gs, svc)
	go func() { _ = gs.Serve(lis) }()
	t.Cleanup(gs.Stop)
	return &testServer{h: h, svc: svc, gs: gs, lis: lis}
}

func (s *testServer) newStream(t *testing.T) (grpc.BidiStreamingClient[wirepb.ClientFrame, wirepb.ServerFrame], context.CancelFunc) {
	t.Helper()
	conn, err := grpc.NewClient("passthrough:///bufnet",
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) {
			return s.lis.DialContext(ctx)
		}),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
	)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	stream, err := wirepb.NewRelayClient(conn).Session(ctx)
	if err != nil {
		cancel()
		_ = conn.Close()
		t.Fatalf("open session: %v", err)
	}
	t.Cleanup(func() {
		cancel()
		_ = conn.Close()
	})
	return stream, cancel
}

// dial 建流并启动唯一的读协程（与客户端真实行为一致）。
func (s *testServer) dial(t *testing.T) *client {
	t.Helper()
	stream, _ := s.newStream(t)
	c := &client{
		t:      t,
		stream: stream,
		frames: make(chan *wirepb.ServerFrame, 1024),
		term:   make(chan struct{}),
		done:   make(chan struct{}),
	}
	go c.pump()
	t.Cleanup(c.close)
	return c
}

// ---------- 测试客户端 ----------

type client struct {
	t      *testing.T
	stream grpc.BidiStreamingClient[wirepb.ClientFrame, wirepb.ServerFrame]

	frames chan *wirepb.ServerFrame
	term   chan struct{}
	done   chan struct{}
	once   sync.Once

	mu      sync.Mutex
	termErr error
	seq     uint32
}

func (c *client) pump() {
	for {
		f, err := c.stream.Recv()
		if err != nil {
			c.mu.Lock()
			c.termErr = err
			c.mu.Unlock()
			close(c.term)
			return
		}
		select {
		case c.frames <- f:
		case <-c.done:
			return
		}
	}
}

func (c *client) close() {
	c.once.Do(func() { close(c.done) })
}

func (c *client) err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.termErr
}

func (c *client) nextSeq() uint32 {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.seq++
	return c.seq
}

func (c *client) send(f *wirepb.ClientFrame) {
	c.t.Helper()
	if err := c.stream.Send(f); err != nil {
		c.t.Fatalf("send: %v", err)
	}
}

func (c *client) sendHelloRequest(channelID string, version uint32) {
	c.t.Helper()
	c.send(&wirepb.ClientFrame{Seq: c.nextSeq(), Body: &wirepb.ClientFrame_HelloRequest{
		HelloRequest: &wirepb.HelloRequest{ChannelId: channelID, ProtoVersion: version},
	}})
}

func (c *client) sendHello(h *wirepb.Hello) {
	c.t.Helper()
	c.send(&wirepb.ClientFrame{Seq: helloSeq, Body: &wirepb.ClientFrame_Hello{Hello: h}})
}

func (c *client) sendData(d *wirepb.Data) {
	c.sendDataSeq(c.nextSeq(), d)
}

func (c *client) sendDataSeq(seq uint32, d *wirepb.Data) {
	c.t.Helper()
	c.send(&wirepb.ClientFrame{Seq: seq, Body: &wirepb.ClientFrame_Data{Data: d}})
}

func (c *client) sendPing(ts int64) {
	c.t.Helper()
	c.send(&wirepb.ClientFrame{Seq: c.nextSeq(), Body: &wirepb.ClientFrame_Ping{Ping: &wirepb.Ping{Ts: ts}}})
}

func (c *client) sendLeave() {
	c.t.Helper()
	c.send(&wirepb.ClientFrame{Seq: c.nextSeq(), Body: &wirepb.ClientFrame_Leave{Leave: &wirepb.Leave{Reason: 0}}})
}

func (c *client) sendRosterRequest() {
	c.t.Helper()
	c.send(&wirepb.ClientFrame{Seq: c.nextSeq(), Body: &wirepb.ClientFrame_RosterRequest{RosterRequest: &wirepb.RosterRequest{}}})
}

// waitFor 跳过不匹配的帧，直到匹配或失败。
func (c *client) waitFor(d time.Duration, match func(*wirepb.ServerFrame) bool, what string) *wirepb.ServerFrame {
	c.t.Helper()
	deadline := time.After(d)
	for {
		select {
		case f := <-c.frames:
			if match(f) {
				return f
			}
		case <-c.term:
			// 服务端可能先发错误帧再关流：pump 已把帧放进缓冲，
			// 此时 term 与 frames 同时就绪，必须先排干已缓冲帧。
			select {
			case f := <-c.frames:
				if match(f) {
					return f
				}
				continue
			default:
			}
			c.t.Fatalf("stream ended while waiting for %s: %v", what, c.err())
		case <-deadline:
			c.t.Fatalf("timeout waiting for %s", what)
		}
	}
}

func (c *client) nextFrame() *wirepb.ServerFrame {
	return c.waitFor(recvTimeout, func(*wirepb.ServerFrame) bool { return true }, "any frame")
}

func (c *client) expectError(code uint32) *wirepb.Error {
	c.t.Helper()
	f := c.waitFor(recvTimeout, func(f *wirepb.ServerFrame) bool { return f.GetError() != nil }, "error frame")
	e := f.GetError()
	if e.GetCode() != code {
		c.t.Fatalf("error code = %d (%s), want %d", e.GetCode(), e.GetMessage(), code)
	}
	return e
}

func (c *client) expectAck(status uint32) *wirepb.Ack {
	c.t.Helper()
	f := c.waitFor(recvTimeout, func(f *wirepb.ServerFrame) bool { return f.GetAck() != nil }, "ack frame")
	a := f.GetAck()
	if a.GetStatus() != status {
		c.t.Fatalf("ack status = %d, want %d", a.GetStatus(), status)
	}
	return a
}

func (c *client) expectData() *wirepb.Data {
	c.t.Helper()
	f := c.waitFor(recvTimeout, func(f *wirepb.ServerFrame) bool { return f.GetData() != nil }, "data frame")
	return f.GetData()
}

func (c *client) expectJoined() *wirepb.Joined {
	c.t.Helper()
	f := c.waitFor(recvTimeout, func(f *wirepb.ServerFrame) bool { return f.GetJoined() != nil }, "joined frame")
	return f.GetJoined()
}

func (c *client) expectStreamEnd(d time.Duration) {
	c.t.Helper()
	select {
	case <-c.term:
	case <-time.After(d):
		c.t.Fatal("timeout waiting for stream end")
	}
}

// expectNoData 在窗口内断言没有 Data 帧（其余帧如 Presence 忽略）。
func (c *client) expectNoData(d time.Duration) {
	c.t.Helper()
	deadline := time.After(d)
	for {
		select {
		case f := <-c.frames:
			if f.GetData() != nil {
				c.t.Fatalf("unexpected data frame: %x", f.GetData().GetMsgId())
			}
		case <-c.term:
			return
		case <-deadline:
			return
		}
	}
}

// ---------- 身份与握手 ----------

type ident struct {
	edPub, edPriv, xPub, xPriv, memberID, deviceID []byte
}

func newIdent(t *testing.T, b byte) *ident {
	t.Helper()
	id, err := crypto.DeriveIdentity(bytes.Repeat([]byte{b}, 32))
	if err != nil {
		t.Fatalf("derive identity: %v", err)
	}
	return &ident{
		edPub:    id.Ed25519Pub,
		edPriv:   id.Ed25519Priv,
		xPub:     id.X25519Pub,
		xPriv:    id.X25519Priv,
		memberID: crypto.MemberID(id.Ed25519Pub),
		deviceID: bytes.Repeat([]byte{b}, 16),
	}
}

func testSeed() []byte { return bytes.Repeat([]byte{0x5A}, 32) }

// helloWith 构造 Hello；mutate 在签名前生效，签名恒用 h 的当前字段。
func (i *ident) helloWith(channelID string, nonce []byte, mutate func(*wirepb.Hello)) *wirepb.Hello {
	h := &wirepb.Hello{
		ChannelId:     channelID,
		MemberId:      append([]byte(nil), i.memberID...),
		DeviceId:      append([]byte(nil), i.deviceID...),
		Ed25519Pub:    append([]byte(nil), i.edPub...),
		X25519Pub:     append([]byte(nil), i.xPub...),
		JoinVerifier:  nil,
		Ts:            time.Now().UnixMilli(),
		ProtoVersion:  wire.ProtoVersion,
		ClientVersion: "test",
		NonceEcho:     append([]byte(nil), nonce...),
		Proof:         bytes.Repeat([]byte{0x00}, 32),
	}
	if mutate != nil {
		mutate(h)
	}
	h.Sig = crypto.SignHello(i.edPriv, helloSeq, h.ChannelId, h.MemberId, h.DeviceId,
		h.Ed25519Pub, h.X25519Pub, h.NonceEcho, h.Ts)
	return h
}

func (c *client) handshake(channelID string, version uint32) *wirepb.Challenge {
	c.t.Helper()
	c.sendHelloRequest(channelID, version)
	f := c.nextFrame()
	if e := f.GetError(); e != nil {
		c.t.Fatalf("handshake rejected: %d %s", e.GetCode(), e.GetMessage())
	}
	ch := f.GetChallenge()
	if ch == nil {
		c.t.Fatalf("want challenge, got %T", f.GetBody())
	}
	return ch
}

// joinOK 完成一次成功准入（create=true 时携带 join_verifier 建信道）。
func joinOK(t *testing.T, c *client, id *ident, channelID string, seed []byte, create bool) *wirepb.Joined {
	t.Helper()
	ch := c.handshake(channelID, wire.ProtoVersion)
	proof := crypto.JoinProof(seed, channelID, id.memberID, ch.Nonce)
	var jv []byte
	if create {
		jv = seed
	}
	c.sendHello(id.helloWith(channelID, ch.Nonce, func(h *wirepb.Hello) {
		h.JoinVerifier = jv
		h.Proof = proof
	}))
	return c.expectJoined()
}

func newData(id *ident, channelID string, kind uint32, target, ct []byte) *wirepb.Data {
	return &wirepb.Data{
		ChannelId:  channelID,
		SenderId:   append([]byte(nil), id.memberID...),
		MsgId:      bytes.Repeat([]byte{0x11}, 16),
		Kind:       kind,
		Ts:         time.Now().UnixMilli(),
		Ciphertext: ct,
		TargetId:   target,
	}
}

// fakeStream 是手写的服务端流：Send 可被闸门卡住，用于确定性复现慢消费者
// （不依赖 bufconn/HTTP2 流控的调度差异）。
type fakeStream struct {
	grpc.ServerStream // 未使用的方法（header/trailer/SendMsg）嵌入 nil 即可

	ctx    context.Context
	cancel context.CancelFunc
	recvCh chan *wirepb.ClientFrame
	sentCh chan *wirepb.ServerFrame

	mu      sync.Mutex
	blocked bool
	release chan struct{}
}

func newFakeStream() *fakeStream {
	ctx, cancel := context.WithCancel(context.Background())
	return &fakeStream{
		ctx:    ctx,
		cancel: cancel,
		recvCh: make(chan *wirepb.ClientFrame, 16),
		sentCh: make(chan *wirepb.ServerFrame, 256),
	}
}

func (f *fakeStream) Recv() (*wirepb.ClientFrame, error) {
	select {
	case fr, ok := <-f.recvCh:
		if !ok {
			return nil, io.EOF
		}
		return fr, nil
	case <-f.ctx.Done():
		return nil, f.ctx.Err()
	}
}

func (f *fakeStream) Send(fr *wirepb.ServerFrame) error {
	f.mu.Lock()
	blocked, release := f.blocked, f.release
	f.mu.Unlock()
	if blocked {
		select {
		case <-release:
		case <-f.ctx.Done():
			return f.ctx.Err()
		}
	}
	select {
	case f.sentCh <- fr:
		return nil
	case <-f.ctx.Done():
		return f.ctx.Err()
	}
}

func (f *fakeStream) Context() context.Context { return f.ctx }

// block 让后续 Send 全部阻塞，返回放行函数（幂等）。
func (f *fakeStream) block() func() {
	release := make(chan struct{})
	f.mu.Lock()
	f.blocked = true
	f.release = release
	f.mu.Unlock()
	var once sync.Once
	return func() { once.Do(func() { close(release) }) }
}

func (f *fakeStream) push(fr *wirepb.ClientFrame) { f.recvCh <- fr }

func (f *fakeStream) nextFrame(t *testing.T, d time.Duration) *wirepb.ServerFrame {
	t.Helper()
	select {
	case fr := <-f.sentCh:
		return fr
	case <-time.After(d):
		t.Fatal("timeout waiting for frame on fake stream")
	}
	return nil
}

// fakeJoin 在手写流上完成一次准入。
func fakeJoin(t *testing.T, f *fakeStream, id *ident, channelID string, seed []byte, create bool) {
	t.Helper()
	f.push(&wirepb.ClientFrame{Seq: 1, Body: &wirepb.ClientFrame_HelloRequest{
		HelloRequest: &wirepb.HelloRequest{ChannelId: channelID, ProtoVersion: wire.ProtoVersion},
	}})
	var ch *wirepb.Challenge
	for ch == nil {
		fr := f.nextFrame(t, recvTimeout)
		if e := fr.GetError(); e != nil {
			t.Fatalf("handshake rejected: %d %s", e.GetCode(), e.GetMessage())
		}
		ch = fr.GetChallenge()
	}
	proof := crypto.JoinProof(seed, channelID, id.memberID, ch.Nonce)
	var jv []byte
	if create {
		jv = seed
	}
	f.push(&wirepb.ClientFrame{Seq: helloSeq, Body: &wirepb.ClientFrame_Hello{Hello: id.helloWith(channelID, ch.Nonce, func(h *wirepb.Hello) {
		h.JoinVerifier = jv
		h.Proof = proof
	})}})
	for {
		fr := f.nextFrame(t, recvTimeout)
		if e := fr.GetError(); e != nil {
			t.Fatalf("join rejected: %d %s", e.GetCode(), e.GetMessage())
		}
		if fr.GetJoined() != nil {
			return
		}
	}
}

// ---------- docs/03:328-344 十四条 ----------

// 1. 超长 channel_id / member_id：拒绝，不断连崩溃
func TestSessionLongChannelIDAndMemberID(t *testing.T) {
	s := startServer(t, hub.DefaultLimits())

	c := s.dial(t)
	c.sendHelloRequest("ABCDEFGH012345678", wire.ProtoVersion) // 17 字符
	c.expectError(wire.CodeChannelInvalid)
	c.expectStreamEnd(recvTimeout)

	id := newIdent(t, 0x31)
	c2 := s.dial(t)
	ch := c2.handshake(testChannel, wire.ProtoVersion)
	c2.sendHello(id.helloWith(testChannel, ch.Nonce, func(h *wirepb.Hello) {
		h.MemberId = append(h.MemberId, 0x00) // 9 字节
	}))
	c2.expectError(wire.CodeIdentityMismatch)
	c2.expectStreamEnd(recvTimeout)
}

// 2. verifier 差 1 字节 → VERIFIER_REJECT
func TestSessionVerifierOffByOne(t *testing.T) {
	s := startServer(t, hub.DefaultLimits())
	seed := testSeed()

	a := s.dial(t)
	joinOK(t, a, newIdent(t, 0x41), testChannel, seed, true)

	b := s.dial(t)
	id := newIdent(t, 0x42)
	ch := b.handshake(testChannel, wire.ProtoVersion)
	wrong := append([]byte(nil), seed...)
	wrong[0] ^= 0x01
	b.sendHello(id.helloWith(testChannel, ch.Nonce, func(h *wirepb.Hello) {
		h.Proof = crypto.JoinProof(wrong, testChannel, id.memberID, ch.Nonce)
	}))
	b.expectError(wire.CodeVerifierReject)
	b.expectStreamEnd(recvTimeout)
}

// 3. 未 HelloRequest 直接 Hello → CHALLENGE_REQUIRED
func TestSessionHelloBeforeHelloRequest(t *testing.T) {
	s := startServer(t, hub.DefaultLimits())
	c := s.dial(t)
	id := newIdent(t, 0x43)
	c.sendHello(id.helloWith(testChannel, bytes.Repeat([]byte{0x01}, 32), nil))
	c.expectError(wire.CodeChallengeRequired)
	c.expectStreamEnd(recvTimeout)
}

// 4. 同一 nonce 重放 Hello → 第二次 CHALLENGE_EXPIRED
func TestSessionNonceReplay(t *testing.T) {
	s := startServer(t, hub.DefaultLimits())
	seed := testSeed()

	a := s.dial(t)
	idA := newIdent(t, 0x44)
	chA := a.handshake(testChannel, wire.ProtoVersion)
	used := append([]byte(nil), chA.Nonce...)
	a.sendHello(idA.helloWith(testChannel, used, func(h *wirepb.Hello) {
		h.JoinVerifier = seed
		h.Proof = crypto.JoinProof(seed, testChannel, idA.memberID, used)
	}))
	a.expectJoined()

	// 新流：拿到新 nonce，但回显已用过的旧 nonce
	b := s.dial(t)
	idB := newIdent(t, 0x45)
	_ = b.handshake(testChannel, wire.ProtoVersion)
	b.sendHello(idB.helloWith(testChannel, used, func(h *wirepb.Hello) {
		h.Proof = crypto.JoinProof(seed, testChannel, idB.memberID, used)
	}))
	b.expectError(wire.CodeChallengeExpired)
	b.expectStreamEnd(recvTimeout)
}

// 5. 伪造 memberID（与公钥不匹配） → IDENTITY_MISMATCH，不入信道
func TestSessionForgedMemberID(t *testing.T) {
	s := startServer(t, hub.DefaultLimits())
	c := s.dial(t)
	id := newIdent(t, 0x46)
	ch := c.handshake(testChannel, wire.ProtoVersion)
	c.sendHello(id.helloWith(testChannel, ch.Nonce, func(h *wirepb.Hello) {
		h.MemberId = bytes.Repeat([]byte{0xAB}, 8)
		h.Proof = bytes.Repeat([]byte{0x00}, 32)
	}))
	c.expectError(wire.CodeIdentityMismatch)
	c.expectStreamEnd(recvTimeout)
	if _, peers := s.h.Counts(); peers != 0 {
		t.Fatalf("forged peer must not be registered, peers=%d", peers)
	}
}

// 6. 非白名单 kind 带 target_id → TARGET_FORBIDDEN（不断流）
func TestSessionTargetForbidden(t *testing.T) {
	s := startServer(t, hub.DefaultLimits())
	seed := testSeed()
	idA := newIdent(t, 0x47)
	idB := newIdent(t, 0x48)

	a := s.dial(t)
	joinOK(t, a, idA, testChannel, seed, true)
	b := s.dial(t)
	joinOK(t, b, idB, testChannel, seed, false)

	a.sendData(newData(idA, testChannel, wire.KindText, idB.memberID, []byte("cipher")))
	a.expectError(wire.CodeTargetForbidden)

	// 不断流：仍然能 ping/pong，且 B 收不到这条 Data
	a.sendPing(12345)
	f := a.waitFor(recvTimeout, func(f *wirepb.ServerFrame) bool { return f.GetPong() != nil }, "pong")
	if f.GetPong().GetTs() != 12345 {
		t.Fatalf("pong ts = %d", f.GetPong().GetTs())
	}
	b.expectNoData(300 * time.Millisecond)
}

// 附加：Data.msg_id 必须 16B；长度不符丢弃并计数，不回错误、不断流（docs/03 §3.3）。
func TestSessionInvalidMsgIDDropped(t *testing.T) {
	s := startServer(t, hub.DefaultLimits())
	seed := testSeed()
	idA := newIdent(t, 0x61)
	idB := newIdent(t, 0x62)

	a := s.dial(t)
	joinOK(t, a, idA, testChannel, seed, true)
	b := s.dial(t)
	joinOK(t, b, idB, testChannel, seed, false)

	bad := newData(idA, testChannel, wire.KindText, nil, []byte("cipher"))
	bad.MsgId = bytes.Repeat([]byte{0x11}, 15)
	a.sendData(bad)
	b.expectNoData(300 * time.Millisecond)

	// 不断流：后续正常 Ping 仍可用
	a.sendPing(2024)
	f := a.waitFor(recvTimeout, func(f *wirepb.ServerFrame) bool { return f.GetPong() != nil }, "pong")
	if f.GetPong().GetTs() != 2024 {
		t.Fatalf("pong ts = %d", f.GetPong().GetTs())
	}
}

// 附加：Data.target_id 长度必须 8B；长度不符按 2006 处理（同连接 10s 内最多一条，不断流）。
func TestSessionInvalidTargetIDLength(t *testing.T) {
	s := startServer(t, hub.DefaultLimits())
	seed := testSeed()
	idA := newIdent(t, 0x63)
	idB := newIdent(t, 0x64)

	a := s.dial(t)
	joinOK(t, a, idA, testChannel, seed, true)
	b := s.dial(t)
	joinOK(t, b, idB, testChannel, seed, false)

	bad := newData(idA, testChannel, wire.KindRead, bytes.Repeat([]byte{0x11}, 7), []byte("cipher"))
	a.sendData(bad)
	a.expectError(wire.CodeTargetForbidden)
	b.expectNoData(300 * time.Millisecond)

	a.sendPing(3030)
	f := a.waitFor(recvTimeout, func(f *wirepb.ServerFrame) bool { return f.GetPong() != nil }, "pong")
	if f.GetPong().GetTs() != 3030 {
		t.Fatalf("pong ts = %d", f.GetPong().GetTs())
	}
}

// 单聊：合法 DIRECT_TEXT(12) 只投递给 target 成员，同信道其他成员收不到。
func TestSessionDirectTextDelivery(t *testing.T) {
	s := startServer(t, hub.DefaultLimits())
	seed := testSeed()
	idA := newIdent(t, 0x81)
	idB := newIdent(t, 0x82)
	idC := newIdent(t, 0x83)

	a := s.dial(t)
	joinOK(t, a, idA, testChannel, seed, true)
	b := s.dial(t)
	joinOK(t, b, idB, testChannel, seed, false)
	c := s.dial(t)
	joinOK(t, c, idC, testChannel, seed, false)

	dm := newData(idA, testChannel, wire.KindDirectText, idB.memberID, []byte("cipher-dm"))
	a.sendData(dm)
	a.expectAck(wire.AckAccepted)

	got := b.expectData()
	if got.GetKind() != wire.KindDirectText || !bytes.Equal(got.GetTargetId(), idB.memberID) || !bytes.Equal(got.GetSenderId(), idA.memberID) {
		t.Fatalf("unexpected direct frame: kind=%d target=%x sender=%x", got.GetKind(), got.GetTargetId(), got.GetSenderId())
	}
	c.expectNoData(300 * time.Millisecond)
}

// 单聊目标不在本信道（错 target）→ AckNoPeer，不给任何人投递。
func TestSessionDirectTextWrongTarget(t *testing.T) {
	s := startServer(t, hub.DefaultLimits())
	seed := testSeed()
	idA := newIdent(t, 0x84)
	idB := newIdent(t, 0x85)
	a := s.dial(t)
	joinOK(t, a, idA, testChannel, seed, true)
	b := s.dial(t)
	joinOK(t, b, idB, testChannel, seed, false)

	ghost := bytes.Repeat([]byte{0x9E}, 8)
	a.sendData(newData(idA, testChannel, wire.KindDirectText, ghost, []byte("cipher-dm")))
	a.expectAck(wire.AckNoPeer)
	b.expectNoData(300 * time.Millisecond)
}

// 伪造 target：单聊 target 等于 sender 自己 / 缺 target，一律 2006 且不投递。
func TestSessionDirectTextForgedTarget(t *testing.T) {
	cases := []struct {
		name   string
		target func(idA *ident) []byte
	}{
		{"self target", func(idA *ident) []byte { return idA.memberID }},
		{"missing target", func(*ident) []byte { return nil }},
		{"short target", func(*ident) []byte { return bytes.Repeat([]byte{0x01}, 7) }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := startServer(t, hub.DefaultLimits())
			seed := testSeed()
			idA := newIdent(t, 0x86)
			idB := newIdent(t, 0x87)
			a := s.dial(t)
			joinOK(t, a, idA, testChannel, seed, true)
			b := s.dial(t)
			joinOK(t, b, idB, testChannel, seed, false)

			a.sendData(newData(idA, testChannel, wire.KindDirectText, tc.target(idA), []byte("cipher-dm")))
			a.expectError(wire.CodeTargetForbidden)
			b.expectNoData(250 * time.Millisecond)
		})
	}
}

// 非白名单 kind 携带 target（含文件类 kind，单聊禁止携带文件帧）→ 2006，不投递。
func TestSessionForbiddenKindWithTarget(t *testing.T) {
	for _, kind := range []uint32{wire.KindFileOffer, wire.KindFileChunk, wire.KindFileEnd, wire.KindTyping, wire.KindChannelMeta} {
		t.Run(fmt.Sprintf("kind=%d", kind), func(t *testing.T) {
			s := startServer(t, hub.DefaultLimits())
			seed := testSeed()
			idA := newIdent(t, 0x88)
			idB := newIdent(t, 0x89)
			a := s.dial(t)
			joinOK(t, a, idA, testChannel, seed, true)
			b := s.dial(t)
			joinOK(t, b, idB, testChannel, seed, false)

			a.sendData(newData(idA, testChannel, kind, idB.memberID, []byte("cipher")))
			a.expectError(wire.CodeTargetForbidden)
			b.expectNoData(250 * time.Millisecond)
		})
	}
}

// 跨信道：单聊 target 只能是本信道成员，不能命中其他信道的同 memberID；
// 且把 Data.channel_id 改为其他信道时按 NOT_REGISTERED 拒绝并断流。
func TestSessionDirectTextCrossChannel(t *testing.T) {
	s := startServer(t, hub.DefaultLimits())
	seed := testSeed()
	seed2 := bytes.Repeat([]byte{0x6B}, 32)
	idA := newIdent(t, 0x8A)
	idB := newIdent(t, 0x8B)
	idC := newIdent(t, 0x8C)

	a := s.dial(t)
	joinOK(t, a, idA, testChannel, seed, true)
	b := s.dial(t)
	joinOK(t, b, idB, testChannel, seed, false)
	c := s.dial(t)
	joinOK(t, c, idC, testChannel2, seed2, true)

	// C 不在 channel1：A 在 channel1 定向 C → AckNoPeer，C 收不到。
	a.sendData(newData(idA, testChannel, wire.KindDirectText, idC.memberID, []byte("cipher-cross")))
	a.expectAck(wire.AckNoPeer)
	c.expectNoData(300 * time.Millisecond)

	// 把 channel_id 改成 channel2 注入 → NOT_REGISTERED 并断流，C 仍收不到。
	a.sendData(newData(idA, testChannel2, wire.KindDirectText, idC.memberID, []byte("cipher-cross")))
	a.expectError(wire.CodeNotRegistered)
	a.expectStreamEnd(recvTimeout)
	c.expectNoData(300 * time.Millisecond)
	b.expectNoData(100 * time.Millisecond)
}

// 7. 未 Hello 直接 Data → NOT_REGISTERED，断开
func TestSessionDataBeforeHello(t *testing.T) {
	s := startServer(t, hub.DefaultLimits())
	id := newIdent(t, 0x49)

	c := s.dial(t)
	c.sendData(newData(id, testChannel, wire.KindText, nil, []byte("cipher")))
	c.expectError(wire.CodeNotRegistered)
	c.expectStreamEnd(recvTimeout)

	// 已发 HelloRequest 但未 Hello 时发 Data 同样是 3001
	c2 := s.dial(t)
	_ = c2.handshake(testChannel, wire.ProtoVersion)
	c2.sendData(newData(id, testChannel, wire.KindText, nil, []byte("cipher")))
	c2.expectError(wire.CodeNotRegistered)
	c2.expectStreamEnd(recvTimeout)
}

// 8. 320 KiB+1 帧 → FRAME_TOO_LARGE
func TestSessionFrameTooLarge(t *testing.T) {
	s := startServer(t, hub.DefaultLimits())
	seed := testSeed()
	id := newIdent(t, 0x4A)

	c := s.dial(t)
	joinOK(t, c, id, testChannel, seed, true)

	big := newData(id, testChannel, wire.KindText, nil, bytes.Repeat([]byte{0x7F}, wire.MaxFrameBytes+1))
	c.sendData(big)
	c.expectError(wire.CodeFrameTooLarge)
	c.expectStreamEnd(recvTimeout)
}

// 9. 队列灌满 → QUEUE_FULL，慢消费者被断开，其他 peer 不受影响
//
// 用「字节配额」触发溢出（而非依赖 HTTP2 流控的调度差异）：
// 慢消费者的 Send 被闸门卡住，一个 32 KiB 帧就占掉 64 KiB 配额的一半，
// 很快撞上 QueueBytesPerPeer → hub 以 2003 驱逐该 peer；其他信道的 peer 不受影响。
func TestSessionQueueFullSlowConsumer(t *testing.T) {
	l := hub.DefaultLimits()
	l.QueueBytesPerPeer = 64 << 10
	s := startServer(t, l)
	seed := testSeed()

	idA := newIdent(t, 0x4B)
	idC := newIdent(t, 0x4C)
	idSlow := newIdent(t, 0x4D)

	a := s.dial(t)
	joinOK(t, a, idA, testChannel, seed, true)
	c := s.dial(t)
	joinOK(t, c, idC, testChannel2, seed, true) // 另一个信道：不应受影响

	// 慢消费者：手写流，Send 被闸门卡住 → per-peer 字节配额必然溢出
	slow := newFakeStream()
	t.Cleanup(slow.cancel)
	go func() { _ = s.svc.Session(slow) }()
	fakeJoin(t, slow, idSlow, testChannel, seed, false)
	release := slow.block()

	ct := bytes.Repeat([]byte{0x33}, 32<<10)
	for i := 0; i < 8; i++ {
		a.sendData(newData(idA, testChannel, wire.KindText, nil, ct))
	}
	release()

	// 慢消费者应当收到 2003（之前可能有已排队的业务帧）
	deadline := time.After(10 * time.Second)
	for {
		select {
		case fr := <-slow.sentCh:
			if e := fr.GetError(); e != nil {
				if e.GetCode() != wire.CodeQueueFull {
					t.Fatalf("error code = %d, want %d", e.GetCode(), wire.CodeQueueFull)
				}
				goto slowDone
			}
		case <-deadline:
			conns, peers := s.h.Counts()
			t.Fatalf("timeout: slow consumer did not receive QUEUE_FULL (conns=%d peers=%d pending=%d roster=%d)",
				conns, peers, len(slow.sentCh), len(s.h.Roster(testChannel)))
		}
	}

slowDone:

	// 其他 peer 不受影响：另一信道的 C 仍可用，A 也仍可用
	c.sendPing(4242)
	f := c.waitFor(recvTimeout, func(f *wirepb.ServerFrame) bool { return f.GetPong() != nil }, "pong for c")
	if f.GetPong().GetTs() != 4242 {
		t.Fatalf("c pong ts = %d", f.GetPong().GetTs())
	}
	a.sendPing(777)
	f = a.waitFor(recvTimeout, func(f *wirepb.ServerFrame) bool { return f.GetPong() != nil }, "pong for a")
	if f.GetPong().GetTs() != 777 {
		t.Fatalf("a pong ts = %d", f.GetPong().GetTs())
	}
}

// 10. 同一 member 双连接 → 旧连接 SESSION_REPLACED
func TestSessionSameMemberTwoConnections(t *testing.T) {
	s := startServer(t, hub.DefaultLimits())
	seed := testSeed()
	id := newIdent(t, 0x4E)

	first := s.dial(t)
	joinOK(t, first, id, testChannel, seed, true)

	second := s.dial(t)
	joinOK(t, second, id, testChannel, seed, false)

	first.expectError(wire.CodeSessionReplaced)
	first.expectStreamEnd(recvTimeout)

	// 新连接正常
	second.sendPing(4242)
	f := second.waitFor(recvTimeout, func(f *wirepb.ServerFrame) bool { return f.GetPong() != nil }, "pong")
	if f.GetPong().GetTs() != 4242 {
		t.Fatalf("pong ts = %d", f.GetPong().GetTs())
	}
}

// 11. 跨信道 Data → 不投递给其他信道
func TestSessionCrossChannelData(t *testing.T) {
	s := startServer(t, hub.DefaultLimits())
	seed := testSeed()
	idA := newIdent(t, 0x51)
	idB := newIdent(t, 0x52)

	a := s.dial(t)
	joinOK(t, a, idA, testChannel, seed, true)
	b := s.dial(t)
	joinOK(t, b, idB, testChannel2, seed, true)

	// A 声称自己是 testChannel2 的成员
	a.sendData(newData(idA, testChannel2, wire.KindText, nil, []byte("cipher")))
	a.expectError(wire.CodeNotRegistered)
	b.expectNoData(300 * time.Millisecond)
}

// 12. 未知 kind → 丢弃并计数，不崩溃、不断流
func TestSessionUnknownKind(t *testing.T) {
	s := startServer(t, hub.DefaultLimits())
	seed := testSeed()
	idA := newIdent(t, 0x53)
	idB := newIdent(t, 0x54)

	a := s.dial(t)
	joinOK(t, a, idA, testChannel, seed, true)
	b := s.dial(t)
	joinOK(t, b, idB, testChannel, seed, false)

	a.sendData(newData(idA, testChannel, 99, nil, []byte("cipher")))
	// 无错误帧，且连接仍可用
	a.sendPing(5150)
	f := a.waitFor(recvTimeout, func(f *wirepb.ServerFrame) bool { return f.GetPong() != nil }, "pong")
	if f.GetPong().GetTs() != 5150 {
		t.Fatalf("pong ts = %d", f.GetPong().GetTs())
	}
	b.expectNoData(300 * time.Millisecond)
}

// 13. 帧乱序 / 重放（seq 回退）→ 丢弃，不重复投递
func TestSessionSeqReplay(t *testing.T) {
	s := startServer(t, hub.DefaultLimits())
	seed := testSeed()
	idA := newIdent(t, 0x55)
	idB := newIdent(t, 0x56)

	a := s.dial(t)
	joinOK(t, a, idA, testChannel, seed, true)
	b := s.dial(t)
	joinOK(t, b, idB, testChannel, seed, false)

	msg := newData(idA, testChannel, wire.KindText, nil, []byte("cipher"))
	a.sendDataSeq(10, msg)
	if got := b.expectData(); !bytes.Equal(got.GetMsgId(), msg.GetMsgId()) {
		t.Fatalf("msg id = %x", got.GetMsgId())
	}

	// seq 回退：丢弃，不再投递
	a.sendDataSeq(9, msg)
	b.expectNoData(300 * time.Millisecond)
}

// 14. 定向 target_id 无对端 → Ack{status=NO_PEER}
func TestSessionTargetedNoPeer(t *testing.T) {
	s := startServer(t, hub.DefaultLimits())
	seed := testSeed()
	id := newIdent(t, 0x57)

	a := s.dial(t)
	joinOK(t, a, id, testChannel, seed, true)

	ghost := bytes.Repeat([]byte{0x9F}, 8)
	a.sendData(newData(id, testChannel, wire.KindRead, ghost, []byte("cipher")))
	a.expectAck(wire.AckNoPeer)
}

// 附加：RosterRequest 返回本信道在线成员快照（含自己与另一成员，服务端不落盘）
func TestSessionRosterRequest(t *testing.T) {
	s := startServer(t, hub.DefaultLimits())
	seed := testSeed()
	idA := newIdent(t, 0x5B)
	idB := newIdent(t, 0x5C)

	a := s.dial(t)
	joinOK(t, a, idA, testChannel, seed, true)
	b := s.dial(t)
	joinOK(t, b, idB, testChannel, seed, false)

	a.sendRosterRequest()
	f := a.waitFor(recvTimeout, func(f *wirepb.ServerFrame) bool { return f.GetRoster() != nil }, "roster")
	roster := f.GetRoster()
	if len(roster.GetRoster()) != 2 {
		t.Fatalf("roster size = %d, want 2", len(roster.GetRoster()))
	}
	seen := map[string]bool{}
	for _, m := range roster.GetRoster() {
		seen[hex.EncodeToString(m.GetMemberId())] = true
		if m.GetStatus() != wire.PresenceOnline {
			t.Fatalf("status = %d", m.GetStatus())
		}
	}
	if !seen[hex.EncodeToString(idA.memberID)] || !seen[hex.EncodeToString(idB.memberID)] {
		t.Fatalf("roster missing member: %v", seen)
	}
}

// 附加：Leave 优雅关流；Ping/Pong 原样回显
func TestSessionLeaveAndPing(t *testing.T) {
	s := startServer(t, hub.DefaultLimits())
	seed := testSeed()
	id := newIdent(t, 0x58)

	c := s.dial(t)
	joinOK(t, c, id, testChannel, seed, true)

	c.sendPing(987654321)
	f := c.waitFor(recvTimeout, func(f *wirepb.ServerFrame) bool { return f.GetPong() != nil }, "pong")
	if f.GetPong().GetTs() != 987654321 {
		t.Fatalf("pong ts = %d", f.GetPong().GetTs())
	}

	c.sendLeave()
	c.expectStreamEnd(recvTimeout)
	waitPeers(t, s, 0)
}

// 附加：令牌桶耗尽 → Ack{status=2}，丢帧但不断流（§4.2）
func TestSessionRateLimitedAck(t *testing.T) {
	l := hub.DefaultLimits()
	l.FrameRate = 1
	l.FrameBurst = 1
	l.ByteRate = 1 << 30
	l.ByteBurst = 1 << 30
	s := startServer(t, l)
	seed := testSeed()
	idA := newIdent(t, 0x59)
	idB := newIdent(t, 0x5A)

	a := s.dial(t)
	joinOK(t, a, idA, testChannel, seed, true)
	b := s.dial(t)
	joinOK(t, b, idB, testChannel, seed, false)

	// 第一个帧消耗掉唯一的帧令牌 → Ack{0}
	a.sendData(newData(idA, testChannel, wire.KindText, nil, []byte("cipher-1")))
	a.expectAck(wire.AckAccepted)
	// 第二个帧令牌桶已空 → Ack{2}（限流，丢帧、清空队列）
	a.sendData(newData(idA, testChannel, wire.KindText, nil, []byte("cipher-2")))
	a.expectAck(wire.AckRateLimited)

	// B 只应收到第一条，且连接仍可用
	if got := b.expectData(); !bytes.Equal(got.GetCiphertext(), []byte("cipher-1")) {
		t.Fatalf("b got ciphertext %q", got.GetCiphertext())
	}
	b.expectNoData(200 * time.Millisecond)
	a.sendPing(2026)
	f := a.waitFor(recvTimeout, func(f *wirepb.ServerFrame) bool { return f.GetPong() != nil }, "pong")
	if f.GetPong().GetTs() != 2026 {
		t.Fatalf("pong ts = %d", f.GetPong().GetTs())
	}
}

// 附加：客户端→服务端 Ack（v1 预留）丢弃并计数，不回错误
func TestSessionClientAckDropped(t *testing.T) {
	s := startServer(t, hub.DefaultLimits())
	seed := testSeed()
	id := newIdent(t, 0x5B)

	c := s.dial(t)
	joinOK(t, c, id, testChannel, seed, true)

	c.send(&wirepb.ClientFrame{Seq: c.nextSeq(), Body: &wirepb.ClientFrame_Ack{Ack: &wirepb.Ack{
		MsgId: bytes.Repeat([]byte{0x01}, 16), Status: wire.AckAccepted,
	}}})

	// 无错误帧、连接仍可用
	c.sendPing(9)
	f := c.waitFor(recvTimeout, func(f *wirepb.ServerFrame) bool { return f.GetPong() != nil }, "pong")
	if f.GetPong().GetTs() != 9 {
		t.Fatalf("pong ts = %d", f.GetPong().GetTs())
	}
}

// 15. 每 IP 并发连接上限（docs/03 §9：默认 20）：第 21 条入口即被拒，
// 释放一条额度后可重新建流。拒绝走 gRPC ResourceExhausted（§6 无连接级错误码）。
func TestSessionPerIPConnectionLimit(t *testing.T) {
	l := hub.DefaultLimits()
	if l.MaxConnsPerIP != 20 {
		t.Fatalf("default max_conns_per_ip = %d, want 20 (docs/03 §9)", l.MaxConnsPerIP)
	}
	s := startServer(t, l)

	// openReady 建流并完成 HelloRequest→Challenge，确保服务端已占用额度。
	openReady := func() (context.CancelFunc, error) {
		stream, cancel := s.newStream(t)
		if err := stream.Send(&wirepb.ClientFrame{Seq: 1, Body: &wirepb.ClientFrame_HelloRequest{
			HelloRequest: &wirepb.HelloRequest{ChannelId: testChannel2, ProtoVersion: wire.ProtoVersion},
		}}); err != nil {
			cancel()
			return nil, err
		}
		if _, err := stream.Recv(); err != nil {
			cancel()
			return nil, err
		}
		return cancel, nil
	}

	cancels := make([]context.CancelFunc, 0, l.MaxConnsPerIP)
	for i := 0; i < l.MaxConnsPerIP; i++ {
		cancel, err := openReady()
		if err != nil {
			t.Fatalf("stream %d/%d rejected below the limit: %v", i+1, l.MaxConnsPerIP, err)
		}
		cancels = append(cancels, cancel)
	}

	// 第 21 条：被 ResourceExhausted 拒绝
	_, err := openReady()
	if status.Code(err) != codes.ResourceExhausted {
		t.Fatalf("21st stream err = %v (code %v), want ResourceExhausted", err, status.Code(err))
	}

	// 释放一条额度后应能重新建流（等待服务端解流）
	cancels[0]()
	deadline := time.Now().Add(5 * time.Second)
	var lastErr error
	for time.Now().Before(deadline) {
		cancel, err := openReady()
		if err == nil {
			cancel()
			return
		}
		lastErr = err
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("after releasing one slot a new stream should be accepted, last err = %v", lastErr)
}

func waitPeers(t *testing.T, s *testServer, want int) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if _, peers := s.h.Counts(); peers == want {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	_, peers := s.h.Counts()
	t.Fatalf("peers = %d, want %d", peers, want)
}

// TestHandshakeTimeout 验证 limits.handshake_timeout 被真正执行（docs/07 §8：10s，测试缩短）。
func TestHandshakeTimeout(t *testing.T) {
	l := hub.DefaultLimits()
	l.HandshakeTimeout = 150 * time.Millisecond
	ts := startServer(t, l)

	stream, _ := ts.newStream(t)
	done := make(chan error, 1)
	go func() {
		_, err := stream.Recv()
		done <- err
	}()

	select {
	case err := <-done:
		if err == nil {
			t.Fatal("server should close the stream on handshake timeout")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("handshake timeout not enforced: stream still open")
	}

	var buf bytes.Buffer
	if err := ts.h.WriteMetrics(&buf); err != nil {
		t.Fatalf("WriteMetrics: %v", err)
	}
	if !strings.Contains(buf.String(), `cryhub_dropped_total{reason="handshake_timeout"} 1`) {
		t.Fatalf("missing handshake_timeout drop:\n%s", buf.String())
	}
	if _, peers := ts.h.Counts(); peers != 0 {
		t.Fatalf("peers = %d, want 0 after handshake timeout", peers)
	}
}
