package service

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestInitPurgesPreviousDayPreviewCache(t *testing.T) {
	cfgDir := t.TempDir()
	previewRoot := t.TempDir()
	spacePreview := filepath.Join(previewRoot, defaultSpaceID)
	if err := os.MkdirAll(spacePreview, 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	oldFile := filepath.Join(spacePreview, "old.tmp")
	freshFile := filepath.Join(spacePreview, "fresh.tmp")
	if err := os.WriteFile(oldFile, []byte("old"), 0o600); err != nil {
		t.Fatalf("write old: %v", err)
	}
	if err := os.WriteFile(freshFile, []byte("fresh"), 0o600); err != nil {
		t.Fatalf("write fresh: %v", err)
	}
	oldTime := startOfLocalDay(time.Now()).Add(-time.Hour)
	if err := os.Chtimes(oldFile, oldTime, oldTime); err != nil {
		t.Fatalf("chtimes: %v", err)
	}

	core := New(Options{Dir: filepath.Join(cfgDir, "vault"), PreviewCacheRoot: previewRoot, DisableAutoDial: true})
	if err := core.Init(); err != nil {
		t.Fatalf("init: %v", err)
	}
	defer core.Close()
	if _, err := os.Stat(oldFile); !os.IsNotExist(err) {
		t.Fatalf("previous-day preview cache should be purged on Init: %v", err)
	}
	if _, err := os.Stat(freshFile); err != nil {
		t.Fatalf("fresh preview cache should remain: %v", err)
	}
}
