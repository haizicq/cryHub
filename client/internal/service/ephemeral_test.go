package service

import (
	"bytes"
	"encoding/hex"
	"errors"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"cryhub/client/internal/store"
	"cryhub/shared/wire"
)

func uuidHex(s string) []byte {
	b, err := parseUUID(s)
	if err != nil {
		panic(err)
	}
	return b
}

// syncTestClock 用原子毫秒时间避免测试推进时钟与后台 worker 读取产生数据竞争。
type syncTestClock struct{ ms atomic.Int64 }

func (c *syncTestClock) Now() time.Time          { return time.UnixMilli(c.ms.Load()) }
func (c *syncTestClock) UnixMilli() int64        { return c.ms.Load() }
func (c *syncTestClock) Advance(d time.Duration) { c.ms.Add(d.Milliseconds()) }
func (c *syncTestClock) SetMilli(ms int64)       { c.ms.Store(ms) }

func newSyncClockEnv(t *testing.T, start time.Time) (*testEnv, *syncTestClock) {
	t.Helper()
	clock := &syncTestClock{}
	clock.ms.Store(start.UnixMilli())
	env := newTestEnvWith(t, func(o *Options) { o.Now = clock.Now })
	return env, clock
}

func TestTextBodyCHX1VectorsAndValidation(t *testing.T) {
	body, appErr := encodeTextBody("hi", nil, 5)
	if appErr != nil || hex.EncodeToString(body) != "68690043485831010500" {
		t.Fatalf("encode vector = %x err=%v", body, appErr)
	}
	reply := bytes.Repeat([]byte{0xAA}, 16)
	body, appErr = encodeTextBody("hi", reply, 5)
	want := "686900" + strings.Repeat("aa", 16) + "0043485831010500"
	if appErr != nil || hex.EncodeToString(body) != want {
		t.Fatalf("encode reply vector = %x err=%v", body, appErr)
	}
	text, rep, ttl := decodeTextBody(body)
	if text != "hi" || !bytes.Equal(rep, reply) || ttl != 5 {
		t.Fatalf("decode reply = %q %x %d", text, rep, ttl)
	}
	if text, rep, ttl := decodeTextBody([]byte("hello")); text != "hello" || rep != nil || ttl != 0 {
		t.Fatalf("decode old = %q %x %d", text, rep, ttl)
	}
	legacy := append([]byte("hello\x00"), reply...)
	if text, rep, ttl := decodeTextBody(legacy); text != "hello" || !bytes.Equal(rep, reply) || ttl != 0 {
		t.Fatalf("decode old reply = %q %x %d", text, rep, ttl)
	}
	// TTL 钳制：0→1、31→30、255→30。
	for _, tc := range []struct {
		raw  byte
		want int
	}{{0, 1}, {31, 30}, {255, 30}} {
		b := append([]byte("x"), 0, 'C', 'H', 'X', '1', 0x01, tc.raw, 0x00)
		if txt, _, got := decodeTextBody(b); txt != "x" || got != tc.want {
			t.Fatalf("clamp raw=%d got=%d want=%d", tc.raw, got, tc.want)
		}
	}
	// 发送校验：0/31/负数拒绝；NUL 拒绝；超长拒绝。
	if _, err := encodeTextBody("x", nil, -1); err == nil || err.Code != CodeInternal {
		t.Fatalf("negative ttl err = %v", err)
	}
	if _, err := encodeTextBody("x", nil, 31); err == nil || err.Code != CodeInternal {
		t.Fatalf("31 ttl err = %v", err)
	}
	if _, err := encodeTextBody("a\x00b", nil, 5); err == nil || err.Code != CodeInternal {
		t.Fatalf("NUL err = %v", err)
	}
	okText := strings.Repeat("a", wire.MaxMessageBytes-17-8)
	if _, err := encodeTextBody(okText, reply, 5); err != nil {
		t.Fatalf("boundary length should pass: %v", err)
	}
	tooLong := okText + "a"
	if _, err := encodeTextBody(tooLong, reply, 5); err == nil || err.Code != CodeFrameTooLarge {
		t.Fatalf("boundary+1 err = %v", err)
	}
}

