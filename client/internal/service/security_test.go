package service

import (
	"bytes"
	"encoding/hex"
	"errors"
	"strings"
	"testing"
	"time"

	"cryhub/client/internal/security"
	"cryhub/client/internal/store"
	"cryhub/shared/crypto"
	"cryhub/shared/wire"
)

func newTestIdentity(t *testing.T) *crypto.Identity {
	t.Helper()
	// 用随机 32B 作为 MasterKey 派生一套真实身份密钥（Ed25519 + X25519）。
	master, err := crypto.NewChannelKey()
	if err != nil {
		t.Fatal(err)
	}
	ident, err := crypto.DeriveIdentity(master)
	if err != nil {
		t.Fatal(err)
	}
	return ident
}

func (e *testEnv) store(t *testing.T) *store.Store {
	t.Helper()
	e.core.mu.Lock()
	defer e.core.mu.Unlock()
	if e.core.st == nil {
		t.Fatal("store not open")
	}
	return e.core.st
}

func (e *testEnv) selfID(t *testing.T) string {
	t.Helper()
	return e.core.selfMemberID()
}

// addMember 直接写入成员表（模拟 roster 已同步）。
func (e *testEnv) addMember(t *testing.T, channelID string, ident *crypto.Identity) string {
	t.Helper()
	st := e.store(t)
	ch, err := st.GetChannel(channelID)
	if err != nil {
		t.Fatalf("get channel: %v", err)
	}
	id := hex.EncodeToString(crypto.MemberID(ident.Ed25519Pub))
	if err := st.PutMember(ch.PK, store.Member{
		MemberID:  id,
		PubEd:     ident.Ed25519Pub,
		PubX:      ident.X25519Pub,
		FirstSeen: time.Now().Unix(),
	}); err != nil {
		t.Fatalf("put member: %v", err)
	}
	return id
}

// converge 模拟本会话期已握手并应用一份完整 roster 快照（含全体本地成员且在线）。
func (e *testEnv) converge(t *testing.T, channelID string) {
	t.Helper()
	st := e.store(t)
	ch, err := st.GetChannel(channelID)
	if err != nil {
		t.Fatalf("get channel: %v", err)
	}
	list, err := st.ListMembers(ch.PK)
	if err != nil {
		t.Fatalf("list members: %v", err)
	}
	roster := make([]RosterMember, 0, len(list))
	for _, m := range list {
		if len(m.PubEd) != 32 || len(m.MemberID) != 16 {
			continue
		}
		x := append([]byte(nil), m.PubX...)
		if len(x) != 32 {
			x = make([]byte, 32)
		}
		roster = append(roster, RosterMember{
			MemberID:   mustHex(m.MemberID),
			Ed25519Pub: append([]byte(nil), m.PubEd...),
			X25519Pub:  x,
			Status:     1,
		})
	}
	e.dialer.mu.Lock()
	e.dialer.roster = roster
	e.dialer.mu.Unlock()
	e.core.dropSession(channelID)
	if _, err := e.core.dialChannel(channelID); err != nil {
		t.Fatalf("converge dial: %v", err)
	}
}

func (e *testEnv) lastSession(t *testing.T) *fakeSession {
	t.Helper()
	e.dialer.mu.Lock()
	defer e.dialer.mu.Unlock()
	if len(e.dialer.sessions) == 0 {
		t.Fatal("no session dialed")
	}
	return e.dialer.sessions[len(e.dialer.sessions)-1]
}

