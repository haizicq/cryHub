package service

import (
	"os"
	"path/filepath"
	"testing"
)

func TestVaultBackupExportImportThroughService(t *testing.T) {
	env := newTestEnv(t)
	env.createVault(t)
	vaultSvc := NewVault(env.core)
	channels := NewChannels(env.core)
	ch, err := channels.Create("备份信道")
	if err != nil {
		t.Fatalf("create channel: %v", err)
	}

	// 导出要求解锁。
	dest := filepath.Join(t.TempDir(), "2026-12-05.crybak")
	info, err := vaultSvc.ExportBackup(dest)
	if err != nil {
		t.Fatalf("export: %v", err)
	}
	if info.SizeBytes <= 0 || info.TotalChunks <= 0 || info.CreatedAt <= 0 || info.Path != dest {
		t.Fatalf("unexpected backup info: %+v", info)
	}

	// 解锁状态导入必须被拒绝（避免覆盖正在使用的库）。
	if _, err := vaultSvc.ImportBackup(dest, strongPassword); err == nil {
		t.Fatal("import while unlocked must fail")
	}

	env.core.Lock()
	state, err := vaultSvc.ImportBackup(dest, strongPassword)
	if err != nil {
		t.Fatalf("import: %v", err)
	}
	if state.State != StateLocked {
		t.Fatalf("state after import = %q", state.State)
	}
	// 导入后旧数据被原子替换为同一份备份，重新解锁应能看到原信道。
	if _, err := env.core.Unlock(strongPassword); err != nil {
		t.Fatalf("unlock after import: %v", err)
	}
	list, err := channels.List()
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	found := false
	for _, item := range list {
		if item.ID == ch.ID && item.Name == "备份信道" {
			found = true
		}
	}
	if !found {
		t.Fatalf("channel missing after import: %+v", list)
	}
}

func TestVaultImportRejectsBadPassword(t *testing.T) {
	env := newTestEnv(t)
	env.createVault(t)
	vaultSvc := NewVault(env.core)
	dest := filepath.Join(t.TempDir(), "bad.crybak")
	if _, err := vaultSvc.ExportBackup(dest); err != nil {
		t.Fatalf("export: %v", err)
	}
	env.core.Lock()
	if _, err := vaultSvc.ImportBackup(dest, "definitely-wrong-password"); err == nil {
		t.Fatal("wrong password must fail")
	}
	// 失败后原库保持不变，仍可用原密码解锁。
	if _, err := env.core.Unlock(strongPassword); err != nil {
		t.Fatalf("original vault must survive failed import: %v", err)
	}
	if _, err := os.Stat(filepath.Join(env.dir, "vault.head")); err != nil {
		t.Fatalf("vault.head missing: %v", err)
	}
}
