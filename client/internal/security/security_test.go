package security

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"regexp"
	"testing"
	"time"

	"cryhub/shared/crypto"
)

const (
	testSASChannel = "ABCDEFGH12345678"
	testSASKeyID   = uint32(0x11223344)
)

func newIdentity(t *testing.T) *crypto.Identity {
	t.Helper()
	master := make([]byte, 32)
	if _, err := rand.Read(master); err != nil {
		t.Fatal(err)
	}
	ident, err := crypto.DeriveIdentity(master)
	if err != nil {
		t.Fatal(err)
	}
	return ident
}

func memberOf(ident *crypto.Identity) SASMember {
	return SASMember{MemberID: crypto.MemberID(ident.Ed25519Pub), Ed25519Pub: ident.Ed25519Pub}
}

func memberKeyOf(ident *crypto.Identity) MemberKey {
	return MemberKey{MemberID: crypto.MemberID(ident.Ed25519Pub), X25519Pub: ident.X25519Pub}
}

func newRotation(t *testing.T, reason RotationReason, epoch int64) Rotation {
	t.Helper()
	key, err := crypto.NewChannelKey()
	if err != nil {
		t.Fatal(err)
	}
	return Rotation{KeyID: crypto.KeyID(key), Key: key, EffectiveFrom: epoch, Reason: reason}
}

func TestRotationPayloadRoundTripAndValidation(t *testing.T) {
	r := newRotation(t, RotateMemberRemoved, 1_765_000_000_123)
	b, err := EncodeRotation(r)
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	if len(b) != RotationPayloadSize {
		t.Fatalf("payload len = %d", len(b))
	}
	got, err := DecodeRotation(b)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if got.KeyID != r.KeyID || got.EffectiveFrom != r.EffectiveFrom || got.Reason != r.Reason ||
		!bytes.Equal(got.Key, r.Key) {
		t.Fatalf("round trip mismatch: %+v", got)
	}

	// keyID 与密钥不匹配必须拒绝（防止把错误版本号封装给成员）。
	bad := r
	bad.KeyID++
	if _, err := EncodeRotation(bad); !errors.Is(err, ErrInvalidRotation) {
		t.Fatalf("key id mismatch err = %v", err)
	}
	// 截断/超长
	if _, err := DecodeRotation(b[:len(b)-1]); !errors.Is(err, ErrInvalidRotation) {
		t.Fatalf("short payload err = %v", err)
	}
	// 未知 reason
	corrupt := append([]byte(nil), b...)
	corrupt[len(corrupt)-1] = 0xff
	if _, err := DecodeRotation(corrupt); !errors.Is(err, ErrInvalidRotation) {
		t.Fatalf("bad reason err = %v", err)
	}
}

func TestSealedRotationOnlyTargetCanOpen(t *testing.T) {
	alice, bob, mallory := newIdentity(t), newIdentity(t), newIdentity(t)
	r := newRotation(t, RotateMemberRemoved, time.Now().UnixMilli())
	const channelID = "ABCDEFGH12345678"

	box, err := SealRotation(memberKeyOf(bob), channelID, r)
	if err != nil {
		t.Fatalf("seal: %v", err)
	}
	got, err := OpenRotation(bob.X25519Priv, channelID, crypto.MemberID(bob.Ed25519Pub), box)
	if err != nil {
		t.Fatalf("bob open: %v", err)
	}
	if got.KeyID != r.KeyID || !bytes.Equal(got.Key, r.Key) {
		t.Fatalf("opened rotation = %+v", got)
	}

	// 被移除成员（mallory）用自己的私钥解不开给 bob 的 box。
	if _, err := OpenRotation(mallory.X25519Priv, channelID, crypto.MemberID(mallory.Ed25519Pub), box); err == nil {
		t.Fatal("mallory must not open rotation sealed for bob")
	}
	// recipientID 必须进 AAD：换成 mallory 的 ID 也不行。
	if _, err := OpenRotation(mallory.X25519Priv, channelID, crypto.MemberID(bob.Ed25519Pub), box); err == nil {
		t.Fatal("aad recipient mismatch must fail")
	}
	// 信道 AAD 绑定。
	if _, err := OpenRotation(bob.X25519Priv, "ZZZZZZZZ12345678", crypto.MemberID(bob.Ed25519Pub), box); err == nil {
		t.Fatal("aad channel mismatch must fail")
	}
	_ = alice
}