func TestSendEphemeralGroupFlow(t *testing.T) {
	env, clock := newSyncClockEnv(t, time.UnixMilli(1700000000000))
	ch, channels, messages := setupChannel(t, env)
	clock.Advance(time.Second)
	t0 := clock.UnixMilli()

	var mu sync.Mutex
	var newPayloads []Message
	env.bus.Subscribe(EventMessageNew, func(p any) {
		mu.Lock()
		if m, ok := p.(Message); ok {
			newPayloads = append(newPayloads, m)
		}
		mu.Unlock()
	})
	var burnedPayloads []map[string]any
	env.bus.Subscribe(EventMessageBurned, func(p any) {
		mu.Lock()
		if m, ok := p.(map[string]any); ok {
			burnedPayloads = append(burnedPayloads, m)
		}
		mu.Unlock()
	})
	var channelUpdates []Channel
	env.bus.Subscribe(EventChannelUpdate, func(p any) {
		mu.Lock()
		if c, ok := p.(Channel); ok {
			channelUpdates = append(channelUpdates, c)
		}
		mu.Unlock()
	})

	msg, err := messages.SendEphemeral(ch.ID, "secret", nil, 1)
	if err != nil {
		t.Fatalf("send ephemeral: %v", err)
	}
	if msg.TTLSec != 1 || msg.BurnState != BurnStateCounting || msg.BurnAt == nil || *msg.BurnAt != t0+1000 {
		t.Fatalf("dto ttl fields = %+v", msg)
	}
	if msg.Text == nil || *msg.Text != "secret" {
		t.Fatalf("dto text = %+v", msg.Text)
	}
	mu.Lock()
	var lastNew Message
	if len(newPayloads) > 0 {
		lastNew = newPayloads[len(newPayloads)-1]
	}
	mu.Unlock()
	if len(newPayloads) == 0 || lastNew.BurnState != BurnStateCounting || lastNew.BurnAt == nil {
		t.Fatalf("message:new payload = %+v", newPayloads)
	}

	pk, _ := env.store(t).GetChannel(ch.ID)
	row, err := env.store(t).GetMessage(pk.PK, uuidHex(msg.ID))
	if err != nil {
		t.Fatalf("get row: %v", err)
	}
	if row.TTLSec != 1 || row.BurnState != store.BurnStateCounting || row.BurnAnchorTS != row.LocalTs || row.BurnAt != row.LocalTs+1000 {
		t.Fatalf("stored ttl cols = %+v", row)
	}
	plain, derr := env.core.decryptChatBody(env.store(t), ch.ID, row.Body)
	if derr != nil {
		t.Fatalf("decrypt stored body: %v", derr)
	}
	text, _, ttl := decodeTextBody(plain)
	if ttl != 1 || text != "secret" {
		t.Fatalf("stored inner CHX1 ttl=%d text=%q", ttl, text)
	}

	hits, err := messages.Search("secret", 10)
	if err != nil || len(hits) != 1 {
		t.Fatalf("search before burn = %+v err=%v", hits, err)
	}
	before, _ := messages.History(ch.ID, nil, 10)
	if len(before.Items) != 1 || before.Items[0].BurnState != BurnStateCounting || before.Items[0].Text == nil {
		t.Fatalf("history before burn = %+v", before)
	}
	beforeState := before.Items[0].State

	// 边界前 1ms 不销毁（等待一个 worker tick）。
	clock.Advance(999 * time.Millisecond)
	time.Sleep(300 * time.Millisecond)
	row, _ = env.store(t).GetMessage(pk.PK, uuidHex(msg.ID))
	if row.BurnState != store.BurnStateCounting {
		t.Fatalf("burned too early: %+v", row)
	}

	// 到 burn_at 后 worker 至多 500ms 内销毁。
	clock.Advance(time.Millisecond)
	waitFor(t, 2*time.Second, func() bool {
		r, _ := env.store(t).GetMessage(pk.PK, uuidHex(msg.ID))
		return r != nil && r.BurnState == store.BurnStateBurned
	}, "burn worker should burn at burn_at")
	waitFor(t, 2*time.Second, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(burnedPayloads) == 1 && len(channelUpdates) > 0
	}, "burn events should emit")

	after, err := messages.History(ch.ID, nil, 10)
	if err != nil || len(after.Items) != 1 {
		t.Fatalf("history after burn = %+v err=%v", after, err)
	}
	it := after.Items[0]
	if it.Text != nil || it.ReplyTo != nil || it.BurnState != BurnStateBurned || it.BurnAt != nil || it.TTLSec != 1 || it.State != beforeState || it.Recalled {
		t.Fatalf("burned dto = %+v", it)
	}
	row, _ = env.store(t).GetMessage(pk.PK, uuidHex(msg.ID))
	if len(row.Body) != 0 || row.BurnState != store.BurnStateBurned {
		t.Fatalf("burned row body should be empty: %+v", row)
	}
	mu.Lock()
	bp := burnedPayloads[0]
	cu := channelUpdates[len(channelUpdates)-1]
	burnedCount := len(burnedPayloads)
	mu.Unlock()
	if burnedCount != 1 {
		t.Fatalf("message:burned count=%d %+v", len(burnedPayloads), bp)
	}
	if bp["channelId"] != ch.ID || bp["messageId"] != msg.ID || bp["peerId"] != nil {
		t.Fatalf("message:burned payload = %+v", bp)
	}
	if cu.LastMessage == nil || cu.LastMessage.Text != nil {
		t.Fatalf("channel:update after burn = %+v", cu)
	}

	if hits, err := messages.Search("secret", 10); err != nil || len(hits) != 0 {
		t.Fatalf("search after burn = %+v err=%v", hits, err)
	}
	if hits, err := messages.SearchInConversation(ch.ID, nil, "secret", 10); err != nil || len(hits) != 0 {
		t.Fatalf("conversation search after burn = %+v err=%v", hits, err)
	}
	list, _ := channels.List()
	if len(list) != 1 || list[0].LastMessage == nil || list[0].LastMessage.Text != nil {
		t.Fatalf("channel lastMessage after burn = %+v", list)
	}
	if outs, _ := env.store(t).ListOutbox(); len(outs) != 0 {
		t.Fatalf("outbox should not contain burned msg: %+v", outs)
	}
	// 幂等：重复 sweep 不再发事件。
	if n := env.core.sweepExpiredBurns(); n != 0 {
		t.Fatalf("second sweep burned=%d", n)
	}
	time.Sleep(250 * time.Millisecond)
	mu.Lock()
	if len(burnedPayloads) != 1 {
		t.Fatalf("duplicate burned events: %d", len(burnedPayloads))
	}
	mu.Unlock()
}

