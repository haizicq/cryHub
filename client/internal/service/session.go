package service

import (
	"context"
	"log/slog"

	"cryhub/client/internal/relayclient"
	"cryhub/shared/crypto"
)

// Session 是服务层对一条已准入中继会话的最小依赖。
// 之所以抽成接口：服务层单测不需要起真实 gRPC 中继。
type Session interface {
	SendSealed(msgID []byte, keyID, kind uint32, ts int64, ciphertext []byte) error
	MemberID() []byte
	Close() error
}

// DialConfig 是建立一条信道会话所需的全部非敏感参数 + 回调。
// ChannelKey/Identity 只在本包与 relayclient 之间传递，永不过桥。
type DialConfig struct {
	Addr       string
	Insecure   bool
	TLSCAFile  string
	ServerName string
	ChannelID  string
	ChannelKey []byte
	// JoinKey 是首建信道时的初始信道密钥（仅用于 join verifier 派生；为空退回 ChannelKey）。
	JoinKey  []byte
	Identity *crypto.Identity
	KeyID    uint32
	// TerminalType 是本端终端类型（desktop / mobile）。
	TerminalType string
	// Nickname 是本端展示昵称（Hello 上报，供其他成员显示）。
	Nickname string
	// KeyLookup 返回历史密钥版本（用于解密轮换前的消息/轮换帧）；nil 时只认 KeyID。
	KeyLookup func(keyID uint32) []byte
	// Logger 是脱敏后的日志入口；nil 时 relayclient 用 slog.Default。
	Logger *slog.Logger

	OnData     func(senderID string, keyID, kind uint32, msgID []byte, ts int64, targetID, body []byte)
	OnPresence func(memberID []byte, status uint32)
	OnError    func(code uint32, msg string)
	// OnRoster 在准入成功和每次轮询响应时回调服务端在线成员快照。
	OnRoster func([]RosterMember)
	// OnAck 在收到服务端对 Data 的 Ack 时回调（detail 为逗号分隔的接收成员 memberID hex）。
	OnAck func(msgID []byte, status uint32, detail string)
}

// RosterMember 是服务端在线成员快照中的一项（只含公开身份与在线状态）。
type RosterMember struct {
	MemberID     []byte
	Ed25519Pub   []byte
	X25519Pub    []byte
	Status       uint32
	JoinedAt     int64
	TerminalType string
	DisplayName  string
}

// RosterSession 是 Session 的可选扩展：主动请求在线成员快照。
// 服务层单测的 FakeSession 不实现它时只跳过轮询，不影响发送。
type RosterSession interface {
	Session
	RequestRoster() error
}

// TargetedSession 是 Session 的可选扩展：发送带 target_id 的定向帧。
// 轮换的逐成员 SealedBox 单播必须使用定向帧，避免被移除成员收到新钥。
type TargetedSession interface {
	Session
	SendSealedTo(targetID, msgID []byte, keyID, kind uint32, ts int64, ciphertext []byte) error
}

// Dialer 建立信道会话。
type Dialer interface {
	Dial(ctx context.Context, cfg DialConfig) (Session, error)
}

// RelayDialer 是接真实中继的实现。
type RelayDialer struct{}

// Dial 实现 Dialer。
func (RelayDialer) Dial(ctx context.Context, cfg DialConfig) (Session, error) {
	return relayclient.Dial(ctx, relayclient.Config{
		Addr:         cfg.Addr,
		Insecure:     cfg.Insecure,
		TLSCAFile:    cfg.TLSCAFile,
		ServerName:   cfg.ServerName,
		ChannelID:    cfg.ChannelID,
		ChannelKey:   cfg.ChannelKey,
		JoinKey:      cfg.JoinKey,
		Identity:     cfg.Identity,
		KeyID:        cfg.KeyID,
		TerminalType: cfg.TerminalType,
		Nickname:     cfg.Nickname,
		KeyLookup:    cfg.KeyLookup,
		Logger:       cfg.Logger,
		OnData:       cfg.OnData,
		OnPresence:   cfg.OnPresence,
		OnError:      cfg.OnError,
		OnAck:        cfg.OnAck,
		OnRoster: func(list []relayclient.RosterMember) {
			if cfg.OnRoster == nil {
				return
			}
			out := make([]RosterMember, 0, len(list))
			for _, m := range list {
				out = append(out, RosterMember(m))
			}
			cfg.OnRoster(out)
		},
	})
}
