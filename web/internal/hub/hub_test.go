package hub

import (
	"bytes"
	"crypto/ed25519"
	"encoding/hex"
	"errors"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"cryhub/shared/crypto"
	"cryhub/shared/wire"
	wirepb "cryhub/shared/wire/gen"
)

const testChannel = "ABCDEFGH01234567"

func ident(tb testing.TB, b byte) (edPub, memberID []byte) {
	tb.Helper()
	seed := bytes.Repeat([]byte{b}, ed25519.SeedSize)
	priv := ed25519.NewKeyFromSeed(seed)
	edPub = append([]byte(nil), priv.Public().(ed25519.PublicKey)...)
	return edPub, crypto.MemberID(edPub)
}

func deviceID(b byte) []byte { return bytes.Repeat([]byte{b}, 16) }

func xPub(b byte) []byte { return bytes.Repeat([]byte{b}, 32) }

// createReq 构造「新建信道」的准入请求（join_verifier = 32 字节 seed）。
func createReq(tb testing.TB, seedByte, identByte, deviceByte byte) (JoinRequest, []byte) {
	tb.Helper()
	edPub, member := ident(tb, identByte)
	seed := bytes.Repeat([]byte{seedByte}, 32)
	return JoinRequest{
		ChannelID:    testChannel,
		MemberID:     hex.EncodeToString(member),
		DeviceID:     hex.EncodeToString(deviceID(deviceByte)),
		Ed25519Pub:   edPub,
		X25519Pub:    xPub(0x42),
		VerifierSeed: seed,
		Nonce:        bytes.Repeat([]byte{0x01}, 32),
		Proof:        bytes.Repeat([]byte{0x02}, 32),
	}, seed
}

// joinReq 构造「已存在信道」的准入请求（join_verifier 空 + 正确 proof）。
func joinReq(tb testing.TB, seed []byte, identByte, deviceByte byte) JoinRequest {
	tb.Helper()
	req, _ := createReq(tb, 0, identByte, deviceByte)
	req.VerifierSeed = nil
	req.Nonce = bytes.Repeat([]byte{0x03}, 32)
	member, err := hex.DecodeString(req.MemberID)
	if err != nil {
		tb.Fatalf("decode member: %v", err)
	}
	req.Proof = crypto.JoinProof(seed, testChannel, member, req.Nonce)
	return req
}

func TestJoinCreateAndRoster(t *testing.T) {
	h := New(DefaultLimits(), nil)
	req, _ := createReq(t, 0xAA, 0x11, 0x01)

	res, err := h.Join(req)
	if err != nil {
		t.Fatalf("Join: %v", err)
	}
	if !res.Created {
		t.Fatal("channel should be created")
	}
	if res.Peer == nil || res.Replaced != nil {
		t.Fatalf("unexpected result: peer=%v replaced=%v", res.Peer, res.Replaced)
	}
	if len(res.Roster) != 1 || res.Roster[0].Status != wire.PresenceOnline {
		t.Fatalf("roster = %+v", res.Roster)
	}
	if got := res.Roster[0].MemberId; !bytes.Equal(got, mustHex(req.MemberID)) {
		t.Fatalf("roster member = %x", got)
	}
	if _, peers := h.Counts(); peers != 1 {
		t.Fatalf("peers = %d", peers)
	}
	if r := h.Roster(testChannel); len(r) != 1 {
		t.Fatalf("Roster len = %d", len(r))
	}
}

func TestJoinChannelInvalid(t *testing.T) {
	h := New(DefaultLimits(), nil)
	req, _ := createReq(t, 0xAA, 0x11, 0x01)
	req.ChannelID = "TOO-LONG-CHANNEL-1"
	if _, err := h.Join(req); !errors.Is(err, ErrChannelInvalid) {
		t.Fatalf("err = %v, want ErrChannelInvalid", err)
	}
}

