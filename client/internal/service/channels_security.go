package service

import (
	"encoding/hex"
	"errors"
	"strings"

	"cryhub/client/internal/security"
	"cryhub/client/internal/store"
	"cryhub/shared/wire"
)

// ChannelSAS 对应 docs/09 §3 的 SAS DTO（1.1 增补，只增不改）。
type ChannelSAS struct {
	ChannelID   string `json:"channelId"`
	Code        string `json:"code"`
	State       string `json:"state"`
	KeyID       string `json:"keyId"`
	MemberCount int    `json:"memberCount"`
	VerifiedAt  *int64 `json:"verifiedAt"`
	// Ready 表示会话已 ACTIVE、已应用含自身的 roster 快照且在线成员公钥无缺口。
	Ready bool `json:"ready"`
	// PendingMembers 是仍缺少有效 Ed25519 公钥的在线成员数。
	PendingMembers int `json:"pendingMembers"`
}

// InviteExport 是导出邀请的过桥 DTO（不含单独的 channelKey 字段；邀请链接/文件本身即凭证）。
type InviteExport struct {
	ChannelID        string         `json:"channelId"`
	RelayAddr        string         `json:"relayAddr"`
	Link             string         `json:"link"`
	File             string         `json:"file"`
	ExpiresAt        *int64         `json:"expiresAt"`
	OwnerFingerprint string         `json:"ownerFingerprint"`
	Network          NetworkProfile `json:"network"`
}

// RemoveMember 移除信道成员并强制轮换密钥（docs/00 §6 C6）。
//
// 顺序不可交换：先删除成员行（成员列表/分发名单立即排除该成员），再轮换；
// 轮换按剩余成员逐个 SealedBox 单播，被移除者拿不到新钥。
// 仅 Owner（本地 role=owner）可调用；不能移除自己。
func (s *Channels) RemoveMember(channelID, memberID string) (Channel, error) {
	c := s.core
	c.Touch()
	if !wire.ValidChannelID(channelID) {
		return Channel{}, NewAppError(CodeChannelInvalid, "信道 ID 无效")
	}
	mid, err := parseMemberID(memberID)
	if err != nil {
		return Channel{}, NewAppError(CodeInternal, "成员 ID 无效")
	}

	c.mu.Lock()
	if c.state != StateUnlocked || c.st == nil {
		c.mu.Unlock()
		return Channel{}, NewAppError(CodeInternal, "保险库已锁定")
	}
	st := c.st
	selfID := c.selfID
	c.mu.Unlock()

	ch, err := st.GetChannel(channelID)
	if err != nil {
		return Channel{}, errorf("信道不存在")
	}
	if ch.Role != 1 {
		return Channel{}, NewAppError(CodeInternal, "仅信道创建者可移除成员")
	}
	if mid == selfID {
		return Channel{}, NewAppError(CodeInternal, "不能移除自己，请使用退出信道")
	}
	victim, err := st.GetMember(ch.PK, mid)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return Channel{}, NewAppError(CodeInternal, "成员不存在")
		}
		return Channel{}, WrapError(err)
	}
	if err := st.DeleteMember(ch.PK, mid); err != nil {
		return Channel{}, WrapError(err)
	}
	c.mu.Lock()
	delete(c.presence[channelID], mid)
	if c.sec != nil {
		c.sec.Reset(channelID)
	}
	c.mu.Unlock()

	dto, _, rotateErr := c.rotateChannelKey(channelID, security.RotateMemberRemoved)
	if rotateErr != nil {
		// 轮换失败则回滚成员行，避免「已移除但密钥未换」的危险半态。
		_ = st.PutMember(ch.PK, *victim)
		return Channel{}, rotateErr
	}
	// 成员变化：已核对信任回退并按当前成员集合 emit sas:state。
	c.resetVerifiedTrust(channelID)
	c.emitSASState(channelID)
	c.bus.Emit(EventMemberRemoved, map[string]any{
		"channelId": channelID,
		"memberId":  mid,
		"reason":    "removed",
	})
	return dto, nil
}

