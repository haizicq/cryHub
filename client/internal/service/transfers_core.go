package service

import (
	"encoding/hex"
	"errors"
	"path/filepath"
	"time"

	"cryhub/client/internal/store"
	"cryhub/client/internal/transfer"
	"cryhub/shared/wire"
)

// fileSession 是 relayclient 会话中文件帧能力的可选扩展。
// 服务层单测的 FakeSession 不必实现它；没有该能力时 Transfers 返回明确错误。
type fileSession interface {
	SendFileData(kind uint32, payload []byte, targetID []byte) error
	SelfMemberID() []byte
	SetInboundFileDataHandler(func(transfer.Inbound))
}

type transferEntry struct {
	mgr  *transfer.Manager
	stop func()
	sess Session
}

// TransferManager 返回 channelID 对应的文件传输管理器（按需创建）。
// 实现 service.TransferBackend，供 Transfers 绑定面使用。
func (c *Core) TransferManager(channelID string) (*transfer.Manager, error) {
	if !wire.ValidChannelID(channelID) {
		return nil, NewAppError(CodeChannelInvalid, "信道 ID 无效")
	}
	c.transferMu.Lock()
	defer c.transferMu.Unlock()
	if entry := c.transfers[channelID]; entry != nil {
		if c.transferEntryUsable(channelID, entry) {
			return entry.mgr, nil
		}
		// 会话已更换/失效：丢弃旧管理器（其 Transport 绑定了旧会话）并按需重建。
		delete(c.transfers, channelID)
		closeTransferEntry(entry)
	}
	return c.createTransferManagerLocked(channelID)
}

// transferEntryUsable 判断已有文件管理器绑定的会话是否仍是当前会话且存活。
func (c *Core) transferEntryUsable(channelID string, entry *transferEntry) bool {
	if entry == nil || entry.mgr == nil {
		return false
	}
	// 离线排队时先于会话建的管理器（sess=nil，动态取当前会话），持续复用。
	if entry.sess == nil {
		return true
	}
	if a, ok := entry.sess.(interface{ Alive() bool }); ok && !a.Alive() {
		return false
	}
	c.mu.Lock()
	cur := c.sessions[channelID]
	c.mu.Unlock()
	return cur == entry.sess
}

// authorizeDirectSend 校验单聊附件发送前置条件：解锁、非自己、信道/成员存在、公钥齐全、在线。
func (c *Core) authorizeDirectSend(channelID, peerID string) error {
	c.mu.Lock()
	if c.state != StateUnlocked || c.st == nil || c.vault == nil {
		c.mu.Unlock()
		return NewAppError(CodeInternal, "保险库已锁定")
	}
	st := c.st
	selfID := c.selfID
	c.mu.Unlock()
	if peerID == selfID {
		return NewAppError(CodeInternal, "不能给自己发送单聊")
	}
	ch, err := st.GetChannel(channelID)
	if err != nil {
		return NewAppError(CodeInternal, "信道不存在")
	}
	target, err := st.GetMember(ch.PK, peerID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return NewAppError(CodeInternal, "成员不存在")
		}
		return WrapError(err)
	}
	if len(target.PubEd) != 32 || len(target.PubX) != 32 {
		return NewAppError(CodeTargetOffline, "对方不在线或公钥尚未同步，单聊消息无法送达")
	}
	return nil
}

