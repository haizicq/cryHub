package service

import (
	"encoding/base64"
	"runtime"

	"cryhub/shared/wire"
)

// CiphertextDebugState 是密文调试开关状态（默认关闭）。
type CiphertextDebugState struct {
	Enabled bool `json:"enabled"`
}

// DebugCiphertext 返回当前密文调试开关。
func (s *System) DebugCiphertext() (CiphertextDebugState, error) {
	s.core.Touch()
	s.core.mu.Lock()
	enabled := s.core.debugCiphertext
	s.core.mu.Unlock()
	return CiphertextDebugState{Enabled: enabled}, nil
}

// SetDebugCiphertext 切换密文调试开关并持久化到当前空间的 settings.json。
func (s *System) SetDebugCiphertext(enabled bool) (CiphertextDebugState, error) {
	s.core.Touch()
	s.core.mu.Lock()
	s.core.debugCiphertext = enabled
	s.core.mu.Unlock()
	_ = s.core.writeSettings(func(cfg *settingsFile) { cfg.DebugCiphertext = enabled })
	return CiphertextDebugState{Enabled: enabled}, nil
}

// localTerminalType 根据构建目标返回本端终端类型；移动端构建（android/ios）自动识别为手机端。
func localTerminalType() string {
	switch runtime.GOOS {
	case "android", "ios":
		return wire.TerminalMobile
	default:
		return wire.TerminalDesktop
	}
}

func normalizeTerminalType(value string) string {
	return wire.NormalizeTerminalType(value)
}

func (c *Core) debugCiphertextEnabled() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.debugCiphertext
}

// emitMessageDebug 在调试开关开启时发出密文记录；body 是实际传输的信道 RSA 聊天密文包。
func (c *Core) emitMessageDebug(channelID, messageID, senderID string, peerID *string, direction string, body []byte, ts int64) {
	if !c.debugCiphertextEnabled() {
		return
	}
	var peer *string
	if peerID != nil {
		value := *peerID
		peer = &value
	}
	c.bus.Emit(EventMessageDebug, MessageDebug{
		ChannelID:  channelID,
		MessageID:  messageID,
		SenderID:   senderID,
		PeerID:     peer,
		Direction:  direction,
		Ciphertext: base64.StdEncoding.EncodeToString(body),
		TS:         ts,
	})
}
