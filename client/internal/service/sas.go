package service

import (
	"crypto/subtle"
	"encoding/hex"

	"cryhub/client/internal/security"
	"cryhub/client/internal/store"
	"cryhub/shared/crypto"
)

// sasConvergedInputs 读取当前成员表并判定 SAS 是否已收敛。
//
// 收敛条件（design §2.3）：
//  1. 会话 ACTIVE（已握手 Joined）；
//  2. 本会话期内至少应用过一份包含自身且有效的 roster 快照；
//  3. 无公钥缺口：所有在线成员在本地成员表中均有有效的 Ed25519 公钥且绑定 MemberID；
//  4. 成员表全部行有效，且成员数 ≥ 2；自身成员行有效。
func (c *Core) sasConvergedInputs(channelID string) (st *store.Store, ch *store.Channel, members []security.SASMember, selfID string, ready bool, pending int, listed []store.Member, err error) {
	c.mu.Lock()
	if c.state != StateUnlocked || c.st == nil {
		c.mu.Unlock()
		return nil, nil, nil, "", false, 0, nil, NewAppError(CodeInternal, "保险库已锁定")
	}
	st = c.st
	selfID = c.selfID
	sess := c.sessions[channelID]
	joined := c.joined[channelID]
	rosterOK := c.rosterSynced[channelID]
	presence := make(map[string]string, len(c.presence[channelID]))
	for id, status := range c.presence[channelID] {
		presence[id] = status
	}
	c.mu.Unlock()

	ch, err = st.GetChannel(channelID)
	if err != nil {
		return nil, nil, nil, "", false, 0, nil, errorf("信道不存在")
	}
	listed, err = st.ListMembers(ch.PK)
	if err != nil {
		return nil, nil, nil, "", false, 0, nil, WrapError(err)
	}

	allValid := true
	validByID := make(map[string]bool, len(listed))
	members = make([]security.SASMember, 0, len(listed))
	for _, m := range listed {
		idBytes, derr := hex.DecodeString(m.MemberID)
		if derr != nil || len(idBytes) != 8 || len(m.PubEd) != 32 ||
			subtle.ConstantTimeCompare(crypto.MemberID(m.PubEd), idBytes) != 1 {
			allValid = false
			continue
		}
		validByID[m.MemberID] = true
		members = append(members, security.SASMember{MemberID: idBytes, Ed25519Pub: m.PubEd})
	}
	pending = 0
	for id, status := range presence {
		if status == MemberOnline && !validByID[id] {
			pending++
		}
	}
	ready = sess != nil && joined && rosterOK && allValid && pending == 0 &&
		len(listed) >= 2 && len(members) == len(listed) && validByID[selfID]
	return st, ch, members, selfID, ready, pending, listed, nil
}

// sasStatus 计算当前 SAS 展示状态（不改变已核对结果，不发送事件）。
func (c *Core) sasStatus(channelID string) (ChannelSAS, error) {
	_, ch, members, _, ready, pending, listed, err := c.sasConvergedInputs(channelID)
	if err != nil {
		return ChannelSAS{}, err
	}
	dto := ChannelSAS{
		ChannelID:      channelID,
		State:          string(security.SASWaiting),
		KeyID:          formatKeyID(ch.KeyID),
		MemberCount:    len(listed),
		Ready:          ready,
		PendingMembers: pending,
	}
	if !ready {
		return dto, nil
	}
	if c.sec == nil {
		return ChannelSAS{}, NewAppError(CodeInternal, "安全模块未初始化")
	}
	v, err := c.sec.Challenge(channelID, ch.KeyID, members)
	if err != nil {
		return ChannelSAS{}, NewAppError(CodeInternal, "成员公钥无效，无法计算 SAS")
	}
	dto = sasDTO(v)
	dto.Ready = true
	dto.PendingMembers = 0
	return dto, nil
}

// emitSASState 计算并向事件总线发送当前 SAS 状态（含 waiting）。
func (c *Core) emitSASState(channelID string) {
	dto, err := c.sasStatus(channelID)
	if err != nil {
		return
	}
	c.bus.Emit(EventSASState, dto)
}

// invalidateSAS 清除某信道的 SAS 核对记录并 emit 最新状态；
// resetTrust=true 时把非己成员的 trust=verified 回退为 0（unverified）。
func (c *Core) invalidateSAS(channelID string, resetTrust bool) {
	if c.sec != nil {
		c.sec.Reset(channelID)
	}
	if resetTrust {
		c.resetVerifiedTrust(channelID)
	}
	c.emitSASState(channelID)
}

func (c *Core) resetVerifiedTrust(channelID string) {
	c.mu.Lock()
	if c.state != StateUnlocked || c.st == nil {
		c.mu.Unlock()
		return
	}
	st := c.st
	selfID := c.selfID
	c.mu.Unlock()
	ch, err := st.GetChannel(channelID)
	if err != nil {
		return
	}
	listed, err := st.ListMembers(ch.PK)
	if err != nil {
		return
	}
	for _, m := range listed {
		if m.MemberID == selfID || m.Trust != 1 {
			continue
		}
		if err := st.SetMemberTrust(ch.PK, m.MemberID, 0); err == nil {
			m.Trust = 0
			c.bus.Emit(EventMemberPresence, map[string]any{
				"channelId": channelID,
				"member":    c.memberDTO(ch, m, selfID),
			})
		}
	}
}

func sasDTO(v security.SASVerification) ChannelSAS {
	dto := ChannelSAS{
		ChannelID:   v.ChannelID,
		Code:        v.Code,
		State:       string(v.State),
		KeyID:       formatKeyID(v.KeyID),
		MemberCount: v.MemberCount,
		Ready:       true,
	}
	if v.VerifiedAt > 0 {
		ts := v.VerifiedAt
		dto.VerifiedAt = &ts
	}
	return dto
}
