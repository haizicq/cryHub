package main

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"google.golang.org/protobuf/proto"

	"cryhub/server/internal/hub"
	"cryhub/server/internal/relay"
	"cryhub/server/internal/tlscert"
	"cryhub/shared/crypto"
	"cryhub/shared/wire"
	wirepb "cryhub/shared/wire/gen"
)

// TestHealthMuxMetrics 验证 /metrics 已接入 Prometheus 文本（docs/05 §8.1），
// 且不包含 channel_id / member_id 等元数据标签。
func TestHealthMuxMetrics(t *testing.T) {
	mux := healthMux(healthOptions{Hub: hub.New(hub.DefaultLimits(), nil), Version: "test"})

	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", "/metrics", nil))
	if rec.Code != 200 {
		t.Fatalf("/metrics status = %d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "text/plain") {
		t.Fatalf("/metrics content-type = %q", ct)
	}
	body := rec.Body.String()
	for _, want := range []string{
		"cryhub_connections",
		"cryhub_peers",
		"cryhub_channels",
		"cryhub_frames_in_total",
		"cryhub_frames_out_total",
		"cryhub_dropped_slow_total",
		"cryhub_rejects_total",
		"cryhub_send_queue_frames",
		"cryhub_send_wait_seconds_count",
		"cryhub_limit_queue_budget_bytes",
		"cryhub_members",
		"cryhub_handshake_seconds_count",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("/metrics missing %q\n%s", want, body)
		}
	}
	for _, bad := range []string{"channel_id", "member_id"} {
		if strings.Contains(body, bad) {
			t.Fatalf("/metrics must not label %q", bad)
		}
	}

	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", "/healthz", nil))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"status":"ok"`) {
		t.Fatalf("/healthz = %d %q", rec.Code, rec.Body.String())
	}
}

// TestReadyzOK 验证无 TLS（dev_insecure）时证书检查降级为 skipped，进程就绪。
func TestReadyzOK(t *testing.T) {
	mux := healthMux(healthOptions{
		Hub:             hub.New(hub.DefaultLimits(), nil),
		Version:         "test",
		MinCertValidity: 7 * 24 * time.Hour,
		MemoryHighWater: 0.9,
		Started:         time.Now(),
	})
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", "/readyz", nil))
	if rec.Code != 200 {
		t.Fatalf("/readyz status = %d body=%s", rec.Code, rec.Body.String())
	}
	var res readyResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatalf("decode readyz: %v", err)
	}
	if res.Status != "ok" || res.Checks["tls_certificate"] != "skipped:dev_insecure" {
		t.Fatalf("readyz = %+v", res)
	}
}

// TestReadyzCertExpiring 验证剩余有效期 < 7 天时返回 503（docs/05 §8.3）。
func TestReadyzCertExpiring(t *testing.T) {
	certFile, keyFile, _ := writeTestCert(t, t.TempDir(), time.Now().Add(24*time.Hour))
	mgr, err := tlscert.Load(certFile, keyFile, nil)
	if err != nil {
		t.Fatalf("load cert: %v", err)
	}
	mux := healthMux(healthOptions{
		Hub:             hub.New(hub.DefaultLimits(), nil),
		Cert:            mgr,
		MinCertValidity: 7 * 24 * time.Hour,
		MemoryHighWater: 0.9,
		Started:         time.Now(),
	})
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", "/readyz", nil))
	if rec.Code != 503 {
		t.Fatalf("/readyz status = %d body=%s", rec.Code, rec.Body.String())
	}
	var res readyResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if res.Status != "not_ready" || res.Checks["tls_certificate"] != "fail" || len(res.Reasons) == 0 {
		t.Fatalf("readyz = %+v", res)
	}
}