func TestRotateKeyKeepsHistoryAndDistributesSealedUnicast(t *testing.T) {
	env := newTestEnv(t)
	env.createVault(t)
	channels := NewChannels(env.core)
	ch, err := channels.Create("轮换测试")
	if err != nil {
		t.Fatal(err)
	}
	oldKeyID := env.core.mustKeyID(ch.ID)
	bob := newTestIdentity(t)
	bobID := env.addMember(t, ch.ID, bob)
	mallory := newTestIdentity(t)

	dto, err := channels.RotateKey(ch.ID)
	if err != nil {
		t.Fatalf("rotate: %v", err)
	}
	newKeyID := env.core.mustKeyID(ch.ID)
	if newKeyID == oldKeyID {
		t.Fatal("rotate must change key id")
	}
	if dto.KeyID != formatKeyID(newKeyID) {
		t.Fatalf("dto keyId = %s, want %s", dto.KeyID, formatKeyID(newKeyID))
	}

	st := env.store(t)
	pk, _ := st.GetChannel(ch.ID)
	oldKey, err := st.GetChannelKey(pk.PK, oldKeyID)
	if err != nil {
		t.Fatalf("old key must be retained for history: %v", err)
	}
	ids, err := st.ChannelKeyIDs(pk.PK)
	if err != nil || len(ids) != 2 {
		t.Fatalf("key history = %v err=%v", ids, err)
	}
	if !env.hasEvent(EventKeyRotated) {
		t.Fatal("key:rotated event missing")
	}
	// 没有活动会话时轮换不阻塞 UI；下次建连自动补发 pending 轮换。
	if _, err := env.core.dialChannel(ch.ID); err != nil {
		t.Fatalf("dial after rotate: %v", err)
	}
	if _, err := st.GetMeta(metaRotatePending(ch.ID)); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("pending rotation should be cleared after delivery: %v", err)
	}

	sess := env.lastSession(t)
	waitFor(t, time.Second, func() bool {
		sess.mu.Lock()
		defer sess.mu.Unlock()
		return len(sess.sent) == 1
	}, "one unicast rotation frame")
	sess.mu.Lock()
	frame := sess.sent[0]
	sess.mu.Unlock()

	if frame.Kind != wire.KindRotate || frame.KeyID != oldKeyID {
		t.Fatalf("rotation frame = %+v", frame)
	}
	if !bytes.Equal(frame.TargetID, mustHex(bobID)) {
		t.Fatalf("target = %x, want bob", frame.TargetID)
	}
	// 外层用旧 key 加密；解出 SealedBox 后仅目标成员能解封。
	selfBytes := mustHex(env.selfID(t))
	h := crypto.DataHeader{
		ChannelID: ch.ID, SenderID: selfBytes, MsgID: frame.MsgID,
		KeyID: frame.KeyID, Kind: frame.Kind, TS: frame.TS, TargetID: frame.TargetID,
	}
	body, err := crypto.Open(crypto.MsgKey(oldKey, oldKeyID), frame.CT, crypto.DataAAD(h))
	if err != nil {
		t.Fatalf("open outer rotation frame: %v", err)
	}
	rot, err := security.OpenRotation(bob.X25519Priv, ch.ID, mustHex(bobID), body)
	if err != nil {
		t.Fatalf("bob open rotation: %v", err)
	}
	newKey, err := st.GetChannelKey(pk.PK, newKeyID)
	if err != nil {
		t.Fatal(err)
	}
	if rot.KeyID != newKeyID || !bytes.Equal(rot.Key, newKey) || rot.Reason != security.RotateManual {
		t.Fatalf("rotation payload = %+v", rot)
	}
	if _, err := security.OpenRotation(mallory.X25519Priv, ch.ID, crypto.MemberID(mallory.Ed25519Pub), body); err == nil {
		t.Fatal("non-recipient must not open rotation box")
	}

	// 历史消息（旧 key 加密）轮换后仍可解；新消息不能被旧 key 解。
	aad := []byte("history-aad")
	oldCT, _ := crypto.Seal(crypto.MsgKey(oldKey, oldKeyID), []byte("history"), aad)
	if pt, err := crypto.Open(crypto.MsgKey(oldKey, oldKeyID), oldCT, aad); err != nil || string(pt) != "history" {
		t.Fatalf("history decrypt after rotation: %v %q", err, pt)
	}
	newCT, _ := crypto.Seal(crypto.MsgKey(newKey, newKeyID), []byte("after"), aad)
	if _, err := crypto.Open(crypto.MsgKey(oldKey, oldKeyID), newCT, aad); err == nil {
		t.Fatal("old key must not decrypt post-rotation ciphertext")
	}
}