// TransferByID 按 transferID 反查管理器；未命中返回 INTERNAL。
func (c *Core) TransferByID(transferID string) (*transfer.Manager, error) {
	if transferID == "" {
		return nil, NewAppError(CodeInternal, "传输不存在")
	}
	c.transferMu.Lock()
	managers := make([]*transfer.Manager, 0, len(c.transfers))
	for _, entry := range c.transfers {
		managers = append(managers, entry.mgr)
	}
	c.transferMu.Unlock()
	for _, m := range managers {
		if m == nil {
			continue
		}
		if _, err := m.Get(transferID); err == nil {
			return m, nil
		}
	}
	// 管理器尚未创建（重启后 / 密钥轮换丢弃管理器 / 转发源信道不在当前会话）：
	// 按持久化的 files 记录反查 channelID 并按需重建管理器。
	c.mu.Lock()
	st := c.st
	unlocked := c.state == StateUnlocked
	c.mu.Unlock()
	if unlocked && st != nil {
		if fid, err := hex.DecodeString(transferID); err == nil && len(fid) == 16 {
			if channelID, _, ferr := st.FindFileChannel(fid); ferr == nil && channelID != "" {
				if m, merr := c.TransferManager(channelID); merr == nil && m != nil {
					if _, gerr := m.Get(transferID); gerr == nil {
						return m, nil
					}
				}
			}
		}
	}
	return nil, NewAppError(CodeInternal, "传输不存在")
}

// createTransferManagerLocked 在持有 transferMu 时按需建管理器。
// 会触发一次建连（首次发送/接收文件时），复用 Core.dialChannel 的会话。
func (c *Core) createTransferManagerLocked(channelID string) (*transfer.Manager, error) {
	c.mu.Lock()
	if c.state != StateUnlocked || c.st == nil || c.vault == nil {
		c.mu.Unlock()
		return nil, NewAppError(CodeInternal, "保险库已锁定")
	}
	if c.migrating {
		c.mu.Unlock()
		return nil, NewAppError(CodeInternal, "正在迁移数据，请稍候")
	}
	st := c.st
	blobKey := append([]byte(nil), c.vault.BlobKey...)
	dir := c.spaceDir
	filesDir := c.filesDir
	if filesDir == "" {
		filesDir = filepath.Join(dir, "files")
	}
	c.mu.Unlock()

	ch, err := st.GetChannel(channelID)
	if err != nil {
		return nil, NewAppError(CodeChannelInvalid, "信道不存在或已离开")
	}
	key, err := st.GetChannelKey(ch.PK, ch.KeyID)
	if err != nil {
		return nil, NewAppError(CodeChannelLocked, "信道密钥缺失，需重新加入")
	}
	chatPriv, chatPub, err := c.channelChatKeys(st, channelID)
	if err != nil {
		return nil, err
	}
	sess, dialErr := c.dialChannel(channelID)
	var fs fileSession
	var entrySess Session
	if dialErr == nil {
		var ok bool
		fs, ok = sess.(fileSession)
		if !ok {
			return nil, NewAppError(CodeInternal, "当前会话不支持文件传输")
		}
		entrySess = sess
	}
	var transport transfer.Transport = &coreFileTransport{core: c, channelID: channelID}
	if fs != nil {
		transport = fs
	}
	mgr, err := transfer.New(transfer.Config{
		ChannelID:         channelID,
		ChannelPK:         ch.PK,
		Store:             st,
		Transport:         transport,
		FilesDir:          filesDir,
		BlobKey:           blobKey,
		ChannelKey:        key,
		KeyID:             ch.KeyID,
		ChatPrivateKeyPEM: chatPriv,
		ChatPublicKeyPEM:  chatPub,
		Emit: func(t transfer.Transfer) {
			c.bus.Emit(EventTransferProg, t)
		},
		EmitState: func(t transfer.Transfer) {
			c.bus.Emit(EventTransferState, t)
		},
		PeerAvailable: func(peerID string) bool {
			if peerID != "" {
				return c.presenceOf(channelID, peerID) == MemberOnline
			}
			return c.onlinePeerCount(channelID) > 0
		},
		// 超过设置上限时需接收方手动点击接收，否则自动接收。
		AutoReceiveMaxBytes: c.AutoReceiveMaxBytes,
	})
	if err != nil {
		return nil, WrapError(err)
	}
	c.mu.Lock()
	if c.fileHandlers == nil {
		c.fileHandlers = map[string]func(transfer.Inbound){}
	}
	c.fileHandlers[channelID] = mgr.HandleInbound
	c.mu.Unlock()
	if fs != nil {
		fs.SetInboundFileDataHandler(mgr.HandleInbound)
	}
	stop := mgr.StartSweeper(time.Second)
	c.transfers[channelID] = &transferEntry{mgr: mgr, stop: stop, sess: entrySess}
	mgr.FlushQueued()
	return mgr, nil
}