// TestReadyzCertHealthy 验证证书剩余有效期充足时 200，并暴露指纹供邀请包使用。
func TestReadyzCertHealthy(t *testing.T) {
	certFile, keyFile, spki := writeTestCert(t, t.TempDir(), time.Now().Add(30*24*time.Hour))
	mgr, err := tlscert.Load(certFile, keyFile, []string{"sha256:" + spki})
	if err != nil {
		t.Fatalf("load pinned cert: %v", err)
	}
	mux := healthMux(healthOptions{
		Hub:             hub.New(hub.DefaultLimits(), nil),
		Cert:            mgr,
		MinCertValidity: 7 * 24 * time.Hour,
		MemoryHighWater: 0.9,
		Started:         time.Now(),
	})
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", "/readyz", nil))
	if rec.Code != 200 {
		t.Fatalf("/readyz status = %d body=%s", rec.Code, rec.Body.String())
	}
	var res readyResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if res.TLSFingerprintSHA2 != spki {
		t.Fatalf("fingerprint = %q, want %q", res.TLSFingerprintSHA2, spki)
	}

	// /metrics 暴露证书到期时间戳与固定状态
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", "/metrics", nil))
	body := rec.Body.String()
	if !strings.Contains(body, "cryhub_tls_cert_expiry_timestamp_seconds") ||
		!strings.Contains(body, "cryhub_tls_cert_pinned 1") {
		t.Fatalf("/metrics missing TLS gauges:\n%s", body)
	}
}

// TestReadyzMemoryHighWater 验证队列字节超过内存预算 90% 时返回 503。
func TestReadyzMemoryHighWater(t *testing.T) {
	l := hub.DefaultLimits()
	l.MemoryBudget = 1 // 极小预算，1 帧即超过高水位
	l.QueueBudget = 1 << 20
	h := hub.New(l, nil)

	edPub, member := testIdentity(t, 0x31)
	seed := bytes.Repeat([]byte{0x44}, 32)
	res, err := h.Join(hub.JoinRequest{
		ChannelID:    "ABCDEFGH01234567",
		MemberID:     hex.EncodeToString(member),
		DeviceID:     "00112233445566778899aabbccddeeff",
		Ed25519Pub:   edPub,
		X25519Pub:    bytes.Repeat([]byte{0x55}, 32),
		VerifierSeed: seed,
	})
	if err != nil {
		t.Fatalf("join: %v", err)
	}
	if err := res.Peer.Enqueue(&wirepb.ServerFrame{Body: &wirepb.ServerFrame_Pong{Pong: &wirepb.Pong{Ts: 1}}}); err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	if st := h.Stats(); st.MemoryBytes <= 0 {
		t.Fatalf("memory bytes = %d", st.MemoryBytes)
	}

	mux := healthMux(healthOptions{Hub: h, MemoryHighWater: 0.9, Started: time.Now()})
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", "/readyz", nil))
	if rec.Code != 503 {
		t.Fatalf("/readyz status = %d body=%s", rec.Code, rec.Body.String())
	}
	var ready readyResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &ready); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if ready.Checks["memory"] != "fail" || ready.MemoryRatio < 0.9 {
		t.Fatalf("readyz = %+v", ready)
	}
}

// TestWSTLSConfig 验证 WSS 监听复用同一证书（热重载 GetCertificate）、TLS 1.3，
// 且 ALPN 仅声明 http/1.1（WebSocket Upgrade 需要 HTTP/1.1）。
func TestWSTLSConfig(t *testing.T) {
	certFile, keyFile, spki := writeTestCert(t, t.TempDir(), time.Now().Add(30*24*time.Hour))
	mgr, err := tlscert.Load(certFile, keyFile, []string{"sha256:" + spki})
	if err != nil {
		t.Fatalf("load pinned cert: %v", err)
	}
	cfg := wsTLSConfig(mgr)
	if cfg.MinVersion != tls.VersionTLS13 {
		t.Fatalf("MinVersion = %x, want TLS 1.3", cfg.MinVersion)
	}
	if len(cfg.NextProtos) != 1 || cfg.NextProtos[0] != "http/1.1" {
		t.Fatalf("NextProtos = %v, want [http/1.1]", cfg.NextProtos)
	}
	if cfg.GetCertificate == nil {
		t.Fatal("GetCertificate must be set for hot reload")
	}
	cert, err := cfg.GetCertificate(&tls.ClientHelloInfo{})
	if err != nil || cert == nil {
		t.Fatalf("GetCertificate = %v, %v", cert, err)
	}
}