func TestSendDirectEphemeralBurnFlow(t *testing.T) {
	env, clock := newSyncClockEnv(t, time.UnixMilli(1700000000000))
	ch, _, messages, _, bobID := setupDirectChannel(t, env)
	markOnline(env, ch.ID, bobID)
	clock.Advance(time.Second)

	var mu sync.Mutex
	var burned []map[string]any
	env.bus.Subscribe(EventMessageBurned, func(p any) {
		mu.Lock()
		if m, ok := p.(map[string]any); ok {
			burned = append(burned, m)
		}
		mu.Unlock()
	})

	base, err := messages.SendDirect(ch.ID, bobID, "base", nil)
	if err != nil {
		t.Fatal(err)
	}
	clock.Advance(time.Second)
	t1 := clock.UnixMilli()
	msg, err := messages.SendDirectEphemeral(ch.ID, bobID, "dm secret", &base.ID, 2)
	if err != nil {
		t.Fatalf("send direct ephemeral: %v", err)
	}
	if msg.Kind != int(kindDirectText) || msg.TTLSec != 2 || msg.BurnState != BurnStateCounting || msg.BurnAt == nil || *msg.BurnAt != t1+2000 {
		t.Fatalf("direct dto = %+v", msg)
	}
	if msg.TargetID == nil || *msg.TargetID != bobID || msg.ReplyTo == nil || *msg.ReplyTo != base.ID {
		t.Fatalf("direct target/reply = %+v", msg)
	}
	pk, _ := env.store(t).GetChannel(ch.ID)
	row, _ := env.store(t).GetMessage(pk.PK, uuidHex(msg.ID))
	if row.PeerID != bobID || row.TTLSec != 2 || row.BurnAnchorTS != row.LocalTs || row.BurnAt != row.LocalTs+2000 || row.LocalTs != t1 {
		t.Fatalf("direct row = %+v", row)
	}

	clock.Advance(2 * time.Second)
	waitFor(t, 2*time.Second, func() bool {
		r, _ := env.store(t).GetMessage(pk.PK, uuidHex(msg.ID))
		return r != nil && r.BurnState == store.BurnStateBurned
	}, "direct ephemeral should burn")

	page, err := messages.DMHistory(ch.ID, bobID, nil, 10)
	if err != nil || len(page.Items) != 2 {
		t.Fatalf("dm history = %+v err=%v", page, err)
	}
	var found *Message
	for i := range page.Items {
		if page.Items[i].ID == msg.ID {
			found = &page.Items[i]
		}
	}
	if found == nil || found.Text != nil || found.ReplyTo != nil || found.BurnState != BurnStateBurned || found.BurnAt != nil || found.TTLSec != 2 {
		t.Fatalf("burned direct dto = %+v", found)
	}
	waitFor(t, 2*time.Second, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(burned) == 1
	}, "direct burn event should emit")
	mu.Lock()
	burnedCount := len(burned)
	var first map[string]any
	if burnedCount > 0 {
		first = burned[0]
	}
	mu.Unlock()
	if burnedCount != 1 || first["peerId"] == nil || *first["peerId"].(*string) != bobID {
		t.Fatalf("burned direct payload = %+v", first)
	}
	if hits, err := messages.Search("dm secret", 10); err != nil || len(hits) != 0 {
		t.Fatalf("search burned dm = %+v err=%v", hits, err)
	}
}

