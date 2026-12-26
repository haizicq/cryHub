package service

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLanguagePersistsAndLocalizesErrors(t *testing.T) {
	defer SetErrorLanguage(LanguageZH)
	env := newTestEnv(t)
	if got := env.core.Language(); got != LanguageZH {
		t.Fatalf("default language = %q", got)
	}

	state, err := env.core.SetLanguage("en")
	if err != nil || state.Language != LanguageEN {
		t.Fatalf("set language = %+v err=%v", state, err)
	}
	raw, err := os.ReadFile(filepath.Join(env.dir, "settings.json"))
	if err != nil || !strings.Contains(string(raw), `"language":"en"`) {
		t.Fatalf("settings.json = %s err=%v", raw, err)
	}

	if got := NewAppError(CodeInternal, "保险库已锁定").Message; got != "Vault is locked" {
		t.Fatalf("english error = %q", got)
	}

	// 新实例从同一目录启动时应恢复英文。
	core := New(Options{Dir: env.dir, Version: "test", Bus: NewBus()})
	if err := core.Init(); err != nil {
		t.Fatalf("init: %v", err)
	}
	defer core.Close()
	if got := core.Language(); got != LanguageEN {
		t.Fatalf("restored language = %q", got)
	}
	boot, err := NewApp(core).Bootstrap()
	if err != nil || boot.Language != LanguageEN {
		t.Fatalf("bootstrap language = %q err=%v", boot.Language, err)
	}

	if _, err := core.SetLanguage(LanguageZH); err != nil {
		t.Fatalf("reset language: %v", err)
	}
	if got := NewAppError(CodeInternal, "保险库已锁定").Message; got != "保险库已锁定" {
		t.Fatalf("chinese error = %q", got)
	}
}
