package service

import (
	"context"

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
	Identity   *crypto.Identity
	KeyID      uint32
	// KeyLookup 返回历史密钥版本（用于解密轮换前的消息/轮换帧）；nil 时只认 KeyID。
	KeyLookup func(keyID uint32) []byte

	OnData     func(senderID string, keyID, kind uint32, msgID []byte, ts int64, body []byte)
	OnPresence func(memberID []byte, status uint32)
	OnError    func(code uint32, msg string)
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
		Addr:       cfg.Addr,
		Insecure:   cfg.Insecure,
		TLSCAFile:  cfg.TLSCAFile,
		ServerName: cfg.ServerName,
		ChannelID:  cfg.ChannelID,
		ChannelKey: cfg.ChannelKey,
		Identity:   cfg.Identity,
		KeyID:      cfg.KeyID,
		KeyLookup:  cfg.KeyLookup,
		OnData:     cfg.OnData,
		OnPresence: cfg.OnPresence,
		OnError:    cfg.OnError,
	})
}
