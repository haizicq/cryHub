package crypto

import (
	"bytes"
	"errors"
	"testing"
	"time"
)

func TestKDFDeterministic(t *testing.T) {
	salt := bytes.Repeat([]byte{1}, SaltLen)
	p := ArgonParams{MemoryKiB: 1024, Time: 1, Threads: 1}
	a, err := DeriveKEK("correct horse battery", salt, p)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := DeriveKEK("correct horse battery", salt, p)
	if !bytes.Equal(a, b) {
		t.Fatal("kek not deterministic")
	}
	c, _ := DeriveKEK("wrong password", salt, p)
	if bytes.Equal(a, c) {
		t.Fatal("different password produced same kek")
	}
	if len(a) != 32 {
		t.Fatalf("kek length = %d", len(a))
	}
}

func TestAEADRoundTripAndTamper(t *testing.T) {
	key := bytes.Repeat([]byte{7}, 32)
	aad := []byte("aad")
	box, err := Seal(key, []byte("hello"), aad)
	if err != nil {
		t.Fatal(err)
	}
	pt, err := Open(key, box, aad)
	if err != nil || string(pt) != "hello" {
		t.Fatalf("open: %v %q", err, pt)
	}
	box[len(box)-1] ^= 1
	if _, err := Open(key, box, aad); err != ErrDecrypt {
		t.Fatalf("tamper should fail, got %v", err)
	}
}

func TestWrapMasterKey(t *testing.T) {
	kek := bytes.Repeat([]byte{3}, 32)
	mk := bytes.Repeat([]byte{4}, 32)
	aad := []byte("header")
	nonce, wrapped, err := WrapMasterKey(kek, mk, aad)
	if err != nil {
		t.Fatal(err)
	}
	got, err := UnwrapMasterKey(kek, nonce, wrapped, aad)
	if err != nil || !bytes.Equal(got, mk) {
		t.Fatalf("unwrap: %v", err)
	}
	if _, err := UnwrapMasterKey(bytes.Repeat([]byte{9}, 32), nonce, wrapped, aad); err != ErrDecrypt {
		t.Fatal("wrong kek should fail")
	}
	badAAD := []byte("other")
	if _, err := UnwrapMasterKey(kek, nonce, wrapped, badAAD); err != ErrDecrypt {
		t.Fatal("wrong aad should fail")
	}
}

func TestIdentityAndChannel(t *testing.T) {
	mk := bytes.Repeat([]byte{5}, 32)
	id, err := DeriveIdentity(mk)
	if err != nil {
		t.Fatal(err)
	}
	if len(id.Ed25519Pub) != 32 || len(id.X25519Pub) != 32 {
		t.Fatal("bad public key lengths")
	}
	if !bytes.Equal(MemberID(id.Ed25519Pub), MemberID(id.Ed25519Pub)) {
		t.Fatal("member id not stable")
	}
	msg := []byte("payload")
	sig := Sign(id.Ed25519Priv, msg)
	if !Verify(id.Ed25519Pub, msg, sig) {
		t.Fatal("signature verify failed")
	}
	if Verify(id.Ed25519Pub, []byte("other"), sig) {
		t.Fatal("signature should fail on other message")
	}

	ck, err := NewChannelKey()
	if err != nil {
		t.Fatal(err)
	}
	cid := ChannelID(ck)
	if len(cid) != 16 {
		t.Fatalf("channel id = %q", cid)
	}
	if cid != ChannelID(ck) {
		t.Fatal("channel id not deterministic")
	}
	kid := KeyID(ck)
	if bytes.Equal(MsgKey(ck, kid), MsgKey(ck, kid+1)) {
		t.Fatal("msg keys should differ by key id")
	}
	if len(VerifierSeed(ck)) != 32 {
		t.Fatal("bad verifier seed length")
	}
}

func TestJoinProof(t *testing.T) {
	seed := bytes.Repeat([]byte{8}, 32)
	mid := bytes.Repeat([]byte{9}, 8)
	nonce := bytes.Repeat([]byte{10}, 32)
	p := JoinProof(seed, "ABCDEFGH12345678", mid, nonce)
	if !VerifyJoinProof(seed, "ABCDEFGH12345678", mid, nonce, p) {
		t.Fatal("proof should verify")
	}
	if VerifyJoinProof(seed, "ABCDEFGH12345678", mid, bytes.Repeat([]byte{11}, 32), p) {
		t.Fatal("proof should fail on other nonce")
	}
	if VerifyJoinProof(seed, "ABCDEFGH12345678", mid, nonce, append([]byte{0}, p[1:]...)) {
		t.Fatal("proof should fail when modified")
	}
}