func TestSealRotationForMembersSkipsNoOneAndRejectsConflicts(t *testing.T) {
	a, b := newIdentity(t), newIdentity(t)
	r := newRotation(t, RotateManual, time.Now().UnixMilli())
	boxes, err := SealRotationForMembers([]MemberKey{memberKeyOf(a), memberKeyOf(b)}, "ABCDEFGH12345678", r)
	if err != nil {
		t.Fatalf("seal for members: %v", err)
	}
	if len(boxes) != 2 {
		t.Fatalf("boxes = %d", len(boxes))
	}
	for _, ident := range []*crypto.Identity{a, b} {
		id := hex.EncodeToString(crypto.MemberID(ident.Ed25519Pub))
		if _, ok := boxes[id]; !ok {
			t.Fatalf("missing box for %s", id)
		}
	}

	// 同一 memberID 绑定不同公钥必须整体拒绝。
	dup := memberKeyOf(a)
	dup.X25519Pub = b.X25519Pub
	if _, err := SealRotationForMembers([]MemberKey{memberKeyOf(a), dup}, "ABCDEFGH12345678", r); !errors.Is(err, ErrInvalidMember) {
		t.Fatalf("duplicate conflicting member err = %v", err)
	}
}

func TestKeyringRotationKeepsHistoryButRetiresOldKey(t *testing.T) {
	old := newRotation(t, RotateManual, 1)
	ring, err := NewKeyring(old.KeyID, old.Key)
	if err != nil {
		t.Fatal(err)
	}
	next := newRotation(t, RotateMemberRemoved, 2)
	if err := ring.Rotate(next); err != nil {
		t.Fatalf("rotate: %v", err)
	}

	id, key := ring.Active()
	if id != next.KeyID || !bytes.Equal(key, next.Key) {
		t.Fatalf("active = %d", id)
	}
	// 旧密钥保留用于历史解密，但已 retired（不得再用于发送）。
	hist, ok := ring.Lookup(old.KeyID)
	if !ok || !bytes.Equal(hist, old.Key) {
		t.Fatal("old key must be retained for history")
	}
	if !ring.Retired(old.KeyID) || ring.Retired(next.KeyID) {
		t.Fatal("retired flags wrong")
	}
	if ring.Len() != 2 {
		t.Fatalf("len = %d", ring.Len())
	}

	// 用新密钥加密的内容，旧密钥解不开（轮换后旧密钥不再能读新消息）。
	aad := []byte("aad")
	ct, err := crypto.Seal(crypto.MsgKey(next.Key, next.KeyID), []byte("after-rotation"), aad)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := crypto.Open(crypto.MsgKey(old.Key, old.KeyID), ct, aad); err == nil {
		t.Fatal("old key must not decrypt ciphertext encrypted with new key")
	}
	if pt, err := crypto.Open(crypto.MsgKey(next.Key, next.KeyID), ct, aad); err != nil || string(pt) != "after-rotation" {
		t.Fatalf("new key decrypt: %v %q", err, pt)
	}

	// 同一 keyID 绑定不同密钥 → 冲突。
	evil := next
	evil.Key = old.Key
	evil.KeyID = crypto.KeyID(evil.Key)
	if err := ring.Rotate(evil); !errors.Is(err, ErrKeyConflict) {
		t.Fatalf("key reuse err = %v", err)
	}
	// 幂等重复应用同一轮换。
	if err := ring.Rotate(next); err != nil {
		t.Fatalf("idempotent rotate: %v", err)
	}
	// 不能销毁当前版本。
	if err := ring.Forget(next.KeyID); !errors.Is(err, ErrKeyConflict) {
		t.Fatalf("forget current err = %v", err)
	}
	if err := ring.Forget(old.KeyID); err != nil {
		t.Fatalf("forget old: %v", err)
	}
	if _, ok := ring.Lookup(old.KeyID); ok {
		t.Fatal("forgotten key still present")
	}
}