func TestJoinVerifierReject(t *testing.T) {
	h := New(DefaultLimits(), nil)

	// 新建信道但 seed 长度不是 32
	req, _ := createReq(t, 0xAA, 0x11, 0x01)
	req.VerifierSeed = bytes.Repeat([]byte{0xAA}, 31)
	if _, err := h.Join(req); !errors.Is(err, ErrVerifierReject) {
		t.Fatalf("short seed: err = %v, want ErrVerifierReject", err)
	}

	first, seed := createReq(t, 0xAA, 0x11, 0x01)
	if _, err := h.Join(first); err != nil {
		t.Fatalf("create: %v", err)
	}

	// 已存在信道却仍提交 seed
	second := joinReq(t, seed, 0x22, 0x01)
	second.VerifierSeed = seed
	if _, err := h.Join(second); !errors.Is(err, ErrVerifierReject) {
		t.Fatalf("non-empty seed: err = %v, want ErrVerifierReject", err)
	}

	// 已存在信道但 proof 差 1 字节
	third := joinReq(t, seed, 0x22, 0x01)
	third.Proof[31] ^= 0x01
	if _, err := h.Join(third); !errors.Is(err, ErrVerifierReject) {
		t.Fatalf("bad proof: err = %v, want ErrVerifierReject", err)
	}
}

func TestJoinMemberConflict(t *testing.T) {
	h := New(DefaultLimits(), nil)
	first, seed := createReq(t, 0xAA, 0x11, 0x01)
	if _, err := h.Join(first); err != nil {
		t.Fatalf("create: %v", err)
	}

	// 同 memberID（0x11）但换一把 ed25519 公钥
	_, member := ident(t, 0x11)
	otherEd, _ := ident(t, 0x12)
	nonce := bytes.Repeat([]byte{0x05}, 32)
	req := JoinRequest{
		ChannelID:  testChannel,
		MemberID:   hex.EncodeToString(member),
		DeviceID:   hex.EncodeToString(deviceID(0x02)),
		Ed25519Pub: otherEd,
		X25519Pub:  xPub(0x42),
		Nonce:      nonce,
		Proof:      crypto.JoinProof(seed, testChannel, member, nonce),
	}
	if _, err := h.Join(req); !errors.Is(err, ErrMemberConflict) {
		t.Fatalf("err = %v, want ErrMemberConflict", err)
	}
}

func TestJoinTooManyDevices(t *testing.T) {
	h := New(DefaultLimits(), nil)
	first, seed := createReq(t, 0xAA, 0x11, 0x01)
	if _, err := h.Join(first); err != nil {
		t.Fatalf("create: %v", err)
	}
	if _, err := h.Join(joinReq(t, seed, 0x11, 0x02)); err != nil {
		t.Fatalf("second device: %v", err)
	}
	if _, err := h.Join(joinReq(t, seed, 0x11, 0x03)); !errors.Is(err, ErrTooManyDevices) {
		t.Fatalf("third device: err = %v, want ErrTooManyDevices", err)
	}
}

func TestJoinChannelFull(t *testing.T) {
	l := DefaultLimits()
	l.MaxMembersPerChannel = 2
	h := New(l, nil)

	first, seed := createReq(t, 0xAA, 0x11, 0x01)
	if _, err := h.Join(first); err != nil {
		t.Fatalf("create: %v", err)
	}
	if _, err := h.Join(joinReq(t, seed, 0x22, 0x01)); err != nil {
		t.Fatalf("second member: %v", err)
	}
	if _, err := h.Join(joinReq(t, seed, 0x33, 0x01)); !errors.Is(err, ErrChannelFull) {
		t.Fatalf("third member: err = %v, want ErrChannelFull", err)
	}
}

