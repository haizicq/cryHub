package service

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"cryhub/shared/crypto"
	"cryhub/shared/wire"
)

// ---- DTO（docs/09 §3，v1.2.0 只增） ----

// ClipboardState 描述剪贴板自动清除的待执行状态（不含剪贴板内容）。
type ClipboardState struct {
	Pending   bool   `json:"pending"`
	Sensitive bool   `json:"sensitive"`
	ClearAt   *int64 `json:"clearAt"`
}

// ScreenshotProtectionState 是截屏防护开关与平台能力。
type ScreenshotProtectionState struct {
	Enabled   bool `json:"enabled"`
	Supported bool `json:"supported"`
}

// NotifyRequest 是一条通知请求；不包含消息正文或任何密钥。
type NotifyRequest struct {
	Title     string  `json:"title"`
	Body      string  `json:"body"`
	ChannelID *string `json:"channelId"`
	// PeerID 是单聊对端 memberID；群聊为 nil。
	PeerID    *string `json:"peerId"`
	MessageID *string `json:"messageId"`
}

// NotifyResult 说明通知实际走了哪条通道。
type NotifyResult struct {
	Shown     bool    `json:"shown"`
	Transport string  `json:"transport"` // native | in-app | none
	Reason    *string `json:"reason"`
}

// NotificationSettings 是通知总开关。
type NotificationSettings struct {
	Enabled bool `json:"enabled"`
}

// ClipboardClearedEvent 是 `clipboard:cleared` 的 payload。
type ClipboardClearedEvent struct {
	Cleared bool   `json:"cleared"`
	Reason  string `json:"reason"` // timeout | canceled | content-changed
}

// System 实现 docs/09 §2 的 SystemApi：剪贴板、截屏防护、系统通知。
// 只操做宿主能力与设置，不触碰 vault 密钥与消息正文。
type System struct {
	core *Core

	mu            sync.Mutex
	clipHash      []byte
	clipSensitive bool
	clipClearAt   int64
	clipTimer     *time.Timer
	clipPending   bool
	clipGen       uint64

	// 版本更新检查/下载状态。
	updateMu      sync.Mutex
	updatePending *pendingUpdate
	updateBusy    bool
}

// NewSystem 构造系统能力服务。
func NewSystem(core *Core) *System { return &System{core: core} }

// ClipboardCopy 写入剪贴板并启动自动清除。
// sensitive=true 用 60s，否则 30s（docs/06 §13）；到期前按 BLAKE3 比对内容，
// 只有内容未被用户改写才清空；文本本身不保存、不写日志。
func (s *System) ClipboardCopy(text string, sensitive bool) (ClipboardState, error) {
	s.core.Touch()
	if s.core.opts.ClipboardWrite == nil || s.core.opts.ClipboardRead == nil {
		return ClipboardState{}, NewAppError(CodeInternal, "当前环境不支持剪贴板操作")
	}
	if text == "" {
		return ClipboardState{}, NewAppError(CodeInternal, "剪贴板内容为空")
	}
	if !s.core.opts.ClipboardWrite(text) {
		return ClipboardState{}, NewAppError(CodeInternal, "写入剪贴板失败")
	}
	ttl := s.core.opts.ClipboardNormalTTL
	if sensitive {
		ttl = s.core.opts.ClipboardSensitiveTTL
	}
	clearAt := s.core.opts.Now().Add(ttl).UnixMilli()
	hash := crypto.B3([]byte(text))

	s.mu.Lock()
	if s.clipTimer != nil {
		s.clipTimer.Stop()
	}
	s.clipGen++
	gen := s.clipGen
	s.clipHash = hash
	s.clipSensitive = sensitive
	s.clipClearAt = clearAt
	s.clipPending = true
	s.clipTimer = time.AfterFunc(ttl, func() { s.clearIfUnchanged(gen) })
	s.mu.Unlock()
	return s.state(), nil
}

