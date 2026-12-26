package service

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeClipboard struct {
	mu   sync.Mutex
	text string
}

func (c *fakeClipboard) read() (string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.text, true
}

func (c *fakeClipboard) write(text string) bool {
	c.mu.Lock()
	c.text = text
	c.mu.Unlock()
	return true
}

func (c *fakeClipboard) set(text string) {
	c.mu.Lock()
	c.text = text
	c.mu.Unlock()
}

func (c *fakeClipboard) get() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.text
}

func newSystemEnv(t *testing.T, mutate func(*Options)) (*testEnv, *System) {
	t.Helper()
	env := newTestEnvWith(t, func(o *Options) {
		o.ClipboardNormalTTL = 40 * time.Millisecond
		o.ClipboardSensitiveTTL = 80 * time.Millisecond
		if mutate != nil {
			mutate(o)
		}
	})
	return env, NewSystem(env.core)
}

func TestClipboardAutoClearOnlyWhenUnchanged(t *testing.T) {
	clip := &fakeClipboard{}
	env, sys := newSystemEnv(t, func(o *Options) {
		o.ClipboardRead = clip.read
		o.ClipboardWrite = clip.write
	})

	state, err := sys.ClipboardCopy("邀请链接等同密钥", true)
	if err != nil {
		t.Fatalf("clipboard copy: %v", err)
	}
	if !state.Pending || !state.Sensitive || state.ClearAt == nil {
		t.Fatalf("unexpected state: %+v", state)
	}
	if clip.get() != "邀请链接等同密钥" {
		t.Fatalf("clipboard not written: %q", clip.get())
	}
	waitFor(t, time.Second, func() bool {
		return env.hasEvent(EventClipboardCleared) && clip.get() == ""
	}, "clipboard should be cleared after sensitive TTL")
	if again, _ := sys.ClipboardState(); again.Pending {
		t.Fatalf("state should not be pending after clear: %+v", again)
	}
}

func TestClipboardContentChangedKeepsUserText(t *testing.T) {
	clip := &fakeClipboard{}
	env, sys := newSystemEnv(t, func(o *Options) {
		o.ClipboardRead = clip.read
		o.ClipboardWrite = clip.write
	})
	if _, err := sys.ClipboardCopy("SAS 1234-5678", false); err != nil {
		t.Fatalf("copy: %v", err)
	}
	clip.set("用户后来复制的其他内容")
	waitFor(t, time.Second, func() bool { return env.hasEvent(EventClipboardCleared) }, "clear event missing")
	if clip.get() != "用户后来复制的其他内容" {
		t.Fatalf("user text must not be cleared: %q", clip.get())
	}
}

func TestClipboardCancel(t *testing.T) {
	clip := &fakeClipboard{text: "before"}
	env, sys := newSystemEnv(t, func(o *Options) {
		o.ClipboardRead = clip.read
		o.ClipboardWrite = clip.write
	})
	if _, err := sys.ClipboardCopy("指纹 3F9A", false); err != nil {
		t.Fatalf("copy: %v", err)
	}
	state, err := sys.ClipboardCancel()
	if err != nil || state.Pending {
		t.Fatalf("cancel = %+v, err=%v", state, err)
	}
	if !env.hasEvent(EventClipboardCleared) {
		t.Fatal("cancel should emit clipboard:cleared")
	}
	time.Sleep(80 * time.Millisecond)
	if clip.get() != "指纹 3F9A" {
		t.Fatalf("canceled clear must leave clipboard untouched: %q", clip.get())
	}
}

func TestScreenshotProtectionUnsupportedIsExplicit(t *testing.T) {
	_, sys := newSystemEnv(t, nil)
	state, err := sys.SetScreenshotProtection(true)
	if err != nil {
		t.Fatalf("set: %v", err)
	}
	if state.Supported || state.Enabled {
		t.Fatalf("unsupported platform must report supported=false: %+v", state)
	}
}

