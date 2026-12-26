package service

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"cryhub/client/internal/security"
	"cryhub/client/internal/store"
	"cryhub/shared/crypto"
	"cryhub/shared/ids"
	"cryhub/shared/wire"
)

// meta 键（只存非秘密值：epoch、pending 标记、owner memberID）。
const (
	metaOwnerPrefix         = "owner:"
	metaOwnerFPPrefix       = "owner_fp:"
	metaRotateEpochPrefix   = "rotate_epoch:"
	metaRotatePendingPrefix = "rotate_pending:"
	// metaJoinKey 保存首建信道的原始 keyID（中继上的 verifier_seed 不随轮换变化）。
	metaJoinKeyPrefix = "join_key:"
)

// pendingRotation 是尚未分发给全部成员的轮换记录。
// 只含版本号与 epoch，不含密钥；密钥从 channel_keys（加密列）读取。
type pendingRotation struct {
	FromKeyID uint32 `json:"fromKeyId"`
	ToKeyID   uint32 `json:"toKeyId"`
	Epoch     int64  `json:"epoch"`
	Reason    int    `json:"reason"`
}

func metaOwner(channelID string) string         { return metaOwnerPrefix + channelID }
func metaOwnerFP(channelID string) string       { return metaOwnerFPPrefix + channelID }
func metaRotateEpoch(channelID string) string   { return metaRotateEpochPrefix + channelID }
func metaRotatePending(channelID string) string { return metaRotatePendingPrefix + channelID }
func metaJoinKey(channelID string) string       { return metaJoinKeyPrefix + channelID }

// rotateChannelKey 是手动/强制轮换的唯一实现：
//   - 新密钥落 channel_keys（旧版本保留，只标 retired，历史消息仍可解）；
//   - epoch 单调递增并持久化，用于接收端防回滚；
//   - 为除自己外的每个成员生成 SealedBox，定向单播（被移除成员不在名单内）。
//
// 返回最新 Channel DTO 与成功分发的成员数。分发失败不阻塞本地轮换，
// pending 标记保留，下次建连时自动重试。
func (c *Core) rotateChannelKey(channelID string, reason security.RotationReason) (Channel, int, error) {
	if !reason.Valid() {
		return Channel{}, 0, NewAppError(CodeInternal, "未知的密钥轮换原因")
	}
	c.mu.Lock()
	if c.state != StateUnlocked || c.st == nil || c.vault == nil {
		c.mu.Unlock()
		return Channel{}, 0, NewAppError(CodeInternal, "保险库已锁定")
	}
	st := c.st
	c.mu.Unlock()

	ch, err := st.GetChannel(channelID)
	if err != nil {
		return Channel{}, 0, errorf("信道不存在")
	}
	oldKeyID := ch.KeyID
	if _, err := st.GetChannelKey(ch.PK, oldKeyID); err != nil {
		return Channel{}, 0, NewAppError(CodeChannelLocked, "信道密钥缺失，需重新加入")
	}
	// 若上一次轮换尚未分发完，沿用最早的 fromKey：离线成员只需持有更早的密钥
	// 就能解开本次单播（历史密钥不删除）。
	fromKeyID := oldKeyID
	if raw, err := st.GetMeta(metaRotatePending(channelID)); err == nil {
		var prev pendingRotation
		if json.Unmarshal(raw, &prev) == nil && prev.FromKeyID != 0 && prev.FromKeyID != oldKeyID {
			if _, err := st.GetChannelKey(ch.PK, prev.FromKeyID); err == nil {
				fromKeyID = prev.FromKeyID
			}
		}
	}

	newKey, newKeyID, err := newUnusedChannelKey(st, ch.PK)
	if err != nil {
		return Channel{}, 0, WrapError(err)
	}
	epoch := c.opts.Now().UnixMilli()
	if last, err := channelEpoch(st, channelID); err == nil && epoch <= last {
		epoch = last + 1
	}
	rot := security.Rotation{KeyID: newKeyID, Key: newKey, EffectiveFrom: epoch, Reason: reason}
	if err := rot.Validate(); err != nil {
		return Channel{}, 0, WrapError(err)
	}

	if err := st.PutChannelKey(ch.PK, newKeyID, newKey); err != nil {
		return Channel{}, 0, WrapError(err)
	}
	// 旧密钥保留（历史消息解密），仅标记 retired。
	_ = st.RetireChannelKey(ch.PK, oldKeyID, c.opts.Now().Unix())
	ch.KeyID = newKeyID
	if _, err := st.PutChannel(*ch); err != nil {
		return Channel{}, 0, WrapError(err)
	}
	_ = st.PutMeta(metaRotateEpoch(channelID), []byte(fmt.Sprintf("%d", epoch)))
	pending, _ := json.Marshal(pendingRotation{FromKeyID: fromKeyID, ToKeyID: newKeyID, Epoch: epoch, Reason: int(reason)})
	_ = st.PutMeta(metaRotatePending(channelID), pending)

	// 旧会话绑定旧密钥。先用它把新钥单播给剩余成员（外层用旧 key），再关闭；
	// 后续建连使用新密钥。无活动会话时保留 pending，下次建连自动补发。
	c.mu.Lock()
	sess := c.sessions[channelID]
	delete(c.sessions, channelID)
	delete(c.joined, channelID)
	delete(c.rosterSynced, channelID)
	c.mu.Unlock()
	// 密钥版本变化：旧 SAS 核对记录失效并 emit 新状态。
	c.invalidateSAS(channelID, false)
	delivered := 0
	if sess != nil {
		if n, err := c.distributePendingRotation(channelID, sess); err == nil {
			delivered = n
		}
		// 先让旧会话把 ROTATE 帧刷出再关闭，避免立即断连丢失轮换帧。
		go func(s Session) {
			time.Sleep(200 * time.Millisecond)
			_ = s.Close()
		}(sess)
	}
	c.dropTransferManager(channelID)
	if sess != nil {
		c.redialAfterRotation(channelID)
	}

	c.bus.Emit(EventKeyRotated, map[string]any{
		"channelId": channelID,
		"keyId":     fmt.Sprintf("%08x", newKeyID),
		"epoch":     epoch,
		"reason":    int(reason),
	})
	dto := c.channelDTO(st, *ch)
	c.bus.Emit(EventChannelUpdate, dto)
	return dto, delivered, nil
}