// TestWSSServeTLS 用 wsTLSConfig 实际启动 ServeTLS，验证 WSS 握手后能以
// 单条二进制 ClientFrame 收到 Challenge（与生产 main 的 WS 监听路径一致）。
func TestWSSServeTLS(t *testing.T) {
	l := hub.DefaultLimits()
	h := hub.New(l, nil)
	svc := relay.New(h, nil, l)
	certFile, keyFile, _ := writeTestCert(t, t.TempDir(), time.Now().Add(30*24*time.Hour))
	mgr, err := tlscert.Load(certFile, keyFile, nil)
	if err != nil {
		t.Fatalf("load cert: %v", err)
	}
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	srv := &http.Server{Handler: svc.WSHandler(), TLSConfig: wsTLSConfig(mgr)}
	go func() { _ = srv.ServeTLS(lis, "", "") }()
	t.Cleanup(func() {
		_ = srv.Close()
		svc.CloseWS()
	})

	client := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{
		MinVersion:         tls.VersionTLS13,
		InsecureSkipVerify: true, // 测试用自签证书
	}}}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, "wss://"+lis.Addr().String()+relay.WSPath, &websocket.DialOptions{HTTPClient: client})
	if err != nil {
		t.Fatalf("wss dial: %v", err)
	}
	defer conn.CloseNow()

	req := &wirepb.ClientFrame{Seq: 1, Body: &wirepb.ClientFrame_HelloRequest{
		HelloRequest: &wirepb.HelloRequest{ChannelId: "ABCDEFGH01234567", ProtoVersion: wire.ProtoVersion},
	}}
	b, err := proto.Marshal(req)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if err := conn.Write(ctx, websocket.MessageBinary, b); err != nil {
		t.Fatalf("ws write: %v", err)
	}
	typ, data, err := conn.Read(ctx)
	if err != nil {
		t.Fatalf("ws read: %v", err)
	}
	if typ != websocket.MessageBinary {
		t.Fatalf("message type = %v, want binary", typ)
	}
	var sf wirepb.ServerFrame
	if err := proto.Unmarshal(data, &sf); err != nil {
		t.Fatalf("unmarshal ServerFrame: %v", err)
	}
	if sf.GetChallenge() == nil || len(sf.GetChallenge().GetNonce()) != 32 {
		t.Fatalf("want 32B Challenge, got %+v", &sf)
	}
}

func testIdentity(t *testing.T, seed byte) (edPub, memberID []byte) {
	t.Helper()
	priv := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{seed}, ed25519.SeedSize))
	edPub = append([]byte(nil), priv.Public().(ed25519.PublicKey)...)
	memberID = crypto.MemberID(edPub)
	return edPub, memberID
}

// writeTestCert 生成自签服务器证书，返回证书/私钥路径与 SPKI SHA-256 指纹。
func writeTestCert(t *testing.T, dir string, notAfter time.Time) (certFile, keyFile, spki string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "cryhub-relay-test"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              notAfter,
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames:              []string{"localhost"},
		IPAddresses:           []net.IP{net.ParseIP("127.0.0.1")},
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("create certificate: %v", err)
	}
	parsed, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatalf("parse certificate: %v", err)
	}
	spki = tlscert.FingerprintSPKI(parsed)

	certFile = filepath.Join(dir, "server.pem")
	keyFile = filepath.Join(dir, "server-key.pem")
	if err := os.WriteFile(certFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatalf("write cert: %v", err)
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatalf("marshal key: %v", err)
	}
	if err := os.WriteFile(keyFile, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}), 0o600); err != nil {
		t.Fatalf("write key: %v", err)
	}
	return certFile, keyFile, spki
}
