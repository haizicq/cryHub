package service

import (
	"bytes"
	"encoding/hex"
	"strings"
	"time"

	"cryhub/client/internal/security"
	"cryhub/client/internal/store"
	"cryhub/shared/crypto"
)

// startRosterPoller 每隔几秒向服务端拉取一次在线成员快照。
// 服务端不存储成员列表，断线后快照自然消失；这里只刷新本地好友状态。
func (c *Core) startRosterPoller(channelID string, sess Session) {
	requester, ok := sess.(RosterSession)
	if !ok {
		return
	}
	interval := c.opts.RosterInterval
	if interval <= 0 {
		interval = defaultRosterInterval
	}
	cancel := make(chan struct{})
	c.mu.Lock()
	if old := c.rosterCancels[channelID]; old != nil {
		close(old)
	}
	c.rosterCancels[channelID] = cancel
	c.mu.Unlock()

	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-cancel:
				return
			case <-ticker.C:
				if err := requester.RequestRoster(); err != nil {
					return
				}
			}
		}
	}()
}

func (c *Core) stopRosterPoller(channelID string) {
	c.mu.Lock()
	cancel := c.rosterCancels[channelID]
	delete(c.rosterCancels, channelID)
	c.mu.Unlock()
	if cancel != nil {
		close(cancel)
	}
}

// dropSession 关闭某信道的会话与文件管理器，并把该信道成员置为离线。
func (c *Core) dropSession(channelID string) {
	c.mu.Lock()
	sess := c.sessions[channelID]
	delete(c.sessions, channelID)
	delete(c.joined, channelID)
	delete(c.rosterSynced, channelID)
	c.mu.Unlock()
	c.stopRosterPoller(channelID)
	if sess != nil {
		_ = sess.Close()
	}
	c.dropTransferManager(channelID)
	c.markChannelOffline(channelID)
	c.emitSASState(channelID)
}

// closeOtherSessions 关闭除 keepChannelID 之外的全部会话（切换网络时保持单信道在线）。
func (c *Core) closeOtherSessions(keepChannelID string) {
	c.mu.Lock()
	ids := make([]string, 0, len(c.sessions))
	for id := range c.sessions {
		if id != keepChannelID {
			ids = append(ids, id)
		}
	}
	c.mu.Unlock()
	for _, id := range ids {
		c.dropSession(id)
	}
}

// disconnectAllSessions 关闭全部会话（删除活动网络 / 锁定时使用）。
func (c *Core) disconnectAllSessions() {
	c.mu.Lock()
	ids := make([]string, 0, len(c.sessions))
	for id := range c.sessions {
		ids = append(ids, id)
	}
	c.mu.Unlock()
	for _, id := range ids {
		c.dropSession(id)
	}
	c.mu.Lock()
	id, name, channelID, addr := c.networkRelayMetaLocked()
	c.relay = RelayState{State: "disconnected", Addr: addr, Since: c.opts.Now().UnixMilli(), NetworkID: id, NetworkName: name, ChannelID: channelID}
	state := c.relay
	c.mu.Unlock()
	c.bus.Emit(EventRelayState, state)
}

// markChannelOffline 把某信道所有已知成员置为离线，并通知前端刷新好友状态。
func (c *Core) markChannelOffline(channelID string) {
	c.mu.Lock()
	st := c.st
	selfID := c.selfID
	previous := make(map[string]string, len(c.presence[channelID]))
	for id, status := range c.presence[channelID] {
		previous[id] = status
	}
	c.mu.Unlock()
	if st == nil {
		return
	}
	ch, err := st.GetChannel(channelID)
	if err != nil {
		return
	}
	members, _ := st.ListMembers(ch.PK)
	next := map[string]string{}
	dtos := make([]Member, 0, len(members))
	for _, m := range members {
		next[m.MemberID] = MemberOffline
		var lastSeen *int64
		if m.LastSeen > 0 {
			ts := m.LastSeen * 1000
			lastSeen = &ts
		}
		dto := Member{
			ID:           m.MemberID,
			Fingerprint:  fingerprint(m.PubEd),
			DisplayName:  m.Alias,
			Status:       MemberOffline,
			IsSelf:       m.MemberID == selfID,
			Trust:        trustName(m.Trust),
			KeyChanged:   m.Trust == 2,
			LastSeen:     lastSeen,
			TerminalType: normalizeTerminalType(m.TerminalType),
		}
		if dto.IsSelf {
			if nick := c.effectiveNickname(channelID); nick != "" {
				dto.DisplayName = nick
			}
		}
		dtos = append(dtos, dto)
	}
	c.mu.Lock()
	c.presence[channelID] = next
	c.mu.Unlock()
	for _, dto := range dtos {
		if previous[dto.ID] == MemberOffline {
			continue
		}
		if dto.DisplayName == "" {
			dto.DisplayName = shortID(dto.ID)
		}
		c.bus.Emit(EventMemberPresence, map[string]any{"channelId": channelID, "member": dto})
	}
	if updated, err := st.GetChannel(channelID); err == nil {
		c.bus.Emit(EventChannelUpdate, c.channelDTO(st, *updated))
	}
}