// coreFileTransport 是会话未建立/重连中时的延迟传输适配器：每次发送取当前可用会话。
type coreFileTransport struct {
	core      *Core
	channelID string
}

func (t *coreFileTransport) current() (fileSession, error) {
	t.core.mu.Lock()
	sess := t.core.sessions[t.channelID]
	t.core.mu.Unlock()
	if sess == nil {
		return nil, errors.New("service: relay not connected")
	}
	if a, ok := sess.(interface{ Alive() bool }); ok && !a.Alive() {
		return nil, errors.New("service: relay session closed")
	}
	fs, ok := sess.(fileSession)
	if !ok {
		return nil, errors.New("service: session does not support file transfer")
	}
	return fs, nil
}

func (t *coreFileTransport) SendFileData(kind uint32, payload []byte, targetID []byte) error {
	fs, err := t.current()
	if err != nil {
		return err
	}
	return fs.SendFileData(kind, payload, targetID)
}

func (t *coreFileTransport) SendFileDataWithID(kind uint32, payload, targetID, msgID []byte) error {
	fs, err := t.current()
	if err != nil {
		return err
	}
	if withID, ok := fs.(interface {
		SendFileDataWithID(uint32, []byte, []byte, []byte) error
	}); ok {
		return withID.SendFileDataWithID(kind, payload, targetID, msgID)
	}
	return fs.SendFileData(kind, payload, targetID)
}

func (t *coreFileTransport) SelfMemberID() []byte {
	return mustHex(t.core.selfMemberID())
}

// dropTransferManagerIfSession 仅当现有管理器绑定的是指定会话时关闭移除。
func (c *Core) dropTransferManagerIfSession(channelID string, sess Session) {
	c.transferMu.Lock()
	entry := c.transfers[channelID]
	if entry == nil || entry.sess != sess {
		c.transferMu.Unlock()
		return
	}
	delete(c.transfers, channelID)
	c.transferMu.Unlock()
	c.mu.Lock()
	delete(c.fileHandlers, channelID)
	c.mu.Unlock()
	closeTransferEntry(entry)
}

// dropTransferManager 关闭并移除某信道管理器（密钥轮换、重连、退出信道时调用）。
// 传输本身已落库（bitmap/state），重新创建后可续传。
func (c *Core) dropTransferManager(channelID string) {
	c.transferMu.Lock()
	entry := c.transfers[channelID]
	delete(c.transfers, channelID)
	c.transferMu.Unlock()
	c.mu.Lock()
	delete(c.fileHandlers, channelID)
	c.mu.Unlock()
	closeTransferEntry(entry)
}

// closeAllTransfers 锁定/退出时关闭全部管理器，释放 blob 句柄与明文 DEK。
func (c *Core) closeAllTransfers() {
	c.transferMu.Lock()
	entries := make([]*transferEntry, 0, len(c.transfers))
	for id, entry := range c.transfers {
		entries = append(entries, entry)
		delete(c.transfers, id)
	}
	c.transferMu.Unlock()
	c.mu.Lock()
	c.fileHandlers = map[string]func(transfer.Inbound){}
	c.mu.Unlock()
	for _, entry := range entries {
		closeTransferEntry(entry)
	}
}

func closeTransferEntry(entry *transferEntry) {
	if entry == nil {
		return
	}
	if entry.stop != nil {
		entry.stop()
	}
	_ = entry.mgr.Close()
}

// transferCount 供测试断言管理器生命周期（不导出）。
func (c *Core) transferCount() int {
	c.transferMu.Lock()
	defer c.transferMu.Unlock()
	return len(c.transfers)
}