func TestJoinSessionReplaced(t *testing.T) {
	h := New(DefaultLimits(), nil)
	first, seed := createReq(t, 0xAA, 0x11, 0x01)
	res1, err := h.Join(first)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	res2, err := h.Join(joinReq(t, seed, 0x11, 0x01))
	if err != nil {
		t.Fatalf("replace: %v", err)
	}
	if res2.Replaced != res1.Peer {
		t.Fatalf("replaced = %v, want original peer", res2.Replaced)
	}
	if !res1.Peer.IsClosed() {
		t.Fatal("old peer should be closed")
	}
	if code := res1.Peer.CloseCode(); code != wire.CodeSessionReplaced {
		t.Fatalf("close code = %d, want %d", code, wire.CodeSessionReplaced)
	}
	if _, peers := h.Counts(); peers != 1 {
		t.Fatalf("peers = %d, want 1", peers)
	}
}

func TestPeerQueueFullThenClosed(t *testing.T) {
	l := DefaultLimits()
	l.QueueFrames = 2
	l.QueueBytesPerPeer = 1 << 20
	p := NewPeer(testChannel, "0011223344556677", "00112233445566778899aabbccddeeff",
		xPub(1), xPub(2), l)

	frame := &wirepb.ServerFrame{Body: &wirepb.ServerFrame_Pong{Pong: &wirepb.Pong{Ts: 1}}}
	for i := 0; i < 2; i++ {
		if err := p.Enqueue(frame); err != nil {
			t.Fatalf("enqueue %d: %v", i, err)
		}
	}
	if err := p.Enqueue(frame); !errors.Is(err, ErrQueueFull) {
		t.Fatalf("err = %v, want ErrQueueFull", err)
	}

	p.Close()
	if err := p.Enqueue(frame); !errors.Is(err, ErrPeerClosed) {
		t.Fatalf("after close: err = %v, want ErrPeerClosed", err)
	}
	p.Close() // 幂等，不得 panic（send chan 未关闭）

	// 队列里的帧仍然可被 writer 取空
	got := 0
	for {
		select {
		case <-p.Frames():
			got++
			continue
		default:
		}
		break
	}
	if got != 2 {
		t.Fatalf("drained %d frames, want 2", got)
	}
}

func TestPeerAllowAndBytes(t *testing.T) {
	l := DefaultLimits()
	l.FrameRate = 10
	l.FrameBurst = 2
	l.ByteRate = 1000
	l.ByteBurst = 1000
	p := NewPeer(testChannel, "0011223344556677", "00112233445566778899aabbccddeeff",
		xPub(1), xPub(2), l)

	if !p.Allow() || !p.Allow() {
		t.Fatal("burst of 2 frames should be allowed")
	}
	if p.Allow() {
		t.Fatal("third frame should be rate limited")
	}
	if !p.AllowBytes(600) {
		t.Fatal("600 bytes should fit burst")
	}
	if p.AllowBytes(600) {
		t.Fatal("second 600 bytes should exceed burst")
	}
	if p.AllowBytes(2000) {
		t.Fatal("more than burst must be rejected")
	}
}

func TestPeerAcceptSeq(t *testing.T) {
	p := NewPeer(testChannel, "0011223344556677", "00112233445566778899aabbccddeeff",
		xPub(1), xPub(2), DefaultLimits())
	if !p.AcceptSeq(5) {
		t.Fatal("first seq should be accepted")
	}
	if p.AcceptSeq(5) {
		t.Fatal("duplicate seq should be rejected")
	}
	if p.AcceptSeq(4) {
		t.Fatal("regressed seq should be rejected")
	}
	if !p.AcceptSeq(6) {
		t.Fatal("higher seq should be accepted")
	}
}