// ClipboardCancel 撤销自动清除（用户点“撤销”时调用）。
func (s *System) ClipboardCancel() (ClipboardState, error) {
	s.core.Touch()
	s.mu.Lock()
	if s.clipTimer != nil {
		s.clipTimer.Stop()
		s.clipTimer = nil
	}
	s.clipGen++
	wasPending := s.clipPending
	s.clipPending = false
	s.clipHash = nil
	s.clipClearAt = 0
	s.mu.Unlock()
	if wasPending {
		s.core.bus.Emit(EventClipboardCleared, ClipboardClearedEvent{Cleared: false, Reason: "canceled"})
	}
	return s.state(), nil
}

// ClipboardState 返回当前自动清除状态。
func (s *System) ClipboardState() (ClipboardState, error) {
	s.core.Touch()
	return s.state(), nil
}

func (s *System) state() ClipboardState {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := ClipboardState{Pending: s.clipPending, Sensitive: s.clipSensitive}
	if s.clipPending {
		at := s.clipClearAt
		out.ClearAt = &at
	}
	return out
}

func (s *System) clearIfUnchanged(gen uint64) {
	read := s.core.opts.ClipboardRead
	write := s.core.opts.ClipboardWrite
	if read == nil || write == nil {
		return
	}
	s.mu.Lock()
	if s.clipGen != gen {
		s.mu.Unlock()
		return // 已被更新的复制/取消取代
	}
	hash := s.clipHash
	pending := s.clipPending
	s.mu.Unlock()
	if !pending || len(hash) == 0 {
		return
	}
	text, ok := read()
	if !ok || !equalHash(crypto.B3([]byte(text)), hash) {
		s.finishClear(gen, false, "content-changed")
		return
	}
	s.mu.Lock()
	if s.clipGen != gen {
		s.mu.Unlock()
		return
	}
	s.mu.Unlock()
	if text != "" {
		write("")
	}
	s.finishClear(gen, true, "timeout")
}

func equalHash(a, b []byte) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func (s *System) finishClear(gen uint64, cleared bool, reason string) {
	s.mu.Lock()
	if s.clipGen != gen {
		s.mu.Unlock()
		return
	}
	s.clipHash = nil
	s.clipPending = false
	s.clipClearAt = 0
	s.clipTimer = nil
	s.mu.Unlock()
	s.core.bus.Emit(EventClipboardCleared, ClipboardClearedEvent{Cleared: cleared, Reason: reason})
}

// ScreenshotProtection 返回当前开关与平台能力。
func (s *System) ScreenshotProtection() (ScreenshotProtectionState, error) {
	s.core.Touch()
	s.core.mu.Lock()
	enabled := s.core.screenshot
	s.core.mu.Unlock()
	return ScreenshotProtectionState{Enabled: enabled, Supported: s.core.opts.ContentProtectionSupported && s.core.opts.SetContentProtection != nil}, nil
}

// SetScreenshotProtection 切换截屏防护并持久化；平台不支持时返回 supported=false 且不报错。
func (s *System) SetScreenshotProtection(enabled bool) (ScreenshotProtectionState, error) {
	s.core.Touch()
	supported := s.core.opts.ContentProtectionSupported && s.core.opts.SetContentProtection != nil
	applied := false
	if supported {
		// 回调返回“宿主调用是否成功”；最终状态应为请求的 enabled（关闭时必须能回到 false）。
		if ok := s.core.opts.SetContentProtection(enabled); ok {
			applied = enabled
		}
	}
	s.core.mu.Lock()
	s.core.screenshot = applied
	s.core.mu.Unlock()
	_ = s.core.writeSettings(func(cfg *settingsFile) { cfg.ScreenshotProtection = applied })
	return ScreenshotProtectionState{Enabled: applied, Supported: supported}, nil
}

const maxPastedImageBytes = 20 << 20 // 20 MiB

