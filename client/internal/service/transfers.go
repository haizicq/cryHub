package service

import (
	"errors"

	"cryhub/client/internal/transfer"
)

// TransferBackend 是 Transfers 绑定面对 Core 的最小依赖；*Core 只需实现这两个方法。
type TransferBackend interface {
	// TransferManager 返回 channelID 对应的文件传输 Manager（未激活信道返回错误）。
	TransferManager(channelID string) (*transfer.Manager, error)
	// TransferByID 按 transferID 反查 Manager。
	TransferByID(transferID string) (*transfer.Manager, error)
}

// Transfers 是 docs/09 §2 TransferApi 的 Go 绑定面（FQN：cryhub/client/internal/service.Transfers.*）。
// 方法签名严格按契约；F3 的 Forward 由契约 1.1 增补。
//
// 接线（client-core）：
//
//	tr := service.NewTransfers(core)          // core 实现 TransferBackend
//	tr.SetErrorWrapper(service.WrapError)     // 方法级 error → JSON AppError
//	application.NewService(tr)
//
// 事件由 transfer.Config.Emit/EmitState 回调交给 service 事件总线（transfer:progress / transfer:state），
// 本类型不重复广播，也不接触 DEK/密文/文件内容。
type Transfers struct {
	core TransferBackend
	wrap func(error) error
}

// NewTransfers 绑定 Core。
func NewTransfers(core TransferBackend) *Transfers { return &Transfers{core: core} }

// SetErrorWrapper 注入错误包装（一般传 service.WrapError），使前端只按 code 处理。
func (t *Transfers) SetErrorWrapper(fn func(error) error) { t.wrap = fn }

var errNoManager = errors.New("service: transfer manager not available")

// Send 对应 Transfers.Send(channelId, paths)。
func (t *Transfers) Send(channelID string, paths []string) ([]transfer.Transfer, error) {
	m, err := t.managerByChannel(channelID)
	if err != nil {
		return nil, t.wrapErr(err)
	}
	out, err := m.Send(paths)
	return out, t.wrapErr(err)
}

// List 对应 Transfers.List(channelId)，返回全部历史（含 done）。
func (t *Transfers) List(channelID string) ([]transfer.Transfer, error) {
	m, err := t.managerByChannel(channelID)
	if err != nil {
		return nil, t.wrapErr(err)
	}
	out, err := m.List()
	return out, t.wrapErr(err)
}

// Accept 对应 Transfers.Accept(transferId)：同时承担 paused/failed 续传语义。
func (t *Transfers) Accept(transferID string) error {
	m, err := t.managerByTransfer(transferID)
	if err != nil {
		return t.wrapErr(err)
	}
	return t.wrapErr(m.Accept(transferID))
}

// Reject 对应 Transfers.Reject(transferId)。
func (t *Transfers) Reject(transferID string) error {
	m, err := t.managerByTransfer(transferID)
	if err != nil {
		return t.wrapErr(err)
	}
	return t.wrapErr(m.Reject(transferID))
}

// Cancel 对应 Transfers.Cancel(transferId)。
func (t *Transfers) Cancel(transferID string) error {
	m, err := t.managerByTransfer(transferID)
	if err != nil {
		return t.wrapErr(err)
	}
	return t.wrapErr(m.Cancel(transferID))
}

// SaveAs 对应 Transfers.SaveAs(transferId, destPath)，返回展示路径。
func (t *Transfers) SaveAs(transferID, destPath string) (string, error) {
	m, err := t.managerByTransfer(transferID)
	if err != nil {
		return "", t.wrapErr(err)
	}
	path, err := m.SaveAs(transferID, destPath)
	return path, t.wrapErr(err)
}

// Forward 对应 F3：把已完成传输转发到 targetChannelID。
// 源内容经 OpenContent 逐块解密，目标 Manager 用目标信道 fileKey 重新包裹 DEK 并逐块重加密，
// 全程只在内存持有单个 256 KiB 明文块，不产生明文临时文件。
func (t *Transfers) Forward(transferID, targetChannelID string) (transfer.Transfer, error) {
	src, err := t.managerByTransfer(transferID)
	if err != nil {
		return transfer.Transfer{}, t.wrapErr(err)
	}
	dst, err := t.managerByChannel(targetChannelID)
	if err != nil {
		return transfer.Transfer{}, t.wrapErr(err)
	}
	content, err := src.OpenContent(transferID)
	if err != nil {
		return transfer.Transfer{}, t.wrapErr(err)
	}
	out, err := dst.SendContent(content)
	return out, t.wrapErr(err)
}

func (t *Transfers) managerByChannel(channelID string) (*transfer.Manager, error) {
	if t.core == nil {
		return nil, errNoManager
	}
	m, err := t.core.TransferManager(channelID)
	if err != nil {
		return nil, err
	}
	if m == nil {
		return nil, errNoManager
	}
	return m, nil
}

func (t *Transfers) managerByTransfer(transferID string) (*transfer.Manager, error) {
	if t.core == nil {
		return nil, errNoManager
	}
	m, err := t.core.TransferByID(transferID)
	if err != nil {
		return nil, err
	}
	if m == nil {
		return nil, errNoManager
	}
	return m, nil
}

func (t *Transfers) wrapErr(err error) error {
	if err == nil {
		return nil
	}
	if t.wrap != nil {
		return t.wrap(err)
	}
	return err
}
