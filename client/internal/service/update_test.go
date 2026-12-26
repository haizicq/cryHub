package service

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCompareVersions(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"v0.2.0", "0.1.0", 1},
		{"0.1.0", "v0.1.0", 0},
		{"0.1.0", "0.1.1", -1},
		{"1.0.0", "0.9.9", 1},
		{"v1.2.3", "1.2", 1},
		{"1.2.3-beta", "1.2.3", -1},
		{"1.2.3", "1.2.3-beta", 1},
	}
	for _, tc := range cases {
		if got := compareVersions(tc.a, tc.b); got != tc.want {
			t.Fatalf("compareVersions(%q, %q) = %d, want %d", tc.a, tc.b, got, tc.want)
		}
	}
}

func TestParseUpdateRepo(t *testing.T) {
	owner, repo, err := parseUpdateRepo("https://gitee.com/team/cryhub.git")
	if err != nil || owner != "team" || repo != "cryhub" {
		t.Fatalf("parse url = %q/%q err=%v", owner, repo, err)
	}
	owner, repo, err = parseUpdateRepo("team/cryhub")
	if err != nil || owner != "team" || repo != "cryhub" {
		t.Fatalf("parse short = %q/%q err=%v", owner, repo, err)
	}
	if _, _, err = parseUpdateRepo("  "); err == nil || !strings.Contains(err.Error(), "尚未配置更新仓库地址") {
		t.Fatalf("empty repo err = %v", err)
	}
}

func TestPickWindowsInstallerAsset(t *testing.T) {
	assets := []giteeAsset{
		{Name: "source.zip"},
		{Name: "cryhub-portable.exe"},
		{Name: "CryHub-Setup-0.2.0.exe"},
	}
	got := pickWindowsInstallerAsset(assets)
	if got == nil || got.Name != "CryHub-Setup-0.2.0.exe" {
		t.Fatalf("picked = %+v", got)
	}
	if got := pickWindowsInstallerAsset([]giteeAsset{{Name: "source.zip"}}); got != nil {
		t.Fatalf("expected nil, got %+v", got)
	}
}