func TestScreenshotProtectionTogglePersists(t *testing.T) {
	applied := false
	env, sys := newSystemEnv(t, func(o *Options) {
		o.ContentProtectionSupported = true
		o.SetContentProtection = func(enabled bool) bool {
			applied = enabled
			return true
		}
	})
	state, err := sys.SetScreenshotProtection(true)
	if err != nil {
		t.Fatalf("set: %v", err)
	}
	if !state.Enabled || !state.Supported || !applied {
		t.Fatalf("unexpected state: %+v, applied=%v", state, applied)
	}
	raw, err := os.ReadFile(filepath.Join(env.dir, "settings.json"))
	if err != nil {
		t.Fatalf("settings missing: %v", err)
	}
	if !containsAll(string(raw), `"screenshotProtection":true`) {
		t.Fatalf("settings not persisted: %s", raw)
	}
	// 再次点击关闭：必须回到 false 并持久化（回归：之前始终返回 true 导致开关关不掉）
	state, err = sys.SetScreenshotProtection(false)
	if err != nil {
		t.Fatalf("disable: %v", err)
	}
	if state.Enabled || !state.Supported || applied {
		t.Fatalf("disable should turn off: %+v, applied=%v", state, applied)
	}
	raw, err = os.ReadFile(filepath.Join(env.dir, "settings.json"))
	if err != nil {
		t.Fatalf("settings missing: %v", err)
	}
	if !containsAll(string(raw), `"screenshotProtection":false`) {
		t.Fatalf("disabled state not persisted: %s", raw)
	}
}

func TestSavePastedImageWritesPreviewTempFile(t *testing.T) {
	env, sys := newSystemEnv(t, nil)
	// 1x1 透明 PNG
	dataURL := "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII="
	picked, err := sys.SavePastedImage(dataURL, "image/png", "截图-20261223-101010.png")
	if err != nil {
		t.Fatalf("save pasted image: %v", err)
	}
	if picked.Path == "" || picked.Name != "截图-20261223-101010.png" || picked.Size <= 0 {
		t.Fatalf("picked = %+v", picked)
	}
	if _, statErr := os.Stat(picked.Path); statErr != nil {
		t.Fatalf("temp file missing: %v", statErr)
	}
	if !strings.HasPrefix(picked.Path, env.core.preview.spaceDir(defaultSpaceID)) {
		t.Fatalf("temp path not in preview cache: %s", picked.Path)
	}
	if _, err := sys.SavePastedImage("data:text/plain;base64,aGVsbG8=", "text/plain", "a.txt"); err == nil {
		t.Fatal("non-image paste must be rejected")
	}
}

func TestNotificationsNativeAndFallback(t *testing.T) {
	var got []string
	env, sys := newSystemEnv(t, func(o *Options) {
		o.NativeNotify = func(title, body string) bool {
			got = append(got, title+"|"+body)
			return false
		}
	})
	result, err := sys.Notify(NotifyRequest{Title: "CryHub", Body: "收到一条新消息"})
	if err != nil {
		t.Fatalf("notify: %v", err)
	}
	if result.Shown || result.Transport != "in-app" {
		t.Fatalf("unexpected result: %+v", result)
	}
	if !env.hasEvent(EventNotifyShow) {
		t.Fatal("fallback must emit notify:show")
	}
	if len(got) != 1 {
		t.Fatalf("native notifier not called: %v", got)
	}

	if _, err := sys.SetNotificationsEnabled(false); err != nil {
		t.Fatalf("disable: %v", err)
	}
	result, _ = sys.Notify(NotifyRequest{Title: "CryHub", Body: "x"})
	if result.Transport != "none" || result.Shown {
		t.Fatalf("disabled notify result: %+v", result)
	}
	if len(got) != 1 {
		t.Fatalf("disabled must not call native notifier: %v", got)
	}
}

func TestNotificationSettingsPersistAcrossRestart(t *testing.T) {
	env, sys := newSystemEnv(t, nil)
	if _, err := sys.SetNotificationsEnabled(false); err != nil {
		t.Fatalf("disable: %v", err)
	}
	core2 := New(Options{Dir: env.dir, Bus: NewBus(), Dialer: &fakeDialer{}})
	if err := core2.Init(); err != nil {
		t.Fatalf("init: %v", err)
	}
	defer core2.Close()
	state, err := NewSystem(core2).Notifications()
	if err != nil || state.Enabled {
		t.Fatalf("notifications = %+v, err=%v", state, err)
	}
}

func containsAll(haystack string, needles ...string) bool {
	for _, needle := range needles {
		found := false
		for i := 0; i+len(needle) <= len(haystack); i++ {
			if haystack[i:i+len(needle)] == needle {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}