func TestFanoutBroadcastAndTargeted(t *testing.T) {
	h := New(DefaultLimits(), nil)
	a, seed := createReq(t, 0xAA, 0x11, 0x01)
	ra, err := h.Join(a)
	if err != nil {
		t.Fatalf("join a: %v", err)
	}
	rb, err := h.Join(joinReq(t, seed, 0x22, 0x01))
	if err != nil {
		t.Fatalf("join b: %v", err)
	}

	data := &wirepb.Data{
		ChannelId:  testChannel,
		SenderId:   mustHex(a.MemberID),
		MsgId:      bytes.Repeat([]byte{0x07}, 16),
		Kind:       wire.KindText,
		Ts:         time.Now().UnixMilli(),
		Ciphertext: []byte("ciphertext"),
	}
	if n, status := h.Fanout(ra.Peer, data); n != 1 || status != wire.AckAccepted {
		t.Fatalf("broadcast: delivered=%d status=%d", n, status)
	}
	if len(rb.Peer.Frames()) != 1 {
		t.Fatal("b should have one frame queued")
	}

	// 定向到不存在的成员 → AckNoPeer
	ghost := &wirepb.Data{
		ChannelId:  testChannel,
		SenderId:   mustHex(a.MemberID),
		Kind:       wire.KindRead,
		TargetId:   bytes.Repeat([]byte{0x99}, 8),
		Ciphertext: []byte("ciphertext"),
	}
	if n, status := h.Fanout(ra.Peer, ghost); n != 0 || status != wire.AckNoPeer {
		t.Fatalf("targeted: delivered=%d status=%d", n, status)
	}

	// 跨信道 → AckRejected
	other := &wirepb.Data{ChannelId: "ZZZZZZZZ01234567", Kind: wire.KindText, Ciphertext: []byte("x")}
	if _, status := h.Fanout(ra.Peer, other); status != wire.AckRejected {
		t.Fatalf("cross channel status = %d", status)
	}
}

func TestMaintenanceEvictsIdlePeersAndChannels(t *testing.T) {
	l := DefaultLimits()
	l.MemberIdleTimeout = time.Minute
	l.ChannelTTL = 10 * time.Minute
	now := time.Now()
	h := New(l, nil)
	h.SetClock(func() time.Time { return now })

	req, _ := createReq(t, 0xAA, 0x11, 0x01)
	res, err := h.Join(req)
	if err != nil {
		t.Fatalf("join: %v", err)
	}

	// 未到空闲阈值：不驱逐
	h.Maintenance(now.Add(30 * time.Second))
	if res.Peer.IsClosed() {
		t.Fatal("peer should not be evicted before idle timeout")
	}

	// 超过空闲阈值：驱逐 peer（Presence(offline) 由 relay 退出路径发送）
	now = now.Add(2 * time.Minute)
	h.Maintenance(now)
	if !res.Peer.IsClosed() {
		t.Fatal("peer should be evicted after idle timeout")
	}

	// relay 调 Leave 后信道变空，再等 TTL 释放
	h.Leave(res.Peer)
	now = now.Add(11 * time.Minute)
	h.Maintenance(now)
	if _, peers := h.Counts(); peers != 0 {
		t.Fatalf("peers = %d", peers)
	}
	h.mu.RLock()
	_, exists := h.channels[testChannel]
	h.mu.RUnlock()
	if exists {
		t.Fatal("empty channel should be released after TTL")
	}
}

func TestOpenConnLimits(t *testing.T) {
	l := DefaultLimits()
	l.MaxConnections = 2
	h := New(l, nil)
	if !h.OpenConn() || !h.OpenConn() {
		t.Fatal("first two connections should be accepted")
	}
	if h.OpenConn() {
		t.Fatal("third connection should be rejected")
	}
	h.CloseConn()
	if !h.OpenConn() {
		t.Fatal("after CloseConn a slot should be free again")
	}
	conns, _ := h.Counts()
	if conns != 2 {
		t.Fatalf("conns = %d, want 2", conns)
	}
	h.CloseConn()
	h.CloseConn()
	h.CloseConn() // 多关不得为负
	if conns, _ := h.Counts(); conns != 0 {
		t.Fatalf("conns = %d, want 0", conns)
	}
}

