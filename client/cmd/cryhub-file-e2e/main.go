// cryhub-file-e2e 用两个本地 Vault 对真实中继跑一次小文件传输，验证：
// OFFER → CTRL(accept) → CHUNK×N → END → 校验 → 落盘重加密 → SaveAs 还原。
//
// 用法：
//
//	go run ./cmd/cryhub-relay            # 另开终端，默认 127.0.0.1:9443 h2c
//	go run ./cmd/cryhub-file-e2e -relay 127.0.0.1:9443 -size 1048576
package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"cryhub/client/internal/relayclient"
	"cryhub/client/internal/store"
	"cryhub/client/internal/transfer"
	"cryhub/client/internal/vault"
	"cryhub/shared/crypto"
)

func main() {
	relayAddr := flag.String("relay", "127.0.0.1:9443", "relay gRPC address")
	insecure := flag.Bool("insecure", true, "use h2c (dev)")
	caFile := flag.String("ca", "", "CA pem for TLS")
	serverName := flag.String("server-name", "localhost", "TLS server name")
	baseDir := flag.String("dir", "", "work dir (default: temp)")
	password := flag.String("password", "cryhub-file-e2e-password", "vault password")
	size := flag.Int64("size", 1024*1024+123, "file size in bytes")
	timeout := flag.Duration("timeout", 30*time.Second, "overall timeout")
	flag.Parse()

	dir := *baseDir
	if dir == "" {
		var err error
		if dir, err = os.MkdirTemp("", "cryhub-file-e2e-*"); err != nil {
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
	defer sa.Close()
	sb, err := store.Open(filepath.Join(dirB, "store.db"), vb.StoreKey)
	if err != nil {
		fail("open store B: %v", err)
	}
	defer sb.Close()

	channelKey, err := crypto.NewChannelKey()
	if err != nil {
		fail("channel key: %v", err)
	}
	channelID := crypto.ChannelID(channelKey)
	keyID := crypto.KeyID(channelKey)
	pkA, err := sa.PutChannel(store.Channel{ID: channelID, Name: "file-e2e", Role: 1, KeyID: keyID})
	if err != nil {
		fail("put channel A: %v", err)
	}
	pkB, err := sb.PutChannel(store.Channel{ID: channelID, Name: "file-e2e", KeyID: keyID})
	if err != nil {
		fail("put channel B: %v", err)
	}
	if err := sa.PutChannelKey(pkA, keyID, channelKey); err != nil {
		fail("key A: %v", err)
	}
	if err := sb.PutChannelKey(pkB, keyID, channelKey); err != nil {
		fail("key B: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), *timeout)
	defer cancel()
	ca, err := relayclient.Dial(ctx, relayclient.Config{
		Addr: *relayAddr, Insecure: *insecure, TLSCAFile: *caFile, ServerName: *serverName,
		ChannelID: channelID, ChannelKey: channelKey, Identity: va.Identity, KeyID: keyID,
	})
	if err != nil {
		fail("dial A: %v", err)
	}
	defer ca.Close()
	cb, err := relayclient.Dial(ctx, relayclient.Config{
		Addr: *relayAddr, Insecure: *insecure, TLSCAFile: *caFile, ServerName: *serverName,
		ChannelID: channelID, ChannelKey: channelKey, Identity: vb.Identity, KeyID: keyID,
	})
	if err != nil {
		fail("dial B: %v", err)
	}
	defer cb.Close()

	mgrA, err := transfer.New(transfer.Config{
		ChannelID: channelID, ChannelPK: pkA, Store: sa, Transport: ca,
		FilesDir: filepath.Join(dirA, "files"), BlobKey: va.BlobKey,
		ChannelKey: channelKey, KeyID: keyID,
	})
	if err != nil {
		fail("manager A: %v", err)
	}
	defer mgrA.Close()
	mgrB, err := transfer.New(transfer.Config{
		ChannelID: channelID, ChannelPK: pkB, Store: sb, Transport: cb,
		FilesDir: filepath.Join(dirB, "files"), BlobKey: vb.BlobKey,
		ChannelKey: channelKey, KeyID: keyID,
	})
	if err != nil {
		fail("manager B: %v", err)
	}
	defer mgrB.Close()
	ca.SetInboundFileDataHandler(mgrA.HandleInbound)
	cb.SetInboundFileDataHandler(mgrB.HandleInbound)
	stopSweepA := mgrA.StartSweeper(time.Second)
	defer stopSweepA()
	stopSweepB := mgrB.StartSweeper(time.Second)
	defer stopSweepB()

	data := make([]byte, *size)
	if _, err := rand.Read(data); err != nil {
		fail("rand: %v", err)
	}
	src := filepath.Join(dir, "payload.bin")
	if err := os.WriteFile(src, data, 0o600); err != nil {
		fail("write src: %v", err)
	}

	created, err := mgrA.Send([]string{src})
	if err != nil {
		fail("send: %v", err)
	}
	id := created[0].ID
	deadline := time.Now().Add(*timeout)
	var last transfer.Transfer
	for time.Now().Before(deadline) {
		tr, err := mgrB.Get(id)
		if err == nil {
			last = tr
			if tr.State == transfer.StateDone {
				break
			}
			if tr.State == transfer.StateFailed || tr.State == transfer.StateCanceled {
				fail("receiver transfer state=%s err=%+v", tr.State, tr.Error)
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	if last.State != transfer.StateDone {
		fail("timeout: last receiver state=%s chunks=%d/%d", last.State, last.ChunksDone, last.ChunksTotal)
	}
	dest := filepath.Join(dir, "restored.bin")
	if _, err := mgrB.SaveAs(id, dest); err != nil {
		fail("save as: %v", err)
	}
	got, err := os.ReadFile(dest)
	if err != nil {
		fail("read restored: %v", err)
	}
	if !bytes.Equal(got, data) {
		fail("restored bytes differ: %d vs %d", len(got), len(data))
	}
	out, err := mgrA.Get(id)
	if err != nil || out.State != transfer.StateDone {
		fail("sender state=%+v err=%v", out, err)
	}
	fmt.Printf("PASS file transfer channel=%s keyID=%08x fileID=%s size=%d chunks=%d bytes=%d sender=%x receiver=%x\n",
		channelID, keyID, id, last.File.Size, last.ChunksTotal, out.BytesDone, ca.MemberID(), cb.MemberID())
}

func fail(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "FAIL: "+format+"\n", args...)
	os.Exit(1)
}
