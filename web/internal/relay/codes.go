package relay

import (
	"errors"

	"cryhub/server/internal/hub"
	"cryhub/shared/wire"
	wirepb "cryhub/shared/wire/gen"
)

// codeForError 是 hub 哨兵错误 → wire 错误码的唯一映射。
// 不新造错误码：全部取自 shared/wire/wire.go 的既有常量。
func codeForError(err error) (uint32, bool) {
	switch {
	case err == nil:
		return 0, false
	case errors.Is(err, hub.ErrChannelInvalid):
		return wire.CodeChannelInvalid, true
	case errors.Is(err, hub.ErrVerifierReject):
		return wire.CodeVerifierReject, true
	case errors.Is(err, hub.ErrMemberConflict):
		return wire.CodeMemberConflict, true
	case errors.Is(err, hub.ErrTooManyDevices):
		return wire.CodeTooManyDevices, true
	case errors.Is(err, hub.ErrChannelFull):
		return wire.CodeChannelFull, true
	case errors.Is(err, hub.ErrQueueFull):
		return wire.CodeQueueFull, true
	case errors.Is(err, hub.ErrRateLimited):
		return wire.CodeRateLimited, true
	case errors.Is(err, hub.ErrNotRegistered):
		return wire.CodeNotRegistered, true
	case errors.Is(err, hub.ErrPeerClosed):
		return 0, false
	default:
		return wire.CodeInternal, true
	}
}

// closeMessage 是关闭原因码对应的面向客户端的短消息（日志脱敏：不含任何密钥材料）。
func closeMessage(code uint32) string {
	switch code {
	case wire.CodeSessionReplaced:
		return "session replaced by a newer connection"
	case wire.CodeQueueFull:
		return "slow consumer: send queue full"
	case wire.CodeServerShutdown:
		return "server shutting down"
	default:
		return "connection closed"
	}
}

func errorFrame(code uint32, message string) *wirepb.ServerFrame {
	return &wirepb.ServerFrame{Body: &wirepb.ServerFrame_Error{Error: &wirepb.Error{
		Code:    code,
		Message: message,
	}}}
}

func ackFrame(msgID []byte, status uint32) *wirepb.ServerFrame {
	return ackFrameDetail(msgID, status, "")
}

func ackFrameDetail(msgID []byte, status uint32, detail string) *wirepb.ServerFrame {
	return &wirepb.ServerFrame{Body: &wirepb.ServerFrame_Ack{Ack: &wirepb.Ack{
		MsgId:  msgID,
		Status: status,
		Detail: detail,
	}}}
}

func pongFrame(ts int64) *wirepb.ServerFrame {
	return &wirepb.ServerFrame{Body: &wirepb.ServerFrame_Pong{Pong: &wirepb.Pong{Ts: ts}}}
}