// SavePastedImage 将聊天输入框粘贴的剪贴板图片写入当前空间预览缓存目录（0o600，随缓存 TTL/锁定/退出/手动清理删除），
// 返回本地临时文件描述供既有附件发送链路使用。仅支持 PNG/JPEG/WebP/GIF/BMP，最大 20 MiB。
func (s *System) SavePastedImage(dataBase64, mime, preferredName string) (PickedFile, error) {
	s.core.Touch()
	raw := strings.TrimSpace(dataBase64)
	mimeType := strings.ToLower(strings.TrimSpace(mime))
	if strings.HasPrefix(raw, "data:") {
		comma := strings.Index(raw, ",")
		if comma < 0 {
			return PickedFile{}, NewAppError(CodeInternal, "剪贴板图片格式无效")
		}
		header := raw[5:comma]
		raw = raw[comma+1:]
		if mimeType == "" {
			if semi := strings.Index(header, ";"); semi >= 0 {
				mimeType = strings.ToLower(header[:semi])
			} else {
				mimeType = strings.ToLower(header)
			}
		}
	}
	raw = strings.Map(func(r rune) rune {
		if r == '\n' || r == '\r' || r == ' ' || r == '\t' {
			return -1
		}
		return r
	}, raw)
	if raw == "" {
		return PickedFile{}, NewAppError(CodeInternal, "剪贴板中没有图片内容")
	}
	if mimeType != "" && !strings.HasPrefix(mimeType, "image/") {
		return PickedFile{}, NewAppError(CodeInternal, "仅支持粘贴图片（PNG/JPEG/WebP/GIF/BMP）")
	}
	if len(raw) > base64.StdEncoding.EncodedLen(maxPastedImageBytes)+4 {
		return PickedFile{}, NewAppError(CodeInternal, "图片过大（最大 20 MB）")
	}
	data, err := base64.StdEncoding.DecodeString(raw)
	if err != nil {
		return PickedFile{}, NewAppError(CodeInternal, "剪贴板图片解码失败")
	}
	if len(data) == 0 || len(data) > maxPastedImageBytes {
		return PickedFile{}, NewAppError(CodeInternal, "图片过大（最大 20 MB）")
	}
	ext := pastedImageExt(mimeType, data)
	if ext == "" {
		return PickedFile{}, NewAppError(CodeInternal, "仅支持粘贴图片（PNG/JPEG/WebP/GIF/BMP）")
	}
	name := pastedImageName(preferredName, ext)
	if s.core.preview == nil {
		return PickedFile{}, NewAppError(CodeInternal, "无法保存粘贴的图片")
	}
	file, tempPath, createErr := s.core.preview.createTemp(s.core.currentSpaceID(), "paste", ext)
	if createErr != nil {
		return PickedFile{}, NewAppError(CodeInternal, "无法保存粘贴的图片")
	}
	_, writeErr := file.Write(data)
	closeErr := file.Close()
	if writeErr != nil || closeErr != nil {
		_ = os.Remove(tempPath)
		return PickedFile{}, NewAppError(CodeInternal, "无法保存粘贴的图片")
	}
	return PickedFile{Path: tempPath, Name: name, Size: int64(len(data))}, nil
}

func pastedImageExt(mimeType string, data []byte) string {
	switch mimeType {
	case "image/png":
		return "png"
	case "image/jpeg", "image/jpg":
		return "jpg"
	case "image/webp":
		return "webp"
	case "image/gif":
		return "gif"
	case "image/bmp":
		return "bmp"
	}
	switch {
	case len(data) >= 8 && data[0] == 0x89 && data[1] == 0x50 && data[2] == 0x4e && data[3] == 0x47:
		return "png"
	case len(data) >= 3 && data[0] == 0xff && data[1] == 0xd8 && data[2] == 0xff:
		return "jpg"
	case len(data) >= 6 && string(data[:4]) == "GIF8":
		return "gif"
	case len(data) >= 12 && string(data[:4]) == "RIFF" && string(data[8:12]) == "WEBP":
		return "webp"
	case len(data) >= 2 && data[0] == 'B' && data[1] == 'M':
		return "bmp"
	}
	return ""
}

func pastedImageName(preferredName, ext string) string {
	base := filepath.Base(strings.TrimSpace(preferredName))
	if base == "." || base == string(filepath.Separator) {
		base = ""
	}
	var b strings.Builder
	for _, r := range base {
		if r >= 0x20 && r != 0x7f && r != '/' && r != '\\' {
			b.WriteRune(r)
		}
		if b.Len() >= 80 {
			break
		}
	}
	name := strings.TrimSpace(b.String())
	if name == "" {
		name = "screenshot-" + strconv.FormatInt(time.Now().UnixMilli(), 10) + "." + ext
	}
	if !strings.HasSuffix(strings.ToLower(name), "."+ext) {
		if dot := strings.LastIndex(name, "."); dot > 0 {
			name = name[:dot]
		}
		name += "." + ext
	}
	return name
}