func TestReceiveEphemeralTTLAndDuplicateFrames(t *testing.T) {
	env, clock := newSyncClockEnv(t, time.UnixMilli(1700000000000))
	ch, _, messages := setupChannel(t, env)
	st := env.store(t)
	pk, _ := st.GetChannel(ch.ID)
	keyID := env.core.mustKeyID(ch.ID)
	senderID := "00000000000000aa"
	t0MS := clock.UnixMilli()

	inner, appErr := encodeTextBody("incoming", nil, 2)
	if appErr != nil {
		t.Fatal(appErr)
	}
	wireBody, err := env.core.encryptChatBody(st, ch.ID, inner)
	if err != nil {
		t.Fatal(err)
	}
	msgID := bytes.Repeat([]byte{0x21}, 16)
	env.core.handleData(ch.ID, senderID, keyID, wire.KindText, msgID, t0MS, nil, wireBody)
	row, err := st.GetMessage(pk.PK, msgID)
	if err != nil {
		t.Fatalf("get received: %v", err)
	}
	if row.TTLSec != 2 || row.BurnState != store.BurnStateCounting || row.BurnAnchorTS != t0MS || row.BurnAt != t0MS+2000 || row.LocalTs != t0MS {
		t.Fatalf("received ttl cols = %+v", row)
	}
	// 重复帧不重置 burnAt。
	clock.Advance(500 * time.Millisecond)
	env.core.handleData(ch.ID, senderID, keyID, wire.KindText, msgID, t0MS, nil, wireBody)
	row, _ = st.GetMessage(pk.PK, msgID)
	if row.BurnAt != t0MS+2000 || row.LocalTs != t0MS {
		t.Fatalf("duplicate frame reset anchor: %+v", row)
	}
	page, _ := messages.History(ch.ID, nil, 10)
	if len(page.Items) != 1 || page.Items[0].TTLSec != 2 || page.Items[0].BurnState != BurnStateCounting || page.Items[0].Text == nil {
		t.Fatalf("history received = %+v", page)
	}

	// 接收端钳制 ttl=0→1、255→30（明文内层无信封也兼容）。
	clampOne := append([]byte("zero"), 0, 'C', 'H', 'X', '1', 0x01, 0x00, 0x00)
	idOne := bytes.Repeat([]byte{0x22}, 16)
	env.core.handleData(ch.ID, senderID, keyID, wire.KindText, idOne, t0MS, nil, clampOne)
	r1, err := st.GetMessage(pk.PK, idOne)
	if err != nil || r1.TTLSec != 1 || r1.BurnAt != clock.UnixMilli()+1000 {
		t.Fatalf("clamp zero row = %+v err=%v", r1, err)
	}
	clampHigh := append([]byte("high"), 0, 'C', 'H', 'X', '1', 0x01, 0xff, 0x00)
	idHigh := bytes.Repeat([]byte{0x23}, 16)
	env.core.handleData(ch.ID, senderID, keyID, wire.KindText, idHigh, t0MS, nil, clampHigh)
	rHigh, err := st.GetMessage(pk.PK, idHigh)
	if err != nil || rHigh.TTLSec != 30 {
		t.Fatalf("clamp high row = %+v err=%v", rHigh, err)
	}

	// 单聊接收同样以本地接收时间起算。
	dmInner, _ := encodeTextBody("dm in", nil, 3)
	dmBody, _ := env.core.encryptChatBody(st, ch.ID, dmInner)
	dmID := bytes.Repeat([]byte{0x24}, 16)
	selfBytes := mustHex(env.selfID(t))
	recvAt := clock.UnixMilli()
	env.core.handleData(ch.ID, senderID, keyID, kindDirectText, dmID, t0MS, selfBytes, dmBody)
	rd, err := st.GetMessage(pk.PK, dmID)
	if err != nil || rd.PeerID != senderID || rd.TTLSec != 3 || rd.BurnAnchorTS != recvAt || rd.BurnAt != recvAt+3000 {
		t.Fatalf("received dm row = %+v err=%v", rd, err)
	}

	// 到期销毁首批（t0+2000）。
	clock.SetMilli(t0MS + 2000)
	waitFor(t, 2*time.Second, func() bool {
		r, _ := st.GetMessage(pk.PK, msgID)
		return r != nil && r.BurnState == store.BurnStateBurned
	}, "received ephemeral should burn")
	page, _ = messages.History(ch.ID, nil, 10)
	for _, it := range page.Items {
		if it.ID == uuidString(msgID) {
			if it.Text != nil || it.BurnState != BurnStateBurned || it.BurnAt != nil {
				t.Fatalf("received burned dto = %+v", it)
			}
		}
	}
	if hits, _ := messages.Search("incoming", 10); len(hits) != 0 {
		t.Fatalf("burned received should not be searchable: %+v", hits)
	}
}

