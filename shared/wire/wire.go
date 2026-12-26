// Package wire 提供 CryHub 帧的序列化、大小校验与协议常量。
// 契约唯一来源：proto/cryhub/v1/relay.proto 与 docs/03-protocol.md。
package wire

import (
	"bytes"
	"errors"
	"fmt"
	"strings"

	"google.golang.org/protobuf/proto"

	wirepb "cryhub/shared/wire/gen"
)

const (
	// ProtoVersion 是当前唯一支持的协议版本。
	ProtoVersion uint32 = 1

	// MaxFrameBytes 单帧硬上限（序列化后）。
	MaxFrameBytes = 320 * 1024
	// MaxMessageBytes 单条文本消息明文上限。
	MaxMessageBytes = 64 * 1024
	// ChunkSize 文件块明文大小。
	ChunkSize = 256 * 1024
	// MaxFileBytes 单文件默认上限。
	MaxFileBytes int64 = 2 << 30
	// MaxMembersPerChannel 每信道成员上限。
	MaxMembersPerChannel = 128
	// PeerQueueDepth 每 peer 发送队列帧数。
	PeerQueueDepth = 32
	// MaxDevicesPerMember 同一成员最多设备数。
	MaxDevicesPerMember = 2
)

// ErrFrameTooLarge 表示序列化后超过 MaxFrameBytes。
var ErrFrameTooLarge = errors.New("wire: frame too large")

// ErrEmptyBody 表示 oneof 为空。
var ErrEmptyBody = errors.New("wire: empty frame body")

// ErrTargetForbidden 表示 target_id 违反 kind 白名单/必填/非己约束（对应 2006）。
var ErrTargetForbidden = errors.New("wire: target_id forbidden")

// 业务类型（Data.kind）。
const (
	KindText        uint32 = 1
	KindFileOffer   uint32 = 2
	KindFileChunk   uint32 = 3
	KindFileEnd     uint32 = 4
	KindFileCtrl    uint32 = 5
	KindRecall      uint32 = 6
	KindTyping      uint32 = 7
	KindRead        uint32 = 8
	KindRotate      uint32 = 9
	KindPresenceExt uint32 = 10
	KindChannelMeta uint32 = 11
	// KindDirectText 是信道内两成员 1:1 单聊文本（必须携带 8B target_id 且不得等于 sender）。
	KindDirectText uint32 = 12

	// KindMax 是当前协议支持的 Data.kind 最大值。
	KindMax uint32 = KindDirectText
)

// SupportedProtoVersion 报告 proto_version 是否在支持列表内（docs/03 §12：当前仅 {1}）。
func SupportedProtoVersion(v uint32) bool { return v == ProtoVersion }

// TargetAllowed 判断该 kind 是否允许携带 target_id（定向单播白名单）。
func TargetAllowed(kind uint32) bool {
	switch kind {
	case KindRotate, KindFileCtrl, KindRead, KindRecall, KindDirectText:
		return true
	default:
		return false
	}
}

// TargetRequired 判断该 kind 是否必须携带 target_id（仅单聊 DIRECT_TEXT）。
func TargetRequired(kind uint32) bool {
	return kind == KindDirectText
}

// ValidateTarget 按统一规则校验 Data.target_id：
//   - 空 target_id：仅非必填 kind 允许；DIRECT_TEXT 缺 target 视为违规；
//   - 非空 target_id：必须恰 8B、属于 TargetAllowed 白名单；
//   - DIRECT_TEXT：target_id 不得等于 sender_id（禁止给自己发单聊）。
//
// 违规返回 ErrTargetForbidden（协议层映射 2006 TARGET_FORBIDDEN）。
func ValidateTarget(kind uint32, senderID, targetID []byte) error {
	if len(targetID) == 0 {
		if TargetRequired(kind) {
			return ErrTargetForbidden
		}
		return nil
	}
	if len(targetID) != 8 || !TargetAllowed(kind) {
		return ErrTargetForbidden
	}
	if TargetRequired(kind) && bytes.Equal(targetID, senderID) {
		return ErrTargetForbidden
	}
	return nil
}