// Language 返回当前界面语言。
func (s *System) Language() (AppLanguageState, error) {
	s.core.Touch()
	return AppLanguageState{Language: s.core.Language()}, nil
}

// SetLanguage 切换界面语言并持久化到 settings.json。
func (s *System) SetLanguage(language string) (AppLanguageState, error) {
	s.core.Touch()
	return s.core.SetLanguage(language)
}

// Notifications 返回通知总开关。
func (s *System) Notifications() (NotificationSettings, error) {
	s.core.Touch()
	s.core.mu.Lock()
	enabled := s.core.notifications
	s.core.mu.Unlock()
	return NotificationSettings{Enabled: enabled}, nil
}

// SetNotificationsEnabled 切换通知总开关并持久化。
func (s *System) SetNotificationsEnabled(enabled bool) (NotificationSettings, error) {
	c := s.core
	c.Touch()
	c.mu.Lock()
	c.notifications = enabled
	c.mu.Unlock()
	if !enabled {
		// 总开关关闭时立即清除任务栏注意态；重新开启后由前端按未读重算恢复。
		c.SetAttention(false, 0)
	}
	_ = c.writeSettings(func(cfg *settingsFile) { cfg.NotificationsEnabled = &enabled })
	return NotificationSettings{Enabled: enabled}, nil
}

// AutoReceiveSettings 是自动接收图片/文件的大小上限（字节）。
type AutoReceiveSettings struct {
	MaxBytes int64 `json:"maxBytes"`
}

// AutoReceiveLimit 返回当前自动接收图片/文件的大小上限。
func (s *System) AutoReceiveLimit() (AutoReceiveSettings, error) {
	s.core.Touch()
	return AutoReceiveSettings{MaxBytes: s.core.AutoReceiveMaxBytes()}, nil
}

// SetAutoReceiveLimit 设置自动接收图片/文件的大小上限（字节，1 MiB..1 GiB）；超出时需手动点击接收。
func (s *System) SetAutoReceiveLimit(maxBytes int64) (AutoReceiveSettings, error) {
	c := s.core
	c.Touch()
	if maxBytes < 1<<20 || maxBytes > 1<<30 {
		return AutoReceiveSettings{}, NewAppError(CodeInternal, "自动接收大小限制需在 1 MiB 到 1 GiB 之间")
	}
	c.mu.Lock()
	c.autoReceiveMaxBytes = maxBytes
	c.mu.Unlock()
	if err := c.writeSettings(func(cfg *settingsFile) { cfg.AutoReceiveMaxBytes = maxBytes }); err != nil {
		return AutoReceiveSettings{}, WrapError(err)
	}
	return AutoReceiveSettings{MaxBytes: maxBytes}, nil
}

// SetAttention 更新任务栏/原生注意态（best-effort）。
// 前端按统一 attention 公式计算 active/unread 后调用；Go 侧负责总开关、负值、去重防御。
func (s *System) SetAttention(active bool, unread int) error {
	s.core.Touch()
	s.core.SetAttention(active, unread)
	return nil
}

// SetAttention 应用任务栏注意态：通知总开关关闭时强制清除；unread<0 归零；
// 与上次状态相同则去重；hook 在锁外调用，hook 为 nil 时仅记录状态不报错。
func (c *Core) SetAttention(active bool, unread int) {
	if unread < 0 {
		unread = 0
	}
	c.attentionMu.Lock()
	defer c.attentionMu.Unlock()
	c.mu.Lock()
	if !c.notifications {
		active = false
	}
	if !active {
		unread = 0
	}
	if c.attentionActive == active && c.attentionUnread == unread {
		c.mu.Unlock()
		return
	}
	c.attentionActive = active
	c.attentionUnread = unread
	hook := c.opts.SetAttention
	c.mu.Unlock()
	if hook != nil {
		hook(active, unread)
	}
}