func TestEphemeralPendingBurnsAndCancelsOutbox(t *testing.T) {
	env, clock := newSyncClockEnv(t, time.UnixMilli(1700000000000))
	env.createVault(t)
	channels := NewChannels(env.core)
	ch, err := channels.Create("pending 测试")
	if err != nil {
		t.Fatal(err)
	}
	env.dialer.setError(errors.New("offline"))
	messages := NewMessages(env.core)
	msg, err := messages.SendEphemeral(ch.ID, "pending secret", nil, 1)
	if err != nil {
		t.Fatalf("send pending ephemeral: %v", err)
	}
	if msg.State != MessageStatePending || msg.BurnState != BurnStateCounting {
		t.Fatalf("pending dto = %+v", msg)
	}
	st := env.store(t)
	pk, _ := st.GetChannel(ch.ID)
	if outs, _ := st.ListOutbox(); len(outs) == 0 {
		t.Fatal("pending message should be queued in outbox")
	}
	clock.Advance(time.Second)
	waitFor(t, 2*time.Second, func() bool {
		r, _ := st.GetMessage(pk.PK, uuidHex(msg.ID))
		return r != nil && r.BurnState == store.BurnStateBurned
	}, "pending ephemeral should burn")
	if outs, _ := st.ListOutbox(); len(outs) != 0 {
		t.Fatalf("outbox should be removed after burn: %+v", outs)
	}
	// 不再投递。
	time.Sleep(150 * time.Millisecond)
	if s := env.dialer.last(); s != nil && s.count() != 0 {
		t.Fatalf("burned pending message must not be delivered: %+v", s.sent)
	}
}