// cleanRemoteNickname 清洗对端 Roster 上报的昵称：去空白与控制字符，最长 32 字符。
func cleanRemoteNickname(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	s = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, s)
	if r := []rune(s); len(r) > 32 {
		s = string(r[:32])
	}
	return strings.TrimSpace(s)
}

// applyRoster 用服务端快照校准本地成员表与在线状态（成员公钥也会落库，供后续验签）。
// 同时维护 SAS 收敛标记：快照含自身且有效时视为已应用完整快照；成员新增/公钥变化会失效旧核对。
func (c *Core) applyRoster(channelID string, roster []RosterMember) {
	c.mu.Lock()
	if c.state != StateUnlocked || c.st == nil {
		c.mu.Unlock()
		return
	}
	st := c.st
	selfID := c.selfID
	prevSynced := c.rosterSynced[channelID]
	c.mu.Unlock()

	ch, err := st.GetChannel(channelID)
	if err != nil {
		return
	}
	existing, _ := st.ListMembers(ch.PK)
	byID := make(map[string]store.Member, len(existing))
	for _, m := range existing {
		byID[m.MemberID] = m
	}
	nowSec := c.opts.Now().Unix()
	nowMS := c.opts.Now().UnixMilli()
	next := make(map[string]string, len(existing)+len(roster))
	dtos := make([]Member, 0, len(existing)+len(roster))
	seen := make(map[string]bool, len(roster))
	aliasChanged := make(map[string]bool, len(roster))
	selfSeen := false
	added := false
	keyChanged := false

	for _, rm := range roster {
		if len(rm.MemberID) != 8 {
			continue
		}
		id := hex.EncodeToString(rm.MemberID)
		if seen[id] {
			continue // 同一成员多设备只展示一次
		}
		seen[id] = true
		old, known := byID[id]
		alias := old.Alias
		if remote := cleanRemoteNickname(rm.DisplayName); remote != "" && remote != old.Alias {
			alias = remote
			aliasChanged[id] = true
		}
		trust := old.Trust
		firstSeen := nowSec
		if known && old.FirstSeen > 0 {
			firstSeen = old.FirstSeen
		}
		validEd := len(rm.Ed25519Pub) == 32 && bytes.Equal(crypto.MemberID(rm.Ed25519Pub), rm.MemberID)
		pubEd := old.PubEd
		changed := false
		if known && len(old.PubEd) == 32 && len(rm.Ed25519Pub) == 32 && !bytes.Equal(old.PubEd, rm.Ed25519Pub) {
			// TOFU：同一 memberID 出现不同公钥（无论新公钥是否自洽）均视为冲突。
			trust = 2
			changed = true
			keyChanged = true
		}
		if validEd {
			if !known {
				added = true
			}
			if !changed {
				pubEd = append([]byte(nil), rm.Ed25519Pub...)
			}
			if id == selfID {
				selfSeen = true
			}
		}
		if !validEd && id == selfID {
			selfSeen = false
		}
		pubX := old.PubX
		if !changed && len(rm.X25519Pub) == 32 {
			pubX = append([]byte(nil), rm.X25519Pub...)
		}
		terminal := normalizeTerminalType(old.TerminalType)
		if strings.TrimSpace(rm.TerminalType) != "" {
			terminal = normalizeTerminalType(rm.TerminalType)
		}
		if validEd || (changed && len(old.PubEd) == 32) {
			_ = st.PutMember(ch.PK, store.Member{
				MemberID:     id,
				PubEd:        pubEd,
				PubX:         pubX,
				Alias:        alias,
				Trust:        trust,
				Status:       1,
				FirstSeen:    firstSeen,
				LastSeen:     nowSec,
				TerminalType: terminal,
			})
		}
		next[id] = MemberOnline
		dto := Member{
			ID:           id,
			Fingerprint:  fingerprint(pubEd),
			DisplayName:  alias,
			Status:       MemberOnline,
			IsSelf:       id == selfID,
			Trust:        trustName(trust),
			KeyChanged:   changed || trust == 2,
			LastSeen:     &nowMS,
			TerminalType: terminal,
		}
		if dto.IsSelf {
			if nick := c.effectiveNickname(channelID); nick != "" {
				dto.DisplayName = nick
			}
		}
		dtos = append(dtos, dto)
	}

	for _, old := range existing {
		if _, online := next[old.MemberID]; online {
			continue
		}
		next[old.MemberID] = MemberOffline
		var lastSeen *int64
		if old.LastSeen > 0 {
			ts := old.LastSeen * 1000
			lastSeen = &ts
		}
		dto := Member{
			ID:           old.MemberID,
			Fingerprint:  fingerprint(old.PubEd),
			DisplayName:  old.Alias,
			Status:       MemberOffline,
			IsSelf:       old.MemberID == selfID,
			Trust:        trustName(old.Trust),
			KeyChanged:   old.Trust == 2,
			LastSeen:     lastSeen,
			TerminalType: normalizeTerminalType(old.TerminalType),
		}
		if dto.IsSelf {
			if nick := c.effectiveNickname(channelID); nick != "" {
				dto.DisplayName = nick
			}
		}
		dtos = append(dtos, dto)
	}

	c.mu.Lock()
	previous := make(map[string]string, len(c.presence[channelID]))
	for id, status := range c.presence[channelID] {
		previous[id] = status
	}
	c.presence[channelID] = next
	c.rosterSynced[channelID] = selfSeen
	c.mu.Unlock()

	newOnline := false
	for _, dto := range dtos {
		if dto.DisplayName == "" {
			dto.DisplayName = shortID(dto.ID)
		}
		if dto.Status == MemberOnline && previous[dto.ID] != MemberOnline {
			newOnline = true
		}
		if previous[dto.ID] == dto.Status && !aliasChanged[dto.ID] {
			continue
		}
		c.bus.Emit(EventMemberPresence, map[string]any{"channelId": channelID, "member": dto})
	}
	if newOnline {
		c.wakePendingOutbox(channelID)
	}
	if updated, err := st.GetChannel(channelID); err == nil {
		c.bus.Emit(EventChannelUpdate, c.channelDTO(st, *updated))
	}

	switch {
	case added:
		// 成员集合新增：清除旧核对记录与 verified 信任，回到待核对。
		c.invalidateSAS(channelID, true)
	case keyChanged:
		// 同一 memberID 公钥变化：TOFU 冲突，保留告警并置 conflict。
		if c.sec != nil {
			listed, _ := st.ListMembers(ch.PK)
			members := make([]security.SASMember, 0, len(listed))
			for _, m := range listed {
				if len(m.PubEd) != 32 || len(m.MemberID) != 16 {
					continue
				}
				members = append(members, security.SASMember{MemberID: mustHex(m.MemberID), Ed25519Pub: m.PubEd})
			}
			if len(members) > 0 {
				_, _ = c.sec.MarkConflict(channelID, ch.KeyID, members)
			}
		}
		c.bus.Emit(EventErrorToast, NewAppError(CodeMemberConflict, "成员公钥发生变化，可能存在中间人"))
		c.emitSASState(channelID)
	default:
		if prevSynced != selfSeen {
			c.emitSASState(channelID)
		}
	}
}

