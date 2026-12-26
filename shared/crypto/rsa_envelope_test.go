package crypto

import (
	"bytes"
	"testing"
)

func TestChannelExportBundleRSAFixedKeyRoundTrip(t *testing.T) {
	plain := []byte(`{"network":{"name":"局域网中继"},"channel":{"id":"ABCDEFGH12345678"},"chatKeys":{"privateKey":"pem"}}`)
	sealed, err := SealChannelExport(plain)
	if err != nil {
		t.Fatalf("seal export: %v", err)
	}
	if bytes.Contains([]byte(sealed), []byte("局域网中继")) {
		t.Fatal("sealed export must not expose plaintext")
	}
	got, err := OpenChannelExport(sealed)
	if err != nil {
		t.Fatalf("open export: %v", err)
	}
	if !bytes.Equal(got, plain) {
		t.Fatalf("roundtrip mismatch: %q", got)
	}
	if _, err := OpenChannelExport("not-a-valid-export"); err == nil {
		t.Fatal("invalid export string must fail")
	}
}

func TestChatRSAEncryptWithPrivateDecryptWithPublic(t *testing.T) {
	privPEM, pubPEM, err := GenerateChatRSAKeyPair()
	if err != nil {
		t.Fatalf("generate key pair: %v", err)
	}
	plain := []byte("聊天文本与附件密钥测试")
	envelope, err := EncryptChatText(privPEM, plain)
	if err != nil {
		t.Fatalf("encrypt chat: %v", err)
	}
	if !IsChatEnvelope(envelope) || bytes.Contains(envelope, plain) {
		t.Fatal("chat envelope format invalid or leaks plaintext")
	}
	got, err := DecryptChatText(pubPEM, envelope)
	if err != nil || !bytes.Equal(got, plain) {
		t.Fatalf("decrypt chat = %q err=%v", got, err)
	}
	otherPriv, otherPub, err := GenerateChatRSAKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := DecryptChatText(otherPub, envelope); err == nil {
		t.Fatal("wrong public key must not decrypt chat envelope")
	}

	dek := bytes.Repeat([]byte{0x5a}, 32)
	wrapped, err := WrapDEKWithPrivateKey(privPEM, dek)
	if err != nil {
		t.Fatalf("wrap dek: %v", err)
	}
	unwrapped, err := UnwrapDEKWithPublicKey(pubPEM, wrapped)
	if err != nil || !bytes.Equal(unwrapped, dek) {
		t.Fatalf("unwrap dek = %x err=%v", unwrapped, err)
	}
	if _, err := UnwrapDEKWithPublicKey(otherPub, wrapped); err == nil {
		t.Fatal("wrong public key must not unwrap DEK")
	}
	_ = otherPriv
}