func TestSASOrderIndependentAndChangesWithRoster(t *testing.T) {
	a, b, c := newIdentity(t), newIdentity(t), newIdentity(t)
	ma, mb, mc := memberOf(a), memberOf(b), memberOf(c)

	code1, err := ComputeSAS(testSASChannel, testSASKeyID, []SASMember{ma, mb, mc})
	if err != nil {
		t.Fatalf("sas: %v", err)
	}
	code2, err := ComputeSAS(testSASChannel, testSASKeyID, []SASMember{mc, ma, mb})
	if err != nil {
		t.Fatalf("sas reordered: %v", err)
	}
	if code1 != code2 {
		t.Fatalf("SAS must be order independent: %s != %s", code1, code2)
	}
	if !regexp.MustCompile(`^\d{4}-\d{4}-\d{4}-\d{4}-\d{4}-\d{4}$`).MatchString(code1) {
		t.Fatalf("SAS format = %q", code1)
	}

	// 成员集合变化 → SAS 必然变化。
	code3, err := ComputeSAS(testSASChannel, testSASKeyID, []SASMember{ma, mb})
	if err != nil {
		t.Fatal(err)
	}
	if code3 == code1 {
		t.Fatal("SAS must change when member set changes")
	}
	// 公钥被替换（但 memberID 仍自洽）→ SAS 变化。
	evil := newIdentity(t)
	code4, err := ComputeSAS(testSASChannel, testSASKeyID, []SASMember{
		ma,
		{MemberID: crypto.MemberID(evil.Ed25519Pub), Ed25519Pub: evil.Ed25519Pub},
		mc,
	})
	if err != nil {
		t.Fatal(err)
	}
	if code4 == code1 {
		t.Fatal("SAS must change when a member public key changes")
	}
	// channelID / keyID 绑定：任一变化都改变 SAS。
	otherChannel, err := ComputeSAS("ABCDEFGH12345679", testSASKeyID, []SASMember{ma, mb, mc})
	if err != nil {
		t.Fatal(err)
	}
	if otherChannel == code1 {
		t.Fatal("SAS must change when channel id changes")
	}
	rotated, err := ComputeSAS(testSASChannel, testSASKeyID+1, []SASMember{ma, mb, mc})
	if err != nil {
		t.Fatal(err)
	}
	if rotated == code1 {
		t.Fatal("SAS must change when key id changes")
	}
	lower, err := ComputeSAS("abcdefgh12345678", testSASKeyID, []SASMember{ma, mb, mc})
	if err != nil || lower != code1 {
		t.Fatalf("lowercase channel id should normalize: %v %q", err, lower)
	}
	if _, err := ComputeSAS("BAD", testSASKeyID, []SASMember{ma}); !errors.Is(err, ErrInvalidMember) {
		t.Fatalf("invalid channel err = %v", err)
	}
}