func TestRemoveMemberForcesRotationAndRemovedMemberCannotDecrypt(t *testing.T) {
	env := newTestEnv(t)
	env.createVault(t)
	channels := NewChannels(env.core)
	ch, err := channels.Create("移除测试")
	if err != nil {
		t.Fatal(err)
	}
	oldKeyID := env.core.mustKeyID(ch.ID)
	bob := newTestIdentity(t)
	bobID := env.addMember(t, ch.ID, bob)
	carol := newTestIdentity(t)
	carolID := env.addMember(t, ch.ID, carol)

	var rotatedReason int = -1
	unsub := env.bus.Subscribe(EventKeyRotated, func(payload any) {
		if m, ok := payload.(map[string]any); ok {
			if r, ok := m["reason"].(int); ok {
				rotatedReason = r
			}
		}
	})
	defer unsub()

	dto, err := channels.RemoveMember(ch.ID, bobID)
	if err != nil {
		t.Fatalf("remove member: %v", err)
	}
	newKeyID := env.core.mustKeyID(ch.ID)
	if newKeyID == oldKeyID || dto.KeyID != formatKeyID(newKeyID) {
		t.Fatalf("removal must rotate key: old=%08x new=%08x dto=%s", oldKeyID, newKeyID, dto.KeyID)
	}
	if rotatedReason != int(security.RotateMemberRemoved) {
		t.Fatalf("rotation reason = %d, want member-removed", rotatedReason)
	}

	st := env.store(t)
	pk, _ := st.GetChannel(ch.ID)
	if _, err := st.GetMember(pk.PK, bobID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("removed member still present: %v", err)
	}
	members, err := channels.Members(ch.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range members {
		if m.ID == bobID {
			t.Fatal("removed member still listed")
		}
	}
	if len(members) != 2 {
		t.Fatalf("members = %+v", members)
	}
	// 模拟下一次建连（无活动会话时轮换不阻塞 UI，pending 在此补发）。
	if _, err := env.core.dialChannel(ch.ID); err != nil {
		t.Fatalf("dial after remove: %v", err)
	}

	sess := env.lastSession(t)
	waitFor(t, time.Second, func() bool {
		sess.mu.Lock()
		defer sess.mu.Unlock()
		return len(sess.sent) >= 1
	}, "rotation frame")
	sess.mu.Lock()
	frame := sess.sent[len(sess.sent)-1]
	sess.mu.Unlock()
	if !bytes.Equal(frame.TargetID, mustHex(carolID)) {
		t.Fatalf("rotation target = %x, want carol", frame.TargetID)
	}
	if bytes.Equal(frame.TargetID, mustHex(bobID)) {
		t.Fatal("removed member must not receive rotation")
	}

	oldKey, err := st.GetChannelKey(pk.PK, oldKeyID)
	if err != nil {
		t.Fatalf("old key history lost: %v", err)
	}
	selfBytes := mustHex(env.selfID(t))
	h := crypto.DataHeader{
		ChannelID: ch.ID, SenderID: selfBytes, MsgID: frame.MsgID,
		KeyID: frame.KeyID, Kind: frame.Kind, TS: frame.TS, TargetID: frame.TargetID,
	}
	body, err := crypto.Open(crypto.MsgKey(oldKey, oldKeyID), frame.CT, crypto.DataAAD(h))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := security.OpenRotation(bob.X25519Priv, ch.ID, mustHex(bobID), body); err == nil {
		t.Fatal("removed member must not open sealed rotation")
	}
	if _, err := security.OpenRotation(carol.X25519Priv, ch.ID, mustHex(carolID), body); err != nil {
		t.Fatalf("remaining member should open rotation: %v", err)
	}

	// 被移除成员只知道旧 key：无法解密移除后新 key 加密的内容。
	newKey, _ := st.GetChannelKey(pk.PK, newKeyID)
	aad := crypto.DataAAD(crypto.DataHeader{ChannelID: ch.ID, KeyID: newKeyID, Kind: wire.KindText})
	postCT, _ := crypto.Seal(crypto.MsgKey(newKey, newKeyID), []byte("post-removal"), aad)
	if _, err := crypto.Open(crypto.MsgKey(oldKey, oldKeyID), postCT, aad); err == nil {
		t.Fatal("removed member's old key must not decrypt post-removal ciphertext")
	}

	// 权限与参数校验。
	if _, err := channels.RemoveMember(ch.ID, env.selfID(t)); err == nil {
		t.Fatal("removing self must fail")
	}
	if _, err := channels.RemoveMember(ch.ID, "0011223344556677"); err == nil {
		t.Fatal("unknown member must fail")
	}
}

func TestRemoveMemberRequiresOwner(t *testing.T) {
	key, _ := crypto.NewChannelKey()
	inv := crypto.Invite{RelayAddr: "127.0.0.1:1", ChannelID: crypto.ChannelID(key), ChannelKey: key}
	link, err := crypto.EncodeInviteLink(inv)
	if err != nil {
		t.Fatal(err)
	}
	env := newTestEnv(t)
	env.createVault(t)
	channels := NewChannels(env.core)
	ch, err := channels.ImportInvite(link)
	if err != nil {
		t.Fatal(err)
	}
	bob := newTestIdentity(t)
	bobID := env.addMember(t, ch.ID, bob)
	_, err = channels.RemoveMember(ch.ID, bobID)
	if err == nil {
		t.Fatal("non-owner must not remove members")
	}
	if appErr := AsAppError(err); appErr == nil || appErr.Message != "仅信道创建者可移除成员" {
		t.Fatalf("err = %v", err)
	}
}

func TestSASConsistentMismatchAlertAndRosterInvalidation(t *testing.T) {
	env := newTestEnv(t)
	env.createVault(t)
	channels := NewChannels(env.core)
	ch, err := channels.Create("SAS 测试")
	if err != nil {
		t.Fatal(err)
	}
	bob := newTestIdentity(t)
	bobID := env.addMember(t, ch.ID, bob)

	// 未握手/未应用 roster 前：state=waiting，code 为空，核对被拒绝。
	waiting, err := channels.SAS(ch.ID)
	if err != nil {
		t.Fatalf("sas waiting: %v", err)
	}
	if waiting.State != string(security.SASWaiting) || waiting.Code != "" || waiting.Ready || waiting.VerifiedAt != nil {
		t.Fatalf("initial sas should be waiting: %+v", waiting)
	}
	if _, err := channels.VerifySAS(ch.ID, "1234-5678-9012-3456-7890-1234"); err == nil || AsAppError(err).Code != CodeSASNotReady {
		t.Fatalf("verify before converged err = %v", err)
	}

	env.converge(t, ch.ID)
	first, err := channels.SAS(ch.ID)
	if err != nil {
		t.Fatalf("sas: %v", err)
	}
	if first.State != string(security.SASUnverified) || first.MemberCount != 2 || strings.Count(first.Code, "-") != 5 || !first.Ready {
		t.Fatalf("initial sas = %+v", first)
	}
	again, _ := channels.SAS(ch.ID)
	if again.Code != first.Code {
		t.Fatal("SAS must be stable for unchanged roster")
	}
	// 允许用户按 4 位分组输入（空格/连字符均可）。
	spaced := strings.ReplaceAll(first.Code, "-", " ")
	verified, err := channels.VerifySAS(ch.ID, spaced)
	if err != nil {
		t.Fatalf("verify sas: %v", err)
	}
	if verified.State != string(security.SASVerified) || verified.VerifiedAt == nil {
		t.Fatalf("verified sas = %+v", verified)
	}
	members, _ := channels.Members(ch.ID)
	if m := findMember(members, bobID); m == nil || m.Trust != TrustVerified || m.KeyChanged {
		t.Fatalf("bob trust after verify = %+v", m)
	}

	// 成员变化 → 旧核对失效，SAS 变化。
	carol := newTestIdentity(t)
	env.addMember(t, ch.ID, carol)
	changed, err := channels.SAS(ch.ID)
	if err != nil {
		t.Fatal(err)
	}
	if changed.State != string(security.SASUnverified) || changed.Code == first.Code {
		t.Fatalf("roster change should invalidate SAS: %+v", changed)
	}

	// 错误 SAS → conflict + 告警 + 成员信任降级。
	wrong := "0000-0000-0000-0000-0000-0000"
	if wrong == changed.Code {
		wrong = "1111-1111-1111-1111-1111-1111"
	}
	conflict, err := channels.VerifySAS(ch.ID, wrong)
	if err != nil {
		t.Fatalf("verify wrong: %v", err)
	}
	if conflict.State != string(security.SASConflict) || conflict.VerifiedAt != nil {
		t.Fatalf("conflict sas = %+v", conflict)
	}
	if !env.hasEvent(EventErrorToast) || !env.hasEvent(EventSASState) {
		t.Fatalf("events = %v", env.eventNames())
	}
	members, _ = channels.Members(ch.ID)
	for _, m := range members {
		if m.IsSelf {
			continue
		}
		if m.Trust != TrustConflict || !m.KeyChanged {
			t.Fatalf("member after conflict = %+v", m)
		}
	}

	// 重新核对正确值可恢复 verified。
	recovered, err := channels.VerifySAS(ch.ID, changed.Code)
	if err != nil || recovered.State != string(security.SASVerified) {
		t.Fatalf("recover sas = %+v err=%v", recovered, err)
	}
	members, _ = channels.Members(ch.ID)
	if m := findMember(members, bobID); m == nil || m.Trust != TrustVerified || m.KeyChanged {
		t.Fatalf("bob trust after re-verify = %+v", m)
	}

	if _, err := channels.VerifySAS(ch.ID, "12-34"); err == nil {
		t.Fatal("invalid sas input must fail")
	}
}

func TestInboundRotationOwnerCheckEpochAndApply(t *testing.T) {
	env := newTestEnv(t)
	env.createVault(t)
	channels := NewChannels(env.core)
	ch, err := channels.Create("入站轮换")
	if err != nil {
		t.Fatal(err)
	}
	oldKeyID := env.core.mustKeyID(ch.ID)
	bob := newTestIdentity(t)
	bobID := env.addMember(t, ch.ID, bob)
	selfID := env.selfID(t)

	rot := newTestRotation(t, security.RotateMemberJoined, env.core.opts.Now().UnixMilli()+1000)
	box := sealRotationToSelf(t, env, ch.ID, rot)

	// Owner 信道：非 Owner 发来的 ROTATE 一律拒绝。
	env.core.handleRotation(ch.ID, bobID, oldKeyID, box)
	if env.core.mustKeyID(ch.ID) != oldKeyID {
		t.Fatal("forged rotation must not change key")
	}
	if !env.hasEvent(EventErrorToast) {
		t.Fatal("forged rotation should raise conflict alert")
	}

	// 合法 Owner 轮换：新钥入库、旧钥保留、epoch 持久化。
	env.core.handleRotation(ch.ID, selfID, oldKeyID, box)
	if got := env.core.mustKeyID(ch.ID); got != rot.KeyID {
		t.Fatalf("key id = %08x, want %08x", got, rot.KeyID)
	}
	st := env.store(t)
	pk, _ := st.GetChannel(ch.ID)
	if _, err := st.GetChannelKey(pk.PK, oldKeyID); err != nil {
		t.Fatal("old key must be kept after inbound rotation")
	}
	epoch, err := channelEpoch(st, ch.ID)
	if err != nil || epoch != rot.EffectiveFrom {
		t.Fatalf("epoch = %d err=%v", epoch, err)
	}
	// 重复帧幂等。
	env.core.handleRotation(ch.ID, selfID, oldKeyID, box)
	if got := env.core.mustKeyID(ch.ID); got != rot.KeyID {
		t.Fatal("duplicate rotation should be idempotent")
	}

	// 回滚帧（更小 epoch）必须被拒绝并告警。
	rollback := newTestRotation(t, security.RotateCompromised, rot.EffectiveFrom-1000)
	rollbackBox := sealRotationToSelf(t, env, ch.ID, rollback)
	before := env.core.mustKeyID(ch.ID)
	env.core.handleRotation(ch.ID, selfID, oldKeyID, rollbackBox)
	if got := env.core.mustKeyID(ch.ID); got != before {
		t.Fatal("rollback rotation must be rejected")
	}
}

func TestSASConsistentAcrossTwoClients(t *testing.T) {
	envA := newTestEnv(t)
	envA.createVault(t)
	chA, err := NewChannels(envA.core).Create("双端 SAS")
	if err != nil {
		t.Fatal(err)
	}
	envB := newTestEnv(t)
	envB.createVault(t)
	alice := envA.core.mustIdentity(t)
	bob := envB.core.mustIdentity(t)

	// B 通过邀请加入同一信道（同一 channelKey / keyID）。
	stA := envA.store(t)
	pk, _ := stA.GetChannel(chA.ID)
	key, err := stA.GetChannelKey(pk.PK, pk.KeyID)
	if err != nil {
		t.Fatal(err)
	}
	inv := crypto.Invite{RelayAddr: "127.0.0.1:1", ChannelID: chA.ID, ChannelKey: key}
	link, err := crypto.EncodeInviteLink(inv)
	if err != nil {
		t.Fatal(err)
	}
	chB, err := NewChannels(envB.core).ImportInvite(link)
	if err != nil {
		t.Fatalf("import: %v", err)
	}

	// 两端 roster 一致：A=[alice,bob]，B=[bob,alice]。
	envA.addMember(t, chA.ID, bob)
	envB.addMember(t, chB.ID, alice)
	envA.converge(t, chA.ID)
	envB.converge(t, chB.ID)

	sasA, err := NewChannels(envA.core).SAS(chA.ID)
	if err != nil {
		t.Fatal(err)
	}
	sasB, err := NewChannels(envB.core).SAS(chB.ID)
	if err != nil {
		t.Fatal(err)
	}
	if sasA.Code != sasB.Code || sasA.MemberCount != 2 || sasB.MemberCount != 2 {
		t.Fatalf("SAS mismatch across clients: A=%+v B=%+v", sasA, sasB)
	}

	// B 用 A 带外朗读的 SAS 核对成功；A 保持未核对（各自独立状态）。
	verified, err := NewChannels(envB.core).VerifySAS(chB.ID, sasA.Code)
	if err != nil || verified.State != string(security.SASVerified) {
		t.Fatalf("B verify: %+v err=%v", verified, err)
	}
	stillA, _ := NewChannels(envA.core).SAS(chA.ID)
	if stillA.State != string(security.SASUnverified) {
		t.Fatalf("A local state should stay unverified: %+v", stillA)
	}

	// 任一端成员变化后两端 SAS 必然不同（需要重新核对）。
	envB.addMember(t, chB.ID, newTestIdentity(t))
	afterA, _ := NewChannels(envA.core).SAS(chA.ID)
	afterB, _ := NewChannels(envB.core).SAS(chB.ID)
	if afterA.Code == afterB.Code || afterB.Code == sasB.Code {
		t.Fatalf("roster change should diverge SAS: A=%s B=%s", afterA.Code, afterB.Code)
	}
}

func (c *Core) mustIdentity(t *testing.T) *crypto.Identity {
	t.Helper()
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.vault.Identity
}

func sealRotationToSelf(t *testing.T, env *testEnv, channelID string, rot security.Rotation) []byte {
	t.Helper()
	env.core.mu.Lock()
	ident := env.core.vault.Identity
	selfID := env.core.selfID
	env.core.mu.Unlock()
	box, err := security.SealRotation(security.MemberKey{
		MemberID:  mustHex(selfID),
		X25519Pub: ident.X25519Pub,
	}, channelID, rot)
	if err != nil {
		t.Fatalf("seal rotation: %v", err)
	}
	return box
}

func newTestRotation(t *testing.T, reason security.RotationReason, epoch int64) security.Rotation {
	t.Helper()
	key, err := crypto.NewChannelKey()
	if err != nil {
		t.Fatal(err)
	}
	return security.Rotation{KeyID: crypto.KeyID(key), Key: key, EffectiveFrom: epoch, Reason: reason}
}

func findMember(members []Member, id string) *Member {
	for i := range members {
		if members[i].ID == id {
			return &members[i]
		}
	}
	return nil
}