// 错误码（docs/03 §6）。
const (
	CodeChannelInvalid     uint32 = 1000
	CodeVerifierReject     uint32 = 1001
	CodeMemberConflict     uint32 = 1002
	CodeSessionReplaced    uint32 = 1003
	CodeVersionUnsupported uint32 = 1004
	CodeIdentityMismatch   uint32 = 1005
	CodeChannelLocked      uint32 = 1006
	CodeTooManyDevices     uint32 = 1007

	CodeFrameTooLarge   uint32 = 2001
	CodeRateLimited     uint32 = 2002
	CodeQueueFull       uint32 = 2003
	CodeChannelFull     uint32 = 2004
	CodeEmptyBody       uint32 = 2005
	CodeTargetForbidden uint32 = 2006

	CodeNotRegistered     uint32 = 3001
	CodeInternal          uint32 = 3002
	CodeAlreadyJoined     uint32 = 3003
	CodeChallengeExpired  uint32 = 3004
	CodeChallengeRequired uint32 = 3005

	CodeServerShutdown uint32 = 4001
)

// Ack 状态。
const (
	AckAccepted    uint32 = 0
	AckRejected    uint32 = 1
	AckRateLimited uint32 = 2
	AckNoPeer      uint32 = 3
)

// Presence 状态。
const (
	PresenceOffline uint32 = 0
	PresenceOnline  uint32 = 1
	PresenceAway    uint32 = 2
)

// 终端类型（设备形态）；手机端与电脑端是独立成员（各自独立的 memberID），此字段仅作展示。
const (
	TerminalDesktop = "desktop"
	TerminalMobile  = "mobile"
)

// NormalizeTerminalType 归一化终端类型；未知/空值按历史桌面客户端处理。
func NormalizeTerminalType(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case TerminalMobile, "phone", "android", "ios":
		return TerminalMobile
	default:
		return TerminalDesktop
	}
}

// MarshalClientFrame 序列化客户端帧并校验大小。
func MarshalClientFrame(f *wirepb.ClientFrame) ([]byte, error) {
	if f == nil || f.GetBody() == nil {
		return nil, ErrEmptyBody
	}
	b, err := proto.Marshal(f)
	if err != nil {
		return nil, fmt.Errorf("wire: marshal client frame: %w", err)
	}
	if len(b) > MaxFrameBytes {
		return nil, fmt.Errorf("%w: %d > %d", ErrFrameTooLarge, len(b), MaxFrameBytes)
	}
	return b, nil
}

// MarshalServerFrame 序列化服务端帧并校验大小。
func MarshalServerFrame(f *wirepb.ServerFrame) ([]byte, error) {
	if f == nil || f.GetBody() == nil {
		return nil, ErrEmptyBody
	}
	b, err := proto.Marshal(f)
	if err != nil {
		return nil, fmt.Errorf("wire: marshal server frame: %w", err)
	}
	if len(b) > MaxFrameBytes {
		return nil, fmt.Errorf("%w: %d > %d", ErrFrameTooLarge, len(b), MaxFrameBytes)
	}
	return b, nil
}

// UnmarshalClientFrame 反序列化并校验大小。
func UnmarshalClientFrame(b []byte) (*wirepb.ClientFrame, error) {
	if len(b) > MaxFrameBytes {
		return nil, fmt.Errorf("%w: %d > %d", ErrFrameTooLarge, len(b), MaxFrameBytes)
	}
	f := &wirepb.ClientFrame{}
	if err := proto.Unmarshal(b, f); err != nil {
		return nil, fmt.Errorf("wire: unmarshal client frame: %w", err)
	}
	if f.GetBody() == nil {
		return nil, ErrEmptyBody
	}
	return f, nil
}

// UnmarshalServerFrame 反序列化并校验大小。
func UnmarshalServerFrame(b []byte) (*wirepb.ServerFrame, error) {
	if len(b) > MaxFrameBytes {
		return nil, fmt.Errorf("%w: %d > %d", ErrFrameTooLarge, len(b), MaxFrameBytes)
	}
	f := &wirepb.ServerFrame{}
	if err := proto.Unmarshal(b, f); err != nil {
		return nil, fmt.Errorf("wire: unmarshal server frame: %w", err)
	}
	if f.GetBody() == nil {
		return nil, ErrEmptyBody
	}
	return f, nil
}

// ValidChannelID 校验 16 字符 Crockford Base32。
func ValidChannelID(s string) bool {
	if len(s) != 16 {
		return false
	}
	for _, r := range s {
		switch {
		case r >= '0' && r <= '9':
		case r >= 'A' && r <= 'H':
		case r >= 'J' && r <= 'K':
		case r >= 'M' && r <= 'N':
		case r >= 'P' && r <= 'T':
		case r >= 'V' && r <= 'Z':
		case r >= 'a' && r <= 'h':
		case r >= 'j' && r <= 'k':
		case r >= 'm' && r <= 'n':
		case r >= 'p' && r <= 't':
		case r >= 'v' && r <= 'z':
		default:
			return false
		}
	}
	return true
}
