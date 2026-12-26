package service

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"cryhub/client/internal/store"
	"cryhub/shared/crypto"
)

func TestSystemPickFilesAndSaveDialog(t *testing.T) {
	// 未注入宿主回调时明确返回 INTERNAL。
	bare := newTestEnv(t)
	sysBare := NewSystem(bare.core)
	if _, err := sysBare.PickFiles(); err == nil || AsAppError(err).Code != CodeInternal || !strings.Contains(err.Error(), "当前环境不支持文件选择对话框") {
		t.Fatalf("nil PickFiles err = %v", err)
	}
	if _, err := sysBare.PickSaveFile("a.txt"); err == nil || AsAppError(err).Code != CodeInternal || !strings.Contains(err.Error(), "当前环境不支持保存对话框") {
		t.Fatalf("nil PickSaveFile err = %v", err)
	}

	tmp := t.TempDir()
	filePath := filepath.Join(tmp, "报告.txt")
	content := []byte("hello pick")
	if err := os.WriteFile(filePath, content, 0o600); err != nil {
		t.Fatal(err)
	}
	dirPath := filepath.Join(tmp, "subdir")
	if err := os.Mkdir(dirPath, 0o700); err != nil {
		t.Fatal(err)
	}

	var (
		pickResult []PickedFile
		pickErr    error
		savePath   string
		saveOK     bool
	)
	env := newTestEnvWith(t, func(o *Options) {
		o.PickFiles = func() ([]PickedFile, error) { return pickResult, pickErr }
		o.PickSaveFile = func(defaultName string) (string, bool) { return savePath, saveOK }
	})
	sys := NewSystem(env.core)

	pickResult = []PickedFile{{Path: filePath}, {Path: dirPath}, {Path: "   "}}
	got, err := sys.PickFiles()
	if err != nil {
		t.Fatalf("pick files: %v", err)
	}
	if len(got) != 1 || got[0].Path != filePath || got[0].Name != "报告.txt" || got[0].Size != int64(len(content)) {
		t.Fatalf("picked = %+v", got)
	}
	if keys := dtoKeys(t, got[0]); strings.Join(keys, ",") != "name,path,size" {
		t.Fatalf("PickedFile keys = %v", keys)
	}

	// 用户取消 → 空切片，不是错误。
	pickResult = nil
	pickErr = nil
	if got, err := sys.PickFiles(); err != nil || len(got) != 0 {
		t.Fatalf("cancel = %+v err=%v", got, err)
	}

	// stat 失败 → INTERNAL「无法读取所选文件」。
	pickResult = []PickedFile{{Path: filepath.Join(tmp, "missing.txt")}}
	if _, err := sys.PickFiles(); err == nil || AsAppError(err).Code != CodeInternal || !strings.Contains(err.Error(), "无法读取所选文件") {
		t.Fatalf("stat failure err = %v", err)
	}

	// 宿主回调错误 → INTERNAL。
	pickResult = nil
	pickErr = errors.New("dialog failure")
	if _, err := sys.PickFiles(); err == nil || AsAppError(err).Code != CodeInternal || !strings.Contains(err.Error(), "无法打开文件选择对话框") {
		t.Fatalf("callback failure err = %v", err)
	}

	// 保存对话框：取消返回 nil。
	saveOK = false
	if p, err := sys.PickSaveFile("report.bin"); err != nil || p != nil {
		t.Fatalf("save cancel = %v err=%v", p, err)
	}
	saveOK = true
	savePath = "  /tmp/report.bin  "
	p, err := sys.PickSaveFile("report.bin")
	if err != nil || p == nil || *p != "/tmp/report.bin" {
		t.Fatalf("save result = %v err=%v", p, err)
	}

	// 新增中文错误文案都有英文映射。
	for _, msg := range []string{
		"当前环境不支持文件选择对话框", "当前环境不支持保存对话框", "无法打开文件选择对话框", "无法读取所选文件",
	} {
		if errorMessagesEN[msg] == "" {
			t.Fatalf("missing EN mapping for %q", msg)
		}
	}
}