// SAS 返回当前 SAS 与核对状态；未收敛时返回 state=waiting、code=""（不展示假配对码）。
func (s *Channels) SAS(channelID string) (ChannelSAS, error) {
	s.core.Touch()
	return s.core.sasStatus(channelID)
}

// VerifySAS 核对用户输入的 SAS。
// 未收敛时拒绝并返回 SAS_NOT_READY；一致 → 全体非己成员 trust=verified；
// 不一致 → trust=conflict 并发出 MEMBER_CONFLICT 告警。
func (s *Channels) VerifySAS(channelID, code string) (ChannelSAS, error) {
	c := s.core
	c.Touch()
	st, ch, members, selfID, ready, _, _, err := c.sasConvergedInputs(channelID)
	if err != nil {
		return ChannelSAS{}, err
	}
	if !ready {
		return ChannelSAS{}, NewAppError(CodeSASNotReady, "成员列表尚未同步完成，请稍后再核对")
	}
	if _, err := security.NormalizeSAS(code); err != nil {
		return ChannelSAS{}, NewAppError(CodeInternal, "SAS 格式无效，应为 6 组 4 位数字")
	}
	if c.sec == nil {
		return ChannelSAS{}, NewAppError(CodeInternal, "安全模块未初始化")
	}
	v, match, err := c.sec.Verify(channelID, ch.KeyID, members, code)
	if err != nil {
		return ChannelSAS{}, NewAppError(CodeInternal, "成员公钥无效，无法核对 SAS")
	}

	trust := 1
	if !match {
		trust = 2
	}
	listed, err := st.ListMembers(ch.PK)
	if err != nil {
		return ChannelSAS{}, WrapError(err)
	}
	for _, m := range listed {
		if m.MemberID == selfID {
			continue
		}
		if err := st.SetMemberTrust(ch.PK, m.MemberID, trust); err == nil {
			m.Trust = trust
			c.bus.Emit(EventMemberPresence, map[string]any{
				"channelId": channelID,
				"member":    c.memberDTO(ch, m, selfID),
			})
		}
	}
	dto := sasDTO(v)
	c.bus.Emit(EventSASState, dto)
	if !match {
		c.bus.Emit(EventErrorToast, NewAppError(CodeMemberConflict, "SAS 核对不一致，请通过其他渠道核实成员指纹"))
	}
	return dto, nil
}

// memberDTO 构造成员 DTO（与 Channels.Members 同一形状）。
func (c *Core) memberDTO(ch *store.Channel, m store.Member, selfID string) Member {
	dto := Member{
		ID:           m.MemberID,
		Fingerprint:  fingerprint(m.PubEd),
		DisplayName:  m.Alias,
		Status:       c.presenceOf(ch.ID, m.MemberID),
		IsSelf:       m.MemberID == selfID,
		Trust:        trustName(m.Trust),
		KeyChanged:   m.Trust == 2,
		TerminalType: normalizeTerminalType(m.TerminalType),
	}
	if dto.DisplayName == "" {
		dto.DisplayName = shortID(m.MemberID)
	}
	if m.LastSeen > 0 {
		ts := m.LastSeen * 1000
		dto.LastSeen = &ts
	}
	return dto
}

func parseMemberID(s string) (string, error) {
	clean := strings.ToLower(strings.TrimSpace(s))
	b, err := hex.DecodeString(clean)
	if err != nil || len(b) != 8 {
		return "", errors.New("service: invalid member id")
	}
	return hex.EncodeToString(b), nil
}

func formatKeyID(id uint32) string {
	const digits = "0123456789abcdef"
	out := make([]byte, 8)
	for i := 7; i >= 0; i-- {
		out[i] = digits[id&0xf]
		id >>= 4
	}
	return string(out)
}
