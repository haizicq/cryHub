package crypto

import (
	"bytes"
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

func TestSASStableAndOrderIndependent(t *testing.T) {
	a := SASMember{MemberID: bytes.Repeat([]byte{1}, 8), Ed25519Pub: bytes.Repeat([]byte{2}, 32)}
	b := SASMember{MemberID: bytes.Repeat([]byte{3}, 8), Ed25519Pub: bytes.Repeat([]byte{4}, 32)}
	s1 := SAS([]SASMember{a, b})
	s2 := SAS([]SASMember{b, a})
	if s1 != s2 {
		t.Fatal("sas should be order independent")
	}
	if len(s1) != 6*4+5 {
		t.Fatalf("unexpected sas format %q", s1)
	}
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
