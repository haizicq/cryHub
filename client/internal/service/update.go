package service

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// UpdateInfo 对应前端 UpdateInfo：版本检查结果（不包含令牌或带令牌的下载地址）。
type UpdateInfo struct {
	CurrentVersion string `json:"currentVersion"`
	LatestVersion  string `json:"latestVersion"`
	HasUpdate      bool   `json:"hasUpdate"`
	Title          string `json:"title"`
	Notes          string `json:"notes"`
	PublishedAt    string `json:"publishedAt"`
	AssetName      string `json:"assetName"`
	AssetSize      int64  `json:"assetSize"`
	CanInstall     bool   `json:"canInstall"`
	CheckedAt      int64  `json:"checkedAt"`
}

// UpdateProgress 是 update:progress 事件的 payload（只含下载/安装进度）。
type UpdateProgress struct {
	Phase      string `json:"phase"` // downloading | installing
	Downloaded int64  `json:"downloaded"`
	Total      int64  `json:"total"`
	Percent    int    `json:"percent"`
}

type giteeRelease struct {
	TagName    string       `json:"tag_name"`
	Name       string       `json:"name"`
	Body       string       `json:"body"`
	CreatedAt  string       `json:"created_at"`
	Prerelease bool         `json:"prerelease"`
	Assets     []giteeAsset `json:"assets"`
}

type giteeAsset struct {
	Name               string `json:"name"`
	Size               int64  `json:"size"`
	BrowserDownloadURL string `json:"browser_download_url"`
}

type pendingUpdate struct {
	info        UpdateInfo
	downloadURL string
	// token 为当前目标环境对应仓库的只读令牌（仅内存持有，不下发前端/不写日志）。
	token  string
	target UpdateTarget
}

// updateAPIBase 默认是 Gitee API v5；单元测试可替换为 httptest 地址。
var updateAPIBase = "https://gitee.com/api/v5"

const (
	msgUpdateNotConfigured = "当前平台尚未配置更新仓库地址，请按 README「版本更新配置」填写 client/internal/service/update_config.go 对应平台变量"
	msgUpdateNetwork       = "无法连接 Gitee 更新服务，请检查网络后重试"
	msgUpdateUnauthorized  = "Gitee 令牌无效或无权访问更新仓库"
	msgUpdateNotFound      = "未找到更新仓库或尚未发布正式版本"
	msgUpdateRateLimited   = "Gitee 请求过于频繁，请稍后再试"
	msgUpdateBadResponse   = "无法解析 Gitee 返回的版本信息"
	msgUpdateAssetMissing  = "该版本暂未提供当前平台的安装包"
	msgUpdateDownloadBusy  = "更新正在下载中，请稍候"
	msgUpdateUpToDate      = "当前已是最新版本，无需更新"
	msgUpdateDownloadFail  = "下载更新失败，请稍后重试"
	msgUpdateWriteFail     = "更新安装包写入失败"
	msgUpdateIncomplete    = "更新安装包下载不完整，请重试"
	msgUpdateLaunchFail    = "启动更新安装程序失败"
	msgUpdateUnsupported   = "当前平台不支持下载并安装更新（仅支持 Windows 与 macOS）"
)

// CheckUpdate 查询 Gitee 最新发行版并判断是否有新版本。
func (s *System) CheckUpdate() (UpdateInfo, error) {
	s.core.Touch()
	info, pending, err := fetchLatestUpdate(s.core.opts.Version)
	if err != nil {
		return UpdateInfo{}, err
	}
	s.updateMu.Lock()
	if info.HasUpdate && pending != nil {
		s.updatePending = pending
	} else {
		s.updatePending = nil
	}
	s.updateMu.Unlock()
	return info, nil
}

