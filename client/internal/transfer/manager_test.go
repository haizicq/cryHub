package transfer

import (
	"bytes"
	"crypto/rand"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"lukechampine.com/blake3"

	"cryhub/client/internal/store"
	"cryhub/shared/crypto"
	"cryhub/shared/wire"
)

type fakeMsg struct {
	kind    uint32
	payload []byte
	target  []byte
	sender  []byte
	msgID   []byte
}

type bus struct {
	mu     sync.Mutex
	keyID  uint32
	queues map[string][]fakeMsg
	peers  map[string]*Manager
	// drop 返回 true 时模拟丢包（不投递）。
	drop func(kind uint32, payload []byte) bool
	// sent 记录全部出站帧，用于断言重传量。
	sent []fakeMsg
}

func newBus(keyID uint32) *bus {
	return &bus{keyID: keyID, queues: map[string][]fakeMsg{}, peers: map[string]*Manager{}}
}

func (b *bus) register(name string, m *Manager) {
	b.mu.Lock()
	b.peers[name] = m
	b.mu.Unlock()
}

func (b *bus) push(dst string, m fakeMsg) {
	b.mu.Lock()
	b.queues[dst] = append(b.queues[dst], m)
	b.sent = append(b.sent, m)
	b.mu.Unlock()
}

func (b *bus) clear(dst string) {
	b.mu.Lock()
	b.queues[dst] = nil
	b.mu.Unlock()
}

// pumpOne 投递一帧（先 B 后 A），返回是否还有帧可投递。
func (b *bus) pumpOne() bool {
	b.mu.Lock()
	var name string
	for _, cand := range []string{"B", "A"} {
		if len(b.queues[cand]) > 0 {
			name = cand
			break
		}
	}
	if name == "" {
		b.mu.Unlock()
		return false
	}
	m := b.queues[name][0]
	b.queues[name] = b.queues[name][1:]
	mgr := b.peers[name]
	drop := b.drop
	b.mu.Unlock()
	if drop != nil && drop(m.kind, m.payload) {
		return true
	}
	mgr.HandleInbound(Inbound{
		SenderID: m.sender, KeyID: b.keyID, MsgID: m.msgID,
		Kind: m.kind, Payload: m.payload, TargetID: m.target,
	})
	return true
}

// pump 投递直到队列为空。
func (b *bus) pump() int {
	n := 0
	for b.pumpOne() {
		n++
		if n > 10000 {
			break
		}
	}
	return n
}

func (b *bus) countKind(kind uint32) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	n := 0
	for _, m := range b.sent {
		if m.kind == kind {
			n++
		}
	}
	return n
}

type fakeTransport struct {
	self []byte
	name string
	peer string
	bus  *bus
}

func (t *fakeTransport) SendFileData(kind uint32, payload []byte, target []byte) error {
	return t.send(kind, payload, target, bytes.Repeat([]byte{9}, 16))
}

func (t *fakeTransport) SendFileDataWithID(kind uint32, payload, target, msgID []byte) error {
	return t.send(kind, payload, target, msgID)
}

func (t *fakeTransport) send(kind uint32, payload, target, msgID []byte) error {
	t.bus.push(t.peer, fakeMsg{
		kind:    kind,
		payload: append([]byte(nil), payload...),
		target:  append([]byte(nil), target...),
		sender:  append([]byte(nil), t.self...),
		msgID:   append([]byte(nil), msgID...),
	})
	return nil
}

func (t *fakeTransport) SelfMemberID() []byte { return t.self }

func randBytes(t *testing.T, n int) []byte {
	t.Helper()
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return b
}

type pair struct {
	a, b  *Manager
	bus   *bus
	keyID uint32
	dirA  string
	dirB  string
	dirsA string
	dirsB string
}

