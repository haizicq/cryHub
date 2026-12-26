// 生成 Go 侧密码学/协议 golden 向量（供 app/tests 对齐，不参与运行时）。
package main

import (
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"

	"golang.org/x/crypto/curve25519"

	"cryhub/shared/crypto"
	"cryhub/shared/wire"
	wirepb "cryhub/shared/wire/gen"
)

func seq(start, n int) []byte {
	b := make([]byte, n)
	for i := 0; i < n; i++ {
		b[i] = byte(start + i)
	}
	return b
}

func hx(b []byte) string { return hex.EncodeToString(b) }

func must(err error) {
	if err != nil {
		panic(err)
	}
}

func main() {
	out := map[string]any{}
	masterKey := seq(0x00, 32)
	password := "cryhub-test-pass"
	salt := seq(0x00, 32)
	kek, err := crypto.DeriveKEK(password, salt, crypto.ArgonParams{MemoryKiB: 64 * 1024, Time: 3, Threads: 2})
	must(err)
	out["argonKek"] = hx(kek)
	out["blake3Hello"] = hx(crypto.B3([]byte("hello cryhub")))
	out["hkdfTest"] = hx(func() []byte { k, _ := crypto.HKDF(masterKey, nil, "cryhub/v1/test", 32); return k }())

	identity, err := crypto.DeriveIdentity(masterKey)
	must(err)
	out["idEdPub"] = hx(identity.Ed25519Pub)
	out["idEdPriv"] = hx(identity.Ed25519Priv)
	out["idXPub"] = hx(identity.X25519Pub)
	out["idXPriv"] = hx(identity.X25519Priv)
	selfMember := crypto.MemberID(identity.Ed25519Pub)
	out["selfMemberId"] = hx(selfMember)

	channelKey := seq(0x20, 32)
	chID := crypto.ChannelID(channelKey)
	out["channelId"] = chID
	out["keyId"] = crypto.KeyID(channelKey)
	out["verifierSeed"] = hx(crypto.VerifierSeed(channelKey))
	out["msgKey"] = hx(crypto.MsgKey(channelKey, crypto.KeyID(channelKey)))
	out["fileKey"] = hx(crypto.FileKey(channelKey, crypto.KeyID(channelKey)))

	peerXPriv := seq(0x40, 32)
	peerXPub, err := curve25519.X25519(peerXPriv, curve25519.Basepoint)
	must(err)
	targetID := seq(0x8a, 8)
	dmKey, err := crypto.DirectMsgKey(identity.X25519Priv, peerXPub, channelKey, chID, crypto.KeyID(channelKey), selfMember, targetID)
	must(err)
	out["dmKey"] = hx(dmKey)

	msgID := seq(0x10, 16)
	hdr, err := crypto.NewDataHeader(chID, selfMember, msgID, crypto.KeyID(channelKey), 12, 1700000000123, targetID)
	must(err)
	out["dataAAD"] = hx(crypto.DataAAD(hdr))
	ct := seq(0x01, 15)
	out["dataSignInput"] = hx(crypto.DataSignInput(hdr, ct))
	out["dataSig"] = hx(crypto.SignData(identity.Ed25519Priv, hdr, ct))

	deviceID := seq(0x60, 16)
	nonce32 := seq(0x70, 32)
	out["helloSignInput"] = hx(crypto.HelloSignInput(7, chID, selfMember, deviceID, identity.Ed25519Pub, identity.X25519Pub, nonce32, 1700000000456))
	out["helloSig"] = hx(crypto.SignHello(identity.Ed25519Priv, 7, chID, selfMember, deviceID, identity.Ed25519Pub, identity.X25519Pub, nonce32, 1700000000456))
	out["joinProof"] = hx(crypto.JoinProof(crypto.VerifierSeed(channelKey), chID, selfMember, nonce32))

	nonce24 := seq(0x90, 24)
	xsealed, err := crypto.SealWithNonce(channelKey, nonce24, []byte("xchacha-golden"), []byte("cryhub/v1/test"))
	must(err)
	out["xchachaSealed"] = hx(xsealed)

	// SAS（self + 另一个固定 ed25519 成员）
	peerSeed := seq(0x41, 32)
	peerEdPriv := ed25519.NewKeyFromSeed(peerSeed)
	peerEdPub := peerEdPriv.Public().(ed25519.PublicKey)
	peerMemberID := crypto.MemberID(peerEdPub)
	members := []crypto.SASMember{
		{MemberID: selfMember, Ed25519Pub: identity.Ed25519Pub},
		{MemberID: peerMemberID, Ed25519Pub: peerEdPub},
	}
	code, err := crypto.SAS(chID, crypto.KeyID(channelKey), members)
	must(err)
	out["sasCode"] = code
	out["sasDigest"] = hx(func() []byte { d, _ := crypto.SASDigest(chID, crypto.KeyID(channelKey), members); return d }())

	fileID := seq(0x80, 16)
	dek := seq(0xb0, 32)
	fk, _ := crypto.HKDF(channelKey, nil, "cryhub/v1/file/"+string([]byte{byte(crypto.KeyID(channelKey) >> 24), byte(crypto.KeyID(channelKey) >> 16), byte(crypto.KeyID(channelKey) >> 8), byte(crypto.KeyID(channelKey))}), 32)
	_ = fk
	wrappedDEK, err := crypto.WrapDEK(crypto.FileKey(channelKey, crypto.KeyID(channelKey)), dek, fileID)
	must(err)
	out["wrapDek"] = hx(wrappedDEK[:])
	chunkNonce := crypto.ChunkNonce(dek[:16], 3)
	out["chunkNonce"] = hx(chunkNonce)
	chunkAAD := crypto.ChunkAAD(chID, selfMember, fileID, 3, 9)
	out["chunkAAD"] = hx(chunkAAD)
	out["blobChunkAAD"] = hx(crypto.BlobChunkAAD(fileID, 3, 9))
	chunkSealed, err := crypto.SealWithNonce(dek, chunkNonce, []byte("chunk-plain"), chunkAAD)
	must(err)
	out["chunkSealed"] = hx(chunkSealed)

	// RSA 信封 golden
	exportPlain := []byte(`{"hello":"cryhub","n":42}`)
	exportSealed, err := crypto.SealChannelExport(exportPlain)
	must(err)
	out["rsaChannelExport"] = exportSealed
	privPEM, pubPEM, err := crypto.GenerateChatRSAKeyPair()
	must(err)
	out["rsaPrivatePem"] = privPEM
	out["rsaPublicPem"] = pubPEM
	wrapKey := seq(0xc0, 32)
	wrapped32, err := crypto.WrapDEKWithPrivateKey(privPEM, wrapKey)
	must(err)
	out["rsaWrapped32"] = hx(wrapped32)
	unwrapped, err := crypto.UnwrapDEKWithPublicKey(pubPEM, wrapped32)
	must(err)
	out["rsaUnwrapped32"] = hx(unwrapped)
	chatEnvelope, err := crypto.EncryptChatText(privPEM, []byte("rsa-chat-golden"))
	must(err)
	out["rsaChatEnvelope"] = hx(chatEnvelope)
	chatBig, err := crypto.EncryptChatText(privPEM, seq(0x21, 600))
	must(err)
	out["rsaChatEnvelopeBig"] = hx(chatBig)
	bigPlain := seq(0x21, 600)
	out["rsaChatBigPlain"] = hx(bigPlain)

	// Protobuf wire golden
	clientHelloReq, err := wire.MarshalClientFrame(&wirepb.ClientFrame{Seq: 3, Body: &wirepb.ClientFrame_HelloRequest{HelloRequest: &wirepb.HelloRequest{
		ChannelId: "ABCDEFGH12345678", ProtoVersion: 1, Capabilities: 3,
	}}})
	must(err)
	out["wireClientHelloRequest"] = hx(clientHelloReq)

	clientData, err := wire.MarshalClientFrame(&wirepb.ClientFrame{Seq: 9, Body: &wirepb.ClientFrame_Data{Data: &wirepb.Data{
		ChannelId: "ABCDEFGH12345678", SenderId: seq(0x01, 8), MsgId: msgID, KeyId: 0x11223344, Kind: 12,
		Ts: 1700000000123, Ciphertext: seq(0xaa, 20), Sig: seq(0x02, 64), TargetId: targetID,
	}}})
	must(err)
	out["wireClientData"] = hx(clientData)

	joinedRoster := &wirepb.Joined{
		ChannelId:    "ABCDEFGH12345678",
		SelfMemberId: seq(0x05, 8),
		Roster: []*wirepb.RosterMember{{
			MemberId: seq(0x05, 8), Ed25519Pub: seq(0x33, 32), X25519Pub: seq(0x44, 32),
			Status: 1, JoinedAt: 1700000000000, TerminalType: "mobile",
		}},
		ChannelCreated: true, ServerTime: 1700000000001, MaxFrameBytes: 320 * 1024, Capabilities: 0,
	}
	serverJoined, err := wire.MarshalServerFrame(&wirepb.ServerFrame{Seq: 4, Body: &wirepb.ServerFrame_Joined{Joined: joinedRoster}})
	must(err)
	out["wireServerJoined"] = hx(serverJoined)

	b, err := json.MarshalIndent(out, "", "  ")
	must(err)
	if err := os.WriteFile("app/tests/fixtures/golden.json", append(b, '\n'), 0o644); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Println("wrote app/tests/fixtures/golden.json")
}