// onlinePeerCount 返回除自己以外的在线成员数。
func (c *Core) onlinePeerCount(channelID string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	selfID := c.selfID
	n := 0
	for id, status := range c.presence[channelID] {
		if id != selfID && status == MemberOnline {
			n++
		}
	}
	return n
}

// watchSession 监听 relayclient 会话关闭信号：会话意外断开后从缓存剔除、
// 关闭绑定该会话的文件管理器并通知前端成员离线，下一次发送会自动重连。
func (c *Core) watchSession(channelID string, sess Session) {
	waiter, ok := sess.(interface{ Closed() <-chan struct{} })
	if !ok {
		return
	}
	ch := waiter.Closed()
	if ch == nil {
		return
	}
	go func() {
		<-ch
		c.handleSessionClosed(channelID, sess)
	}()
}

func (c *Core) handleSessionClosed(channelID string, sess Session) {
	c.mu.Lock()
	current := c.sessions[channelID]
	stillCurrent := current == sess
	if stillCurrent {
		delete(c.sessions, channelID)
		delete(c.joined, channelID)
		delete(c.rosterSynced, channelID)
	}
	c.mu.Unlock()
	if stillCurrent {
		c.stopRosterPoller(channelID)
		_ = sess.Close()
		c.markChannelOffline(channelID)
		c.emitSASState(channelID)
		c.scheduleRedial(channelID)
	}
	// 文件管理器捕获了旧会话的 Transport：仅当它绑定的正是这个会话时丢弃重建。
	c.dropTransferManagerIfSession(channelID, sess)
}

