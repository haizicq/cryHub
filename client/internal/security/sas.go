package security

import (
	"bytes"
	"crypto/subtle"
	"encoding/hex"
	"sort"
	"strings"
	"sync"
	"time"

	"cryhub/shared/crypto"
)

// SASState 是 SAS 核对状态（docs/09 DTO 取值）。
type SASState string

const (
	// SASUnverified 表示尚未人工核对，或成员/密钥已变化需要重新核对。
	SASUnverified SASState = "unverified"
	// SASVerified 表示当前成员集合与密钥版本的 SAS 已核对一致。
	SASVerified SASState = "verified"
	// SASConflict 表示核对不一致，可能存在中间人或成员公钥被替换。
	SASConflict SASState = "conflict"
)

// SASMember 是参与 SAS 计算的成员（MemberID = BLAKE3(Ed25519Pub)[:8]）。
type SASMember struct {
	MemberID   []byte
	Ed25519Pub []byte
}

// SASVerification 是一次核对的结果（可安全过桥，不含密钥）。
type SASVerification struct {
	ChannelID   string
	Code        string
	State       SASState
	KeyID       uint32
	MemberCount int
	VerifiedAt  int64 // Unix 毫秒；未验证/冲突为 0
}

// NormalizeSAS 把用户输入归一化为 6 组 4 位数字（"1234-5678-..."）。
// 只接受数字、空格、连字符；数字总数必须为 24，否则返回 ErrInvalidSAS。
func NormalizeSAS(s string) (string, error) {
	var digits strings.Builder
	for _, r := range s {
		switch {
		case r >= '0' && r <= '9':
			digits.WriteRune(r)
		case r == ' ' || r == '-' || r == '\t':
			// 允许分组分隔符
		default:
			return "", ErrInvalidSAS
		}
	}
	raw := digits.String()
	if len(raw) != 24 {
		return "", ErrInvalidSAS
	}
	groups := make([]string, 6)
	for i := 0; i < 6; i++ {
		groups[i] = raw[i*4 : i*4+4]
	}
	return strings.Join(groups, "-"), nil
}

// MatchSAS 常量时间比较两组 SAS（先归一化）。
func MatchSAS(expected, provided string) bool {
	a, err := NormalizeSAS(expected)
	if err != nil {
		return false
	}
	b, err := NormalizeSAS(provided)
	if err != nil {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

// ComputeSAS 计算全体成员的 6 组短认证串。
//
// 成员按 MemberID 字节序排序后拼接，因此两端输入顺序不同也得到同一结果；
// 成员变动（增删或公钥替换）必然改变 SAS。算法复用 shared/crypto.SAS。
func ComputeSAS(members []SASMember) (string, error) {
	if _, err := sasDigest(members); err != nil {
		return "", err
	}
	raw := make([]crypto.SASMember, 0, len(members))
	for _, m := range members {
		raw = append(raw, crypto.SASMember{MemberID: m.MemberID, Ed25519Pub: m.Ed25519Pub})
	}
	return crypto.SAS(raw), nil
}

func sasDigest(members []SASMember) ([]byte, error) {
	if len(members) == 0 {
		return nil, ErrInvalidMember
	}
	sorted := append([]SASMember(nil), members...)
	seen := make(map[string]bool, len(sorted))
	for _, m := range sorted {
		if len(m.MemberID) != 8 || len(m.Ed25519Pub) != 32 {
			return nil, ErrInvalidMember
		}
		if subtle.ConstantTimeCompare(crypto.MemberID(m.Ed25519Pub), m.MemberID) != 1 {
			return nil, ErrInvalidMember
		}
		id := hex.EncodeToString(m.MemberID)
		if seen[id] {
			return nil, ErrInvalidMember
		}
		seen[id] = true
	}
	sort.Slice(sorted, func(i, j int) bool {
		return bytes.Compare(sorted[i].MemberID, sorted[j].MemberID) < 0
	})
	parts := [][]byte{[]byte(crypto.DomainSAS)}
	for _, m := range sorted {
		parts = append(parts, m.MemberID, m.Ed25519Pub)
	}
	return crypto.B3(parts...), nil
}

type sasRecord struct {
	verification SASVerification
	digest       []byte
}

// Registry 保存各信道的 SAS 核对状态（仅内存，锁定/退出即清空）。
// 状态与成员集合/密钥版本的摘要绑定：成员或 keyID 变化后自动回到 unverified。
type Registry struct {
	mu     sync.Mutex
	states map[string]sasRecord
	now    func() time.Time
}

// NewRegistry 创建 SAS 状态表；now 为 nil 时使用 time.Now。
func NewRegistry(now func() time.Time) *Registry {
	if now == nil {
		now = time.Now
	}
	return &Registry{states: map[string]sasRecord{}, now: now}
}

func (r *Registry) challengeLocked(channelID string, keyID uint32, members []SASMember) (sasRecord, error) {
	code, err := ComputeSAS(members)
	if err != nil {
		return sasRecord{}, err
	}
	digest, err := sasDigest(members)
	if err != nil {
		return sasRecord{}, err
	}
	v := SASVerification{
		ChannelID:   channelID,
		Code:        code,
		State:       SASUnverified,
		KeyID:       keyID,
		MemberCount: len(members),
	}
	if prev, ok := r.states[channelID]; ok &&
		prev.verification.KeyID == keyID &&
		subtle.ConstantTimeCompare(prev.digest, digest) == 1 {
		// 成员与密钥未变：保留已有核对结果（verified / conflict）。
		return prev, nil
	}
	rec := sasRecord{verification: v, digest: digest}
	r.states[channelID] = rec
	return rec, nil
}

// Challenge 返回当前成员集合的 SAS 与核对状态，不改变已核对结果（除非成员/密钥变化）。
func (r *Registry) Challenge(channelID string, keyID uint32, members []SASMember) (SASVerification, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	rec, err := r.challengeLocked(channelID, keyID, members)
	if err != nil {
		return SASVerification{}, err
	}
	return rec.verification, nil
}

// Verify 核对用户输入的 SAS。
// 返回最新状态与是否一致；不一致时状态置 conflict，一致时置 verified 并记录时间。
func (r *Registry) Verify(channelID string, keyID uint32, members []SASMember, provided string) (SASVerification, bool, error) {
	normalized, err := NormalizeSAS(provided)
	if err != nil {
		return SASVerification{}, false, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	rec, err := r.challengeLocked(channelID, keyID, members)
	if err != nil {
		return SASVerification{}, false, err
	}
	v := rec.verification
	if MatchSAS(v.Code, normalized) {
		v.State = SASVerified
		v.VerifiedAt = r.now().UnixMilli()
		rec.verification = v
		r.states[channelID] = rec
		return v, true, nil
	}
	v.State = SASConflict
	v.VerifiedAt = 0
	rec.verification = v
	r.states[channelID] = rec
	return v, false, nil
}

// Get 返回已记录的 SAS 状态。
func (r *Registry) Get(channelID string) (SASVerification, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	rec, ok := r.states[channelID]
	return rec.verification, ok
}

// Reset 清除某信道的核对状态（成员被移除/信道退出）。
func (r *Registry) Reset(channelID string) {
	r.mu.Lock()
	delete(r.states, channelID)
	r.mu.Unlock()
}

// Clear 清空全部状态（Vault 锁定）。
func (r *Registry) Clear() {
	r.mu.Lock()
	r.states = map[string]sasRecord{}
	r.mu.Unlock()
}