// DownloadUpdate 下载当前平台最新版安装包，启动安装/打开安装介质并退出当前客户端。
func (s *System) DownloadUpdate() error {
	s.core.Touch()
	if runtime.GOOS != "windows" && runtime.GOOS != "darwin" {
		return NewAppError(CodeInternal, msgUpdateUnsupported)
	}

	s.updateMu.Lock()
	if s.updateBusy {
		s.updateMu.Unlock()
		return NewAppError(CodeInternal, msgUpdateDownloadBusy)
	}
	pending := s.updatePending
	s.updateMu.Unlock()

	if pending == nil || !pending.info.HasUpdate || !pending.info.CanInstall {
		info, latest, err := fetchLatestUpdate(s.core.opts.Version)
		if err != nil {
			return err
		}
		if !info.HasUpdate {
			return NewAppError(CodeInternal, msgUpdateUpToDate)
		}
		if !info.CanInstall || latest == nil {
			return NewAppError(CodeInternal, msgUpdateAssetMissing)
		}
		pending = latest
	}

	s.updateMu.Lock()
	if s.updateBusy {
		s.updateMu.Unlock()
		return NewAppError(CodeInternal, msgUpdateDownloadBusy)
	}
	s.updateBusy = true
	s.updatePending = pending
	s.updateMu.Unlock()

	fail := func(err error) error {
		s.updateMu.Lock()
		s.updateBusy = false
		s.updateMu.Unlock()
		return err
	}

	installerPath, err := s.downloadUpdateInstaller(pending)
	if err != nil {
		return fail(err)
	}

	s.core.bus.Emit(EventUpdateProgress, UpdateProgress{
		Phase:      "installing",
		Downloaded: pending.info.AssetSize,
		Total:      pending.info.AssetSize,
		Percent:    100,
	})
	if err := launchUpdateInstaller(installerPath, pending.target); err != nil {
		return fail(NewAppError(CodeInternal, msgUpdateLaunchFail))
	}
	if s.core.opts.QuitApp != nil {
		go func() {
			time.Sleep(800 * time.Millisecond)
			s.core.opts.QuitApp()
		}()
	}
	return nil
}

