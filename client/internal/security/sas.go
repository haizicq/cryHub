package security

import (
	"bytes"
	"crypto/subtle"
	"encoding/binary"
	"encoding/hex"
	"sort"
	"strings"
	"sync"
	"time"

	"cryhub/shared/crypto"
	"cryhub/shared/wire"
)

// SASState 是 SAS 核对状态（docs/09 DTO 取值）。
type SASState string

const (
	// SASWaiting 表示会话/roster/成员公钥尚未收敛（或仅自己一人），暂不可核对。
	SASWaiting SASState = "waiting"
	// SASUnverified 表示尚未人工核对，或成员/密钥已变化需要重新核对。
	SASUnverified SASState = "unverified"
	// SASVerified 表示当前成员集合与密钥版本的 SAS 已核对一致。
	SASVerified SASState = "verified"
	// SASConflict 表示核对不一致，可能存在中间人或成员公钥被替换。
	SASConflict SASState = "conflict"
)

// MaxSASMembers 是 SAS 规范输入中成员数上限（与线上协议成员上限一致）。
const MaxSASMembers = 128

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

// ComputeSAS 计算绑定信道、密钥版本与全体成员的 6 组短认证串。
//
// 规范输入（全部大端、固定长度，与 shared/crypto 的 SAS 算法逐字节一致）：
//
//	BLAKE3("cryhub/v1/sas" || channelID(16) || keyID(4) || len(1) ||
//	       对按 MemberID 升序的每个成员: memberID(8) || ed25519Pub(32))
//
// 成员输入顺序无关；channelID、keyID、成员增删或公钥变化都会改变结果。
func ComputeSAS(channelID string, keyID uint32, members []SASMember) (string, error) {
	digest, _, err := canonicalSAS(channelID, keyID, members)
	if err != nil {
		return "", err
	}
	groups := make([]string, 6)
	for i := 0; i < 6; i++ {
		v := binary.BigEndian.Uint16(digest[i*2 : i*2+2])
		groups[i] = pad4(int(v % 2048))
	}
	return strings.Join(groups, "-"), nil
}

func pad4(v int) string {
	const digits = "0123456789"
	out := [4]byte{'0', '0', '0', '0'}
	for i := 3; i >= 0 && v > 0; i-- {
		out[i] = digits[v%10]
		v /= 10
	}
	return string(out[:])
}

// canonicalSAS 校验并构造规范输入，返回摘要与按 MemberID 排序后的成员。
func canonicalSAS(channelID string, keyID uint32, members []SASMember) ([]byte, []SASMember, error) {
	norm := strings.ToUpper(strings.TrimSpace(channelID))
	if !wire.ValidChannelID(norm) {
		return nil, nil, ErrInvalidMember
	}
	if len(members) == 0 || len(members) > MaxSASMembers {
		return nil, nil, ErrInvalidMember
	}
	sorted := append([]SASMember(nil), members...)
	seen := make(map[string]bool, len(sorted))
	for _, m := range sorted {
		if len(m.MemberID) != 8 || len(m.Ed25519Pub) != 32 {
			return nil, nil, ErrInvalidMember
		}
		if subtle.ConstantTimeCompare(crypto.MemberID(m.Ed25519Pub), m.MemberID) != 1 {
			return nil, nil, ErrInvalidMember
		}
		id := hex.EncodeToString(m.MemberID)
		if seen[id] {
			return nil, nil, ErrInvalidMember
		}
		seen[id] = true
	}
	sort.Slice(sorted, func(i, j int) bool {
		return bytes.Compare(sorted[i].MemberID, sorted[j].MemberID) < 0
	})
	var keyBuf [4]byte
	binary.BigEndian.PutUint32(keyBuf[:], keyID)
	parts := make([][]byte, 0, 4+2*len(sorted))
	parts = append(parts, []byte(crypto.DomainSAS), []byte(norm), keyBuf[:], []byte{byte(len(sorted))})
	for _, m := range sorted {
		parts = append(parts, m.MemberID, m.Ed25519Pub)
	}
	return crypto.B3(parts...), sorted, nil
}

type sasRecord struct {
	verification SASVerification
	digest       []byte
}

// Registry 保存各信道的 SAS 核对状态（仅内存，锁定/退出即清空）。
// 状态与 channelID/keyID/成员集合摘要绑定：任一变化后自动失效。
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
	digest, sorted, err := canonicalSAS(channelID, keyID, members)
	if err != nil {
		return sasRecord{}, err
	}
	norm := strings.ToUpper(strings.TrimSpace(channelID))
	rec := sasRecord{
		verification: SASVerification{
			ChannelID:   norm,
			State:       SASUnverified,
			KeyID:       keyID,
			MemberCount: len(sorted),
		},
		digest: digest,
	}
	rec.verification.Code = codeFromDigest(digest)
	if prev, ok := r.states[norm]; ok &&
		prev.verification.KeyID == keyID &&
		subtle.ConstantTimeCompare(prev.digest, digest) == 1 {
		// 信道/密钥/成员均未变：保留已有核对结果（verified / conflict）。
		if prev.verification.State == SASVerified || prev.verification.State == SASConflict {
			return prev, nil
		}
	}
	r.states[norm] = rec
	return rec, nil
}

func codeFromDigest(digest []byte) string {
	groups := make([]string, 6)
	for i := 0; i < 6; i++ {
		v := binary.BigEndian.Uint16(digest[i*2 : i*2+2])
		groups[i] = pad4(int(v % 2048))
	}
	return strings.Join(groups, "-")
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

// MarkConflict 把当前输入的 SAS 状态置为 conflict（例如检测到成员公钥变化）。
func (r *Registry) MarkConflict(channelID string, keyID uint32, members []SASMember) (SASVerification, error) {
	digest, sorted, err := canonicalSAS(channelID, keyID, members)
	if err != nil {
		return SASVerification{}, err
	}
	norm := strings.ToUpper(strings.TrimSpace(channelID))
	v := SASVerification{
		ChannelID:   norm,
		Code:        codeFromDigest(digest),
		State:       SASConflict,
		KeyID:       keyID,
		MemberCount: len(sorted),
	}
	r.mu.Lock()
	r.states[norm] = sasRecord{verification: v, digest: digest}
	r.mu.Unlock()
	return v, nil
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
		r.states[v.ChannelID] = rec
		return v, true, nil
	}
	v.State = SASConflict
	v.VerifiedAt = 0
	rec.verification = v
	r.states[v.ChannelID] = rec
	return v, false, nil
}

// Get 返回已记录的 SAS 状态。
func (r *Registry) Get(channelID string) (SASVerification, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	rec, ok := r.states[strings.ToUpper(strings.TrimSpace(channelID))]
	return rec.verification, ok
}

// Reset 清除某信道的核对状态（成员被移除/信道退出/成员集合变化）。
func (r *Registry) Reset(channelID string) {
	r.mu.Lock()
	delete(r.states, strings.ToUpper(strings.TrimSpace(channelID)))
	r.mu.Unlock()
}

// Clear 清空全部状态（Vault 锁定）。
func (r *Registry) Clear() {
	r.mu.Lock()
	r.states = map[string]sasRecord{}
	r.mu.Unlock()
}