func TestDMKeyDirectionalAndBound(t *testing.T) {
	a, b := newIdentity(t), newIdentity(t)
	channelKey, err := crypto.NewChannelKey()
	if err != nil {
		t.Fatal(err)
	}
	const channelID = "ABCDEFGH12345678"
	const keyID = uint32(7)
	aID, bID := crypto.MemberID(a.Ed25519Pub), crypto.MemberID(b.Ed25519Pub)
	// A 发送给 B：A 用 (privA,pubB,sender=A,target=B)，B 用 (privB,pubA,sender=A,target=B)。
	abA, err := DMKey(a.X25519Priv, b.X25519Pub, channelKey, channelID, keyID, aID, bID)
	if err != nil {
		t.Fatal(err)
	}
	abB, err := DMKey(b.X25519Priv, a.X25519Pub, channelKey, channelID, keyID, aID, bID)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(abA, abB) {
		t.Fatal("A->B DM key mismatch")
	}
	// 反向不同。
	ba, err := DMKey(b.X25519Priv, a.X25519Pub, channelKey, channelID, keyID, bID, aID)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(abA, ba) {
		t.Fatal("direction must be bound in DM key")
	}
	// 与群消息密钥不同。
	if bytes.Equal(abA, crypto.MsgKey(channelKey, keyID)) {
		t.Fatal("DM key must differ from group message key")
	}
	// channelID / keyID / channelKey 任一变化都不同。
	for name, args := range map[string]struct {
		a, b []byte
		ch   string
		kid  uint32
	}{
		"channel": {a.X25519Priv, b.X25519Pub, "ABCDEFGH12345679", keyID},
		"keyid":   {a.X25519Priv, b.X25519Pub, channelID, keyID + 1},
	} {
		k, err := DMKey(args.a, args.b, channelKey, args.ch, args.kid, aID, bID)
		if err != nil || bytes.Equal(k, abA) {
			t.Fatalf("%s change must alter DM key: %v", name, err)
		}
	}
	otherKey, _ := crypto.NewChannelKey()
	if k, err := DMKey(a.X25519Priv, b.X25519Pub, otherKey, channelID, keyID, aID, bID); err != nil || bytes.Equal(k, abA) {
		t.Fatal("channel key change must alter DM key")
	}
	// 全零公钥拒绝。
	if _, err := DMKey(a.X25519Priv, make([]byte, 32), channelKey, channelID, keyID, aID, bID); !errors.Is(err, ErrInvalidDM) {
		t.Fatalf("zero pubkey err = %v", err)
	}
	if _, err := DMKey(a.X25519Priv, b.X25519Pub, channelKey, channelID, keyID, aID, aID); !errors.Is(err, ErrInvalidDM) {
		t.Fatalf("same sender/target err = %v", err)
	}
}

// 固定向量（与 shared/crypto 新 SAS 实现约定一致，防客户端/共享层算法漂移）。
func TestSASFixedVectorMatchesShared(t *testing.T) {
	a, err := crypto.DeriveIdentity(bytes.Repeat([]byte{0x11}, 32))
	if err != nil {
		t.Fatal(err)
	}
	b, err := crypto.DeriveIdentity(bytes.Repeat([]byte{0x22}, 32))
	if err != nil {
		t.Fatal(err)
	}
	const want = "1018-0873-1247-1154-1203-0732"
	got, err := ComputeSAS("ABCDEFGH01234567", 0x01020304, []SASMember{memberOf(a), memberOf(b)})
	if err != nil || got != want {
		t.Fatalf("SAS fixed vector = %q err=%v, want %s", got, err, want)
	}
	rev, err := ComputeSAS("abcdefgh01234567", 0x01020304, []SASMember{memberOf(b), memberOf(a)})
	if err != nil || rev != want {
		t.Fatalf("SAS reversed/normalized vector = %q err=%v, want %s", rev, err, want)
	}
}