func fetchLatestUpdate(currentVersion string) (UpdateInfo, *pendingUpdate, error) {
	target := updateTargetResolver()
	repoRaw, token := updateConfigForTarget(target)
	owner, repo, err := parseUpdateRepo(repoRaw)
	if err != nil {
		return UpdateInfo{}, nil, err
	}
	endpoint := strings.TrimRight(updateAPIBase, "/") +
		"/repos/" + url.PathEscape(owner) + "/" + url.PathEscape(repo) + "/releases/latest"
	query := url.Values{}
	if token != "" {
		query.Set("access_token", token)
	}
	if encoded := query.Encode(); encoded != "" {
		endpoint += "?" + encoded
	}

	req, err := http.NewRequest(http.MethodGet, endpoint, nil)
	if err != nil {
		return UpdateInfo{}, nil, NewAppError(CodeInternal, msgUpdateNetwork)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "CryHub-Client")
	client := &http.Client{Timeout: 20 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return UpdateInfo{}, nil, NewAppError(CodeInternal, msgUpdateNetwork)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return UpdateInfo{}, nil, giteeStatusError(resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return UpdateInfo{}, nil, NewAppError(CodeInternal, msgUpdateBadResponse)
	}
	var release giteeRelease
	if err := json.Unmarshal(body, &release); err != nil {
		return UpdateInfo{}, nil, NewAppError(CodeInternal, msgUpdateBadResponse)
	}
	tag := strings.TrimSpace(release.TagName)
	if tag == "" {
		return UpdateInfo{}, nil, NewAppError(CodeInternal, msgUpdateBadResponse)
	}

	info := UpdateInfo{
		CurrentVersion: currentVersion,
		LatestVersion:  tag,
		HasUpdate:      compareVersions(tag, currentVersion) > 0,
		Title:          strings.TrimSpace(release.Name),
		Notes:          strings.TrimSpace(release.Body),
		PublishedAt:    strings.TrimSpace(release.CreatedAt),
		CheckedAt:      time.Now().UnixMilli(),
	}
	asset := pickUpdateAsset(release.Assets, target)
	if asset != nil {
		info.AssetName = strings.TrimSpace(asset.Name)
		info.AssetSize = asset.Size
		info.CanInstall = strings.TrimSpace(asset.BrowserDownloadURL) != ""
	}
	if !info.HasUpdate || !info.CanInstall || asset == nil {
		return info, nil, nil
	}
	return info, &pendingUpdate{
		info:        info,
		downloadURL: strings.TrimSpace(asset.BrowserDownloadURL),
		token:       token,
		target:      target,
	}, nil
}

func giteeStatusError(status int) *AppError {
	switch status {
	case http.StatusUnauthorized, http.StatusForbidden:
		return NewAppError(CodeInternal, msgUpdateUnauthorized)
	case http.StatusNotFound:
		return NewAppError(CodeInternal, msgUpdateNotFound)
	case http.StatusTooManyRequests:
		return NewAppError(CodeRateLimited, msgUpdateRateLimited)
	default:
		return NewAppError(CodeInternal, fmt.Sprintf("Gitee 更新服务返回异常（HTTP %d）", status))
	}
}

func (s *System) downloadUpdateInstaller(pending *pendingUpdate) (string, error) {
	dir := filepath.Join(os.TempDir(), "CryHub", "updates")
	return s.downloadUpdateInstallerTo(dir, pending)
}

func (s *System) downloadUpdateInstallerTo(dir string, pending *pendingUpdate) (string, error) {
	if pending == nil || pending.downloadURL == "" {
		return "", NewAppError(CodeInternal, msgUpdateAssetMissing)
	}
	endpoint := pending.downloadURL
	if token := strings.TrimSpace(pending.token); token != "" {
		parsed, err := url.Parse(endpoint)
		if err != nil {
			return "", NewAppError(CodeInternal, msgUpdateDownloadFail)
		}
		query := parsed.Query()
		if query.Get("access_token") == "" {
			query.Set("access_token", token)
			parsed.RawQuery = query.Encode()
		}
		endpoint = parsed.String()
	}

	client := &http.Client{Timeout: 30 * time.Minute}
	resp, err := client.Get(endpoint)
	if err != nil {
		return "", NewAppError(CodeInternal, msgUpdateDownloadFail)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", giteeStatusError(resp.StatusCode)
	}
	total := resp.ContentLength
	if total <= 0 {
		total = pending.info.AssetSize
	}

	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", NewAppError(CodeInternal, "无法创建更新缓存目录")
	}
	target := pending.target
	if target == UpdateTargetUnknown {
		target = updateTargetResolver()
	}
	name := filepath.Base(strings.TrimSpace(pending.info.AssetName))
	if !validUpdateAssetName(name, target) {
		name = defaultUpdateAssetName(pending.info.LatestVersion, target)
	}
	finalPath := filepath.Join(dir, name)

	tmp, err := os.CreateTemp(dir, "*.part")
	if err != nil {
		return "", NewAppError(CodeInternal, "无法创建更新缓存目录")
	}
	tmpPath := tmp.Name()
	complete := false
	defer func() {
		_ = tmp.Close()
		if !complete {
			_ = os.Remove(tmpPath)
		}
	}()

	buf := make([]byte, 32*1024)
	var written int64
	lastEmit := time.Time{}
	for {
		n, readErr := resp.Body.Read(buf)
		if n > 0 {
			if _, writeErr := tmp.Write(buf[:n]); writeErr != nil {
				return "", NewAppError(CodeInternal, msgUpdateWriteFail)
			}
			written += int64(n)
			now := time.Now()
			if lastEmit.IsZero() || now.Sub(lastEmit) >= 150*time.Millisecond || (total > 0 && written >= total) {
				s.emitUpdateProgress(written, total)
				lastEmit = now
			}
		}
		if readErr != nil {
			if readErr == io.EOF {
				break
			}
			return "", NewAppError(CodeInternal, msgUpdateDownloadFail)
		}
	}
	if err := tmp.Close(); err != nil {
		return "", NewAppError(CodeInternal, msgUpdateWriteFail)
	}
	if written == 0 {
		return "", NewAppError(CodeInternal, msgUpdateDownloadFail)
	}
	if total > 0 && written != total {
		return "", NewAppError(CodeInternal, msgUpdateIncomplete)
	}
	_ = os.Remove(finalPath)
	if err := os.Rename(tmpPath, finalPath); err != nil {
		return "", NewAppError(CodeInternal, msgUpdateWriteFail)
	}
	complete = true
	s.emitUpdateProgress(written, total)
	return finalPath, nil
}

func (s *System) emitUpdateProgress(downloaded, total int64) {
	percent := 0
	if total > 0 {
		percent = int(downloaded * 100 / total)
		if percent > 100 {
			percent = 100
		}
	}
	s.core.bus.Emit(EventUpdateProgress, UpdateProgress{
		Phase:      "downloading",
		Downloaded: downloaded,
		Total:      total,
		Percent:    percent,
	})
}