func TestSealedBox(t *testing.T) {
	recipient, err := DeriveIdentity(bytes.Repeat([]byte{12}, 32))
	if err != nil {
		t.Fatal(err)
	}
	aad := RotateAAD("ABCDEFGH12345678", MemberID(recipient.Ed25519Pub))
	box, err := SealBoxRecipient(recipient.X25519Pub, []byte("new key"), aad)
	if err != nil {
		t.Fatal(err)
	}
	pt, err := OpenBoxRecipient(recipient.X25519Priv, box, aad)
	if err != nil || string(pt) != "new key" {
		t.Fatalf("open box: %v %q", err, pt)
	}
	other, _ := DeriveIdentity(bytes.Repeat([]byte{13}, 32))
	if _, err := OpenBoxRecipient(other.X25519Priv, box, aad); err != ErrDecrypt {
		t.Fatal("wrong recipient should fail")
	}
}

func sasTestMembers(t *testing.T) []SASMember {
	t.Helper()
	ia, err := DeriveIdentity(bytes.Repeat([]byte{0x11}, 32))
	if err != nil {
		t.Fatal(err)
	}
	ib, err := DeriveIdentity(bytes.Repeat([]byte{0x22}, 32))
	if err != nil {
		t.Fatal(err)
	}
	return []SASMember{
		{MemberID: MemberID(ia.Ed25519Pub), Ed25519Pub: ia.Ed25519Pub},
		{MemberID: MemberID(ib.Ed25519Pub), Ed25519Pub: ib.Ed25519Pub},
	}
}

func TestSASStableAndOrderIndependent(t *testing.T) {
	members := sasTestMembers(t)
	s1, err := SAS("ABCDEFGH01234567", 0x01020304, members)
	if err != nil {
		t.Fatalf("SAS: %v", err)
	}
	s2, err := SAS("abcdefgh01234567", 0x01020304, []SASMember{members[1], members[0]})
	if err != nil {
		t.Fatalf("SAS reordered: %v", err)
	}
	if s1 != s2 {
		t.Fatalf("sas should be case/order independent: %q != %q", s1, s2)
	}
	if len(s1) != 6*4+5 {
		t.Fatalf("unexpected sas format %q", s1)
	}
	// 固定向量（防跨版本实现漂移）。
	if s1 != "1018-0873-1247-1154-1203-0732" {
		t.Fatalf("fixed SAS vector = %q, want 1018-0873-1247-1154-1203-0732", s1)
	}
}

func TestSASBindsChannelKeyIDAndMembers(t *testing.T) {
	members := sasTestMembers(t)
	base, err := SAS("ABCDEFGH01234567", 7, members)
	if err != nil {
		t.Fatal(err)
	}
	otherCh, err := SAS("ABCDEFGH01234568", 7, members)
	if err != nil {
		t.Fatal(err)
	}
	if otherCh == base {
		t.Fatal("different channelID must change SAS")
	}
	otherKey, err := SAS("ABCDEFGH01234567", 8, members)
	if err != nil {
		t.Fatal(err)
	}
	if otherKey == base {
		t.Fatal("different keyID must change SAS")
	}
	onlyOne, err := SAS("ABCDEFGH01234567", 7, members[:1])
	if err != nil {
		t.Fatal(err)
	}
	if onlyOne == base {
		t.Fatal("different member count must change SAS")
	}
	// 成员固定但成员集合相同、信道不同（各自新建信道场景）：SAS 必不同。
	chB := ChannelID(bytes.Repeat([]byte{0xAB}, 32))
	chC := ChannelID(bytes.Repeat([]byte{0xCD}, 32))
	sB, err := SAS(chB, 1, members)
	if err != nil {
		t.Fatal(err)
	}
	sC, err := SAS(chC, 1, members)
	if err != nil {
		t.Fatal(err)
	}
	if sB == sC {
		t.Fatal("two independently created channels must yield different SAS")
	}
}

