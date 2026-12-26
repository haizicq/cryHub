package service

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestChannelsExportInviteFile(t *testing.T) {
	env := newTestEnv(t)
	env.createVault(t)
	channels := NewChannels(env.core)
	ch, err := channels.Create("导出文件测试")
	if err != nil {
		t.Fatalf("create channel: %v", err)
	}
	dest := filepath.Join(t.TempDir(), "CryHub-Invite-test.cryhub")
	saved, err := channels.ExportInviteFile(ch.ID, dest)
	if err != nil {
		t.Fatalf("export invite file: %v", err)
	}
	if saved.ChannelID != ch.ID || saved.File == "" || saved.Link == "" {
		t.Fatalf("saved invite = %+v", saved)
	}
	raw, err := os.ReadFile(dest)
	if err != nil {
		t.Fatalf("read exported file: %v", err)
	}
	if string(raw) != saved.File {
		t.Fatalf("file content mismatch: %d bytes vs %d", len(raw), len(saved.File))
	}
	if strings.Contains(string(raw), "\n") {
		t.Fatal("invite file should be a single sealed string")
	}

	// 另一台设备读取导出文件内容后应能加入同一信道。
	envB := newTestEnv(t)
	envB.createVault(t)
	chB, err := NewChannels(envB.core).ImportInvite(string(raw))
	if err != nil {
		t.Fatalf("import from file content: %v", err)
	}
	if chB.ID != ch.ID || chB.KeyID != ch.KeyID {
		t.Fatalf("imported channel = %+v", chB)
	}

	if _, err := channels.ExportInviteFile(ch.ID, "   "); err == nil || AsAppError(err) == nil || AsAppError(err).Message != "保存路径为空" {
		t.Fatalf("empty dest err = %v", err)
	}
	bad := filepath.Join(t.TempDir(), "missing-dir", "x.cryhub")
	if _, err := channels.ExportInviteFile(ch.ID, bad); err == nil {
		t.Fatal("unwritable dest must fail")
	} else if appErr := AsAppError(err); appErr == nil || appErr.Message != "保存邀请文件失败，请检查保存路径" {
		t.Fatalf("unwritable dest err = %v", err)
	}
}
