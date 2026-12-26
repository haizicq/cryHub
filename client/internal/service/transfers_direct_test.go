package service

import (
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTransfersSendDirectSuccessAndPersistence(t *testing.T) {
	dialer := &fileDialer{}
	env := newTestEnvWith(t, func(o *Options) { o.Dialer = dialer })
	env.createVault(t)
	ch, err := NewChannels(env.core).Create("单聊附件信道")
	if err != nil {
		t.Fatalf("create channel: %v", err)
	}
	bob := newTestIdentity(t)
	bobID := env.addMember(t, ch.ID, bob)
	markOnline(env, ch.ID, bobID)

	src := filepath.Join(t.TempDir(), "private.zip")
	content := []byte("secret direct payload")
	if err := os.WriteFile(src, content, 0o600); err != nil {
		t.Fatal(err)
	}

	tr := NewTransfersWithWrapper(env.core, func(err error) error { return WrapError(err) })
	created, err := tr.SendDirect(ch.ID, bobID, []string{src})
	if err != nil {
		t.Fatalf("send direct: %v", err)
	}
	if len(created) != 1 {
		t.Fatalf("created = %d, want 1", len(created))
	}
	out := created[0]
	if out.ChannelID != ch.ID || out.Direction != "out" || out.File.Name != "private.zip" {
		t.Fatalf("unexpected transfer: %+v", out)
	}
	if out.PeerID == nil || *out.PeerID != bobID {
		t.Fatalf("peerId = %v, want %s", out.PeerID, bobID)
	}
	listed, err := tr.List(ch.ID)
	if err != nil || len(listed) != 1 || listed[0].PeerID == nil || *listed[0].PeerID != bobID {
		t.Fatalf("list = %+v err=%v", listed, err)
	}
	fid, err := hex.DecodeString(out.ID)
	if err != nil {
		t.Fatal(err)
	}
	rec, err := env.store(t).GetFile(env.selfID(t), fid)
	if err != nil || rec.PeerID != bobID {
		t.Fatalf("stored record = %+v err=%v", rec, err)
	}
}

func TestTransfersSendDirectValidation(t *testing.T) {
	env := newTestEnvWith(t, func(o *Options) { o.Dialer = &fileDialer{} })
	env.createVault(t)
	ch, err := NewChannels(env.core).Create("校验信道")
	if err != nil {
		t.Fatalf("create channel: %v", err)
	}
	bob := newTestIdentity(t)
	bobID := env.addMember(t, ch.ID, bob)
	markOnline(env, ch.ID, bobID)
	carol := newTestIdentity(t)
	carolID := env.addMember(t, ch.ID, carol)
	src := filepath.Join(t.TempDir(), "a.bin")
	if err := os.WriteFile(src, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	tr := NewTransfersWithWrapper(env.core, func(err error) error { return WrapError(err) })
	expect := func(name string, err error, code, msg string) {
		t.Helper()
		if err == nil {
			t.Fatalf("%s: expected error", name)
		}
		appErr := AsAppError(err)
		if appErr == nil || appErr.Code != code || !strings.Contains(appErr.Message, msg) {
			t.Fatalf("%s: err = %v, want code=%s msg~%q", name, err, code, msg)
		}
	}

	_, err = tr.SendDirect("bad", bobID, []string{src})
	expect("invalid channel", err, CodeChannelInvalid, "信道 ID 无效")

	_, err = tr.SendDirect(ch.ID, "not-hex", []string{src})
	expect("invalid peer", err, CodeInternal, "成员 ID 无效")

	_, err = tr.SendDirect(ch.ID, env.selfID(t), []string{src})
	expect("self peer", err, CodeInternal, "不能给自己发送单聊")

	_, err = tr.SendDirect(ch.ID, "0011223344556677", []string{src})
	expect("unknown member", err, CodeInternal, "成员不存在")

	queued, err := tr.SendDirect(ch.ID, carolID, []string{src})
	if err != nil {
		t.Fatalf("offline peer should queue instead of failing: %v", err)
	}
	if len(queued) != 1 || queued[0].State != "queued" {
		t.Fatalf("offline peer transfer = %+v, want queued", queued)
	}

	_, err = tr.SendDirect(ch.ID, bobID, nil)
	expect("empty paths", err, CodeInternal, "没有可发送的文件")

	_, err = tr.SendDirect(ch.ID, bobID, []string{filepath.Join(t.TempDir(), "missing.bin")})
	expect("missing file", err, CodeInternal, "")

	_, err = tr.SendDirect(ch.ID, bobID, []string{t.TempDir()})
	expect("directory", err, CodeInternal, "")

	_, err = tr.SendDirect("0123456789ABCDEF", bobID, []string{src})
	expect("missing channel", err, CodeInternal, "信道不存在")

	env.core.Lock()
	_, err = tr.SendDirect(ch.ID, bobID, []string{src})
	expect("locked", err, CodeInternal, "保险库已锁定")
}
