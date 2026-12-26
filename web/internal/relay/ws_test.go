package relay_test

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"google.golang.org/protobuf/proto"

	"cryhub/server/internal/hub"
	"cryhub/server/internal/relay"
	"cryhub/shared/crypto"
	"cryhub/shared/wire"
	wirepb "cryhub/shared/wire/gen"
)

// ---------- WebSocket 测试客户端 ----------

type wsClient struct {
	t    *testing.T
	conn *websocket.Conn

	frames chan *wirepb.ServerFrame
	done   chan struct{}
	term   chan struct{}
	once   sync.Once

	mu      sync.Mutex
	termErr error
	seq     uint32
}

func wsURL(httpURL string) string {
	return "ws" + strings.TrimPrefix(httpURL, "http") + relay.WSPath
}

// startWSServer 在 httptest 上启动只暴露 /ws/relay 的 WS 网关（与 gRPC 共用 hub/relay）。
func startWSServer(t *testing.T, h *hub.Hub, svc *relay.Relay) string {
	t.Helper()
	srv := httptest.NewServer(svc.WSHandler())
	t.Cleanup(srv.Close)
	return wsURL(srv.URL)
}

func dialWS(t *testing.T, url string) *wsClient {
	return dialWSClient(t, url, nil)
}

func dialWSClient(t *testing.T, url string, client *http.Client) *wsClient {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), recvTimeout)
	defer cancel()
	var opts *websocket.DialOptions
	if client != nil {
		opts = &websocket.DialOptions{HTTPClient: client}
	}
	conn, resp, err := websocket.Dial(ctx, url, opts)
	if err != nil {
		code := 0
		if resp != nil {
			code = resp.StatusCode
		}
		t.Fatalf("ws dial %s: %v (http %d)", url, err, code)
	}
	c := &wsClient{
		t:      t,
		conn:   conn,
		frames: make(chan *wirepb.ServerFrame, 1024),
		done:   make(chan struct{}),
		term:   make(chan struct{}),
	}
	go c.pump()
	t.Cleanup(c.close)
	return c
}

func (c *wsClient) pump() {
	defer close(c.term)
	for {
		typ, data, err := c.conn.Read(context.Background())
		if err != nil {
			c.mu.Lock()
			c.termErr = err
			c.mu.Unlock()
			return
		}
		if typ != websocket.MessageBinary {
			continue // 服务端只发二进制帧
		}
		f := &wirepb.ServerFrame{}
		if err := proto.Unmarshal(data, f); err != nil {
			c.mu.Lock()
			c.termErr = fmt.Errorf("decode ServerFrame: %w", err)
			c.mu.Unlock()
			return
		}
		select {
		case c.frames <- f:
		case <-c.done:
			return
		}
	}
}

func (c *wsClient) close() {
	c.once.Do(func() {
		close(c.done)
		_ = c.conn.CloseNow()
	})
	select {
	case <-c.term:
	case <-time.After(2 * time.Second):
	}
}

func (c *wsClient) err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.termErr
}

func (c *wsClient) nextSeq() uint32 {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.seq++
	return c.seq
}

func (c *wsClient) sendRaw(typ websocket.MessageType, data []byte) error {
	ctx, cancel := context.WithTimeout(context.Background(), recvTimeout)
	defer cancel()
	return c.conn.Write(ctx, typ, data)
}

func (c *wsClient) send(f *wirepb.ClientFrame) {
	c.t.Helper()
	b, err := proto.Marshal(f)
	if err != nil {
		c.t.Fatalf("marshal ClientFrame: %v", err)
	}
	if err := c.sendRaw(websocket.MessageBinary, b); err != nil {
		c.t.Fatalf("ws send: %v", err)
	}
}

func (c *wsClient) sendHelloRequest(channelID string, version uint32) {
	c.t.Helper()
	c.send(&wirepb.ClientFrame{Seq: c.nextSeq(), Body: &wirepb.ClientFrame_HelloRequest{
		HelloRequest: &wirepb.HelloRequest{ChannelId: channelID, ProtoVersion: version},
	}})
}

