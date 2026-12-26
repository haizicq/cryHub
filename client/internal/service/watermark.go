package service

import (
	"encoding/hex"
	"strings"

	"cryhub/client/internal/store"
	"cryhub/shared/crypto"
	"cryhub/shared/wire"
)

// 信道水印本地策略：meta 键为 "watermark:<CHANNEL_ID>"，缺失视为 true（默认开启）。
// 追溯码由当前信道密钥 HKDF 派生（4B → 8 位大写 hex），密钥轮换后随之变化。
const (
	watermarkMetaPrefix = "watermark:"
	watermarkDomain     = "cryhub/v1/watermark"
)

func watermarkMetaKey(channelID string) string {
	return watermarkMetaPrefix + strings.ToUpper(strings.TrimSpace(channelID))
}

func (c *Core) channelWatermarkEnabled(st *store.Store, channelID string) bool {
	raw, err := st.GetMeta(watermarkMetaKey(channelID))
	if err != nil {
		return true
	}
	return strings.TrimSpace(string(raw)) != "0"
}

func (c *Core) channelWatermarkCode(st *store.Store, ch *store.Channel, memberID string) string {
	memberID = strings.ToLower(strings.TrimSpace(memberID))
	if ch == nil || memberID == "" {
		return ""
	}
	key, err := st.GetChannelKey(ch.PK, ch.KeyID)
	if err != nil || len(key) != 32 {
		return ""
	}
	return deriveWatermarkCode(key, ch.ID, memberID)
}

// deriveWatermarkCode = UPPER(HEX(HKDF-SHA256(channelKey, nil,
// "cryhub/v1/watermark"||channelID||memberID, 4)))；与移动端逐字节一致。
func deriveWatermarkCode(channelKey []byte, channelID, memberID string) string {
	if len(channelKey) != 32 {
		return ""
	}
	info := watermarkDomain + strings.ToUpper(strings.TrimSpace(channelID)) + strings.ToLower(strings.TrimSpace(memberID))
	out, err := crypto.HKDF(channelKey, nil, info, 4)
	if err != nil {
		return ""
	}
	return strings.ToUpper(hex.EncodeToString(out))
}

// SetWatermark 切换某信道的本地水印开关并持久化（任意成员可设，属本地/邀请导出策略）。
func (s *Channels) SetWatermark(channelID string, enabled bool) (Channel, error) {
	c := s.core
	c.Touch()
	if !wire.ValidChannelID(channelID) {
		return Channel{}, NewAppError(CodeChannelInvalid, "信道 ID 无效")
	}
	c.mu.Lock()
	if c.state != StateUnlocked || c.st == nil {
		c.mu.Unlock()
		return Channel{}, NewAppError(CodeInternal, "保险库已锁定")
	}
	st := c.st
	c.mu.Unlock()

	ch, err := st.GetChannel(channelID)
	if err != nil {
		return Channel{}, errorf("信道不存在")
	}
	val := "0"
	if enabled {
		val = "1"
	}
	if err := st.PutMeta(watermarkMetaKey(channelID), []byte(val)); err != nil {
		return Channel{}, WrapError(err)
	}
	dto := c.channelDTO(st, *ch)
	c.bus.Emit(EventChannelUpdate, dto)
	return dto, nil
}