func newUnusedChannelKey(st *store.Store, channelPK int64) ([]byte, uint32, error) {
	for i := 0; i < 8; i++ {
		key, err := crypto.NewChannelKey()
		if err != nil {
			return nil, 0, err
		}
		id := crypto.KeyID(key)
		if _, err := st.GetChannelKey(channelPK, id); err != nil {
			return key, id, nil
		}
	}
	return nil, 0, errors.New("service: unable to allocate unique key id")
}

// distributePendingRotation 把当前轮换逐成员单播给剩余成员。
// 外层用旧信道密钥 AEAD 加密，内层是该成员专属的 SealedBox；
// 因此中继看不到新钥，被移除成员即使在线也拿不到可解封的 box。
func (c *Core) distributePendingRotation(channelID string, sess Session) (int, error) {
	targeted, ok := sess.(TargetedSession)
	if !ok {
		return 0, errors.New("service: session does not support targeted rotation")
	}
	c.mu.Lock()
	if c.state != StateUnlocked || c.st == nil {
		c.mu.Unlock()
		return 0, nil
	}
	st := c.st
	selfID := c.selfID
	c.mu.Unlock()

	raw, err := st.GetMeta(metaRotatePending(channelID))
	if errors.Is(err, store.ErrNotFound) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	var p pendingRotation
	if err := json.Unmarshal(raw, &p); err != nil {
		_ = st.DeleteMeta(metaRotatePending(channelID))
		return 0, err
	}
	ch, err := st.GetChannel(channelID)
	if err != nil {
		return 0, err
	}
	if ch.KeyID != p.ToKeyID {
		// 已有更新的轮换，旧 pending 作废（新轮换会重新分发）。
		_ = st.DeleteMeta(metaRotatePending(channelID))
		return 0, nil
	}
	fromKey, err := st.GetChannelKey(ch.PK, p.FromKeyID)
	if err != nil {
		_ = st.DeleteMeta(metaRotatePending(channelID))
		return 0, errors.New("service: previous channel key missing")
	}
	toKey, err := st.GetChannelKey(ch.PK, p.ToKeyID)
	if err != nil {
		_ = st.DeleteMeta(metaRotatePending(channelID))
		return 0, err
	}
	rot := security.Rotation{KeyID: p.ToKeyID, Key: toKey, EffectiveFrom: p.Epoch, Reason: security.RotationReason(p.Reason)}
	if err := rot.Validate(); err != nil {
		_ = st.DeleteMeta(metaRotatePending(channelID))
		return 0, err
	}

	listed, err := st.ListMembers(ch.PK)
	if err != nil {
		return 0, err
	}
	var targets []security.MemberKey
	for _, m := range listed {
		if m.MemberID == selfID || len(m.PubX) != 32 {
			continue
		}
		targets = append(targets, security.MemberKey{MemberID: mustHex(m.MemberID), X25519Pub: m.PubX})
	}
	if len(targets) == 0 {
		_ = st.DeleteMeta(metaRotatePending(channelID))
		return 0, nil
	}
	boxes, err := security.SealRotationForMembers(targets, channelID, rot)
	if err != nil {
		return 0, err
	}

	selfBytes := mustHex(selfID)
	sent, failed := 0, 0
	for _, target := range targets {
		id := hex.EncodeToString(target.MemberID)
		box := boxes[id]
		if box == nil {
			failed++
			continue
		}
		msgID, err := ids.UUIDv7()
		if err != nil {
			failed++
			continue
		}
		ts := c.opts.Now().UnixMilli()
		h := crypto.DataHeader{
			ChannelID: channelID,
			SenderID:  selfBytes,
			MsgID:     msgID[:],
			KeyID:     p.FromKeyID,
			Kind:      wire.KindRotate,
			TS:        ts,
			TargetID:  target.MemberID,
		}
		outer, err := crypto.Seal(crypto.MsgKey(fromKey, p.FromKeyID), box, crypto.DataAAD(h))
		if err != nil {
			failed++
			continue
		}
		if err := targeted.SendSealedTo(target.MemberID, msgID[:], p.FromKeyID, wire.KindRotate, ts, outer); err != nil {
			failed++
			continue
		}
		sent++
	}
	if failed == 0 {
		_ = st.DeleteMeta(metaRotatePending(channelID))
		return sent, nil
	}
	return sent, fmt.Errorf("service: rotation delivered to %d/%d members", sent, len(targets))
}