func TestBroadcastPresenceAndAll(t *testing.T) {
	h := New(DefaultLimits(), nil)
	a, seed := createReq(t, 0xAA, 0x11, 0x01)
	ra, _ := h.Join(a)
	_, _ = h.Join(joinReq(t, seed, 0x22, 0x01))

	if n := h.BroadcastPresence(testChannel, mustHex(a.MemberID), wire.PresenceOnline, ra.Peer); n != 1 {
		t.Fatalf("presence broadcast = %d, want 1", n)
	}
	if n := h.BroadcastAll(&wirepb.ServerFrame{Body: &wirepb.ServerFrame_Error{Error: &wirepb.Error{
		Code: wire.CodeServerShutdown,
	}}}); n != 2 {
		t.Fatalf("broadcast all = %d, want 2", n)
	}
}

// ---------- 信道出向带宽（docs/03 §9：20 MiB/s） ----------

func TestTokenBucketAllowAndRefill(t *testing.T) {
	t0 := time.Now()
	b := newTokenBucket(1000, 2000, t0)

	if !b.allow(1500, t0) {
		t.Fatal("1500 <= burst should be allowed")
	}
	if b.allow(600, t0) {
		t.Fatal("1500+600 > burst should be rejected")
	}
	if !b.allow(400, t0) {
		t.Fatal("1500+400 should still fit burst")
	}
	if b.allow(200, t0) {
		t.Fatal("tokens exhausted, 200 more must be rejected")
	}

	// 1 秒后补 1000 令牌（上限为 burst）
	t1 := t0.Add(time.Second)
	if !b.allow(1000, t1) {
		t.Fatal("refilled tokens should allow 1000")
	}
	if b.allow(200, t1) {
		t.Fatal("only 100 tokens left, 200 must be rejected")
	}
	if b.allow(2001, t1) {
		t.Fatal("n > burst must always be rejected")
	}

	// rate<=0 表示不限速（未配置）
	unlimited := newTokenBucket(0, 0, t0)
	if !unlimited.allow(1<<30, t0) {
		t.Fatal("rate<=0 must not throttle")
	}
}

// TestFanoutChannelBandwidth 验证同一信道的扇出副本共享出向令牌桶：
// 突发只够 1 份副本时另一份被丢弃，Ack 回 RATE_LIMITED，连接不断。
func TestFanoutChannelBandwidth(t *testing.T) {
	l := DefaultLimits()
	l.ChannelByteRate = 1      // 1 B/s：测试期间几乎不补充
	l.ChannelByteBurst = 1000  // 1 KB 突发
	h := New(l, nil)
	fixed := time.Now()
	h.SetClock(func() time.Time { return fixed })

	a, seed := createReq(t, 0xAA, 0x11, 0x01)
	ra, err := h.Join(a)
	if err != nil {
		t.Fatalf("join a: %v", err)
	}
	rb, err := h.Join(joinReq(t, seed, 0x22, 0x01))
	if err != nil {
		t.Fatalf("join b: %v", err)
	}
	rc, err := h.Join(joinReq(t, seed, 0x33, 0x01))
	if err != nil {
		t.Fatalf("join c: %v", err)
	}

	data := &wirepb.Data{
		ChannelId:  testChannel,
		SenderId:   mustHex(a.MemberID),
		MsgId:      bytes.Repeat([]byte{0x07}, 16),
		Kind:       wire.KindText,
		Ts:         fixed.UnixMilli(),
		Ciphertext: bytes.Repeat([]byte{0x41}, 600),
	}
	size := int64(proto.Size(&wirepb.ServerFrame{Body: &wirepb.ServerFrame_Data{Data: data}}))
	if size <= 500 || size >= 1000 {
		t.Fatalf("frame size = %d, want 500 < size < 1000 (1 份通过、1 份被拒)", size)
	}

	// 2 个目标、突发只够 1 份 → 投递 1 份，另一份被信道带宽丢弃
	delivered, status := h.Fanout(ra.Peer, data)
	if delivered != 1 {
		t.Fatalf("delivered = %d, want 1", delivered)
	}
	if status != wire.AckRateLimited {
		t.Fatalf("status = %d, want AckRateLimited(%d)", status, wire.AckRateLimited)
	}
	if queued := len(rb.Peer.Frames()) + len(rc.Peer.Frames()); queued != 1 {
		t.Fatalf("queued copies = %d, want 1", queued)
	}

	// 令牌已耗尽：再扇出全部丢弃，连接仍可用
	if delivered, status := h.Fanout(ra.Peer, data); delivered != 0 || status != wire.AckRateLimited {
		t.Fatalf("second fanout: delivered=%d status=%d", delivered, status)
	}

	// 补满后（1 小时 >> burst/rate）又能投递 1 份
	fixed = fixed.Add(time.Hour)
	if delivered, _ := h.Fanout(ra.Peer, data); delivered != 1 {
		t.Fatalf("after refill delivered = %d, want 1", delivered)
	}
	if ra.Peer.IsClosed() {
		t.Fatal("sender must stay connected when channel bandwidth is exhausted")
	}
}