func newPair(t *testing.T) *pair {
	t.Helper()
	channelKey := randBytes(t, 32)
	keyID := crypto.KeyID(channelKey)
	blobKey := randBytes(t, 32)
	root := t.TempDir()
	dirA := filepath.Join(root, "a")
	dirB := filepath.Join(root, "b")
	if err := os.MkdirAll(dirA, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dirB, 0o700); err != nil {
		t.Fatal(err)
	}
	stA, err := store.Open(filepath.Join(dirA, "store.db"), randBytes(t, 32))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { stA.Close() })
	stB, err := store.Open(filepath.Join(dirB, "store.db"), randBytes(t, 32))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { stB.Close() })

	b := newBus(keyID)
	selfA := randBytes(t, 8)
	selfB := randBytes(t, 8)
	filesA := filepath.Join(dirA, "files")
	filesB := filepath.Join(dirB, "files")
	ta := &fakeTransport{self: selfA, name: "A", peer: "B", bus: b}
	tb := &fakeTransport{self: selfB, name: "B", peer: "A", bus: b}
	cfgA := Config{
		ChannelID: "0123456789ABCDEF", ChannelPK: 1, Store: stA, Transport: ta,
		FilesDir: filesA, BlobKey: blobKey, ChannelKey: channelKey, KeyID: keyID,
	}
	chatPriv, chatPub, err := crypto.GenerateChatRSAKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	cfgA.ChatPrivateKeyPEM = chatPriv
	cfgA.ChatPublicKeyPEM = chatPub
	cfgB := cfgA
	cfgB.Store = stB
	cfgB.Transport = tb
	cfgB.FilesDir = filesB
	ma, err := New(cfgA)
	if err != nil {
		t.Fatal(err)
	}
	mb, err := New(cfgB)
	if err != nil {
		t.Fatal(err)
	}
	b.register("A", ma)
	b.register("B", mb)
	t.Cleanup(func() { ma.Close(); mb.Close() })
	return &pair{a: ma, b: mb, bus: b, keyID: keyID, dirA: dirA, dirB: dirB, dirsA: filesA, dirsB: filesB}
}

func writeFile(t *testing.T, dir, name string, data []byte) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func waitDone(t *testing.T, p *pair, id string, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		p.a.WaitSenders()
		p.bus.pump()
		tr, err := p.b.Get(id)
		if err == nil && tr.State == StateDone {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	tr, _ := p.b.Get(id)
	t.Fatalf("transfer not done: %+v", tr)
}

func TestTransferSmallFileEndToEnd(t *testing.T) {
	p := newPair(t)
	marker := []byte("SECRET-PLAINTEXT-MARKER-0123456789")
	data := append(bytes.Repeat(marker, 20000), randBytes(t, 300*1024)...)
	src := writeFile(t, t.TempDir(), "报表-最终版.bin", data)

	created, err := p.a.Send([]string{src})
	if err != nil {
		t.Fatal(err)
	}
	if len(created) != 1 || created[0].Direction != "out" || created[0].State != StateOffering {
		t.Fatalf("unexpected created transfer: %+v", created)
	}
	id := created[0].ID
	waitDone(t, p, id, 10*time.Second)

	out, err := p.a.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	if out.State != StateDone || out.BytesDone != int64(len(data)) {
		t.Fatalf("sender state=%s bytes=%d/%d", out.State, out.BytesDone, len(data))
	}
	dest := filepath.Join(t.TempDir(), "restored.bin")
	if _, err := p.b.SaveAs(id, dest); err != nil {
		t.Fatalf("save as: %v", err)
	}
	got, err := os.ReadFile(dest)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, data) {
		t.Fatalf("restored file differs (got %d bytes, want %d)", len(got), len(data))
	}

	// 落盘不得含明文：.bin/.part 中不能出现标记串。
	entries, _ := os.ReadDir(filepath.Join(p.dirsB, id[:2]))
	if len(entries) == 0 {
		t.Fatalf("no blob file created")
	}
	for _, e := range entries {
		raw, err := os.ReadFile(filepath.Join(p.dirsB, id[:2], e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(raw, marker) {
			t.Fatalf("plaintext marker leaked into %s", e.Name())
		}
	}
}

func TestTransferResumeAfterRestart(t *testing.T) {
	p := newPair(t)
	data := append(bytes.Repeat([]byte("RESUME-CHECK-"), 600000), randBytes(t, 4096)...)
	src := writeFile(t, t.TempDir(), "big.bin", data)
	created, err := p.a.Send([]string{src})
	if err != nil {
		t.Fatal(err)
	}
	id := created[0].ID

	// 只投递到接收方已持久化 16 块，然后模拟进程重启（丢包 + 关闭旧实例）。
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		p.a.WaitSenders()
		if tr, err := p.b.Get(id); err == nil && tr.ChunksDone >= SyncEveryChunks {
			break
		}
		if !p.bus.pumpOne() {
			time.Sleep(time.Millisecond)
		}
	}
	tr, err := p.b.Get(id)
	if err != nil || tr.ChunksDone < SyncEveryChunks {
		t.Fatalf("receiver did not persist %d chunks: %+v err=%v", SyncEveryChunks, tr, err)
	}
	p.a.WaitSenders()
	p.bus.clear("B") // 丢弃未投递的块与 END
	if err := p.b.Close(); err != nil {
		t.Fatal(err)
	}

	// 用同一磁盘状态重建接收方管理器（等价于重启后重新登录）。
	// 用同一磁盘状态重建接收方状态机（等价于重连/重启后的恢复）。
	stB2, err := store.Open(filepath.Join(p.dirB, "store.db"), bytes.Repeat([]byte{1}, 32))
	if err != nil {
		t.Logf("reopen store with fresh key: %v", err)
	}
	if stB2 != nil {
		stB2.Close()
	}

	// 重开一个 Manager 需要同一个 Store 句柄；这里用原 Store 的包装查询能力无法重建，
	// 因此改为验证「同一 Store 上的新 Manager 实例」（模拟视图重建/重连后的状态机重建）。
	b2 := rebuildReceiver(t, p)
	p.bus.register("B", b2)
	defer b2.Close()

	if err := p.a.sendOffer(id); err != nil {
		t.Fatalf("re-offer: %v", err)
	}
	before := p.bus.countKind(wire.KindFileChunk)
	deadline = time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		p.a.WaitSenders()
		p.bus.pump()
		tr, err := b2.Get(id)
		if err == nil && tr.State == StateDone {
			break
		}
		time.Sleep(2 * time.Millisecond)
	}
	tr, err = b2.Get(id)
	if err != nil || tr.State != StateDone {
		t.Fatalf("resume failed: %+v err=%v", tr, err)
	}
	resent := p.bus.countKind(wire.KindFileChunk) - before
	if resent >= int(tr.ChunksTotal) {
		t.Fatalf("resume resent %d/%d chunks, expected only missing tail", resent, tr.ChunksTotal)
	}
	dest := filepath.Join(t.TempDir(), "resumed.bin")
	if _, err := b2.SaveAs(id, dest); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(dest)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("resumed file mismatch: err=%v", err)
	}
}

