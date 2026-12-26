package crypto

import (
	"bytes"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"golang.org/x/crypto/curve25519"
)

func randRead(b []byte) error {
	_, err := rand.Read(b)
	return err
}

// SealBoxRecipient 用接收方 X25519 公钥封装数据，输出 ephPub(32)||nonce(24)||ct。
func SealBoxRecipient(recipientPub, plaintext, aad []byte) ([]byte, error) {
	if len(recipientPub) != 32 {
		return nil, fmt.Errorf("%w: recipient pub must be 32 bytes", ErrInvalidInput)
	}
	ephPriv := make([]byte, 32)
	if err := randRead(ephPriv); err != nil {
		return nil, err
	}
	ephPub, err := curve25519.X25519(ephPriv, curve25519.Basepoint)
	if err != nil {
		return nil, err
	}
	shared, err := curve25519.X25519(ephPriv, recipientPub)
	if err != nil {
		return nil, err
	}
	key, err := HKDF(shared, nil, DomainRotate, 32)
	Zero(shared)
	Zero(ephPriv)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, 24)
	if err := randRead(nonce); err != nil {
		return nil, err
	}
	fullAAD := append(append([]byte(nil), aad...), ephPub...)
	ct, err := SealWithNonce(key, nonce, plaintext, fullAAD)
	Zero(key)
	if err != nil {
		return nil, err
	}
	out := make([]byte, 0, 32+24+len(ct))
	out = append(out, ephPub...)
	out = append(out, nonce...)
	out = append(out, ct...)
	return out, nil
}

// OpenBoxRecipient 解封 SealedBox。
func OpenBoxRecipient(recipientPriv, box, aad []byte) ([]byte, error) {
	if len(recipientPriv) != 32 || len(box) < 32+24+16 {
		return nil, ErrDecrypt
	}
	ephPub := box[:32]
	nonce := box[32:56]
	ct := box[56:]
	shared, err := curve25519.X25519(recipientPriv, ephPub)
	if err != nil {
		return nil, ErrDecrypt
	}
	key, err := HKDF(shared, nil, DomainRotate, 32)
	Zero(shared)
	if err != nil {
		return nil, ErrDecrypt
	}
	defer Zero(key)
	fullAAD := append(append([]byte(nil), aad...), ephPub...)
	return OpenWithNonce(key, nonce, ct, fullAAD)
}

// RotateAAD 构造轮换单播的 AAD（含 channelID、recipientID；ephPub 由 SealBox 追加）。
func RotateAAD(channelID string, recipientID []byte) []byte {
	out := make([]byte, 0, len(DomainRotate)+16+8)
	out = append(out, []byte(DomainRotate)...)
	out = append(out, []byte(channelID)...)
	out = append(out, recipientID...)
	return out
}

// SASMember 是参与 SAS 计算的成员。
type SASMember struct {
	MemberID   []byte
	Ed25519Pub []byte
}

// normalizeChannelID 校验并归一化 16 字符 Crockford Base32 channelID（大写）。
func normalizeChannelID(channelID string) (string, error) {
	if len(channelID) != 16 {
		return "", fmt.Errorf("%w: channel id must be 16 characters", ErrInvalidInput)
	}
	upper := strings.ToUpper(channelID)
	for _, r := range upper {
		switch {
		case r >= '0' && r <= '9':
		case r >= 'A' && r <= 'H':
		case r >= 'J' && r <= 'K':
		case r >= 'M' && r <= 'N':
		case r >= 'P' && r <= 'T':
		case r >= 'V' && r <= 'Z':
		default:
			return "", fmt.Errorf("%w: invalid channel id character %q", ErrInvalidInput, r)
		}
	}
	return upper, nil
}

// maxSASMembers 与协议每信道成员上限一致。
const maxSASMembers = 128

// SASDigest 计算绑定 channelID + keyID + 排序成员集合的 SAS 规范摘要。
//
// 规范输入（全部大端、固定长度、无歧义）：
//
//	"cryhub/v1/sas" || channelID(16B ASCII 大写) || keyID(4B BE) || uint8(len(members))
//	|| 对按 MemberID 8B 字节序升序排列的每个成员：memberID(8B) || ed25519Pub(32B)
//
// 空成员、非法 channelID、成员长度/绑定关系非法、重复 MemberID 均返回 ErrInvalidMember。
func SASDigest(channelID string, keyID uint32, members []SASMember) ([]byte, error) {
	ch, err := normalizeChannelID(channelID)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidMember, err)
	}
	if len(members) == 0 || len(members) > maxSASMembers {
		return nil, ErrInvalidMember
	}
	sorted := append([]SASMember(nil), members...)
	seen := make(map[string]struct{}, len(sorted))
	for _, m := range sorted {
		if len(m.MemberID) != 8 || len(m.Ed25519Pub) != 32 {
			return nil, ErrInvalidMember
		}
		if subtle.ConstantTimeCompare(MemberID(m.Ed25519Pub), m.MemberID) != 1 {
			return nil, ErrInvalidMember
		}
		key := string(m.MemberID)
		if _, dup := seen[key]; dup {
			return nil, ErrInvalidMember
		}
		seen[key] = struct{}{}
	}
	sort.Slice(sorted, func(i, j int) bool {
		return bytes.Compare(sorted[i].MemberID, sorted[j].MemberID) < 0
	})
	var b4 [4]byte
	binary.BigEndian.PutUint32(b4[:], keyID)
	parts := make([][]byte, 0, 4+2*len(sorted))
	parts = append(parts, []byte(DomainSAS), []byte(ch), b4[:], []byte{byte(len(sorted))})
	for _, m := range sorted {
		parts = append(parts, m.MemberID, m.Ed25519Pub)
	}
	return B3(parts...), nil
}

