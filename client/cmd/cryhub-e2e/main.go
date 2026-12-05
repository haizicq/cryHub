// cryhub-e2e 用两个本地 Vault 对真实中继跑文本往返，验证准入、加密与扇出。
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"cryhub/client/internal/relayclient"
	"cryhub/client/internal/store"
	"cryhub/client/internal/vault"
	"cryhub/shared/crypto"
	"cryhub/shared/wire"
)

type received struct {
	sender string
	body   string
}

func main() {
	relayAddr := flag.String("relay", "127.0.0.1:9443", "relay gRPC address")
	insecure := flag.Bool("insecure", true, "use h2c (dev); set false with -ca")
	caFile := flag.String("ca", "", "CA pem for TLS")
	serverName := flag.String("server-name", "localhost", "TLS server name")
	baseDir := flag.String("dir", "", "work dir (default: temp)")
	password := flag.String("password", "cryhub-e2e-password", "vault password")
	timeout := flag.Duration("timeout", 15*time.Second, "per-step timeout")
	flag.Parse()

	dir := *baseDir
	if dir == "" {
		var err error
		dir, err = os.MkdirTemp("", "cryhub-e2e-*")
		if err != nil {
			fail("temp dir: %v", err)
		}
		defer os.RemoveAll(dir)
	}
	dirA := filepath.Join(dir, "a")
	dirB := filepath.Join(dir, "b")

	va, err := vault.Create(dirA, *password)
	if err != nil {
		fail("create vault A: %v", err)
	}
	vb, err := vault.Create(dirB, *password)
	if err != nil {
		fail("create vault B: %v", err)
	}
	sa, err := store.Open(filepath.Join(dirA, "store.db"), va.StoreKey)
	if err != nil {
		fail("open store A: %v", err)
	}
	sb, err := store.Open(filepath.Join(dirB, "store.db"), vb.StoreKey)
	if err != nil {
		fail("open store B: %v", err)
	}
	defer sa.Close()
	defer sb.Close()

	channelKey, err := crypto.NewChannelKey()
	if err != nil {
		fail("channel key: %v", err)
	}
	channelID := crypto.ChannelID(channelKey)
	keyID := crypto.KeyID(channelKey)

	pkA, err := sa.PutChannel(store.Channel{ID: channelID, Name: "e2e", Role: 1, KeyID: keyID})
	if err != nil {
		fail("put channel A: %v", err)
	}
	pkB, err := sb.PutChannel(store.Channel{ID: channelID, Name: "e2e", KeyID: keyID})
	if err != nil {
		fail("put channel B: %v", err)
	}
	if err := sa.PutChannelKey(pkA, keyID, channelKey); err != nil {
		fail("key A: %v", err)
	}
	if err := sb.PutChannelKey(pkB, keyID, channelKey); err != nil {
		fail("key B: %v", err)
	}

	aMsgs := make(chan received, 4)
	bMsgs := make(chan received, 4)

	ctx, cancel := context.WithTimeout(context.Background(), *timeout)
	defer cancel()

	ca, err := relayclient.Dial(ctx, relayclient.Config{
		Addr: *relayAddr, Insecure: *insecure, TLSCAFile: *caFile, ServerName: *serverName, ChannelID: channelID, ChannelKey: channelKey,
		Identity: va.Identity, KeyID: keyID,
		OnMessage: func(sender string, _ uint32, msgID []byte, ts int64, body []byte) {
			_ = sa.InsertMessage(pkA, store.Message{MsgID: msgID, SenderID: sender, KeyID: keyID, Kind: wire.KindText, TS: ts, Body: body, State: 0})
			aMsgs <- received{sender: sender, body: string(body)}
		},
	})
	if err != nil {
		fail("dial A: %v", err)
	}
	defer ca.Close()

	cb, err := relayclient.Dial(ctx, relayclient.Config{
		Addr: *relayAddr, Insecure: *insecure, TLSCAFile: *caFile, ServerName: *serverName, ChannelID: channelID, ChannelKey: channelKey,
		Identity: vb.Identity, KeyID: keyID,
		OnMessage: func(sender string, _ uint32, msgID []byte, ts int64, body []byte) {
			_ = sb.InsertMessage(pkB, store.Message{MsgID: msgID, SenderID: sender, KeyID: keyID, Kind: wire.KindText, TS: ts, Body: body, State: 0})
			bMsgs <- received{sender: sender, body: string(body)}
		},
	})
	if err != nil {
		fail("dial B: %v", err)
	}
	defer cb.Close()

	if _, err := ca.SendText("hello from A"); err != nil {
		fail("A send: %v", err)
	}
	if got := waitMsg(bMsgs, *timeout); got != "hello from A" {
		fail("B received %q", got)
	}
	if _, err := cb.SendText("hello from B"); err != nil {
		fail("B send: %v", err)
	}
	if got := waitMsg(aMsgs, *timeout); got != "hello from B" {
		fail("A received %q", got)
	}

	if err := sa.InsertMessage(pkA, store.Message{MsgID: []byte("0123456789abcdef"), SenderID: "self", KeyID: keyID, Kind: wire.KindText, TS: time.Now().UnixMilli(), Body: []byte("stored"), State: 2}); err != nil {
		fail("store insert: %v", err)
	}
	if n, err := sa.CountMessages(pkA); err != nil || n < 1 {
		fail("store count = %d, err=%v", n, err)
	}

	if n, err := sa.CountMessages(pkA); err != nil || n < 1 {
		fail("A persisted count = %d, err=%v", n, err)
	}
	if n, err := sb.CountMessages(pkB); err != nil || n < 1 {
		fail("B persisted count = %d, err=%v", n, err)
	}

	fmt.Printf("PASS channel=%s keyID=%08x A=%x B=%x persistedA=%d persistedB=%d\n", channelID, keyID, ca.MemberID(), cb.MemberID(), mustCount(sa, pkA), mustCount(sb, pkB))
}

func mustCount(s *store.Store, pk int64) int {
	n, _ := s.CountMessages(pk)
	return n
}

func waitMsg(ch chan received, d time.Duration) string {
	select {
	case m := <-ch:
		return m.body
	case <-time.After(d):
		return "<timeout>"
	}
}

func fail(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "FAIL: "+format+"\n", args...)
	os.Exit(1)
}