func TestCheckUpdateGiteeSuccess(t *testing.T) {
	const token = "secret-token"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/team/cryhub/releases/latest" {
			t.Errorf("path = %q", r.URL.Path)
		}
		if r.URL.Query().Get("access_token") != token {
			t.Errorf("access_token missing")
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"tag_name":"v0.2.0","name":"CryHub 0.2.0","body":"修复若干问题","created_at":"2026-12-19T10:00:00Z","assets":[{"name":"CryHub-Setup-0.2.0.exe","size":12345,"browser_download_url":"https://gitee.com/team/cryhub/releases/download/v0.2.0/CryHub-Setup-0.2.0.exe"}]}`)
	}))
	defer srv.Close()

	oldBase := updateAPIBase
	oldRepo, oldToken := UpdateWindowsRepo, UpdateWindowsToken
	oldResolver := updateTargetResolver
	defer func() {
		updateAPIBase = oldBase
		UpdateWindowsRepo, UpdateWindowsToken = oldRepo, oldToken
		updateTargetResolver = oldResolver
	}()
	updateAPIBase = srv.URL
	updateTargetResolver = func() UpdateTarget { return UpdateTargetWindows }
	UpdateWindowsRepo = "https://gitee.com/team/cryhub"
	UpdateWindowsToken = token

	env := newTestEnvWith(t, func(o *Options) { o.Version = "0.1.0" })
	sys := NewSystem(env.core)
	info, err := sys.CheckUpdate()
	if err != nil {
		t.Fatalf("check: %v", err)
	}
	if !info.HasUpdate || info.LatestVersion != "v0.2.0" || info.CurrentVersion != "0.1.0" {
		t.Fatalf("info = %+v", info)
	}
	if !info.CanInstall || info.AssetName != "CryHub-Setup-0.2.0.exe" || info.AssetSize != 12345 {
		t.Fatalf("asset info = %+v", info)
	}
	raw, _ := json.Marshal(info)
	if strings.Contains(string(raw), token) || strings.Contains(string(raw), "browser_download_url") {
		t.Fatalf("UpdateInfo leaks download details: %s", raw)
	}
}

func TestCheckUpdateGiteeNotFound(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "not found", http.StatusNotFound)
	}))
	defer srv.Close()

	oldBase := updateAPIBase
	oldRepo := UpdateWindowsRepo
	oldResolver := updateTargetResolver
	defer func() {
		updateAPIBase = oldBase
		UpdateWindowsRepo = oldRepo
		updateTargetResolver = oldResolver
	}()
	updateAPIBase = srv.URL
	updateTargetResolver = func() UpdateTarget { return UpdateTargetWindows }
	UpdateWindowsRepo = "team/cryhub"

	env := newTestEnvWith(t, func(o *Options) { o.Version = "0.1.0" })
	if _, err := NewSystem(env.core).CheckUpdate(); err == nil || !strings.Contains(err.Error(), "未找到更新仓库") {
		t.Fatalf("err = %v", err)
	}
}

func TestDownloadUpdateInstallerProgress(t *testing.T) {
	payload := []byte("fake installer binary")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/octet-stream")
		_, _ = w.Write(payload)
	}))
	defer srv.Close()

	env := newTestEnvWith(t, nil)
	sys := NewSystem(env.core)
	dir := t.TempDir()
	pending := &pendingUpdate{
		info: UpdateInfo{
			LatestVersion: "v0.2.0",
			AssetName:     "CryHub-Setup-0.2.0.exe",
			AssetSize:     int64(len(payload)),
			CanInstall:    true,
		},
		downloadURL: srv.URL + "/download",
		target:      UpdateTargetWindows,
	}
	path, err := sys.downloadUpdateInstallerTo(dir, pending)
	if err != nil {
		t.Fatalf("download: %v", err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read downloaded: %v", err)
	}
	if string(got) != string(payload) {
		t.Fatalf("downloaded = %q", got)
	}
	if filepath.Base(path) != "CryHub-Setup-0.2.0.exe" {
		t.Fatalf("file name = %q", filepath.Base(path))
	}
	waitFor(t, time.Second, func() bool { return env.hasEvent(EventUpdateProgress) }, "update progress event missing")
}

func TestPickMacInstallerAsset(t *testing.T) {
	assets := []giteeAsset{
		{Name: "source.zip", BrowserDownloadURL: "https://x/source.zip"},
		{Name: "CryHub-0.3.0-macos-x64.dmg", BrowserDownloadURL: "https://x/x64.dmg"},
		{Name: "CryHub-0.3.0-macos-arm64.dmg", BrowserDownloadURL: "https://x/arm64.dmg"},
		{Name: "CryHub-0.3.0-macos-x64.pkg", BrowserDownloadURL: "https://x/x64.pkg"},
	}
	if got := pickMacInstallerAsset(assets, false); got == nil || got.Name != "CryHub-0.3.0-macos-x64.dmg" {
		t.Fatalf("intel picked = %+v", got)
	}
	if got := pickMacInstallerAsset(assets, true); got == nil || got.Name != "CryHub-0.3.0-macos-arm64.dmg" {
		t.Fatalf("arm picked = %+v", got)
	}
	// 分仓库可上传不含架构词的通用包名；仍要避开另一架构的包
	generic := []giteeAsset{
		{Name: "CryHub-0.3.0.dmg", BrowserDownloadURL: "https://x/generic.dmg"},
		{Name: "CryHub-0.3.0-arm64.dmg", BrowserDownloadURL: "https://x/arm64.dmg"},
	}
	if got := pickMacInstallerAsset(generic, false); got == nil || got.Name != "CryHub-0.3.0.dmg" {
		t.Fatalf("intel generic picked = %+v", got)
	}
	if got := pickMacInstallerAsset(generic, true); got == nil || got.Name != "CryHub-0.3.0-arm64.dmg" {
		t.Fatalf("arm generic picked = %+v", got)
	}
}

func TestCheckUpdateTargetSpecificRepoTokenAndAsset(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/repos/team/win-repo/releases/latest":
			if r.URL.Query().Get("access_token") != "win-token" {
				t.Errorf("win token missing")
			}
			_, _ = io.WriteString(w, `{"tag_name":"v0.4.0","assets":[{"name":"CryHub-Setup-0.4.0.exe","size":10,"browser_download_url":"https://gitee.com/team/win-repo/releases/download/v0.4.0/CryHub-Setup-0.4.0.exe"}]}`)
		case "/repos/team/mac-intel/releases/latest":
			if r.URL.Query().Get("access_token") != "intel-token" {
				t.Errorf("intel token missing")
			}
			_, _ = io.WriteString(w, `{"tag_name":"v0.4.0","assets":[{"name":"CryHub-0.4.0-macos-x64.dmg","size":20,"browser_download_url":"https://gitee.com/team/mac-intel/releases/download/v0.4.0/CryHub-0.4.0-macos-x64.dmg"},{"name":"CryHub-0.4.0-macos-arm64.dmg","size":21,"browser_download_url":"https://gitee.com/team/mac-intel/releases/download/v0.4.0/CryHub-0.4.0-macos-arm64.dmg"}]}`)
		case "/repos/team/mac-arm/releases/latest":
			if r.URL.Query().Get("access_token") != "arm-token" {
				t.Errorf("arm token missing")
			}
			_, _ = io.WriteString(w, `{"tag_name":"v0.4.0","assets":[{"name":"CryHub-0.4.0-macos-x64.dmg","size":20,"browser_download_url":"https://gitee.com/team/mac-arm/releases/download/v0.4.0/CryHub-0.4.0-macos-x64.dmg"},{"name":"CryHub-0.4.0-macos-arm64.dmg","size":21,"browser_download_url":"https://gitee.com/team/mac-arm/releases/download/v0.4.0/CryHub-0.4.0-macos-arm64.dmg"}]}`)
		default:
			t.Errorf("unexpected path %q", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	oldBase := updateAPIBase
	oldWinRepo, oldWinToken := UpdateWindowsRepo, UpdateWindowsToken
	oldIntelRepo, oldIntelToken := UpdateMacIntelRepo, UpdateMacIntelToken
	oldArmRepo, oldArmToken := UpdateMacARMRepo, UpdateMacARMToken
	oldResolver := updateTargetResolver
	defer func() {
		updateAPIBase = oldBase
		UpdateWindowsRepo, UpdateWindowsToken = oldWinRepo, oldWinToken
		UpdateMacIntelRepo, UpdateMacIntelToken = oldIntelRepo, oldIntelToken
		UpdateMacARMRepo, UpdateMacARMToken = oldArmRepo, oldArmToken
		updateTargetResolver = oldResolver
	}()
	updateAPIBase = srv.URL
	UpdateWindowsRepo, UpdateWindowsToken = "team/win-repo", "win-token"
	UpdateMacIntelRepo, UpdateMacIntelToken = "team/mac-intel", "intel-token"
	UpdateMacARMRepo, UpdateMacARMToken = "team/mac-arm", "arm-token"

	cases := []struct {
		target UpdateTarget
		asset  string
	}{
		{UpdateTargetWindows, "CryHub-Setup-0.4.0.exe"},
		{UpdateTargetMacIntel, "CryHub-0.4.0-macos-x64.dmg"},
		{UpdateTargetMacARM, "CryHub-0.4.0-macos-arm64.dmg"},
	}
	for _, tc := range cases {
		updateTargetResolver = func() UpdateTarget { return tc.target }
		env := newTestEnvWith(t, func(o *Options) { o.Version = "0.1.0" })
		info, err := NewSystem(env.core).CheckUpdate()
		if err != nil {
			t.Fatalf("%s check: %v", tc.target, err)
		}
		if !info.HasUpdate || !info.CanInstall || info.AssetName != tc.asset {
			t.Fatalf("%s info = %+v", tc.target, info)
		}
	}
}