// SAS 计算绑定 channelID + keyID + 成员集合的 6 组 4 位十进制短认证串，成员输入顺序不影响结果。
// 输入非法或成员为空返回错误，不输出部分码。
func SAS(channelID string, keyID uint32, members []SASMember) (string, error) {
	d, err := SASDigest(channelID, keyID, members)
	if err != nil {
		return "", err
	}
	groups := make([]string, 6)
	for i := 0; i < 6; i++ {
		v := binary.BigEndian.Uint16(d[i*2 : i*2+2])
		groups[i] = fmt.Sprintf("%04d", v%2048)
	}
	return strings.Join(groups, "-"), nil
}

// InviteNetwork 是信道绑定的网络配置随邀请导出的公开连接信息（不含任何密钥）。
// 旧版邀请没有该字段时仍可导入，由客户端回退到 relay 地址生成网络配置。
type InviteNetwork struct {
	Name       string `json:"name,omitempty"`
	Host       string `json:"host"`
	Port       int    `json:"port"`
	Insecure   bool   `json:"insecure"`
	ServerName string `json:"server_name,omitempty"`
	TLSCAFile  string `json:"tls_ca_file,omitempty"`
}

// Invite 是信道邀请包（链接 / .cryhub 文件 / 二维码同源）。
type Invite struct {
	RelayAddr        string         `json:"relay"`
	ChannelID        string         `json:"channel_id"`
	ChannelKey       []byte         `json:"channel_key"`
	ExpiresAt        int64          `json:"expires_at"`
	OwnerFingerprint string         `json:"owner_fp"`
	Network          *InviteNetwork `json:"network,omitempty"`
}

const inviteFileMagic = "CRYHUB-INVITE\n"

// Validate 校验邀请字段与 channelID 是否匹配。
func (inv Invite) Validate() error {
	if inv.RelayAddr == "" {
		return errors.New("crypto: invite missing relay address")
	}
	if len(inv.ChannelKey) != 32 {
		return errors.New("crypto: invite channel key must be 32 bytes")
	}
	if inv.ChannelID == "" {
		inv.ChannelID = ChannelID(inv.ChannelKey)
	}
	if ChannelID(inv.ChannelKey) != inv.ChannelID {
		return errors.New("crypto: invite channel id does not match key")
	}
	if inv.ExpiresAt > 0 && time.Now().Unix() > inv.ExpiresAt {
		return errors.New("crypto: invite expired")
	}
	if inv.Network != nil {
		n := inv.Network
		if strings.TrimSpace(n.Host) == "" || n.Port < 1 || n.Port > 65535 {
			return errors.New("crypto: invite network address invalid")
		}
		if !n.Insecure && strings.TrimSpace(n.TLSCAFile) == "" {
			return errors.New("crypto: invite network requires CA file")
		}
	}
	return nil
}

// EncodeInviteLink 编码为 cryhub://invite/<base64url(json)>。
func EncodeInviteLink(inv Invite) (string, error) {
	if err := inv.Validate(); err != nil {
		return "", err
	}
	b, err := json.Marshal(inv)
	if err != nil {
		return "", err
	}
	return "cryhub://invite/" + base64.RawURLEncoding.EncodeToString(b), nil
}

// DecodeInviteLink 解析邀请链接。
func DecodeInviteLink(link string) (Invite, error) {
	var inv Invite
	const prefix = "cryhub://invite/"
	if !strings.HasPrefix(link, prefix) {
		return inv, errors.New("crypto: invalid invite link")
	}
	b, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(link, prefix))
	if err != nil {
		return inv, fmt.Errorf("crypto: decode invite: %w", err)
	}
	if err := json.Unmarshal(b, &inv); err != nil {
		return inv, fmt.Errorf("crypto: parse invite: %w", err)
	}
	if err := inv.Validate(); err != nil {
		return inv, err
	}
	return inv, nil
}

// MarshalInviteFile 生成 .cryhub 文件内容。
func MarshalInviteFile(inv Invite) ([]byte, error) {
	if err := inv.Validate(); err != nil {
		return nil, err
	}
	b, err := json.Marshal(inv)
	if err != nil {
		return nil, err
	}
	return append([]byte(inviteFileMagic), b...), nil
}

// ParseInviteFile 解析 .cryhub 文件。
func ParseInviteFile(b []byte) (Invite, error) {
	var inv Invite
	if !bytes.HasPrefix(b, []byte(inviteFileMagic)) {
		return inv, errors.New("crypto: invalid invite file")
	}
	if err := json.Unmarshal(bytes.TrimPrefix(b, []byte(inviteFileMagic)), &inv); err != nil {
		return inv, fmt.Errorf("crypto: parse invite file: %w", err)
	}
	if err := inv.Validate(); err != nil {
		return inv, err
	}
	return inv, nil
}