func (c *wsClient) sendHello(h *wirepb.Hello) {
	c.t.Helper()
	c.send(&wirepb.ClientFrame{Seq: helloSeq, Body: &wirepb.ClientFrame_Hello{Hello: h}})
}

func (c *wsClient) sendData(d *wirepb.Data) {
	c.sendDataSeq(c.nextSeq(), d)
}

func (c *wsClient) sendDataSeq(seq uint32, d *wirepb.Data) {
	c.t.Helper()
	c.send(&wirepb.ClientFrame{Seq: seq, Body: &wirepb.ClientFrame_Data{Data: d}})
}

func (c *wsClient) sendPing(ts int64) {
	c.t.Helper()
	c.send(&wirepb.ClientFrame{Seq: c.nextSeq(), Body: &wirepb.ClientFrame_Ping{Ping: &wirepb.Ping{Ts: ts}}})
}

func (c *wsClient) sendLeave() {
	c.t.Helper()
	c.send(&wirepb.ClientFrame{Seq: c.nextSeq(), Body: &wirepb.ClientFrame_Leave{Leave: &wirepb.Leave{Reason: 0}}})
}

func (c *wsClient) sendRosterRequest() {
	c.t.Helper()
	c.send(&wirepb.ClientFrame{Seq: c.nextSeq(), Body: &wirepb.ClientFrame_RosterRequest{RosterRequest: &wirepb.RosterRequest{}}})
}

func (c *wsClient) waitFor(d time.Duration, match func(*wirepb.ServerFrame) bool, what string) *wirepb.ServerFrame {
	c.t.Helper()
	deadline := time.After(d)
	for {
		select {
		case f := <-c.frames:
			if match(f) {
				return f
			}
		case <-c.term:
			select {
			case f := <-c.frames:
				if match(f) {
					return f
				}
			default:
			}
			c.t.Fatalf("ws closed while waiting for %s: %v", what, c.err())
		case <-deadline:
			c.t.Fatalf("timeout waiting for %s", what)
		}
	}
}

func (c *wsClient) expectError(code uint32) *wirepb.Error {
	c.t.Helper()
	f := c.waitFor(recvTimeout, func(f *wirepb.ServerFrame) bool { return f.GetError() != nil }, "error frame")
	e := f.GetError()
	if e.GetCode() != code {
		c.t.Fatalf("error code = %d (%s), want %d", e.GetCode(), e.GetMessage(), code)
	}
	return e
}

func (c *wsClient) expectAck(status uint32) *wirepb.Ack {
	c.t.Helper()
	f := c.waitFor(recvTimeout, func(f *wirepb.ServerFrame) bool { return f.GetAck() != nil }, "ack frame")
	a := f.GetAck()
	if a.GetStatus() != status {
		c.t.Fatalf("ack status = %d, want %d", a.GetStatus(), status)
	}
	return a
}

func (c *wsClient) expectJoined() *wirepb.Joined {
	c.t.Helper()
	f := c.waitFor(recvTimeout, func(f *wirepb.ServerFrame) bool { return f.GetJoined() != nil }, "joined frame")
	return f.GetJoined()
}

func (c *wsClient) expectData() *wirepb.Data {
	c.t.Helper()
	f := c.waitFor(recvTimeout, func(f *wirepb.ServerFrame) bool { return f.GetData() != nil }, "data frame")
	return f.GetData()
}

