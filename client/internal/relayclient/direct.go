package relayclient

import "cryhub/shared/wire"

// 单聊业务 kind（协议定稿为 12 DIRECT_TEXT，与 shared/wire 对齐）。
const (
	kindDirectText uint32 = 12
	kindMax        uint32 = kindDirectText
)

// targetAllowed 判断业务 kind 是否允许携带 target_id（定向单播白名单）。
func targetAllowed(kind uint32) bool {
	switch kind {
	case wire.KindRotate, wire.KindFileCtrl, wire.KindRead, wire.KindRecall, kindDirectText:
		return true
	default:
		return false
	}
}