// scheduleRedial 在会话非预期断开（如中继重启/网络抖动/限流）后以退避方式自动重连该信道，
// 不局限于当前活动网络；避免客户端永久停在离线态而看不到其他终端上线。
func (c *Core) scheduleRedial(channelID string) {
	c.mu.Lock()
	if c.closed || c.state != StateUnlocked || c.st == nil {
		c.mu.Unlock()
		return
	}
	st := c.st
	if _, err := st.GetChannel(channelID); err != nil {
		c.mu.Unlock()
		return
	}
	if c.redialing == nil {
		c.redialing = map[string]bool{}
	}
	if c.redialing[channelID] {
		c.mu.Unlock()
		return
	}
	c.redialing[channelID] = true
	prev := c.relay
	var state RelayState
	emitState := prev.ChannelID == channelID
	if emitState {
		c.relay = RelayState{
			State:       "backoff",
			Addr:        prev.Addr,
			Since:       c.opts.Now().UnixMilli(),
			Attempt:     prev.Attempt,
			NextRetryMs: 2000,
			NetworkID:   prev.NetworkID,
			NetworkName: prev.NetworkName,
			ChannelID:   channelID,
		}
		state = c.relay
	}
	c.mu.Unlock()
	if emitState {
		c.bus.Emit(EventRelayState, state)
	}
	go c.redialLoop(channelID)
}

func (c *Core) redialLoop(channelID string) {
	delay := 2 * time.Second
	defer func() {
		c.mu.Lock()
		delete(c.redialing, channelID)
		c.mu.Unlock()
	}()
	for {
		timer := time.NewTimer(delay)
		<-timer.C
		c.mu.Lock()
		if c.closed || c.state != StateUnlocked || c.st == nil {
			c.mu.Unlock()
			return
		}
		if _, ok := c.sessions[channelID]; ok {
			c.mu.Unlock()
			return
		}
		st := c.st
		c.mu.Unlock()
		if st == nil {
			return
		}
		if _, err := st.GetChannel(channelID); err != nil {
			return
		}
		if _, err := c.dialChannel(channelID); err == nil {
			return
		}
		if delay < 15*time.Second {
			delay *= 2
			if delay > 15*time.Second {
				delay = 15 * time.Second
			}
		}
	}
}

// EnsureChannelOnline 是发送前的硬门禁：没有其他在线成员时直接失败。
// 服务端无离线存储，继续发送只会得到 0 个投递副本，因此不再入 outbox。
func (c *Core) EnsureChannelOnline(channelID string) error {
	if c.onlinePeerCount(channelID) > 0 {
		return nil
	}
	return NewAppError(CodeNotRegistered, "信道内没有其他在线成员，消息不会被服务端存储")
}

// handleDeliveryAck 处理服务端 Ack：detail 中的成员 ID 为本条 Data 实际入队（在线）的接收方，
// 保存供消息 DTO 展示，并广播 message:receipt 事件给前端（前端据此提示未全部送达）。
func (c *Core) handleDeliveryAck(channelID string, msgID []byte, status uint32, detail string) {
	if len(msgID) != 16 {
		return
	}
	msgStr := uuidString(msgID)
	recipients := parseReceiptMembers(detail)
	c.mu.Lock()
	if c.receipts == nil {
		c.receipts = map[string]map[string][]string{}
	}
	if c.receipts[channelID] == nil {
		c.receipts[channelID] = map[string][]string{}
	}
	stored := make([]string, len(recipients))
	copy(stored, recipients)
	c.receipts[channelID][msgStr] = stored
	c.mu.Unlock()
	c.bus.Emit(EventMessageReceipt, map[string]any{
		"channelId":   channelID,
		"messageId":   msgStr,
		"deliveredTo": recipients,
		"status":      int(status),
	})
}

// parseReceiptMembers 解析 Ack.detail 中的逗号分隔成员 ID（16 hex），去重并保序。
func parseReceiptMembers(detail string) []string {
	if strings.TrimSpace(detail) == "" {
		return []string{}
	}
	seen := make(map[string]struct{})
	out := make([]string, 0, 4)
	for _, part := range strings.Split(detail, ",") {
		id := strings.ToLower(strings.TrimSpace(part))
		if len(id) != 16 {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		valid := true
		for i := 0; i < len(id); i++ {
			ch := id[i]
			if !((ch >= '0' && ch <= '9') || (ch >= 'a' && ch <= 'f')) {
				valid = false
				break
			}
		}
		if !valid {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out
}