func TestSASValidationAndCompare(t *testing.T) {
	a := newIdentity(t)
	if _, err := ComputeSAS(testSASChannel, testSASKeyID, nil); !errors.Is(err, ErrInvalidMember) {
		t.Fatalf("empty members err = %v", err)
	}
	if _, err := ComputeSAS(testSASChannel, testSASKeyID, []SASMember{{MemberID: []byte{1}, Ed25519Pub: a.Ed25519Pub}}); !errors.Is(err, ErrInvalidMember) {
		t.Fatalf("short member id err = %v", err)
	}
	// memberID 与公钥不匹配 → 拒绝（防身份替换）。
	if _, err := ComputeSAS(testSASChannel, testSASKeyID, []SASMember{{MemberID: crypto.MemberID(a.Ed25519Pub), Ed25519Pub: newIdentity(t).Ed25519Pub}}); !errors.Is(err, ErrInvalidMember) {
		t.Fatalf("identity mismatch err = %v", err)
	}
	// 重复成员 → 拒绝。
	m := memberOf(a)
	if _, err := ComputeSAS(testSASChannel, testSASKeyID, []SASMember{m, m}); !errors.Is(err, ErrInvalidMember) {
		t.Fatalf("duplicate err = %v", err)
	}

	code, _ := ComputeSAS(testSASChannel, testSASKeyID, []SASMember{m})
	spaced := code[0:4] + " " + code[5:9] + " " + code[10:14] + " " + code[15:19] + " " + code[20:24] + " " + code[25:]
	if !MatchSAS(code, spaced) {
		t.Fatalf("spaced input should match: %q", spaced)
	}
	wrong := "0000-0000-0000-0000-0000-0000"
	if code == wrong {
		wrong = "1111-1111-1111-1111-1111-1111"
	}
	if MatchSAS(code, wrong) {
		t.Fatal("different SAS must not match")
	}
	if _, err := NormalizeSAS("12-34"); !errors.Is(err, ErrInvalidSAS) {
		t.Fatalf("short sas err = %v", err)
	}
	if _, err := NormalizeSAS("abcd-efgh"); !errors.Is(err, ErrInvalidSAS) {
		t.Fatalf("letters err = %v", err)
	}
	if MatchSAS(code, "not-a-sas") {
		t.Fatal("invalid input must not match")
	}
}

func TestSASRegistryVerifyConflictAndInvalidate(t *testing.T) {
	now := time.Unix(1_765_000_000, 0)
	reg := NewRegistry(func() time.Time { return now })
	a, b := newIdentity(t), newIdentity(t)
	members := []SASMember{memberOf(a), memberOf(b)}
	const ch = "ABCDEFGH12345678"
	const keyID = uint32(0x11223344)

	v, err := reg.Challenge(ch, keyID, members)
	if err != nil {
		t.Fatal(err)
	}
	if v.State != SASUnverified || v.MemberCount != 2 || v.VerifiedAt != 0 {
		t.Fatalf("initial challenge = %+v", v)
	}
	// 正确核对 → verified。
	got, ok, err := reg.Verify(ch, keyID, members, v.Code)
	if err != nil || !ok || got.State != SASVerified || got.VerifiedAt != now.UnixMilli() {
		t.Fatalf("verify ok = %v %v %+v", ok, err, got)
	}
	// 同一成员集合再次 Challenge 保留 verified。
	again, _ := reg.Challenge(ch, keyID, members)
	if again.State != SASVerified {
		t.Fatalf("verified state lost: %+v", again)
	}

	// 错误 SAS → conflict。
	wrong := "0000-0000-0000-0000-0000-0001"
	if MatchSAS(v.Code, wrong) {
		wrong = "0000-0000-0000-0000-0000-0002"
	}
	bad, ok, err := reg.Verify(ch, keyID, members, wrong)
	if err != nil || ok || bad.State != SASConflict || bad.VerifiedAt != 0 {
		t.Fatalf("conflict state = %+v ok=%v err=%v", bad, ok, err)
	}
	// 相同摘要下 conflict 保持（不因再次查看被清除）。
	still, _ := reg.Challenge(ch, keyID, members)
	if still.State != SASConflict {
		t.Fatalf("conflict should persist: %+v", still)
	}

	// 成员变化 → 回到 unverified，需要重新核对。
	c := newIdentity(t)
	changed, _ := reg.Challenge(ch, keyID, []SASMember{memberOf(a), memberOf(b), memberOf(c)})
	if changed.State != SASUnverified || changed.Code == v.Code {
		t.Fatalf("roster change should invalidate: %+v", changed)
	}

	// keyID 变化 → 同样失效。
	rotated, _ := reg.Challenge(ch, keyID+1, members)
	if rotated.State != SASUnverified {
		t.Fatalf("key rotation should invalidate SAS: %+v", rotated)
	}

	reg.Reset(ch)
	if _, ok := reg.Get(ch); ok {
		t.Fatal("reset should clear channel state")
	}
	_, _ = reg.Challenge(ch, keyID, members)
	reg.Clear()
	if _, ok := reg.Get(ch); ok {
		t.Fatal("clear should drop all state")
	}
}