func channelEpoch(st *store.Store, channelID string) (int64, error) {
	raw, err := st.GetMeta(metaRotateEpoch(channelID))
	if err != nil {
		return 0, err
	}
	var epoch int64
	if _, err := fmt.Sscanf(string(raw), "%d", &epoch); err != nil {
		return 0, err
	}
	return epoch, nil
}

// handleRotation 处理入站 ROTATE（body 已由 relayclient 用旧 key 解出 SealedBox 外层）。
func (c *Core) handleRotation(channelID, senderID string, outerKeyID uint32, body []byte) {
	c.mu.Lock()
	if c.state != StateUnlocked || c.st == nil || c.vault == nil {
		c.mu.Unlock()
		return
	}
	st := c.st
	identity := c.vault.Identity
	selfID := c.selfID
	c.mu.Unlock()

	ch, err := st.GetChannel(channelID)
	if err != nil {
		return
	}
	// 只接受 Owner 发起的轮换（docs/02 §7.2）。
	if !c.rotationSenderAllowed(st, ch, senderID, selfID) {
		c.reportRotationConflict(channelID, "收到非创建者的密钥轮换，已忽略")
		return
	}

	rot, err := security.OpenRotation(identity.X25519Priv, channelID, mustHex(selfID), body)
	if err != nil {
		c.reportRotationConflict(channelID, "密钥轮换解封失败，可能不是发给本机")
		return
	}
	oldKeyID := ch.KeyID
	_, existingErr := st.GetChannelKey(ch.PK, rot.KeyID)
	last, _ := channelEpoch(st, channelID)
	if rot.EffectiveFrom < last {
		c.reportRotationConflict(channelID, "检测到旧版本密钥轮换，已忽略")
		return
	}
	if rot.EffectiveFrom == last {
		if existingErr == nil {
			return // 幂等重复帧
		}
		c.reportRotationConflict(channelID, "密钥轮换 epoch 冲突，已忽略")
		return
	}
	// epoch 更新：keyID 不允许复用，也不允许轮换到当前版本。
	if existingErr == nil {
		c.reportRotationConflict(channelID, "密钥轮换 keyID 冲突，已忽略")
		return
	}
	if rot.KeyID == oldKeyID {
		c.reportRotationConflict(channelID, "密钥轮换版本冲突，已忽略")
		return
	}
	if err := st.PutChannelKey(ch.PK, rot.KeyID, rot.Key); err != nil {
		return
	}
	_ = st.RetireChannelKey(ch.PK, oldKeyID, c.opts.Now().Unix())
	ch.KeyID = rot.KeyID
	if _, err := st.PutChannel(*ch); err != nil {
		return
	}
	_ = st.PutMeta(metaRotateEpoch(channelID), []byte(fmt.Sprintf("%d", rot.EffectiveFrom)))
	_ = st.DeleteMeta(metaRotatePending(channelID))

	// 关闭旧密钥会话，后续按需用新密钥重连。
	c.mu.Lock()
	sess := c.sessions[channelID]
	delete(c.sessions, channelID)
	delete(c.joined, channelID)
	delete(c.rosterSynced, channelID)
	c.mu.Unlock()
	c.invalidateSAS(channelID, false)
	if sess != nil {
		go func(s Session) {
			time.Sleep(200 * time.Millisecond)
			_ = s.Close()
		}(sess)
	}
	c.dropTransferManager(channelID)
	if sess != nil {
		c.redialAfterRotation(channelID)
	}

	c.bus.Emit(EventKeyRotated, map[string]any{
		"channelId": channelID,
		"keyId":     fmt.Sprintf("%08x", rot.KeyID),
		"epoch":     rot.EffectiveFrom,
		"reason":    int(rot.Reason),
	})
	dto := c.channelDTO(st, *ch)
	c.bus.Emit(EventChannelUpdate, dto)
	_ = outerKeyID
}

