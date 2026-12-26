// Package tlscert 管理服务端 TLS 证书：热重载、SPKI 指纹固定与就绪检查。
//
// 设计要点（docs/05 §10.5、§11）：
//   - 证书续期只替换文件，进程内 `Reload()` 原子换发，不重启、不断连；
//   - 配置了 tls_pins 时，仅接受 SPKI SHA-256 指纹白名单内的叶子证书，
//     防止误替换/降级；不匹配时保留旧证书并返回错误；
//   - 只把证书与公钥指纹留在内存，不落盘、不记录私钥内容。
package tlscert

import (
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"
)

// Manager 持有当前生效的证书，可由 SIGHUP 或多实例轮询触发重载。
type Manager struct {
	certFile string
	keyFile  string
	pins     map[string]struct{} // 归一化后的小写 hex SPKI SHA-256

	mu      sync.RWMutex
	cert    *tls.Certificate
	leaf    *x509.Certificate
	fp      string
	modTime time.Time
}

// Load 读取证书与私钥并做首次校验。pins 为空表示不固定指纹。
func Load(certFile, keyFile string, pins []string) (*Manager, error) {
	m := &Manager{certFile: certFile, keyFile: keyFile}
	if len(pins) > 0 {
		normalized, err := ParsePins(pins)
		if err != nil {
			return nil, err
		}
		m.pins = normalized
	}
	if err := m.Reload(); err != nil {
		return nil, err
	}
	return m, nil
}

// ParsePins 归一化指纹白名单：接受 "sha256:AA:BB..."、"sha256:aabb..."、
// 或直接 64 hex（大小写不敏感，冒号忽略）。返回小写 hex 集合。
func ParsePins(pins []string) (map[string]struct{}, error) {
	out := make(map[string]struct{}, len(pins))
	for _, raw := range pins {
		fp, err := NormalizePin(raw)
		if err != nil {
			return nil, err
		}
		out[fp] = struct{}{}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("tlscert: tls_pins must not be empty when provided")
	}
	return out, nil
}

// NormalizePin 把一条指纹归一化为 64 位小写 hex。
func NormalizePin(raw string) (string, error) {
	s := strings.ToLower(strings.TrimSpace(raw))
	s = strings.ReplaceAll(s, ":", "")
	s = strings.ReplaceAll(s, " ", "")
	if strings.HasPrefix(s, "sha256") {
		s = strings.TrimPrefix(s, "sha256")
	}
	if len(s) != sha256.Size*2 {
		return "", fmt.Errorf("tlscert: invalid pin %q: want 64 hex chars (SHA-256)", raw)
	}
	if _, err := hex.DecodeString(s); err != nil {
		return "", fmt.Errorf("tlscert: invalid pin %q: %w", raw, err)
	}
	return s, nil
}

// Reload 重新读取证书文件并原子替换。任何校验失败都保留旧证书。
func (m *Manager) Reload() error {
	pair, err := tls.LoadX509KeyPair(m.certFile, m.keyFile)
	if err != nil {
		return fmt.Errorf("tlscert: load %s/%s: %w", m.certFile, m.keyFile, err)
	}
	if len(pair.Certificate) == 0 {
		return fmt.Errorf("tlscert: certificate chain is empty")
	}
	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		return fmt.Errorf("tlscert: parse leaf certificate: %w", err)
	}
	if time.Now().After(leaf.NotAfter) {
		return fmt.Errorf("tlscert: certificate expired at %s", leaf.NotAfter.Format(time.RFC3339))
	}
	fp := FingerprintSPKI(leaf)
	if len(m.pins) > 0 {
		if _, ok := m.pins[fp]; !ok {
			return fmt.Errorf("tlscert: certificate fingerprint sha256:%s is not in tls_pins", fp)
		}
	}
	pair.Leaf = leaf

	m.mu.Lock()
	m.cert = &pair
	m.leaf = leaf
	m.fp = fp
	m.modTime = certModTime(m.certFile, m.keyFile)
	m.mu.Unlock()
	return nil
}

// ReloadIfChanged 仅在证书或私钥文件的 mtime/大小变化时重载（ACME 轮询用）。
func (m *Manager) ReloadIfChanged() (bool, error) {
	mt := certModTime(m.certFile, m.keyFile)
	m.mu.RLock()
	same := mt.Equal(m.modTime)
	m.mu.RUnlock()
	if same {
		return false, nil
	}
	if err := m.Reload(); err != nil {
		return false, err
	}
	return true, nil
}

// TLSConfig 返回服务端 tls.Config：仅 TLS 1.3、ALPN h2、每次握手读取当前证书。
func (m *Manager) TLSConfig() *tls.Config {
	return &tls.Config{
		MinVersion:     tls.VersionTLS13,
		NextProtos:     []string{"h2"},
		GetCertificate: m.GetCertificate,
	}
}

// GetCertificate 实现 tls.Config.GetCertificate，只读快照，不阻塞握手。
func (m *Manager) GetCertificate(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	m.mu.RLock()
	cert := m.cert
	m.mu.RUnlock()
	if cert == nil {
		return nil, fmt.Errorf("tlscert: no certificate loaded")
	}
	return cert, nil
}

// Leaf 返回当前叶子证书（副本指针不可变）。
func (m *Manager) Leaf() *x509.Certificate {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.leaf
}

// Fingerprint 返回当前叶子证书的 SPKI SHA-256（小写 hex），供邀请包/就绪检查使用。
func (m *Manager) Fingerprint() string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.fp
}

// Pinned 报告是否配置了指纹固定白名单。
func (m *Manager) Pinned() bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return len(m.pins) > 0
}

// ExpiresAt 返回当前叶子证书的 NotAfter。
func (m *Manager) ExpiresAt() time.Time {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.leaf == nil {
		return time.Time{}
	}
	return m.leaf.NotAfter
}

// Check 判断证书是否仍在有效期内且剩余有效期不少于 minValidity。
func (m *Manager) Check(now time.Time, minValidity time.Duration) error {
	m.mu.RLock()
	leaf := m.leaf
	m.mu.RUnlock()
	if leaf == nil {
		return fmt.Errorf("tlscert: no certificate loaded")
	}
	if now.After(leaf.NotAfter) {
		return fmt.Errorf("tlscert: certificate expired at %s", leaf.NotAfter.Format(time.RFC3339))
	}
	if minValidity > 0 && leaf.NotAfter.Sub(now) < minValidity {
		return fmt.Errorf("tlscert: certificate expires %s, less than %s remaining",
			leaf.NotAfter.Format(time.RFC3339), minValidity)
	}
	return nil
}

// FingerprintSPKI 计算证书 SPKI 的 SHA-256（hex），与客户端固定逻辑一致。
func FingerprintSPKI(cert *x509.Certificate) string {
	if cert == nil {
		return ""
	}
	sum := sha256.Sum256(cert.RawSubjectPublicKeyInfo)
	return hex.EncodeToString(sum[:])
}

// ParseCertificatePEM 解析 PEM 证书（供测试与运维工具使用）。
func ParseCertificatePEM(data []byte) (*x509.Certificate, error) {
	block, _ := pem.Decode(data)
	if block == nil {
		return nil, fmt.Errorf("tlscert: no PEM block found")
	}
	return x509.ParseCertificate(block.Bytes)
}

// certModTime 取证书与私钥文件的（较新）修改时间；读不到时返回零值。
func certModTime(paths ...string) time.Time {
	var newest time.Time
	for _, p := range paths {
		st, err := os.Stat(p)
		if err != nil {
			return time.Time{}
		}
		if st.ModTime().After(newest) {
			newest = st.ModTime()
		}
	}
	return newest
}
