package service

import (
	"testing"
	"time"

	"cryhub/client/internal/security"
	"cryhub/shared/crypto"
)

// 独立新建的两个信道即便成员集合相同，SAS 也必然不同（channelID/keyID 绑定）。
func TestSASIndependentChannelsDifferAndWaitingPending(t *testing.T) {
	env := newTestEnv(t)
	env.createVault(t)
	channels := NewChannels(env.core)
	ch1, err := channels.Create("信道一")
	if err != nil {
		t.Fatal(err)
	}
	ch2, err := channels.Create("信道二")
	if err != nil {
		t.Fatal(err)
	}
	if ch1.ID == ch2.ID {
		t.Fatal("independently created channels must have different channelId")
	}
	bob := newTestIdentity(t)
	bobID := env.addMember(t, ch1.ID, bob)
	env.addMember(t, ch2.ID, bob)
	env.converge(t, ch1.ID)
	env.converge(t, ch2.ID)

	s1, err := channels.SAS(ch1.ID)
	if err != nil {
		t.Fatal(err)
	}
	s2, err := channels.SAS(ch2.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !s1.Ready || !s2.Ready || s1.State != string(security.SASUnverified) || s2.State != string(security.SASUnverified) {
		t.Fatalf("sas states: ch1=%+v ch2=%+v", s1, s2)
	}
	if s1.Code == "" || s1.Code == s2.Code {
		t.Fatalf("SAS must differ across channels: ch1=%s ch2=%s", s1.Code, s2.Code)
	}
	if s1.ChannelID != ch1.ID || s1.MemberCount != 2 || s1.PendingMembers != 0 {
		t.Fatalf("sas dto fields: %+v", s1)
	}
	// B 在独立信道上用 A 的 SAS 核对 → conflict（不是 verified）。
	if _, err := channels.VerifySAS(ch2.ID, s1.Code); err != nil {
		t.Fatal(err)
	}
	conflict, _ := channels.SAS(ch2.ID)
	if conflict.State != string(security.SASConflict) {
		t.Fatalf("cross-channel SAS should conflict: %+v", conflict)
	}

	// 在线成员缺公钥 → pendingMembers>0，SAS 回到 waiting 且 code 为空。
	env.core.mu.Lock()
	env.core.presence[ch1.ID]["0011223344556677"] = MemberOnline
	env.core.mu.Unlock()
	waiting, err := channels.SAS(ch1.ID)
	if err != nil {
		t.Fatal(err)
	}
	if waiting.State != string(security.SASWaiting) || waiting.Code != "" || waiting.Ready || waiting.PendingMembers != 1 {
		t.Fatalf("pending member should block SAS: %+v", waiting)
	}
	if _, err := channels.VerifySAS(ch1.ID, s1.Code); err == nil || AsAppError(err).Code != CodeSASNotReady {
		t.Fatalf("verify while waiting err = %v", err)
	}
	_ = bobID
}

// 通过 roster 新增成员 → 旧核对失效、trust 回退、SAS 变化；
// 同一 memberID 公钥变化 → conflict + 告警；kept key/成员不变时状态稳定。
func TestSASInvalidatedOnRosterMemberAddAndKeyChange(t *testing.T) {
	env := newTestEnv(t)
	env.createVault(t)
	channels := NewChannels(env.core)
	ch, err := channels.Create("roster 失效测试")
	if err != nil {
		t.Fatal(err)
	}
	bob := newTestIdentity(t)
	bobID := env.addMember(t, ch.ID, bob)
	env.converge(t, ch.ID)
	first, err := channels.SAS(ch.ID)
	if err != nil || !first.Ready {
		t.Fatalf("initial sas: %v %+v", err, first)
	}
	if _, err := channels.VerifySAS(ch.ID, first.Code); err != nil {
		t.Fatal(err)
	}
	members, _ := channels.Members(ch.ID)
	if m := findMember(members, bobID); m == nil || m.Trust != TrustVerified {
		t.Fatalf("bob trust after verify = %+v", m)
	}

	selfIdent := env.core.mustIdentity(t)
	presenceRoster := func(extra ...*crypto.Identity) []RosterMember {
		out := []RosterMember{{
			MemberID: crypto.MemberID(selfIdent.Ed25519Pub), Ed25519Pub: selfIdent.Ed25519Pub, X25519Pub: selfIdent.X25519Pub, Status: 1,
		}, {
			MemberID: crypto.MemberID(bob.Ed25519Pub), Ed25519Pub: bob.Ed25519Pub, X25519Pub: bob.X25519Pub, Status: 1,
		}}
		for _, id := range extra {
			out = append(out, RosterMember{MemberID: crypto.MemberID(id.Ed25519Pub), Ed25519Pub: id.Ed25519Pub, X25519Pub: id.X25519Pub, Status: 1})
		}
		return out
	}

	// 新增成员 carol：旧核对失效且 bob trust 回退。
	carol := newTestIdentity(t)
	env.core.applyRoster(ch.ID, presenceRoster(carol))
	afterAdd, err := channels.SAS(ch.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !afterAdd.Ready || afterAdd.State != string(security.SASUnverified) || afterAdd.MemberCount != 3 || afterAdd.Code == first.Code {
		t.Fatalf("after adding member: %+v", afterAdd)
	}
	members, _ = channels.Members(ch.ID)
	if m := findMember(members, bobID); m == nil || m.Trust != TrustTOFU {
		t.Fatalf("bob trust should reset to tofu: %+v", m)
	}

	// 再次核对，然后用同一 memberID + 不同公钥的 roster 触发 TOFU 冲突。
	if _, err := channels.VerifySAS(ch.ID, afterAdd.Code); err != nil {
		t.Fatal(err)
	}
	mallory := newTestIdentity(t)
	forged := []RosterMember{
		{MemberID: crypto.MemberID(selfIdent.Ed25519Pub), Ed25519Pub: selfIdent.Ed25519Pub, X25519Pub: selfIdent.X25519Pub, Status: 1},
		{MemberID: mustHex(bobID), Ed25519Pub: mallory.Ed25519Pub, X25519Pub: mallory.X25519Pub, Status: 1},
		{MemberID: crypto.MemberID(carol.Ed25519Pub), Ed25519Pub: carol.Ed25519Pub, X25519Pub: carol.X25519Pub, Status: 1},
	}
	env.core.applyRoster(ch.ID, forged)
	conflict, err := channels.SAS(ch.ID)
	if err != nil {
		t.Fatal(err)
	}
	if conflict.State != string(security.SASConflict) {
		t.Fatalf("key change should yield conflict: %+v", conflict)
	}
	if !env.hasEvent(EventErrorToast) {
		t.Fatal("key change should alert MEMBER_CONFLICT toast")
	}
	members, _ = channels.Members(ch.ID)
	if m := findMember(members, bobID); m == nil || m.Trust != TrustConflict || !m.KeyChanged {
		t.Fatalf("bob should be marked keyChanged/conflict: %+v", m)
	}
}

// 断线后回到 waiting；重连并应用同一 roster 快照后恢复 verified（Registry 内存态保留）。
func TestSASReconnectRestoresVerifiedForSameRoster(t *testing.T) {
	env := newTestEnv(t)
	env.createVault(t)
	channels := NewChannels(env.core)
	ch, err := channels.Create("重连 SAS 测试")
	if err != nil {
		t.Fatal(err)
	}
	bob := newTestIdentity(t)
	env.addMember(t, ch.ID, bob)
	env.converge(t, ch.ID)
	before, err := channels.SAS(ch.ID)
	if err != nil || !before.Ready {
		t.Fatalf("before: %v %+v", err, before)
	}
	if _, err := channels.VerifySAS(ch.ID, before.Code); err != nil {
		t.Fatal(err)
	}
	env.core.dropSession(ch.ID)
	waiting, _ := channels.SAS(ch.ID)
	if waiting.State != string(security.SASWaiting) || waiting.Code != "" {
		t.Fatalf("disconnected SAS should be waiting: %+v", waiting)
	}
	env.converge(t, ch.ID)
	restored, err := channels.SAS(ch.ID)
	if err != nil {
		t.Fatal(err)
	}
	if restored.State != string(security.SASVerified) || restored.Code != before.Code || restored.VerifiedAt == nil {
		t.Fatalf("same roster reconnect should restore verified: before=%+v after=%+v", before, restored)
	}
}

// 密钥轮换后 SAS 必变且旧核对失效；重连收敛后回到 unverified。
func TestSASInvalidatedByKeyRotation(t *testing.T) {
	env := newTestEnv(t)
	env.createVault(t)
	channels := NewChannels(env.core)
	ch, err := channels.Create("轮换 SAS 测试")
	if err != nil {
		t.Fatal(err)
	}
	bob := newTestIdentity(t)
	env.addMember(t, ch.ID, bob)
	env.converge(t, ch.ID)
	before, err := channels.SAS(ch.ID)
	if err != nil || !before.Ready {
		t.Fatalf("before rotate: %v %+v", err, before)
	}
	if _, err := channels.VerifySAS(ch.ID, before.Code); err != nil {
		t.Fatal(err)
	}
	if _, err := channels.RotateKey(ch.ID); err != nil {
		t.Fatalf("rotate: %v", err)
	}
	rotated, err := channels.SAS(ch.ID)
	if err != nil {
		t.Fatal(err)
	}
	if rotated.State == string(security.SASVerified) || rotated.Code == before.Code {
		t.Fatalf("rotation must invalidate SAS: before=%+v after=%+v", before, rotated)
	}
	// redialAfterRotation 会异步用新钥重连；fakeDialer 的 roster 快照仍为原成员集合。
	var after ChannelSAS
	waitFor(t, 2*time.Second, func() bool {
		s, serr := channels.SAS(ch.ID)
		if serr != nil || !s.Ready || s.State != string(security.SASUnverified) {
			return false
		}
		after = s
		return true
	}, "redial after rotation should converge with new key")
	if after.Code == before.Code || after.KeyID == before.KeyID {
		t.Fatalf("after reconnect: before=%+v after=%+v", before, after)
	}
	// 异步重连完成后状态保持稳定。
	time.Sleep(30 * time.Millisecond)
	again, _ := channels.SAS(ch.ID)
	if again.State != after.State || again.Code != after.Code {
		t.Fatalf("SAS should stay stable after reconnect: %+v vs %+v", again, after)
	}
}