func TestSASRejectsInvalidInput(t *testing.T) {
	members := sasTestMembers(t)
	bad := []struct {
		name    string
		channel string
		members []SASMember
	}{
		{"empty members", "ABCDEFGH01234567", nil},
		{"short channel", "ABCDEFGH0123456", members},
		{"bad channel char", "ABCDEFGH0123456I", members},
		{"duplicate member", "ABCDEFGH01234567", []SASMember{members[0], members[0]}},
		{"short member id", "ABCDEFGH01234567", []SASMember{{MemberID: []byte{1}, Ed25519Pub: members[0].Ed25519Pub}}},
		{"member id mismatch", "ABCDEFGH01234567", []SASMember{{MemberID: MemberID(members[1].Ed25519Pub), Ed25519Pub: members[0].Ed25519Pub}}},
	}
	for _, tc := range bad {
		if _, err := SAS(tc.channel, 1, tc.members); !errors.Is(err, ErrInvalidMember) {
			t.Errorf("%s: err = %v, want ErrInvalidMember", tc.name, err)
		}
		if _, err := SASDigest(tc.channel, 1, tc.members); !errors.Is(err, ErrInvalidMember) {
			t.Errorf("%s digest: err = %v, want ErrInvalidMember", tc.name, err)
		}
	}
}

func TestDirectMsgKey(t *testing.T) {
	keyA, _ := DeriveIdentity(bytes.Repeat([]byte{0x31}, 32))
	keyB, _ := DeriveIdentity(bytes.Repeat([]byte{0x32}, 32))
	chKey := bytes.Repeat([]byte{0x44}, 32)
	ch := "ABCDEFGH01234567"
	sender, target := MemberID(keyA.Ed25519Pub), MemberID(keyB.Ed25519Pub)

	ab, err := DirectMsgKey(keyA.X25519Priv, keyB.X25519Pub, chKey, ch, 5, sender, target)
	if err != nil {
		t.Fatalf("A->B key: %v", err)
	}
	ba, err := DirectMsgKey(keyB.X25519Priv, keyA.X25519Pub, chKey, ch, 5, sender, target)
	if err != nil {
		t.Fatalf("B decrypt key: %v", err)
	}
	if !bytes.Equal(ab, ba) {
		t.Fatal("sender/recipient must derive the same DM key for one direction")
	}
	rev, err := DirectMsgKey(keyA.X25519Priv, keyB.X25519Pub, chKey, ch, 5, target, sender)
	if err != nil {
		t.Fatalf("reverse key: %v", err)
	}
	if bytes.Equal(ab, rev) {
		t.Fatal("A->B and B->A must use different DM keys")
	}

	variants := []struct {
		name string
		key  []byte
	}{
		{"channel", mustDirectKey(t, keyA.X25519Priv, keyB.X25519Pub, chKey, "ABCDEFGH01234568", 5, sender, target)},
		{"keyID", mustDirectKey(t, keyA.X25519Priv, keyB.X25519Pub, chKey, ch, 6, sender, target)},
		{"channelKey", mustDirectKey(t, keyA.X25519Priv, keyB.X25519Pub, bytes.Repeat([]byte{0x45}, 32), ch, 5, sender, target)},
	}
	for _, v := range variants {
		if bytes.Equal(ab, v.key) {
			t.Errorf("changing %s must change DM key", v.name)
		}
	}
	if bytes.Equal(ab, MsgKey(chKey, 5)) {
		t.Fatal("DM key must differ from group MsgKey")
	}

	// 双向 AEAD + 签名：AAD 覆盖 target_id，篡改 target 必失败。
	msgID := bytes.Repeat([]byte{0x77}, 16)
	h, err := NewDataHeader(ch, sender, msgID, 5, 12, 1700000000000, target)
	if err != nil {
		t.Fatalf("header: %v", err)
	}
	ct, err := Seal(ab, []byte("hello direct"), DataAAD(h))
	if err != nil {
		t.Fatal(err)
	}
	sig := SignData(keyA.Ed25519Priv, h, ct)
	if !VerifyData(keyA.Ed25519Pub, h, ct, sig) {
		t.Fatal("valid direct signature rejected")
	}
	if _, err := Open(ba, ct, DataAAD(h)); err != nil {
		t.Fatalf("recipient decrypt: %v", err)
	}
	tampered := h
	tampered.TargetID = bytes.Repeat([]byte{0x78}, 8)
	if _, err := Open(ba, ct, DataAAD(tampered)); !errors.Is(err, ErrDecrypt) {
		t.Fatalf("tampered target AAD err = %v, want ErrDecrypt", err)
	}
	if VerifyData(keyA.Ed25519Pub, tampered, ct, sig) {
		t.Fatal("tampered target signature accepted")
	}
	if _, err := NewDataHeader(ch, sender, msgID, 5, 12, 1, []byte{1, 2}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("short target header err = %v", err)
	}

	// 低阶点/全零公钥必须拒绝。
	if _, err := X25519Shared(keyA.X25519Priv, make([]byte, 32)); err == nil {
		t.Fatal("all-zero peer pub must be rejected")
	}
	if _, err := DirectMsgKey([]byte{1, 2, 3}, keyB.X25519Pub, chKey, ch, 5, sender, target); err == nil {
		t.Fatal("bad private key length must be rejected")
	}
}