func launchUpdateInstaller(installerPath string, target UpdateTarget) error {
	if target == UpdateTargetUnknown {
		target = updateTargetResolver()
	}
	if target == UpdateTargetMacIntel || target == UpdateTargetMacARM {
		// macOS：用系统默认方式打开 .dmg/.pkg/.zip（挂载镜像或启动安装向导）。
		cmd := exec.Command("open", installerPath)
		if err := cmd.Start(); err != nil {
			return err
		}
		go func() { _ = cmd.Wait() }()
		return nil
	}
	args := []string{
		"/SILENT",
		"/SUPPRESSMSGBOXES",
		"/NORESTART",
		"/CLOSEAPPLICATIONS",
		"/FORCECLOSEAPPLICATIONS",
		"/RELAUNCH",
	}
	// 已安装版本升级时显式沿用当前程序目录，避免安装器回退到默认 C 盘目录。
	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(exe)
		if _, statErr := os.Stat(filepath.Join(dir, "unins000.exe")); statErr == nil {
			args = append(args, "/DIR="+dir)
		}
	}
	cmd := exec.Command(installerPath, args...)
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}

func sanitizeVersion(version string) string {
	version = strings.TrimSpace(version)
	if version == "" {
		return "latest"
	}
	var b strings.Builder
	for _, r := range version {
		switch {
		case r >= '0' && r <= '9', r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r == '.', r == '-', r == '_':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	out := strings.Trim(b.String(), "._-")
	if out == "" {
		return "latest"
	}
	return out
}

// parseUpdateRepo 支持完整 Gitee 链接或 owner/repo；未配置返回可读错误。
func parseUpdateRepo(raw string) (string, string, error) {
	value := strings.TrimSpace(raw)
	if value == "" {
		return "", "", NewAppError(CodeInternal, msgUpdateNotConfigured)
	}
	value = strings.TrimSuffix(value, ".git")
	if strings.Contains(value, "://") {
		parsed, err := url.Parse(value)
		if err != nil {
			return "", "", NewAppError(CodeInternal, "更新仓库地址格式无效（应类似 https://gitee.com/owner/repo）")
		}
		value = strings.Trim(parsed.Path, "/")
	}
	parts := strings.Split(strings.Trim(value, "/"), "/")
	if len(parts) < 2 || strings.TrimSpace(parts[0]) == "" || strings.TrimSpace(parts[1]) == "" {
		return "", "", NewAppError(CodeInternal, "更新仓库地址格式无效（应类似 https://gitee.com/owner/repo）")
	}
	return strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1]), nil
}

// pickUpdateAsset 按目标平台/芯片选择发行版附件。
func pickUpdateAsset(assets []giteeAsset, target UpdateTarget) *giteeAsset {
	switch target {
	case UpdateTargetWindows:
		return pickWindowsInstallerAsset(assets)
	case UpdateTargetMacIntel:
		return pickMacInstallerAsset(assets, false)
	case UpdateTargetMacARM:
		return pickMacInstallerAsset(assets, true)
	default:
		return nil
	}
}

func containsAnyFold(value string, needles ...string) bool {
	for _, n := range needles {
		if strings.Contains(value, n) {
			return true
		}
	}
	return false
}