func (c *wsClient) expectNoData(d time.Duration) {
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

// expectClose 等待服务端关闭连接并校验 WebSocket 关闭码。
func (c *wsClient) expectClose(want websocket.StatusCode) {
	c.t.Helper()
	select {
	case <-c.term:
	case <-time.After(recvTimeout):
		c.t.Fatal("timeout waiting for ws close")
	}
	if got := websocket.CloseStatus(c.err()); got != want {
		c.t.Fatalf("ws close status = %v (%v), want %v", got, c.err(), want)
	}
}

func (c *wsClient) handshake(channelID string, version uint32) *wirepb.Challenge {
	c.t.Helper()
	c.sendHelloRequest(channelID, version)
	f := c.waitFor(recvTimeout, func(*wirepb.ServerFrame) bool { return true }, "challenge")
	if e := f.GetError(); e != nil {
		c.t.Fatalf("handshake rejected: %d %s", e.GetCode(), e.GetMessage())
	}
	ch := f.GetChallenge()
	if ch == nil {
		c.t.Fatalf("want challenge, got %T", f.GetBody())
	}
	return ch
}

// joinWS 在 WebSocket 上完成一次成功准入（create=true 时携带 join_verifier 建信道）。
func joinWS(t *testing.T, c *wsClient, id *ident, channelID string, seed []byte, create bool) *wirepb.Joined {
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

func waitHubCounts(t *testing.T, h *hub.Hub, wantConns, wantPeers int) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		conns, peers := h.Counts()
		if conns == wantConns && peers == wantPeers {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	conns, peers := h.Counts()
	t.Fatalf("hub counts = (conns=%d, peers=%d), want (%d, %d)", conns, peers, wantConns, wantPeers)
}

func rosterIDs(roster []*wirepb.RosterMember) map[string]bool {
	out := make(map[string]bool, len(roster))
	for _, m := range roster {
		out[hex.EncodeToString(m.GetMemberId())] = true
	}
	return out
}

// ---------- 测试用例 ----------

// TestWSOverTLS：WSS（同一证书的 TLS 1.3，ALPN http/1.1）可完成完整准入与 Ping/Leave。
func TestWSOverTLS(t *testing.T) {
	l := hub.DefaultLimits()
	h := hub.New(l, nil)
	svc := relay.New(h, nil, l)
	srv := httptest.NewTLSServer(svc.WSHandler())
	t.Cleanup(srv.Close)

	c := dialWSClient(t, wsURL(srv.URL), srv.Client())
	joined := joinWS(t, c, newIdent(t, 0x51), testChannel, testSeed(), true)
	if joined.GetChannelId() != testChannel || !joined.GetChannelCreated() {
		t.Fatalf("joined over TLS = %+v", joined)
	}
	c.sendPing(5151)
	f := c.waitFor(recvTimeout, func(f *wirepb.ServerFrame) bool { return f.GetPong() != nil }, "pong over TLS")
	if f.GetPong().GetTs() != 5151 {
		t.Fatalf("pong ts = %d", f.GetPong().GetTs())
	}
	c.sendLeave()
	c.expectClose(websocket.StatusNormalClosure)
	waitHubCounts(t, h, 0, 0)
}

// TestWSHandshakeJoinPingLeave：WSS/WS 入口完整复用 HelloRequest→Challenge→Hello→Joined、
// Ping/Pong、RosterRequest、Leave 与 hub 计数。
func TestWSHandshakeJoinPingLeave(t *testing.T) {
	l := hub.DefaultLimits()
	h := hub.New(l, nil)
	svc := relay.New(h, nil, l)
	url := startWSServer(t, h, svc)

	c := dialWS(t, url)
	id := newIdent(t, 0x21)
	seed := testSeed()
	joined := joinWS(t, c, id, testChannel, seed, true)

	if joined.GetChannelId() != testChannel || !joined.GetChannelCreated() {
		t.Fatalf("joined = %+v", joined)
	}
	if !bytes.Equal(joined.GetSelfMemberId(), id.memberID) {
		t.Fatalf("self_member_id = %x, want %x", joined.GetSelfMemberId(), id.memberID)
	}
	if joined.GetMaxFrameBytes() != wire.MaxFrameBytes {
		t.Fatalf("max_frame_bytes = %d, want %d", joined.GetMaxFrameBytes(), wire.MaxFrameBytes)
	}
	if ids := rosterIDs(joined.GetRoster()); len(ids) != 1 || !ids[hex.EncodeToString(id.memberID)] {
		t.Fatalf("joined roster = %v", ids)
	}
	waitHubCounts(t, h, 1, 1)

	c.sendPing(123456)
	f := c.waitFor(recvTimeout, func(f *wirepb.ServerFrame) bool { return f.GetPong() != nil }, "pong")
	if f.GetPong().GetTs() != 123456 {
		t.Fatalf("pong ts = %d", f.GetPong().GetTs())
	}

	c.sendRosterRequest()
	rf := c.waitFor(recvTimeout, func(f *wirepb.ServerFrame) bool { return f.GetRoster() != nil }, "roster")
	if ids := rosterIDs(rf.GetRoster().GetRoster()); len(ids) != 1 || !ids[hex.EncodeToString(id.memberID)] {
		t.Fatalf("roster = %v", ids)
	}
	if rf.GetRoster().GetServerTime() == 0 {
		t.Fatal("roster server_time = 0")
	}

	c.sendLeave()
	c.expectClose(websocket.StatusNormalClosure)
	waitHubCounts(t, h, 0, 0)
}

// TestWSRejectUnadmitted：未完成准入的 Data/Hello 被既有错误码拒绝并关闭；
// 文本消息与非法 protobuf 在传输适配层被拒绝（1003 / 1007）。
func TestWSRejectUnadmitted(t *testing.T) {
	t.Run("data before hello_request", func(t *testing.T) {
		l := hub.DefaultLimits()
		h := hub.New(l, nil)
		svc := relay.New(h, nil, l)
		c := dialWS(t, startWSServer(t, h, svc))
		id := newIdent(t, 0x22)
		c.sendData(newData(id, testChannel, wire.KindText, nil, []byte("cipher")))
		c.expectError(wire.CodeNotRegistered)
		c.expectClose(websocket.StatusNormalClosure)
		waitHubCounts(t, h, 0, 0)
	})

	t.Run("hello before hello_request", func(t *testing.T) {
		l := hub.DefaultLimits()
		h := hub.New(l, nil)
		svc := relay.New(h, nil, l)
		c := dialWS(t, startWSServer(t, h, svc))
		id := newIdent(t, 0x23)
		c.sendHello(id.helloWith(testChannel, bytes.Repeat([]byte{0x01}, 32), nil))
		c.expectError(wire.CodeChallengeRequired)
		c.expectClose(websocket.StatusNormalClosure)
		waitHubCounts(t, h, 0, 0)
	})

	t.Run("wrong proto version", func(t *testing.T) {
		l := hub.DefaultLimits()
		h := hub.New(l, nil)
		svc := relay.New(h, nil, l)
		c := dialWS(t, startWSServer(t, h, svc))
		c.sendHelloRequest(testChannel, 99)
		c.expectError(wire.CodeVersionUnsupported)
		c.expectClose(websocket.StatusNormalClosure)
		waitHubCounts(t, h, 0, 0)
	})

	t.Run("bad verifier proof", func(t *testing.T) {
		l := hub.DefaultLimits()
		h := hub.New(l, nil)
		svc := relay.New(h, nil, l)
		url := startWSServer(t, h, svc)
		seed := testSeed()

		a := dialWS(t, url)
		joinWS(t, a, newIdent(t, 0x24), testChannel, seed, true)

		b := dialWS(t, url)
		idB := newIdent(t, 0x25)
		ch := b.handshake(testChannel, wire.ProtoVersion)
		wrong := append([]byte(nil), seed...)
		wrong[0] ^= 0x01
		b.sendHello(idB.helloWith(testChannel, ch.Nonce, func(h *wirepb.Hello) {
			h.Proof = crypto.JoinProof(wrong, testChannel, idB.memberID, ch.Nonce)
		}))
		b.expectError(wire.CodeVerifierReject)
		b.expectClose(websocket.StatusNormalClosure)
		waitHubCounts(t, h, 1, 1)
	})

	t.Run("text message rejected", func(t *testing.T) {
		l := hub.DefaultLimits()
		h := hub.New(l, nil)
		svc := relay.New(h, nil, l)
		c := dialWS(t, startWSServer(t, h, svc))
		if err := c.sendRaw(websocket.MessageText, []byte("not-a-binary-frame")); err != nil {
			t.Fatalf("send text: %v", err)
		}
		c.expectClose(websocket.StatusUnsupportedData)
		waitHubCounts(t, h, 0, 0)
	})

	t.Run("invalid protobuf rejected", func(t *testing.T) {
		l := hub.DefaultLimits()
		h := hub.New(l, nil)
		svc := relay.New(h, nil, l)
		c := dialWS(t, startWSServer(t, h, svc))
		if err := c.sendRaw(websocket.MessageBinary, []byte{0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff}); err != nil {
			t.Fatalf("send garbage: %v", err)
		}
		c.expectClose(websocket.StatusInvalidFramePayloadData)
		waitHubCounts(t, h, 0, 0)
	})
}

// TestWSFrameForwarding：WS→WS 的 Data 经同一个 hub 扇出、Ack 与广播字段保持一致。
func TestWSFrameForwarding(t *testing.T) {
	l := hub.DefaultLimits()
	h := hub.New(l, nil)
	svc := relay.New(h, nil, l)
	url := startWSServer(t, h, svc)
	seed := testSeed()
	idA := newIdent(t, 0x31)
	idB := newIdent(t, 0x32)

	a := dialWS(t, url)
	joinWS(t, a, idA, testChannel, seed, true)
	b := dialWS(t, url)
	joinWS(t, b, idB, testChannel, seed, false)
	waitHubCounts(t, h, 2, 2)

	// A → B 广播
	msg := newData(idA, testChannel, wire.KindText, nil, []byte("cipher-from-ws-a"))
	a.sendData(msg)
	a.expectAck(wire.AckAccepted)
	got := b.expectData()
	if !bytes.Equal(got.GetMsgId(), msg.GetMsgId()) ||
		!bytes.Equal(got.GetSenderId(), idA.memberID) ||
		!bytes.Equal(got.GetCiphertext(), []byte("cipher-from-ws-a")) ||
		got.GetKind() != wire.KindText {
		t.Fatalf("forwarded data mismatch: %+v", got)
	}
	a.expectNoData(200 * time.Millisecond)

	// B → A 广播
	msg2 := newData(idB, testChannel, wire.KindText, nil, []byte("cipher-from-ws-b"))
	b.sendData(msg2)
	b.expectAck(wire.AckAccepted)
	got2 := a.expectData()
	if !bytes.Equal(got2.GetMsgId(), msg2.GetMsgId()) || !bytes.Equal(got2.GetCiphertext(), []byte("cipher-from-ws-b")) {
		t.Fatalf("forwarded data mismatch: %+v", got2)
	}
}

// TestWSFrameTooLarge：320 KiB+1 由共享 session 回 2001 FRAME_TOO_LARGE；
// 超过 WS 读上限（384 KiB）在传输层以 1009 关闭。
func TestWSFrameTooLarge(t *testing.T) {
	t.Run("320KiB+1 -> FRAME_TOO_LARGE", func(t *testing.T) {
		l := hub.DefaultLimits()
		h := hub.New(l, nil)
		svc := relay.New(h, nil, l)
		c := dialWS(t, startWSServer(t, h, svc))
		id := newIdent(t, 0x41)
		joinWS(t, c, id, testChannel, testSeed(), true)

		big := newData(id, testChannel, wire.KindText, nil, bytes.Repeat([]byte{0x7F}, wire.MaxFrameBytes+1))
		c.sendData(big)
		c.expectError(wire.CodeFrameTooLarge)
		c.expectClose(websocket.StatusNormalClosure)
		waitHubCounts(t, h, 0, 0)
	})

	t.Run("above ws read limit -> 1009", func(t *testing.T) {
		l := hub.DefaultLimits()
		h := hub.New(l, nil)
		svc := relay.New(h, nil, l)
		c := dialWS(t, startWSServer(t, h, svc))
		id := newIdent(t, 0x42)
		joinWS(t, c, id, testChannel, testSeed(), true)

		// 384 KiB 上限之外：传输层直接 1009，不进入 protobuf 解码。
		_ = c.sendRaw(websocket.MessageBinary, bytes.Repeat([]byte{0x7F}, 400<<10))
		c.expectClose(websocket.StatusMessageTooBig)
		waitHubCounts(t, h, 0, 0)
	})
}

// TestWSHubRosterInterop：WS 与 gRPC 共用同一 hub/relay，加入后的 Joined.roster、
// RosterRequest 与 hub.Roster 成员列表互通，且可跨传输转发 Data。
func TestWSHubRosterInterop(t *testing.T) {
	l := hub.DefaultLimits()
	h := hub.New(l, nil)
	svc := relay.New(h, nil, l)
	wsURL := startWSServer(t, h, svc)
	ts := startServerWith(t, h, svc) // 同一 hub/relay 上的 gRPC 服务
	seed := testSeed()
	idW := newIdent(t, 0x61)
	idG := newIdent(t, 0x62)

	wc := dialWS(t, wsURL)
	joinWS(t, wc, idW, testChannel, seed, true)

	gc := ts.dial(t)
	gJoined := joinOK(t, gc, idG, testChannel, seed, false)
	if ids := rosterIDs(gJoined.GetRoster()); len(ids) != 2 ||
		!ids[hex.EncodeToString(idW.memberID)] || !ids[hex.EncodeToString(idG.memberID)] {
		t.Fatalf("gRPC Joined.roster = %v, want WS member + gRPC member", ids)
	}

	// WS 侧 RosterRequest 也看到两名成员。
	wc.sendRosterRequest()
	rf := wc.waitFor(recvTimeout, func(f *wirepb.ServerFrame) bool { return f.GetRoster() != nil }, "roster")
	if ids := rosterIDs(rf.GetRoster().GetRoster()); len(ids) != 2 ||
		!ids[hex.EncodeToString(idW.memberID)] || !ids[hex.EncodeToString(idG.memberID)] {
		t.Fatalf("WS roster = %v, want both members", ids)
	}

	// hub 成员列表直接可查（两种传输写入同一个信道表）。
	hubIDs := rosterIDs(h.Roster(testChannel))
	if len(hubIDs) != 2 || !hubIDs[hex.EncodeToString(idW.memberID)] || !hubIDs[hex.EncodeToString(idG.memberID)] {
		t.Fatalf("hub roster = %v, want both members", hubIDs)
	}
	waitHubCounts(t, h, 2, 2)

	// gRPC → WS
	fromGRPC := newData(idG, testChannel, wire.KindText, nil, []byte("from-grpc"))
	gc.sendData(fromGRPC)
	gc.expectAck(wire.AckAccepted)
	got := wc.expectData()
	if !bytes.Equal(got.GetSenderId(), idG.memberID) || !bytes.Equal(got.GetCiphertext(), []byte("from-grpc")) {
		t.Fatalf("WS did not receive gRPC frame: %+v", got)
	}

	// WS → gRPC
	fromWS := newData(idW, testChannel, wire.KindText, nil, []byte("from-ws"))
	wc.sendData(fromWS)
	wc.expectAck(wire.AckAccepted)
	got2 := gc.expectData()
	if !bytes.Equal(got2.GetSenderId(), idW.memberID) || !bytes.Equal(got2.GetCiphertext(), []byte("from-ws")) {
		t.Fatalf("gRPC did not receive WS frame: %+v", got2)
	}
}

// TestWSPerIPConnectionLimit：每 IP 并发上限在 WS 入口同样生效；拒绝不发任何帧，
// 以 WebSocket 关闭码 1013 关闭；释放额度后可重新准入。
func TestWSPerIPConnectionLimit(t *testing.T) {
	l := hub.DefaultLimits()
	l.MaxConnsPerIP = 1
	h := hub.New(l, nil)
	svc := relay.New(h, nil, l)
	url := startWSServer(t, h, svc)

	first := dialWS(t, url)
	joinWS(t, first, newIdent(t, 0x71), testChannel, testSeed(), true)
	waitHubCounts(t, h, 1, 1)

	second := dialWS(t, url)
	second.expectClose(websocket.StatusTryAgainLater)
	select {
	case f := <-second.frames:
		t.Fatalf("over-limit WS connection must not receive any frame, got %+v", f)
	default:
	}

	first.close()
	waitHubCounts(t, h, 0, 0)

	deadline := time.Now().Add(3 * time.Second)
	var lastErr error
	for time.Now().Before(deadline) {
		third := dialWS(t, url)
		ch := third.handshake(testChannel2, wire.ProtoVersion)
		if ch != nil {
			return
		}
		lastErr = errors.New("handshake failed")
		third.close()
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("after releasing the only per-IP slot a new WS session should be accepted: %v", lastErr)
}
