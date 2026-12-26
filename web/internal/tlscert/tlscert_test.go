package tlscert_test

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"cryhub/server/internal/tlscert"
)

// genCert 生成自签服务器证书并返回证书/私钥路径与 SPKI SHA-256 指纹。
func genCert(t *testing.T, dir string, notBefore, notAfter time.Time) (certFile, keyFile, spki string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(time.Now().UnixNano()),
		Subject:               pkix.Name{CommonName: "cryhub-relay-test"},
		NotBefore:             notBefore,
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
	writePEM(t, certFile, "CERTIFICATE", der)
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatalf("marshal key: %v", err)
	}
	writePEM(t, keyFile, "EC PRIVATE KEY", keyDER)
	return certFile, keyFile, spki
}

func writePEM(t *testing.T, path, typ string, der []byte) {
	t.Helper()
	if err := os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: typ, Bytes: der}), 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func TestLoadAndFingerprint(t *testing.T) {
	dir := t.TempDir()
	certFile, keyFile, spki := genCert(t, dir, time.Now().Add(-time.Hour), time.Now().Add(30*24*time.Hour))

	m, err := tlscert.Load(certFile, keyFile, nil)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got := m.Fingerprint(); got != spki {
		t.Fatalf("fingerprint = %q, want %q", got, spki)
	}
	if m.Pinned() {
		t.Fatal("Pinned should be false without tls_pins")
	}
	if !m.ExpiresAt().After(time.Now()) {
		t.Fatalf("ExpiresAt = %v", m.ExpiresAt())
	}
	if err := m.Check(time.Now(), 7*24*time.Hour); err != nil {
		t.Fatalf("Check(7d): %v", err)
	}

	cfg := m.TLSConfig()
	if cfg.MinVersion != tls.VersionTLS13 {
		t.Fatalf("MinVersion = %x, want TLS 1.3", cfg.MinVersion)
	}
	if len(cfg.NextProtos) == 0 || cfg.NextProtos[0] != "h2" {
		t.Fatalf("NextProtos = %v", cfg.NextProtos)
	}
	cert, err := cfg.GetCertificate(&tls.ClientHelloInfo{})
	if err != nil || cert == nil || cert.Leaf == nil {
		t.Fatalf("GetCertificate = %v, %v", cert, err)
	}
}

func TestNormalizePin(t *testing.T) {
	spki := strings.Repeat("ab", 32)
	cases := []string{
		spki,
		strings.ToUpper(spki),
		"sha256:" + spki,
		"SHA256:" + strings.ToUpper(spki),
		"sha256:" + strings.Join(splitPairs(spki), ":"),
	}
	for _, raw := range cases {
		got, err := tlscert.NormalizePin(raw)
		if err != nil {
			t.Fatalf("NormalizePin(%q): %v", raw, err)
		}
		if got != spki {
			t.Fatalf("NormalizePin(%q) = %q, want %q", raw, got, spki)
		}
	}
	for _, bad := range []string{"", "abc", "sha256:zz" + strings.Repeat("0", 62)} {
		if _, err := tlscert.NormalizePin(bad); err == nil {
			t.Fatalf("NormalizePin(%q) should fail", bad)
		}
	}
}

func splitPairs(s string) []string {
	out := make([]string, 0, len(s)/2)
	for i := 0; i < len(s); i += 2 {
		out = append(out, s[i:i+2])
	}
	return out
}

func TestLoadPinMismatch(t *testing.T) {
	dir := t.TempDir()
	certFile, keyFile, spki := genCert(t, dir, time.Now().Add(-time.Hour), time.Now().Add(30*24*time.Hour))

	if _, err := tlscert.Load(certFile, keyFile, []string{"sha256:" + strings.Repeat("00", 32)}); err == nil {
		t.Fatal("Load with wrong pin should fail")
	} else if !strings.Contains(err.Error(), "not in tls_pins") {
		t.Fatalf("err = %v", err)
	}

	m, err := tlscert.Load(certFile, keyFile, []string{"sha256:" + spki})
	if err != nil {
		t.Fatalf("Load with matching pin: %v", err)
	}
	if !m.Pinned() {
		t.Fatal("Pinned should be true")
	}
}

func TestReloadKeepsPreviousOnMismatch(t *testing.T) {
	dir := t.TempDir()
	certFile, keyFile, spki := genCert(t, dir, time.Now().Add(-time.Hour), time.Now().Add(30*24*time.Hour))
	m, err := tlscert.Load(certFile, keyFile, []string{spki})
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	// 换成另一张不在白名单的证书：必须拒绝并保留旧证书。
	genCert(t, dir, time.Now().Add(-time.Hour), time.Now().Add(40*24*time.Hour))
	if err := m.Reload(); err == nil {
		t.Fatal("Reload with unpinned certificate should fail")
	}
	if got := m.Fingerprint(); got != spki {
		t.Fatalf("fingerprint changed after failed reload: %q", got)
	}
}

func TestReloadIfChanged(t *testing.T) {
	dir := t.TempDir()
	certFile, keyFile, spki := genCert(t, dir, time.Now().Add(-time.Hour), time.Now().Add(30*24*time.Hour))
	m, err := tlscert.Load(certFile, keyFile, nil)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	changed, err := m.ReloadIfChanged()
	if err != nil || changed {
		t.Fatalf("ReloadIfChanged = %v, %v; want false, nil", changed, err)
	}

	_, _, newSPKI := genCert(t, dir, time.Now().Add(-time.Hour), time.Now().Add(60*24*time.Hour))
	future := time.Now().Add(2 * time.Second)
	for _, p := range []string{certFile, keyFile} {
		if err := os.Chtimes(p, future, future); err != nil {
			t.Fatalf("chtimes: %v", err)
		}
	}
	changed, err = m.ReloadIfChanged()
	if err != nil || !changed {
		t.Fatalf("ReloadIfChanged = %v, %v; want true, nil", changed, err)
	}
	if got := m.Fingerprint(); got != newSPKI || got == spki {
		t.Fatalf("fingerprint = %q, want changed to %q", got, newSPKI)
	}
}

func TestExpiredCertificateRejected(t *testing.T) {
	dir := t.TempDir()
	certFile, keyFile, _ := genCert(t, dir, time.Now().Add(-2*time.Hour), time.Now().Add(-time.Hour))
	if _, err := tlscert.Load(certFile, keyFile, nil); err == nil || !strings.Contains(err.Error(), "expired") {
		t.Fatalf("err = %v, want expired", err)
	}
}

func TestCheckMinValidity(t *testing.T) {
	dir := t.TempDir()
	certFile, keyFile, _ := genCert(t, dir, time.Now().Add(-time.Hour), time.Now().Add(24*time.Hour))
	m, err := tlscert.Load(certFile, keyFile, nil)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if err := m.Check(time.Now(), 7*24*time.Hour); err == nil {
		t.Fatal("Check(7d) should fail for a cert with 24h left")
	}
	if err := m.Check(time.Now(), 0); err != nil {
		t.Fatalf("Check(0): %v", err)
	}
}