// PickFiles 打开原生多选文件对话框，返回绝对路径/名称/大小列表。
// 用户取消返回空切片；宿主不支持或所选文件无法读取时返回 INTERNAL。
func (s *System) PickFiles() ([]PickedFile, error) {
	s.core.Touch()
	if s.core.opts.PickFiles == nil {
		return nil, NewAppError(CodeInternal, "当前环境不支持文件选择对话框")
	}
	picked, err := s.core.opts.PickFiles()
	if err != nil {
		if appErr := AsAppError(err); appErr != nil {
			return nil, appErr
		}
		return nil, NewAppError(CodeInternal, "无法打开文件选择对话框")
	}
	out := make([]PickedFile, 0, len(picked))
	for _, item := range picked {
		path := strings.TrimSpace(item.Path)
		if path == "" {
			continue
		}
		info, statErr := os.Stat(path)
		if statErr != nil {
			return nil, NewAppError(CodeInternal, "无法读取所选文件")
		}
		if !info.Mode().IsRegular() {
			continue
		}
		out = append(out, PickedFile{Path: path, Name: filepath.Base(path), Size: info.Size()})
	}
	return out, nil
}

// PickDirectory 打开原生目录选择对话框；用户取消返回 (nil, nil)；宿主不支持/非法目录返回 INTERNAL。
func (s *System) PickDirectory(initialDir string) (*string, error) {
	s.core.Touch()
	if s.core.opts.PickDirectory == nil {
		return nil, NewAppError(CodeInternal, "当前环境不支持目录选择对话框")
	}
	chosen, ok := s.core.opts.PickDirectory(strings.TrimSpace(initialDir))
	if !ok {
		return nil, nil
	}
	chosen = strings.TrimSpace(chosen)
	if chosen == "" {
		return nil, nil
	}
	abs, err := filepath.Abs(chosen)
	if err != nil {
		return nil, NewAppError(CodeInternal, "无法读取所选目录")
	}
	clean := filepath.Clean(abs)
	info, err := os.Stat(clean)
	if err != nil || !info.IsDir() {
		return nil, NewAppError(CodeInternal, "无法读取所选目录")
	}
	return &clean, nil
}

// PickSaveFile 打开原生保存对话框；用户取消返回 (nil, nil)。
func (s *System) PickSaveFile(defaultName string) (*string, error) {
	s.core.Touch()
	if s.core.opts.PickSaveFile == nil {
		return nil, NewAppError(CodeInternal, "当前环境不支持保存对话框")
	}
	path, ok := s.core.opts.PickSaveFile(defaultName)
	path = strings.TrimSpace(path)
	if !ok || path == "" {
		return nil, nil
	}
	return &path, nil
}

// Profile 返回个人昵称配置（无需解锁；ChannelNicknames 永不为 nil）。
func (s *System) Profile() (ProfileSettings, error) {
	s.core.Touch()
	s.core.mu.Lock()
	defer s.core.mu.Unlock()
	return s.core.profileSettingsLocked(), nil
}

// SetProfile 保存全局昵称；空串允许（清空并回退默认）。
func (s *System) SetProfile(nickname string) (ProfileSettings, error) {
	s.core.Touch()
	nickname = strings.TrimSpace(nickname)
	if err := validateNickname(nickname); err != nil {
		return ProfileSettings{}, err
	}
	c := s.core
	if err := c.writeSettings(func(cfg *settingsFile) { cfg.Nickname = nickname }); err != nil {
		return ProfileSettings{}, WrapError(err)
	}
	c.mu.Lock()
	c.nickname = nickname
	out := c.profileSettingsLocked()
	c.mu.Unlock()
	return out, nil
}

// SetChannelNickname 保存按信道覆盖昵称；nickname 为空串表示清除覆盖。
func (s *System) SetChannelNickname(channelID, nickname string) (ProfileSettings, error) {
	s.core.Touch()
	channelID = strings.ToUpper(strings.TrimSpace(channelID))
	if !wire.ValidChannelID(channelID) {
		return ProfileSettings{}, NewAppError(CodeChannelInvalid, "信道 ID 无效")
	}
	nickname = strings.TrimSpace(nickname)
	if err := validateNickname(nickname); err != nil {
		return ProfileSettings{}, err
	}
	c := s.core
	if err := c.writeSettings(func(cfg *settingsFile) {
		if cfg.ChannelNicknames == nil {
			cfg.ChannelNicknames = map[string]string{}
		}
		if nickname == "" {
			delete(cfg.ChannelNicknames, channelID)
		} else {
			cfg.ChannelNicknames[channelID] = nickname
		}
	}); err != nil {
		return ProfileSettings{}, WrapError(err)
	}
	c.mu.Lock()
	if c.channelNicknames == nil {
		c.channelNicknames = map[string]string{}
	}
	if nickname == "" {
		delete(c.channelNicknames, channelID)
	} else {
		c.channelNicknames[channelID] = nickname
	}
	out := c.profileSettingsLocked()
	c.mu.Unlock()
	return out, nil
}

