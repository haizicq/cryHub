package service

import (
	"strings"
	"unicode"
)

// minPasswordRunes = 10（docs/00 §6 A1：≥10 字符 + zxcvbn≥3）。
const minPasswordRunes = 10

// maxPasswordRunes 防止超长口令拖垮 Argon2id 派生。
const maxPasswordRunes = 256

// commonPasswords 是 zxcvbn 字典里最常见口令的子集：
// 命中直接判 0 分（真实 zxcvbn 由前端密码强度条补充，Go 侧必须能独立拒绝弱口令）。
var commonPasswords = map[string]struct{}{
	"password": {}, "password1": {}, "password123": {}, "passw0rd": {},
	"12345678": {}, "123456789": {}, "1234567890": {}, "qwertyuiop": {},
	"qwerty123": {}, "abc123456": {}, "iloveyou": {}, "admin123": {},
	"letmein123": {}, "welcome123": {}, "monkey123": {}, "dragon123": {},
	"cryhub123": {}, "cryhub2025": {}, "changeme123": {}, "1111111111": {},
}

// CheckPassword 校验新口令（建库 / 改密共用），不满足时返回带用户可读中文的 AppError。
//
// 评分是 zxcvbn 的 Go 侧等价最小实现（长度 + 字符类别 + 常见口令 + 重复/序列惩罚），
// 目标 ≥3 分；弱口令一律拒绝，不接受「刚好 8 位」。
func CheckPassword(password string) *AppError {
	runes := []rune(password)
	if len(runes) < minPasswordRunes {
		return NewAppError(CodeInternal, "密码至少 10 个字符")
	}
	if len(runes) > maxPasswordRunes {
		return NewAppError(CodeInternal, "密码过长（最多 256 个字符）")
	}
	if scorePassword(password, runes) < 3 {
		return NewAppError(CodeInternal, "密码强度不足：请混合大小写字母、数字与符号，避免常见口令")
	}
	return nil
}

// ScorePassword 返回 0..4 的强度分（供测试与前端提示复用）。
func ScorePassword(password string) int {
	return scorePassword(password, []rune(password))
}

func scorePassword(password string, runes []rune) int {
	if _, bad := commonPasswords[strings.ToLower(password)]; bad {
		return 0
	}
	lower := strings.ToLower(password)
	for common := range commonPasswords {
		if len(common) >= 8 && strings.Contains(lower, common) {
			return 0
		}
	}
	var hasLower, hasUpper, hasDigit, hasSymbol bool
	for _, r := range runes {
		switch {
		case unicode.IsLower(r):
			hasLower = true
		case unicode.IsUpper(r):
			hasUpper = true
		case unicode.IsDigit(r):
			hasDigit = true
		default:
			hasSymbol = true
		}
	}
	classes := 0
	for _, ok := range []bool{hasLower, hasUpper, hasDigit, hasSymbol} {
		if ok {
			classes++
		}
	}
	score := 0
	if len(runes) >= minPasswordRunes {
		score++
	}
	if len(runes) >= 14 {
		score++
	}
	switch {
	case classes >= 3:
		score += 2
	case classes == 2:
		score++
	default:
		score--
	}
	if isRepeatedOrSequential(runes) {
		score -= 2
	}
	if score < 0 {
		score = 0
	}
	if score > 4 {
		score = 4
	}
	return score
}

// isRepeatedOrSequential 识别 "aaaaaaaaaa"、"1234567890"、"abcdefghij"、"1qaz2wsx" 之类。
func isRepeatedOrSequential(runes []rune) bool {
	if len(runes) == 0 {
		return true
	}
	allSame, ascending, descending := true, true, true
	for i := 1; i < len(runes); i++ {
		d := int(runes[i]) - int(runes[i-1])
		if runes[i] != runes[0] {
			allSame = false
		}
		if d != 1 {
			ascending = false
		}
		if d != -1 {
			descending = false
		}
	}
	return allSame || ascending || descending
}