func TestProfileNicknamePersistenceValidationAndDisplay(t *testing.T) {
	env := newTestEnv(t)
	env.createVault(t)
	channels := NewChannels(env.core)
	ch, err := channels.Create("昵称信道")
	if err != nil {
		t.Fatalf("create channel: %v", err)
	}
	sys := NewSystem(env.core)

	initial, err := sys.Profile()
	if err != nil || initial.Nickname != "" || initial.ChannelNicknames == nil || len(initial.ChannelNicknames) != 0 {
		t.Fatalf("initial profile = %+v err=%v", initial, err)
	}
	if keys := dtoKeys(t, initial); strings.Join(keys, ",") != "channelNicknames,nickname" {
		t.Fatalf("ProfileSettings keys = %v", keys)
	}

	// 全局昵称：trim + 持久化。
	saved, err := sys.SetProfile("  小明  ")
	if err != nil || saved.Nickname != "小明" {
		t.Fatalf("set profile = %+v err=%v", saved, err)
	}
	raw, err := os.ReadFile(filepath.Join(env.dir, "settings.json"))
	if err != nil || !strings.Contains(string(raw), `"nickname":"小明"`) {
		t.Fatalf("settings.json = %s err=%v", raw, err)
	}

	// 校验：长度与控制字符。
	if _, err := sys.SetProfile(strings.Repeat("字", 33)); err == nil || AsAppError(err).Code != CodeInternal || !strings.Contains(err.Error(), "昵称最多 32 个字符") {
		t.Fatalf("too long err = %v", err)
	}
	if _, err := sys.SetProfile("坏\x01名"); err == nil || AsAppError(err).Code != CodeInternal || !strings.Contains(err.Error(), "昵称不能包含控制字符") {
		t.Fatalf("control char err = %v", err)
	}

	// 按信道覆盖：规范化大写键。
	saved, err = sys.SetChannelNickname(strings.ToLower(ch.ID), " 工作名 ")
	if err != nil || saved.ChannelNicknames[ch.ID] != "工作名" {
		t.Fatalf("set channel nickname = %+v err=%v", saved, err)
	}
	if _, err := sys.SetChannelNickname("bad-channel", "x"); err == nil || AsAppError(err).Code != CodeChannelInvalid {
		t.Fatalf("invalid channel err = %v", err)
	}
	if _, err := sys.SetChannelNickname(ch.ID, strings.Repeat("名", 33)); err == nil || AsAppError(err).Code != CodeInternal {
		t.Fatalf("channel nickname too long err = %v", err)
	}

	// 显示点 1：自己发送的消息 senderName 与历史记录使用有效昵称。
	markTestPeerOnline(env, ch.ID)
	messages := NewMessages(env.core)
	msg, err := messages.Send(ch.ID, "第一条", nil)
	if err != nil {
		t.Fatalf("send: %v", err)
	}
	if msg.SenderName != "工作名" {
		t.Fatalf("channel override senderName = %q", msg.SenderName)
	}
	page, err := messages.History(ch.ID, nil, 10)
	if err != nil || len(page.Items) != 1 || page.Items[0].SenderName != "工作名" {
		t.Fatalf("history = %+v err=%v", page, err)
	}

	// 显示点 2：Members 中 self DisplayName 使用有效昵称。
	members, err := channels.Members(ch.ID)
	if err != nil {
		t.Fatalf("members: %v", err)
	}
	selfID := env.selfID(t)
	foundSelf := false
	for _, m := range members {
		if m.ID == selfID {
			foundSelf = true
			if !m.IsSelf || m.DisplayName != "工作名" {
				t.Fatalf("self member = %+v", m)
			}
		}
	}
	if !foundSelf {
		t.Fatal("self member not returned")
	}

	// 显示点 3：presence 事件中 self DisplayName 使用有效昵称。
	c := env.core
	var presenceSelf []Member
	unsub := env.bus.Subscribe(EventMemberPresence, func(payload any) {
		if m, ok := payload.(map[string]any)["member"].(Member); ok && m.IsSelf {
			presenceSelf = append(presenceSelf, m)
		}
	})
	c.applyRoster(ch.ID, []RosterMember{{
		MemberID:   crypto.MemberID(c.vault.Identity.Ed25519Pub),
		Ed25519Pub: c.vault.Identity.Ed25519Pub,
		X25519Pub:  c.vault.Identity.X25519Pub,
		Status:     1,
	}})
	c.markChannelOffline(ch.ID)
	unsub()
	if len(presenceSelf) == 0 {
		t.Fatal("no self presence events captured")
	}
	for _, m := range presenceSelf {
		if m.DisplayName != "工作名" {
			t.Fatalf("presence self displayName = %q, want 工作名", m.DisplayName)
		}
	}

	// 清除信道覆盖 → 回退全局昵称。
	saved, err = sys.SetChannelNickname(ch.ID, "")
	if err != nil || len(saved.ChannelNicknames) != 0 {
		t.Fatalf("clear channel nickname = %+v err=%v", saved, err)
	}
	markTestPeerOnline(env, ch.ID)
	msg, err = messages.Send(ch.ID, "第二条", nil)
	if err != nil || msg.SenderName != "小明" {
		t.Fatalf("global fallback senderName = %q err=%v", msg.SenderName, err)
	}

	// 保存空全局昵称 → 回退「我」。
	if _, err := sys.SetProfile("  "); err != nil {
		t.Fatalf("clear global: %v", err)
	}
	markTestPeerOnline(env, ch.ID)
	msg, err = messages.Send(ch.ID, "第三条", nil)
	if err != nil || msg.SenderName != "我" {
		t.Fatalf("default senderName = %q err=%v", msg.SenderName, err)
	}

	// 新实例从 settings.json 恢复昵称（空间隔离持久化）。
	if _, err := sys.SetProfile("持久昵称"); err != nil {
		t.Fatalf("set persistent: %v", err)
	}
	if _, err := sys.SetChannelNickname(ch.ID, "持久覆盖"); err != nil {
		t.Fatalf("set persistent override: %v", err)
	}
	core2 := New(Options{Dir: env.dir, Version: "test", Bus: NewBus()})
	if err := core2.Init(); err != nil {
		t.Fatalf("init core2: %v", err)
	}
	defer core2.Close()
	restored, err := NewSystem(core2).Profile()
	if err != nil || restored.Nickname != "持久昵称" || restored.ChannelNicknames[ch.ID] != "持久覆盖" {
		t.Fatalf("restored profile = %+v err=%v", restored, err)
	}
}

func TestProfileSettingsKeepsOtherFields(t *testing.T) {
	env := newTestEnv(t)
	env.createVault(t)
	if _, err := NewVault(env.core).SetAutoLock(5); err != nil {
		t.Fatalf("set auto lock: %v", err)
	}
	if _, err := NewRelay(env.core).UpsertNetwork(NetworkProfileInput{
		Name: "保留", Host: "127.0.0.1", Port: 9443, ChannelID: "ABCDEFGH12345678", Insecure: true,
	}); err != nil {
		t.Fatalf("upsert network: %v", err)
	}
	if _, err := NewSystem(env.core).SetProfile("昵称"); err != nil {
		t.Fatalf("set profile: %v", err)
	}
	raw, err := os.ReadFile(filepath.Join(env.dir, "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	var cfg settingsFile
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatalf("unmarshal settings: %v", err)
	}
	if cfg.AutoLockMinutes != 5 || len(cfg.Networks) != 1 || cfg.Networks[0].Name != "保留" || cfg.Nickname != "昵称" {
		t.Fatalf("settings fields lost: %+v", cfg)
	}
	var _ store.FileRecord
}