// TestWriteMetrics 断言 /metrics 文本包含 docs/05 §8.1 的指标且不泄露元数据。
func TestWriteMetrics(t *testing.T) {
	h := New(DefaultLimits(), nil)
	a, seed := createReq(t, 0xAA, 0x11, 0x01)
	ra, err := h.Join(a)
	if err != nil {
		t.Fatalf("join a: %v", err)
	}
	if _, err := h.Join(joinReq(t, seed, 0x22, 0x01)); err != nil {
		t.Fatalf("join b: %v", err)
	}

	m := h.Metrics()
	m.AddFrameInKind(wire.KindText)
	m.AddFrameInControl(FramePing)
	m.AddBytesIn(123)
	m.AddFrameOut()
	m.AddBytesOut(456)
	m.IncReject(wire.CodeRateLimited)
	m.IncConnReject(ConnRejectIPLimit)
	m.ObserveHandshake(15 * time.Millisecond)
	m.SetIPUsage(3, 2)

	data := &wirepb.Data{
		ChannelId:  testChannel,
		SenderId:   mustHex(a.MemberID),
		MsgId:      bytes.Repeat([]byte{0x07}, 16),
		Kind:       wire.KindText,
		Ts:         time.Now().UnixMilli(),
		Ciphertext: []byte("ciphertext"),
	}
	if delivered, _ := h.Fanout(ra.Peer, data); delivered != 1 {
		t.Fatalf("delivered = %d, want 1", delivered)
	}

	var buf bytes.Buffer
	if err := h.WriteMetrics(&buf); err != nil {
		t.Fatalf("WriteMetrics: %v", err)
	}
	out := buf.String()

	want := []string{
		"# TYPE cryhub_connections gauge",
		"cryhub_connections 0",
		"cryhub_peers 2",
		"cryhub_channels 1",
		"# TYPE cryhub_memory_bytes gauge",
		"cryhub_send_queue_frames 1",
		"cryhub_ip_sources 2",
		"# TYPE cryhub_frames_in_total counter",
		`cryhub_frames_in_total{kind="1"} 1`,
		`cryhub_frames_in_total{kind="ping"} 1`,
		"cryhub_frames_out_total 1",
		"cryhub_bytes_in_total 123",
		"cryhub_bytes_out_total 456",
		`cryhub_channel_frames_out_total{channel_hash="`,
		`cryhub_channel_bytes_out_total{channel_hash="`,
		"# TYPE cryhub_dropped_slow_total counter",
		`cryhub_rejects_total{code="2002"} 1`,
		`cryhub_conn_rejects_total{reason="ip_limit"} 1`,
		"# TYPE cryhub_handshake_seconds histogram",
		`cryhub_handshake_seconds_bucket{le="+Inf"} 1`,
		"cryhub_handshake_seconds_count 1",
	}
	for _, w := range want {
		if !strings.Contains(out, w) {
			t.Fatalf("metrics missing %q\n---\n%s", w, out)
		}
	}
	for _, bad := range []string{"channel_id", "member_id", testChannel, "ciphertext"} {
		if strings.Contains(out, bad) {
			t.Fatalf("metrics must not contain %q\n---\n%s", bad, out)
		}
	}
}