func mustDirectKey(t *testing.T, priv, pub, chKey []byte, ch string, keyID uint32, sender, target []byte) []byte {
	t.Helper()
	k, err := DirectMsgKey(priv, pub, chKey, ch, keyID, sender, target)
	if err != nil {
		t.Fatalf("DirectMsgKey: %v", err)
	}
	return k
}

func TestInviteRoundTrip(t *testing.T) {
	ck, _ := NewChannelKey()
	inv := Invite{
		RelayAddr:        "relay.example:7443",
		ChannelID:        ChannelID(ck),
		ChannelKey:       ck,
		ExpiresAt:        time.Now().Add(time.Hour).Unix(),
		OwnerFingerprint: "ABCD-EFGH-IJKL-MNOP",
	}
	link, err := EncodeInviteLink(inv)
	if err != nil {
		t.Fatal(err)
	}
	got, err := DecodeInviteLink(link)
	if err != nil || got.ChannelID != inv.ChannelID {
		t.Fatalf("decode link: %v", err)
	}
	file, err := MarshalInviteFile(inv)
	if err != nil {
		t.Fatal(err)
	}
	got2, err := ParseInviteFile(file)
	if err != nil || got2.ChannelID != inv.ChannelID {
		t.Fatalf("parse file: %v", err)
	}
	inv.ChannelKey = bytes.Repeat([]byte{1}, 32)
	if _, err := MarshalInviteFile(inv); err == nil {
		t.Fatal("channel id mismatch should fail")
	}
}

func TestBlobFormatAndDEK(t *testing.T) {
	fileID := [16]byte{1, 2, 3}
	key := bytes.Repeat([]byte{21}, 32)
	dek := bytes.Repeat([]byte{22}, 32)
	wrapped, err := WrapDEK(key, dek, fileID[:])
	if err != nil {
		t.Fatal(err)
	}
	got, err := UnwrapDEK(key, wrapped, fileID[:])
	if err != nil || !bytes.Equal(got, dek) {
		t.Fatalf("unwrap dek: %v", err)
	}

	sum := make([]byte, 32)
	h, err := NewBlobHeader(fileID, 1234, sum)
	if err != nil {
		t.Fatal(err)
	}
	h.WrappedDEK = wrapped
	b := h.Marshal()
	if len(b) != BlobHeaderBytes {
		t.Fatalf("header length = %d", len(b))
	}
	parsed, err := ParseBlobHeader(b)
	if err != nil {
		t.Fatal(err)
	}
	if parsed.PlainSize != 1234 || parsed.FileID != fileID {
		t.Fatal("parsed header mismatch")
	}
	if len(ChunkNonce(h.NoncePrefix[:], 7)) != 24 {
		t.Fatal("bad nonce length")
	}
}

func TestDataAndHelloSign(t *testing.T) {
	id, _ := DeriveIdentity(bytes.Repeat([]byte{31}, 32))
	h := DataHeader{
		ChannelID: "ABCDEFGH12345678",
		SenderID:  MemberID(id.Ed25519Pub),
		MsgID:     bytes.Repeat([]byte{32}, 16),
		KeyID:     7,
		Kind:      1,
		TS:        123456789,
	}
	ct := []byte("ciphertext")
	sig := SignData(id.Ed25519Priv, h, ct)
	if !VerifyData(id.Ed25519Pub, h, ct, sig) {
		t.Fatal("data signature should verify")
	}
	h2 := h
	h2.TargetID = bytes.Repeat([]byte{33}, 8)
	if VerifyData(id.Ed25519Pub, h2, ct, sig) {
		t.Fatal("target change must invalidate signature")
	}

	nonce := bytes.Repeat([]byte{34}, 32)
	hsig := SignHello(id.Ed25519Priv, 1, h.ChannelID, h.SenderID, bytes.Repeat([]byte{35}, 16), id.Ed25519Pub, id.X25519Pub, nonce, 42)
	if !VerifyHello(id.Ed25519Pub, 1, h.ChannelID, h.SenderID, bytes.Repeat([]byte{35}, 16), id.Ed25519Pub, id.X25519Pub, nonce, 42, hsig) {
		t.Fatal("hello signature should verify")
	}
	if VerifyHello(id.Ed25519Pub, 2, h.ChannelID, h.SenderID, bytes.Repeat([]byte{35}, 16), id.Ed25519Pub, id.X25519Pub, nonce, 42, hsig) {
		t.Fatal("hello signature should fail on seq change")
	}
}