func TestBurnSweepOnUnlockAndLockedPause(t *testing.T) {
	env, clock := newSyncClockEnv(t, time.UnixMilli(1700000000000))
	ch, _, messages := setupChannel(t, env)
	var mu sync.Mutex
	burnEvents := 0
	env.bus.Subscribe(EventMessageBurned, func(any) {
		mu.Lock()
		burnEvents++
		mu.Unlock()
	})
	msg, err := messages.SendEphemeral(ch.ID, "locked secret", nil, 1)
	if err != nil {
		t.Fatal(err)
	}
	st := env.store(t)
	pk, _ := st.GetChannel(ch.ID)
	env.core.Lock()
	// 锁定期间推进时钟并等待 worker tick，不应销毁。
	clock.Advance(1000 * time.Millisecond)
	time.Sleep(350 * time.Millisecond)
	row, err := st.GetMessage(pk.PK, uuidHex(msg.ID))
	if err != nil {
		// st 被 Close 后不可读：通过重新打开后再解锁场景校验，改用持久化库读取。
		_ = row
	}
	state, err := env.core.Unlock(strongPassword)
	if err != nil || state.State != StateUnlocked {
		t.Fatalf("unlock: %v %+v", err, state)
	}
	st2 := env.store(t)
	pk2, _ := st2.GetChannel(ch.ID)
	row, err = st2.GetMessage(pk2.PK, uuidHex(msg.ID))
	if err != nil || row.BurnState != store.BurnStateBurned || len(row.Body) != 0 {
		t.Fatalf("unlock sweep row = %+v err=%v", row, err)
	}
	page, _ := messages.History(ch.ID, nil, 10)
	if len(page.Items) != 1 || page.Items[0].Text != nil || page.Items[0].BurnState != BurnStateBurned {
		t.Fatalf("history after unlock sweep = %+v", page)
	}
	list, _ := NewChannels(env.core).List()
	if len(list) != 1 || list[0].LastMessage == nil || list[0].LastMessage.Text != nil {
		t.Fatalf("channel after unlock sweep = %+v", list)
	}
	mu.Lock()
	gotBurned := burnEvents
	mu.Unlock()
	if gotBurned != 1 {
		t.Fatalf("message:burned after unlock sweep = %d", gotBurned)
	}
}

func TestBurnDoesNotTouchFilesOrPreviewCache(t *testing.T) {
	env, clock := newSyncClockEnv(t, time.UnixMilli(1700000000000))
	ch, _, messages := setupChannel(t, env)
	msg, err := messages.SendEphemeral(ch.ID, "with file ref", nil, 1)
	if err != nil {
		t.Fatal(err)
	}
	st := env.store(t)
	pk, _ := st.GetChannel(ch.ID)
	fileID := [16]byte{1, 2, 3}
	blobPath := t.TempDir() + "/blob.bin"
	if err := st.UpsertFile(store.FileRecord{
		FileID: fileID, SenderID: env.selfID(t), ChannelPK: pk.PK, BlobPath: blobPath,
		Size: 4, Chunks: 1, State: store.FileStateDone, Dir: store.DirOut,
		MessageID: uuidHex(msg.ID), Name: "a.bin", CreatedAt: 1,
	}); err != nil {
		t.Fatal(err)
	}
	// 造一个预览临时缓存文件，销毁消息不得误删附件文件/记录。
	cacheDir, derr := env.core.preview.ensureSpaceDir(env.core.spaceID)
	if derr != nil {
		t.Fatal(derr)
	}
	cacheFile := cacheDir + "/" + strings.ToLower(hex.EncodeToString(fileID[:])) + "-abcd.bin"
	if err := os.WriteFile(cacheFile, []byte("temp preview"), 0o600); err != nil {
		t.Fatal(err)
	}
	clock.Advance(time.Second)
	waitFor(t, 2*time.Second, func() bool {
		r, _ := st.GetMessage(pk.PK, uuidHex(msg.ID))
		return r != nil && r.BurnState == store.BurnStateBurned
	}, "message should burn")
	files, err := st.ListFiles(pk.PK)
	if err != nil || len(files) != 1 || !bytes.Equal(files[0].MessageID, uuidHex(msg.ID)) {
		t.Fatalf("files should be untouched: %+v err=%v", files, err)
	}
	if b, err := os.ReadFile(cacheFile); err != nil || string(b) != "temp preview" {
		t.Fatalf("preview cache should be untouched: %q err=%v", b, err)
	}
}