// redialAfterRotation 在轮换后异步用新钥重建会话，保证双方旋转后仍能继续接收消息。
func (c *Core) redialAfterRotation(channelID string) {
	go func() {
		c.mu.Lock()
		unlocked := c.state == StateUnlocked
		c.mu.Unlock()
		if !unlocked {
			return
		}
		_, _ = c.dialChannel(channelID)
	}()
}

func (c *Core) reportRotationConflict(channelID, message string) {
	c.bus.Emit(EventErrorToast, NewAppError(CodeMemberConflict, message))
}

// rotationSenderAllowed 判断 ROTATE 发送者是否为信道 Owner：
//   - 本地是创建者（role=owner）：只有自己；
//   - 已记录 owner memberID：严格匹配；
//   - 仅有邀请里的 Owner 指纹且该成员已在 roster：按指纹锁定；
//   - 都未知（旧数据/邀请未带指纹）：至少要求发送者是已知成员。
func (c *Core) rotationSenderAllowed(st *store.Store, ch *store.Channel, senderID, selfID string) bool {
	if ch.Role == 1 {
		return senderID == selfID
	}
	if owner, err := st.GetMeta(metaOwner(ch.ID)); err == nil && len(owner) > 0 {
		return string(owner) == senderID
	}
	if fp, err := st.GetMeta(metaOwnerFP(ch.ID)); err == nil && len(fp) > 0 {
		if listed, err := st.ListMembers(ch.PK); err == nil {
			for _, m := range listed {
				if fingerprint(m.PubEd) == string(fp) {
					return m.MemberID == senderID
				}
			}
		}
	}
	_, err := st.GetMember(ch.PK, senderID)
	return err == nil
}

// storeOwner 记录信道创建者 memberID（公开信息，用于接收端校验轮换来源）。
func storeOwner(st *store.Store, channelID, ownerMemberID string) {
	_ = st.PutMeta(metaOwner(channelID), []byte(ownerMemberID))
}
