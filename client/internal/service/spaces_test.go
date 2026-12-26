package service

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCreateRequiresPasswordHint(t *testing.T) {
	env := newTestEnv(t)
	core := env.core

	if _, err := core.Create(strongPassword, ""); err == nil {
		t.Fatal("empty hint must be rejected")
	}
	if _, err := core.Create(strongPassword, "   "); err == nil {
		t.Fatal("blank hint must be rejected")
	}
	if _, err := core.Create(strongPassword, strings.Repeat("提", maxPasswordHintRunes+1)); err == nil {
		t.Fatal("overlong hint must be rejected")
	}
	if got := core.State().State; got != StateUninitialized {
		t.Fatalf("rejected create changed state: %q", got)
	}

	state, err := core.Create(strongPassword, "  我的提示词  ")
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if state.PasswordHint != "我的提示词" || state.SpaceID != defaultSpaceID || state.SpaceName != defaultSpaceName {
		t.Fatalf("unexpected state: %+v", state)
	}
	if b, err := os.ReadFile(filepath.Join(env.dir, "space.json")); err != nil || !strings.Contains(string(b), "我的提示词") {
		t.Fatalf("space.json missing hint: %s err=%v", b, err)
	}
	core.Lock()
	locked := core.State()
	if locked.State != StateLocked || locked.PasswordHint != "我的提示词" {
		t.Fatalf("hint must stay readable while locked: %+v", locked)
	}
}

func TestSpacesAreIndependentAndSwitchable(t *testing.T) {
	env := newTestEnv(t)
	core := env.core
	env.createVault(t)

	channels := NewChannels(core)
	if _, err := channels.Create("默认空间信道"); err != nil {
		t.Fatalf("create default channel: %v", err)
	}

	// 未锁定时不允许切换/新建空间
	if _, err := core.CreateSpace("不允许"); err == nil {
		t.Fatal("create space while unlocked must be rejected")
	}
	if _, err := core.SwitchSpace(defaultSpaceID); err == nil {
		t.Fatal("switch space while unlocked must be rejected")
	}

	core.Lock()
	state, err := core.CreateSpace("第二空间")
	if err != nil {
		t.Fatalf("create space: %v", err)
	}
	newID := state.SpaceID
	if newID == "" || newID == defaultSpaceID || state.SpaceName != "第二空间" || state.State != StateUninitialized || state.PasswordHint != "" {
		t.Fatalf("unexpected new space state: %+v", state)
	}
	spaceDir := filepath.Join(filepath.Dir(env.dir), "spaces", newID)
	if _, err := os.Stat(spaceDir); err != nil {
		t.Fatalf("new space dir missing: %v", err)
	}

	list, err := core.ListSpaces()
	if err != nil || len(list) != 2 {
		t.Fatalf("list spaces: %+v err=%v", list, err)
	}
	if list[0].ID != defaultSpaceID || !list[0].Initialized || list[0].Active {
		t.Fatalf("default space info = %+v", list[0])
	}
	if list[1].ID != newID || list[1].Initialized || !list[1].Active {
		t.Fatalf("new space info = %+v", list[1])
	}

	const newPassword = "Sp4ce!Str0ng-Pass"
	created, err := core.Create(newPassword, "第二个提示词")
	if err != nil {
		t.Fatalf("create vault in new space: %v", err)
	}
	if created.SpaceID != newID || created.PasswordHint != "第二个提示词" || created.State != StateUnlocked {
		t.Fatalf("unexpected new vault state: %+v", created)
	}
	if _, err := os.Stat(filepath.Join(spaceDir, "vault.head")); err != nil {
		t.Fatalf("new space vault.head missing: %v", err)
	}
	if list, err := channels.List(); err != nil || len(list) != 0 {
		t.Fatalf("new space must not see default channels: %+v err=%v", list, err)
	}

	// 新空间用自己的密码解锁，原密码不可用
	core.Lock()
	if _, err := core.Unlock(strongPassword); err == nil {
		t.Fatal("default password must not unlock new space")
	}
	if _, err := core.Unlock(newPassword); err != nil {
		t.Fatalf("unlock new space: %v", err)
	}
	core.Lock()

	// 切回默认空间：原数据与提示词保留，原密码仍可用
	back, err := core.SwitchSpace(defaultSpaceID)
	if err != nil {
		t.Fatalf("switch to default: %v", err)
	}
	if back.SpaceID != defaultSpaceID || back.State != StateLocked || back.PasswordHint != "测试提示词" || back.SpaceName != defaultSpaceName {
		t.Fatalf("unexpected default state after switch: %+v", back)
	}
	if _, err := core.Unlock(newPassword); err == nil {
		t.Fatal("new space password must not unlock default space")
	}
	if _, err := core.Unlock(strongPassword); err != nil {
		t.Fatalf("unlock default space: %v", err)
	}
	if list, err := channels.List(); err != nil || len(list) != 1 || list[0].Name != "默认空间信道" {
		t.Fatalf("default channels lost after switching back: %+v err=%v", list, err)
	}
	core.Lock()

	// 非法/不存在的空间 ID 必须拒绝（含路径穿越）
	for _, bad := range []string{"", "sp-not-exists", "../spaces", "..", "DEFAULT"} {
		if _, err := core.SwitchSpace(bad); err == nil {
			t.Fatalf("switch to invalid space %q must fail", bad)
		}
	}
}

func TestActiveSpacePersistsAcrossRestart(t *testing.T) {
	env := newTestEnv(t)
	env.createVault(t)
	env.core.Lock()

	state, err := env.core.CreateSpace("持久空间")
	if err != nil {
		t.Fatalf("create space: %v", err)
	}
	newID := state.SpaceID
	const spacePassword = "Pers1st!Space-Pass"
	if _, err := env.core.Create(spacePassword, "持久空间提示"); err != nil {
		t.Fatalf("create vault: %v", err)
	}
	env.core.Lock()
	env.core.Close()

	// 重启后恢复上次活动的空间（保持锁定，需用该空间密码解锁）
	core2 := New(Options{Dir: env.dir})
	if err := core2.Init(); err != nil {
		t.Fatalf("re-init: %v", err)
	}
	defer core2.Close()
	got := core2.State()
	if got.SpaceID != newID || got.SpaceName != "持久空间" || got.PasswordHint != "持久空间提示" || got.State != StateLocked {
		t.Fatalf("active space not restored: %+v", got)
	}
	if _, err := core2.Unlock(strongPassword); err == nil {
		t.Fatal("default password must not unlock restored active space")
	}
	if _, err := core2.Unlock(spacePassword); err != nil {
		t.Fatalf("unlock restored active space: %v", err)
	}
	core2.Lock()
	if _, err := core2.SwitchSpace(defaultSpaceID); err != nil {
		t.Fatalf("switch back to default after restart: %v", err)
	}
	if _, err := core2.Unlock(strongPassword); err != nil {
		t.Fatalf("default vault must still unlock after restart: %v", err)
	}
}