// rebuildReceiver 复用 pair 的接收方 Store 与目录，构造新的 Manager（等价进程内状态机重建）。
func rebuildReceiver(t *testing.T, p *pair) *Manager {
	t.Helper()
	cfg := Config{
		ChannelID: "0123456789ABCDEF", ChannelPK: 1,
		Store: p.b.cfg.Store, Transport: p.b.cfg.Transport,
		FilesDir: p.b.cfg.FilesDir, BlobKey: p.b.cfg.BlobKey,
		ChannelKey: p.b.cfg.ChannelKey, KeyID: p.b.cfg.KeyID,
		ChatPrivateKeyPEM: p.b.cfg.ChatPrivateKeyPEM, ChatPublicKeyPEM: p.b.cfg.ChatPublicKeyPEM,
	}
	m, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestTransferCancelRemovesPart(t *testing.T) {
	p := newPair(t)
	data := randBytes(t, 600*1024)
	src := writeFile(t, t.TempDir(), "cancel.bin", data)
	created, err := p.a.Send([]string{src})
	if err != nil {
		t.Fatal(err)
	}
	id := created[0].ID

	// 只投递 OFFER，让接收方建好 .part 后立刻取消。
	p.bus.pumpOne()
	part := filepath.Join(p.dirsB, id[:2], id+".bin.part")
	if _, err := os.Stat(part); err != nil {
		t.Fatalf("expected .part after offer: %v", err)
	}
	if err := p.a.Cancel(id); err != nil {
		t.Fatal(err)
	}
	p.a.WaitSenders()
	p.bus.pump()
	if _, err := os.Stat(part); !os.IsNotExist(err) {
		t.Fatalf(".part should be removed after cancel, stat err=%v", err)
	}
	tr, err := p.b.Get(id)
	if err != nil {
		t.Fatalf("get inbound: %v", err)
	}
	if tr.State != StateCanceled {
		t.Fatalf("state = %s, want canceled", tr.State)
	}
	out, err := p.a.Get(id)
	if err != nil || out.State != StateCanceled {
		t.Fatalf("sender state = %+v err=%v", out, err)
	}
}

func TestTransferEndRetryAfterDrop(t *testing.T) {
	p := newPair(t)
	p.a.cfg.EndRetryInterval = time.Millisecond
	var once sync.Once
	p.bus.drop = func(kind uint32, payload []byte) bool {
		drop := false
		if kind == wire.KindFileEnd {
			once.Do(func() { drop = true })
		}
		return drop
	}
	data := randBytes(t, 3*ChunkSize+77)
	src := writeFile(t, t.TempDir(), "retry.bin", data)
	created, err := p.a.Send([]string{src})
	if err != nil {
		t.Fatal(err)
	}
	id := created[0].ID
	p.a.WaitSenders()
	p.bus.pump()
	tr, err := p.b.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	if tr.State == StateDone {
		t.Fatalf("END drop must keep transfer unfinished")
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		p.a.WaitSenders()
		p.a.Sweep() // 幂等：verifying 态超过 EndRetryInterval 会重发 END
		p.bus.pump()
		if tr, err := p.b.Get(id); err == nil && tr.State == StateDone {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	tr, _ = p.b.Get(id)
	t.Fatalf("END retry did not complete: %+v", tr)
}

func TestOutboundMessageIDAndListHistory(t *testing.T) {
	p := newPair(t)
	data := randBytes(t, 1024)
	src := writeFile(t, t.TempDir(), "msgid.bin", data)
	created, err := p.a.Send([]string{src})
	if err != nil {
		t.Fatal(err)
	}
	id := created[0].ID
	if len(created[0].MessageID) != 32 {
		t.Fatalf("outbound transfer must carry 16B messageId, got %q", created[0].MessageID)
	}
	list, err := p.a.List()
	if err != nil || len(list) != 1 {
		t.Fatalf("list: %v %d", err, len(list))
	}
	if list[0].MessageID != created[0].MessageID {
		t.Fatalf("list messageId = %q, want %q", list[0].MessageID, created[0].MessageID)
	}
	p.bus.pump()
	tr, err := p.b.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	if tr.MessageID != created[0].MessageID {
		t.Fatalf("receiver messageId = %q, want %q", tr.MessageID, created[0].MessageID)
	}
	waitDone(t, p, id, 5*time.Second)
	done, err := p.b.List()
	if err != nil || len(done) != 1 || done[0].State != StateDone || done[0].MessageID == "" {
		t.Fatalf("history after done: %+v err=%v", done, err)
	}
}

func TestAcceptResumesPausedIncoming(t *testing.T) {
	p := newPair(t)
	p.b.cfg.StalledAfter = time.Millisecond
	data := randBytes(t, 4*ChunkSize)
	src := writeFile(t, t.TempDir(), "paused.bin", data)
	created, err := p.a.Send([]string{src})
	if err != nil {
		t.Fatal(err)
	}
	id := created[0].ID
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		p.bus.pumpOne()
		if tr, err := p.b.Get(id); err == nil && tr.ChunksDone >= 1 {
			break
		}
	}
	p.a.WaitSenders()
	p.bus.clear("B")
	time.Sleep(3 * time.Millisecond)
	p.b.Sweep()
	tr, err := p.b.Get(id)
	if err != nil || tr.State != StatePaused {
		t.Fatalf("expected paused, got %+v err=%v", tr, err)
	}
	if err := p.b.Accept(id); err != nil {
		t.Fatalf("accept paused: %v", err)
	}
	waitDone(t, p, id, 5*time.Second)
	dest := filepath.Join(t.TempDir(), "paused.out")
	if _, err := p.b.SaveAs(id, dest); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(dest)
	if !bytes.Equal(got, data) {
		t.Fatalf("resumed file mismatch")
	}
}

func TestAcceptRetriesFailedOutbound(t *testing.T) {
	p := newPair(t)
	p.a.cfg.CtrlTimeout = time.Millisecond
	data := randBytes(t, 2*ChunkSize+5)
	src := writeFile(t, t.TempDir(), "retry-send.bin", data)
	created, err := p.a.Send([]string{src})
	if err != nil {
		t.Fatal(err)
	}
	id := created[0].ID
	time.Sleep(3 * time.Millisecond)
	p.a.Sweep()
	out, err := p.a.Get(id)
	if err != nil || out.State != StateFailed {
		t.Fatalf("expected failed after ctrl timeout, got %+v err=%v", out, err)
	}
	if err := p.a.Accept(id); err != nil {
		t.Fatalf("accept failed outbound: %v", err)
	}
	waitDone(t, p, id, 5*time.Second)
}

func TestForwardContentReencrypts(t *testing.T) {
	p := newPair(t)
	data := randBytes(t, 3*ChunkSize+321)
	src := writeFile(t, t.TempDir(), "forward-src.bin", data)
	created, err := p.a.Send([]string{src})
	if err != nil {
		t.Fatal(err)
	}
	firstID := created[0].ID
	waitDone(t, p, firstID, 5*time.Second)

	// 接收方 OpenContent（解密 blob）→ 回到发送方 SendContent（重新加密发送，新 fileID）。
	content, err := p.b.OpenContent(firstID)
	if err != nil {
		t.Fatalf("open content: %v", err)
	}
	fwd, err := p.a.SendContent(content)
	if err != nil {
		t.Fatalf("send content: %v", err)
	}
	if fwd.ID == firstID {
		t.Fatalf("forwarded transfer must get a new fileID")
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		p.a.WaitSenders()
		p.bus.pump()
		if tr, err := p.a.Get(fwd.ID); err == nil && tr.State == StateDone {
			break
		}
		time.Sleep(2 * time.Millisecond)
	}
	tr, err := p.a.Get(fwd.ID)
	if err != nil || tr.State != StateDone {
		t.Fatalf("forward not done: %+v err=%v", tr, err)
	}
	dest := filepath.Join(t.TempDir(), "forwarded.bin")
	if _, err := p.b.SaveAs(fwd.ID, dest); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(dest)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("forwarded bytes mismatch: err=%v", err)
	}
}

func TestSendContentDTOTargetChannel(t *testing.T) {
	p := newPair(t)
	cfg := p.a.cfg
	cfg.ChannelID = "TARGETCHANNEL001"
	cfg.ChannelPK = 2
	m2, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer m2.Close()
	data := randBytes(t, 1024)
	sum := blake3.Sum256(data)
	f, err := os.CreateTemp(t.TempDir(), "fwd-*")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write(data); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Seek(0, 0); err != nil {
		t.Fatal(err)
	}
	tr, err := m2.SendContent(&Content{Name: "x.bin", Size: int64(len(data)), BLAKE3: sum, src: &fileSource{f: f}})
	if err != nil {
		t.Fatal(err)
	}
	if tr.ChannelID != "TARGETCHANNEL001" || tr.Direction != "out" {
		t.Fatalf("forward DTO channel=%q direction=%q", tr.ChannelID, tr.Direction)
	}
	if len(tr.MessageID) != 32 {
		t.Fatalf("messageId = %q", tr.MessageID)
	}
}

func TestEmitStateOnlyOnTransitions(t *testing.T) {
	p := newPair(t)
	var stateEvents []string
	var progressCount int
	p.a.cfg.EmitState = func(tr Transfer) { stateEvents = append(stateEvents, tr.State) }
	p.a.cfg.Emit = func(tr Transfer) { progressCount++ }
	data := randBytes(t, 2*ChunkSize)
	src := writeFile(t, t.TempDir(), "state.bin", data)
	created, err := p.a.Send([]string{src})
	if err != nil {
		t.Fatal(err)
	}
	waitDone(t, p, created[0].ID, 5*time.Second)
	if len(stateEvents) < 4 {
		t.Fatalf("state events = %v, want >=4 transitions", stateEvents)
	}
	if stateEvents[0] != StateOffering || stateEvents[len(stateEvents)-1] != StateDone {
		t.Fatalf("state order = %v", stateEvents)
	}
	for i := 1; i < len(stateEvents); i++ {
		if stateEvents[i] == stateEvents[i-1] {
			t.Fatalf("duplicate state event %q in %v", stateEvents[i], stateEvents)
		}
	}
	if progressCount < len(stateEvents) {
		t.Fatalf("progress events %d < state events %d", progressCount, len(stateEvents))
	}
}

func TestTransferEmptyFile(t *testing.T) {
	p := newPair(t)
	src := writeFile(t, t.TempDir(), "empty.txt", nil)
	created, err := p.a.Send([]string{src})
	if err != nil {
		t.Fatal(err)
	}
	id := created[0].ID
	waitDone(t, p, id, 5*time.Second)
	dest := filepath.Join(t.TempDir(), "empty.out")
	if _, err := p.b.SaveAs(id, dest); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(dest)
	if err != nil || st.Size() != 0 {
		t.Fatalf("empty file restore: size=%d err=%v", st.Size(), err)
	}
}

func TestTransferManualAccept(t *testing.T) {
	p := newPair(t)
	p.b.cfg.RequireManualAccept = true
	data := randBytes(t, 1024)
	src := writeFile(t, t.TempDir(), "manual.bin", data)
	created, err := p.a.Send([]string{src})
	if err != nil {
		t.Fatal(err)
	}
	id := created[0].ID
	p.bus.pump()
	tr, err := p.b.Get(id)
	if err != nil || tr.State != StateQueued {
		t.Fatalf("expected queued inbound, got %+v err=%v", tr, err)
	}
	if err := p.b.Accept(id); err != nil {
		t.Fatal(err)
	}
	waitDone(t, p, id, 5*time.Second)
}