func validateNickname(nickname string) error {
	if utf8.RuneCountInString(nickname) > 32 {
		return NewAppError(CodeInternal, "昵称最多 32 个字符")
	}
	for _, r := range nickname {
		if r < 0x20 || r == 0x7f {
			return NewAppError(CodeInternal, "昵称不能包含控制字符")
		}
	}
	return nil
}

func (c *Core) profileSettingsLocked() ProfileSettings {
	out := ProfileSettings{
		Nickname:         c.nickname,
		ChannelNicknames: make(map[string]string, len(c.channelNicknames)),
	}
	for id, name := range c.channelNicknames {
		out.ChannelNicknames[id] = name
	}
	return out
}

// effectiveNicknameLocked 返回当前信道的有效昵称：信道覆盖优先，其次全局昵称。
func (c *Core) effectiveNicknameLocked(channelID string) string {
	if channelID != "" {
		if name := strings.TrimSpace(c.channelNicknames[strings.ToUpper(channelID)]); name != "" {
			return name
		}
	}
	return strings.TrimSpace(c.nickname)
}

// effectiveNickname 返回指定信道的有效昵称（无则空串）。
func (c *Core) effectiveNickname(channelID string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.effectiveNicknameLocked(channelID)
}

// Notify 触发一次通知：优先原生通知，不可用时发 `notify:show` 让前端降级为应用内 Toast。
func (s *System) Notify(req NotifyRequest) (NotifyResult, error) {
	s.core.Touch()
	return s.core.dispatchNotify(req), nil
}

func (c *Core) dispatchNotify(req NotifyRequest) NotifyResult {
	c.mu.Lock()
	enabled := c.notifications
	c.mu.Unlock()
	if !enabled {
		reason := "disabled"
		return NotifyResult{Shown: false, Transport: "none", Reason: &reason}
	}
	if c.opts.NativeNotify != nil && c.opts.NativeNotify(req.Title, req.Body) {
		return NotifyResult{Shown: true, Transport: "native"}
	}
	c.bus.Emit(EventNotifyShow, req)
	reason := "native-unavailable"
	return NotifyResult{Shown: false, Transport: "in-app", Reason: &reason}
}

// notifyIncoming 在收到新消息时按“未聚焦 + 未静音 + 总开关”决定是否打断用户。
// 通知只带渠道定位字段（channelId/peerId/messageId）与固定通用文案，
// 不含消息内容、文件名、发送者昵称或任何密钥。
func (c *Core) notifyIncoming(channelID, peerID, messageID string) {
	c.mu.Lock()
	enabled := c.notifications
	lang := c.language
	softLocked := c.softLocked
	c.mu.Unlock()
	if !enabled {
		return
	}
	if !softLocked && (c.opts.ShouldNotify == nil || !c.opts.ShouldNotify()) {
		return
	}
	c.mu.Lock()
	st := c.st
	c.mu.Unlock()
	if st != nil {
		if ch, err := st.GetChannel(channelID); err == nil && ch.Muted {
			return
		}
	}
	title := "归墟"
	body := "收到一条新消息"
	if lang == LanguageEN {
		title = "CryHub"
		body = "You have a new message"
	}
	if peerID != "" {
		if lang == LanguageEN {
			body = "You have a new private message"
		} else {
			body = "收到一条新私聊"
		}
	}
	req := NotifyRequest{Title: title, Body: body}
	ch := channelID
	req.ChannelID = &ch
	if peerID != "" {
		peer := peerID
		req.PeerID = &peer
	}
	if messageID != "" {
		mid := messageID
		req.MessageID = &mid
	}
	c.dispatchNotify(req)
}
