package service

import "strings"

// 界面语言取值（与安装器 / 前端契约一致）。
const (
	LanguageZH = "zh-CN"
	LanguageEN = "en"
)

// AppLanguageState 对应前端 LanguageState。
type AppLanguageState struct {
	Language string `json:"language"`
}

func normalizeUILanguage(value string) string {
	if strings.EqualFold(strings.TrimSpace(value), LanguageEN) {
		return LanguageEN
	}
	return LanguageZH
}

// Language 返回当前界面语言。
func (c *Core) Language() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.language == "" {
		return LanguageZH
	}
	return c.language
}

// SetLanguage 持久化界面语言，并同步后端错误文案语言。
func (c *Core) SetLanguage(value string) (AppLanguageState, error) {
	lang := strings.TrimSpace(value)
	if lang != LanguageZH && !strings.EqualFold(lang, LanguageEN) {
		return AppLanguageState{}, NewAppError(CodeInternal, "不支持的语言")
	}
	lang = normalizeUILanguage(lang)

	c.mu.Lock()
	c.language = lang
	c.mu.Unlock()
	SetErrorLanguage(lang)
	if err := c.writeSettings(func(s *settingsFile) { s.Language = lang }); err != nil {
		return AppLanguageState{}, WrapError(err)
	}
	return AppLanguageState{Language: lang}, nil
}
