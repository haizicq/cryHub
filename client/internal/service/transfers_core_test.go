package service

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"cryhub/client/internal/transfer"
	"cryhub/shared/crypto"
)

// fileFakeSession 在 fakeSession 基础上实现 relayclient 的文件帧能力。
type fileFakeSession struct {
	*fakeSession
	mu       sync.Mutex
	frames   int
	payloads [][]byte
	handler  func(transfer.Inbound)
}

func (s *fileFakeSession) SendFileData(_ uint32, payload []byte, _ []byte) error {
	s.mu.Lock()
	s.frames++
	s.payloads = append(s.payloads, append([]byte(nil), payload...))
	s.mu.Unlock()
	return nil
}

func (s *fileFakeSession) firstPayload() []byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.payloads) == 0 {
		return nil
	}
	return append([]byte(nil), s.payloads[0]...)
}

func (s *fileFakeSession) SelfMemberID() []byte { return s.memberID }

func (s *fileFakeSession) SetInboundFileDataHandler(fn func(transfer.Inbound)) {
	s.mu.Lock()
	s.handler = fn
	s.mu.Unlock()
}

func (s *fileFakeSession) frameCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.frames
}

type fileDialer struct {
	mu       sync.Mutex
	sessions []*fileFakeSession
}

func (d *fileDialer) Dial(_ context.Context, cfg DialConfig) (Session, error) {
	s := &fileFakeSession{fakeSession: &fakeSession{memberID: crypto.MemberID(cfg.Identity.Ed25519Pub)}}
	d.mu.Lock()
	d.sessions = append(d.sessions, s)
	d.mu.Unlock()
	return s, nil
}

func TestTransferManagerLifecycleAndEvents(t *testing.T) {
	dialer := &fileDialer{}
	env := newTestEnvWith(t, func(o *Options) { o.Dialer = dialer })
	env.createVault(t)

	ch, err := NewChannels(env.core).Create("文件信道")
	if err != nil {
		t.Fatalf("create channel: %v", err)
	}
	markTestPeerOnline(env, ch.ID)
	src := filepath.Join(t.TempDir(), "payload.bin")
	if err := os.WriteFile(src, []byte("hello file transfer"), 0o600); err != nil {
		t.Fatalf("write payload: %v", err)
	}

	tr := NewTransfers(env.core)
	tr.setErrorWrapper(func(err error) error { return WrapError(err) })
	created, err := tr.Send(ch.ID, []string{src})
	if err != nil {
		t.Fatalf("send: %v", err)
	}
	if sess := dialer.sessions[0]; sess != nil {
		offer, perr := transfer.ParseOffer(sess.firstPayload())
		if perr != nil {
			t.Fatalf("parse offer: %v", perr)
		}
		if offer.DEKMode != transfer.DEKModeChannelRSA || len(offer.RSAWrappedDEK) == 0 {
			t.Fatalf("attachment DEK should be wrapped by channel RSA private key: %+v", offer)
		}
	}
	if len(created) != 1 {
		t.Fatalf("created = %d, want 1", len(created))
	}
	out := created[0]
	if out.ChannelID != ch.ID || out.Direction != "out" || out.File.Name != "payload.bin" {
		t.Fatalf("unexpected transfer DTO: %+v", out)
	}
	if env.core.transferCount() != 1 {
		t.Fatalf("manager count = %d", env.core.transferCount())
	}
	if _, err := env.core.TransferByID(out.ID); err != nil {
		t.Fatalf("TransferByID: %v", err)
	}
	if !env.hasEvent(EventTransferProg) {
		t.Fatal("transfer:progress not emitted")
	}
	if !env.hasEvent(EventTransferState) {
		t.Fatal("transfer:state not emitted")
	}
	listed, err := tr.List(ch.ID)
	if err != nil || len(listed) != 1 {
		t.Fatalf("list = %v, err=%v", listed, err)
	}
	dialer.mu.Lock()
	sess := dialer.sessions[len(dialer.sessions)-1]
	dialer.mu.Unlock()
	if sess.frameCount() == 0 {
		t.Fatal("OFFER frame was not sent through the session transport")
	}

	// 锁定后必须关闭管理器（释放 blob 句柄与明文 DEK）。
	env.core.Lock()
	if env.core.transferCount() != 0 {
		t.Fatalf("managers should be closed on lock: %d", env.core.transferCount())
	}

	// 解锁后按需重建（会话也重新建立）。
	if _, err := env.core.Unlock(strongPassword); err != nil {
		t.Fatalf("unlock: %v", err)
	}
	if _, err := env.core.TransferManager(ch.ID); err != nil {
		t.Fatalf("manager after unlock: %v", err)
	}
	if env.core.transferCount() != 1 {
		t.Fatalf("manager should be recreated: %d", env.core.transferCount())
	}
}

func TestTransferManagerRejectsUnsupportedSession(t *testing.T) {
	env := newTestEnv(t)
	env.createVault(t)
	ch, err := NewChannels(env.core).Create("普通信道")
	if err != nil {
		t.Fatalf("create channel: %v", err)
	}
	if _, err := env.core.TransferManager(ch.ID); err == nil {
		t.Fatal("session without file capability must fail explicitly")
	}
}

func TestTransferManagerInvalidChannel(t *testing.T) {
	env := newTestEnv(t)
	env.createVault(t)
	if _, err := env.core.TransferManager("not-a-channel"); err == nil {
		t.Fatal("invalid channel id must fail")
	}
	var appErr *AppError
	if err := func() error { _, e := env.core.TransferManager("not-a-channel"); return e }(); err != nil {
		appErr = AsAppError(err)
	}
	if appErr == nil || appErr.Code != CodeChannelInvalid {
		t.Fatalf("code = %+v", appErr)
	}
}

// 离线附件：目标离线时以 queued 入队不报错；目标上线后 FlushQueued 自动重发 OFFER。
func TestOfflineAttachmentQueuedAndFlushedOnPeerOnline(t *testing.T) {
	dialer := &fileDialer{}
	env := newTestEnvWith(t, func(o *Options) { o.Dialer = dialer })
	env.createVault(t)
	ch, err := NewChannels(env.core).Create("离线附件信道")
	if err != nil {
		t.Fatalf("create channel: %v", err)
	}
	bob := newTestIdentity(t)
	bobID := env.addMember(t, ch.ID, bob)
	src := filepath.Join(t.TempDir(), "pending.bin")
	if err := os.WriteFile(src, []byte("queued payload"), 0o600); err != nil {
		t.Fatal(err)
	}
	tr := NewTransfersWithWrapper(env.core, func(err error) error { return WrapError(err) })
	created, err := tr.SendDirect(ch.ID, bobID, []string{src})
	if err != nil {
		t.Fatalf("offline send direct: %v", err)
	}
	if len(created) != 1 || created[0].State != "queued" {
		t.Fatalf("created = %+v, want queued", created)
	}
	for _, s := range dialer.sessions {
		if s.frameCount() != 0 {
			t.Fatalf("queued transfer must not send frames while peer offline: %d", s.frameCount())
		}
	}
	m, err := env.core.TransferManager(ch.ID)
	if err != nil {
		t.Fatalf("manager: %v", err)
	}
	markOnline(env, ch.ID, bobID)
	m.FlushQueued()
	total := 0
	for _, s := range dialer.sessions {
		total += s.frameCount()
	}
	if total == 0 {
		t.Fatal("OFFER should be resent once peer is online")
	}
	got, err := m.Get(created[0].ID)
	if err != nil || got.State != "offering" {
		t.Fatalf("flushed transfer = %+v err=%v, want offering", got, err)
	}
}
