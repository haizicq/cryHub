package backup

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"cryhub/client/internal/store"
	"cryhub/client/internal/vault"
	"cryhub/shared/crypto"
)

const testPassword = "CryHub-Backup!2026"

func prepareVault(t *testing.T, dir string) *vault.Vault {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	v, err := vault.Create(dir, testPassword)
	if err != nil {
		t.Fatalf("vault create: %v", err)
	}
	st, err := store.Open(filepath.Join(dir, "store.db"), v.StoreKey)
	if err != nil {
		t.Fatalf("store open: %v", err)
	}
	key, err := crypto.NewChannelKey()
	if err != nil {
		t.Fatalf("channel key: %v", err)
	}
	pk, err := st.PutChannel(store.Channel{ID: crypto.ChannelID(key), Name: "备份信道", KeyID: crypto.KeyID(key)})
	if err != nil {
		t.Fatalf("put channel: %v", err)
	}
	if err := st.PutChannelKey(pk, crypto.KeyID(key), key); err != nil {
		t.Fatalf("put key: %v", err)
	}
	msgID := bytes.Repeat([]byte{0x11}, 16)
	if err := st.InsertMessage(pk, store.Message{
		MsgID: msgID, SenderID: "3F9A1C4B8D2E6A70", KeyID: crypto.KeyID(key),
		Kind: 1, TS: 1_700_000_000_000, Body: []byte("备份里的正文"), State: 0,
	}); err != nil {
		t.Fatalf("insert message: %v", err)
	}
	if err := st.Close(); err != nil {
		t.Fatalf("close store: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "files", "ab"), 0o700); err != nil {
		t.Fatalf("files dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "files", "ab", "deadbeef.bin"), []byte("cipher-blob"), 0o600); err != nil {
		t.Fatalf("blob: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(`{"autoLockMinutes":5}`), 0o600); err != nil {
		t.Fatalf("settings: %v", err)
	}
	return v
}

func TestExportImportRoundTrip(t *testing.T) {
	src := filepath.Join(t.TempDir(), "vault")
	v := prepareVault(t, src)
	defer v.Lock()

	dest := filepath.Join(t.TempDir(), "manual.crybak")
	info, err := Export(src, dest, v.Master)
	if err != nil {
		t.Fatalf("export: %v", err)
	}
	if info.SizeBytes <= int64(HeaderLen+HeadLen+MACLen) || info.TotalChunks == 0 || info.CreatedAt == 0 {
		t.Fatalf("unexpected info: %+v", info)
	}
	if _, err := os.Stat(dest); err != nil {
		t.Fatalf("backup file missing: %v", err)
	}

	// 容器头必须是 magic，正文不得出现明文文件名/正文。
	raw, err := os.ReadFile(dest)
	if err != nil {
		t.Fatalf("read backup: %v", err)
	}
	if string(raw[:8]) != Magic {
		t.Fatalf("magic = %q", raw[:8])
	}
	for _, plain := range []string{"备份里的正文", "deadbeef.bin", "备份信道"} {
		if bytes.Contains(raw, []byte(plain)) {
			t.Fatalf("backup leaks plaintext %q", plain)
		}
	}

	restored := filepath.Join(t.TempDir(), "restored")
	if _, err := Import(dest, restored, testPassword); err != nil {
		t.Fatalf("import: %v", err)
	}
	rv, err := vault.Open(restored, testPassword)
	if err != nil {
		t.Fatalf("open restored vault: %v", err)
	}
	defer rv.Lock()
	st, err := store.Open(filepath.Join(restored, "store.db"), rv.StoreKey)
	if err != nil {
		t.Fatalf("open restored store: %v", err)
	}
	defer st.Close()
	channels, err := st.ListChannels()
	if err != nil || len(channels) != 1 {
		t.Fatalf("channels = %v, err=%v", channels, err)
	}
	if channels[0].Name != "备份信道" {
		t.Fatalf("channel name = %q", channels[0].Name)
	}
	msgs, err := st.ListMessages(channels[0].PK, 10)
	if err != nil || len(msgs) != 1 {
		t.Fatalf("messages = %v, err=%v", msgs, err)
	}
	if string(msgs[0].Body) != "备份里的正文" {
		t.Fatalf("message body = %q", msgs[0].Body)
	}
	if blob, err := os.ReadFile(filepath.Join(restored, "files", "ab", "deadbeef.bin")); err != nil || string(blob) != "cipher-blob" {
		t.Fatalf("blob = %q, err=%v", blob, err)
	}
	if settings, err := os.ReadFile(filepath.Join(restored, "settings.json")); err != nil || !bytes.Contains(settings, []byte(`"autoLockMinutes":5`)) {
		t.Fatalf("settings = %q, err=%v", settings, err)
	}
}

func TestImportWrongPasswordAndTamper(t *testing.T) {
	src := filepath.Join(t.TempDir(), "vault")
	v := prepareVault(t, src)
	defer v.Lock()
	dest := filepath.Join(t.TempDir(), "manual.crybak")
	if _, err := Export(src, dest, v.Master); err != nil {
		t.Fatalf("export: %v", err)
	}

	if _, err := Import(dest, filepath.Join(t.TempDir(), "a"), "wrong password"); err == nil {
		t.Fatal("wrong password must fail")
	}

	raw, err := os.ReadFile(dest)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	raw[len(raw)-40] ^= 0xff // 破坏最后一段密文
	tampered := filepath.Join(t.TempDir(), "tampered.crybak")
	if err := os.WriteFile(tampered, raw, 0o600); err != nil {
		t.Fatalf("write tampered: %v", err)
	}
	if _, err := Import(tampered, filepath.Join(t.TempDir(), "b"), testPassword); err == nil {
		t.Fatal("tampered backup must fail")
	}

	notBackup := filepath.Join(t.TempDir(), "plain.crybak")
	if err := os.WriteFile(notBackup, []byte("not a backup at all, definitely not"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	if _, err := Import(notBackup, filepath.Join(t.TempDir(), "c"), testPassword); err == nil {
		t.Fatal("non-backup must fail")
	}
}

func TestExportRequiresVaultHead(t *testing.T) {
	dir := t.TempDir()
	if _, err := Export(dir, filepath.Join(t.TempDir(), "x.crybak"), make([]byte, 32)); err == nil {
		t.Fatal("export without vault.head must fail")
	}
}
