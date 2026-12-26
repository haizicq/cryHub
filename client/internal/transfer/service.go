package transfer

import "errors"

// Service 是 docs/09 §2 TransferApi 的 Go 侧绑定面（Wails FQN：
// cryhub/client/internal/transfer.Service.<Method>）。
//
// 它只做路由，不持有密钥。多信道管理者（Core）注入两个解析函数：
// 按 channelID 取 Manager、按 transferID 反查 Manager。
//
// 接线示例（client-core）：
//
//	svc := transfer.NewService(transfer.ServiceConfig{
//	    ByChannel:  core.TransferManager,
//	    ByTransfer: core.TransferByID,
//	    WrapError:  service.WrapError, // 统一转 JSON AppError
//	})
//	application.NewService(svc)
//
// 事件由 transfer.Config.Emit 回调交给 service 事件总线，本类型不重复广播。
type Service struct {
	byChannel  func(channelID string) (*Manager, error)
	byTransfer func(transferID string) (*Manager, error)
	wrap       func(error) error
}

// ServiceConfig 是 Service 的构造参数。
type ServiceConfig struct {
	// ByChannel 按 channelID 返回 Manager（未激活信道应返回 ErrNoManager）。
	ByChannel func(channelID string) (*Manager, error)
	// ByTransfer 按 transferID 反查 Manager（可遍历当前信道的 Manager.Get）。
	ByTransfer func(transferID string) (*Manager, error)
	// WrapError 可选：把本地 error 转成 service.AppError（JSON），保持前端只按 code 处理。
	WrapError func(error) error
}

// NewService 构造绑定面。
func NewService(cfg ServiceConfig) *Service {
	return &Service{byChannel: cfg.ByChannel, byTransfer: cfg.ByTransfer, wrap: cfg.WrapError}
}

// ErrNoManager 表示信道/传输未接线。
var ErrNoManager = errors.New("transfer: manager not available")

// Send 对应 Transfers.Send(channelId, paths)。
func (s *Service) Send(channelID string, paths []string) ([]Transfer, error) {
	m, err := s.channel(channelID)
	if err != nil {
		return nil, s.wrapErr(err)
	}
	out, err := m.Send(paths)
	return out, s.wrapErr(err)
}

// SendDirect 对应 Transfers.SendDirect(channelId, peerId, paths)。
func (s *Service) SendDirect(channelID, peerID string, paths []string) ([]Transfer, error) {
	m, err := s.channel(channelID)
	if err != nil {
		return nil, s.wrapErr(err)
	}
	out, err := m.SendDirect(peerID, paths)
	return out, s.wrapErr(err)
}

// List 对应 Transfers.List(channelId)。
func (s *Service) List(channelID string) ([]Transfer, error) {
	m, err := s.channel(channelID)
	if err != nil {
		return nil, s.wrapErr(err)
	}
	out, err := m.List()
	return out, s.wrapErr(err)
}

// Accept 对应 Transfers.Accept(transferId)。
func (s *Service) Accept(transferID string) error {
	m, err := s.byTID(transferID)
	if err != nil {
		return s.wrapErr(err)
	}
	return s.wrapErr(m.Accept(transferID))
}

// Reject 对应 Transfers.Reject(transferId)。
func (s *Service) Reject(transferID string) error {
	m, err := s.byTID(transferID)
	if err != nil {
		return s.wrapErr(err)
	}
	return s.wrapErr(m.Reject(transferID))
}

// Cancel 对应 Transfers.Cancel(transferId)。
func (s *Service) Cancel(transferID string) error {
	m, err := s.byTID(transferID)
	if err != nil {
		return s.wrapErr(err)
	}
	return s.wrapErr(m.Cancel(transferID))
}

// SaveAs 对应 Transfers.SaveAs(transferId, destPath)，返回展示路径。
func (s *Service) SaveAs(transferID, destPath string) (string, error) {
	m, err := s.byTID(transferID)
	if err != nil {
		return "", s.wrapErr(err)
	}
	path, err := m.SaveAs(transferID, destPath)
	return path, s.wrapErr(err)
}

// Forward 对应契约 1.2.0 的 transfers.forward(transferId, targetChannelId)（F3）。
// DTO 由目标信道 Manager 生成：ChannelID=目标信道、Direction="out"、新 fileID/messageId。
// 源内容通过 OpenContent 逐块解密，目标 SendContent 用目标信道 fileKey 重包 DEK 并重加密，
// 内存只保留单个 256 KiB 明文块，无明文临时文件。
func (s *Service) Forward(transferID, targetChannelID string) (Transfer, error) {
	src, err := s.byTID(transferID)
	if err != nil {
		return Transfer{}, s.wrapErr(err)
	}
	dst, err := s.channel(targetChannelID)
	if err != nil {
		return Transfer{}, s.wrapErr(err)
	}
	content, err := src.OpenContent(transferID)
	if err != nil {
		return Transfer{}, s.wrapErr(err)
	}
	out, err := dst.SendContent(content)
	return out, s.wrapErr(err)
}

func (s *Service) wrapErr(err error) error {
	if err == nil {
		return nil
	}
	if s.wrap != nil {
		return s.wrap(err)
	}
	return err
}

func (s *Service) channel(channelID string) (*Manager, error) {
	if s.byChannel == nil {
		return nil, ErrNoManager
	}
	return s.byChannel(channelID)
}

func (s *Service) byTID(transferID string) (*Manager, error) {
	if s.byTransfer == nil {
		return nil, ErrNoManager
	}
	return s.byTransfer(transferID)
}