// pickMacInstallerAsset 选择 macOS 安装包：优先 .dmg > .pkg > .zip；
// Intel 与 Apple Silicon（M 系列）分别匹配架构标记并互相排斥；
// 仓库按芯片拆分且包名不含架构词时，也可选到通用命名的安装包。
func pickMacInstallerAsset(assets []giteeAsset, arm bool) *giteeAsset {
	var best *giteeAsset
	bestScore := -1
	for i := range assets {
		name := strings.TrimSpace(assets[i].Name)
		if name == "" || strings.TrimSpace(assets[i].BrowserDownloadURL) == "" {
			continue
		}
		lower := strings.ToLower(name)
		extScore := 0
		switch {
		case strings.HasSuffix(lower, ".dmg"):
			extScore = 3
		case strings.HasSuffix(lower, ".pkg"):
			extScore = 2
		case strings.HasSuffix(lower, ".zip"):
			extScore = 1
		default:
			continue
		}
		if strings.Contains(lower, "source") || strings.Contains(lower, "src") {
			continue
		}
		isARM := containsAnyFold(lower, "arm64", "aarch64", "apple-silicon", "apple_silicon", "apple silicon", "macos-arm", "mac-arm")
		isIntel := containsAnyFold(lower, "x64", "amd64", "x86_64", "intel", "macos-intel", "mac-x64")
		if arm && isIntel {
			continue
		}
		if !arm && isARM {
			continue
		}
		score := extScore * 10
		if (arm && isARM) || (!arm && isIntel) {
			score += 6
		}
		if containsAnyFold(lower, "mac", "darwin", "osx") {
			score += 2
		}
		if strings.Contains(lower, "cryhub") {
			score += 1
		}
		if score > bestScore {
			bestScore = score
			best = &assets[i]
		}
	}
	return best
}

func validUpdateAssetName(name string, target UpdateTarget) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	if lower == "" || lower == "." || lower == ".." {
		return false
	}
	switch target {
	case UpdateTargetWindows:
		return strings.HasSuffix(lower, ".exe")
	case UpdateTargetMacIntel, UpdateTargetMacARM:
		return strings.HasSuffix(lower, ".dmg") || strings.HasSuffix(lower, ".pkg") || strings.HasSuffix(lower, ".zip")
	default:
		return strings.HasSuffix(lower, ".exe") || strings.HasSuffix(lower, ".dmg") || strings.HasSuffix(lower, ".pkg") || strings.HasSuffix(lower, ".zip")
	}
}

func defaultUpdateAssetName(version string, target UpdateTarget) string {
	v := sanitizeVersion(version)
	switch target {
	case UpdateTargetMacIntel:
		return fmt.Sprintf("CryHub-%s-macos-x64.dmg", v)
	case UpdateTargetMacARM:
		return fmt.Sprintf("CryHub-%s-macos-arm64.dmg", v)
	default:
		return fmt.Sprintf("CryHub-Setup-%s.exe", v)
	}
}

// pickWindowsInstallerAsset 优先选择 setup .exe，其次任意 .exe。
func pickWindowsInstallerAsset(assets []giteeAsset) *giteeAsset {
	for i := range assets {
		lower := strings.ToLower(strings.TrimSpace(assets[i].Name))
		if strings.HasSuffix(lower, ".exe") && strings.Contains(lower, "setup") {
			return &assets[i]
		}
	}
	for i := range assets {
		lower := strings.ToLower(strings.TrimSpace(assets[i].Name))
		if strings.HasSuffix(lower, ".exe") {
			return &assets[i]
		}
	}
	return nil
}

// compareVersions 比较两个版本号（忽略 v/V 前缀）：a>b 返回 1，a<b 返回 -1，相等返回 0。
func compareVersions(a, b string) int {
	coreA, preA := splitVersion(a)
	coreB, preB := splitVersion(b)
	n := len(coreA)
	if len(coreB) > n {
		n = len(coreB)
	}
	for i := 0; i < n; i++ {
		var ai, bi int
		if i < len(coreA) {
			ai = coreA[i]
		}
		if i < len(coreB) {
			bi = coreB[i]
		}
		if ai != bi {
			if ai > bi {
				return 1
			}
			return -1
		}
	}
	if preA == preB {
		return 0
	}
	if preA == "" {
		return 1
	}
	if preB == "" {
		return -1
	}
	if preA > preB {
		return 1
	}
	return -1
}

func splitVersion(version string) ([]int, string) {
	value := strings.TrimSpace(version)
	value = strings.TrimPrefix(strings.TrimPrefix(value, "v"), "V")
	prerelease := ""
	if idx := strings.IndexAny(value, "-+"); idx >= 0 {
		prerelease = value[idx+1:]
		value = value[:idx]
	}
	parts := strings.Split(value, ".")
	nums := make([]int, 0, len(parts))
	for _, part := range parts {
		digits := ""
		for _, r := range part {
			if r < '0' || r > '9' {
				break
			}
			digits += string(r)
		}
		n, _ := strconv.Atoi(digits)
		nums = append(nums, n)
	}
	return nums, prerelease
}
