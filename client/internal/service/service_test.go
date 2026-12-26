package service

import (
	"context"
	"encoding/json"
	"sort"
	"sync"
	"testing"
	"time"

	"cryhub/shared/crypto"
)

// strongPassword 满足 Go 侧策略（≥10 + ≥3 类字符，非常见口令）。
const strongPassword = "CryHub-Str0ng!Pass"

type sentFrame struct {
	TargetID []byte
	MsgID    []byte
	KeyID    uint32
	Kind     uint32
	TS       int64
	CT       []byte
}

type fakeSession struct {
	mu       sync.Mutex
	memberID []byte
	sent     []sentFrame
	sendErr  error
	closed   bool
}

func (s *fakeSession) SendSealed(msgID []byte, keyID, kind uint32, ts int64, ciphertext []byte) error {
	return s.record(nil, msgID, keyID, kind, ts, ciphertext)
}

// SendSealedTo 实现 TargetedSession（轮换单播）。
func (s *fakeSession) SendSealedTo(targetID, msgID []byte, keyID, kind uint32, ts int64, ciphertext []byte) error {
	return s.record(targetID, msgID, keyID, kind, ts, ciphertext)
}

func (s *fakeSession) record(targetID, msgID []byte, keyID, kind uint32, ts int64, ciphertext []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.sendErr != nil {
		return s.sendErr
	}
	s.sent = append(s.sent, sentFrame{
		TargetID: append([]byte(nil), targetID...),
		MsgID:    append([]byte(nil), msgID...),
		KeyID:    keyID,
		Kind:     kind,
		TS:       ts,
		CT:       append([]byte(nil), ciphertext...),
	})
	return nil
}

func (s *fakeSession) MemberID() []byte { return s.memberID }

func (s *fakeSession) Close() error {
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
	return nil
}

func (s *fakeSession) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.sent)
}

type fakeDialer struct {
	mu         sync.Mutex
	sessions   []*fakeSession
	err        error
	memberID   []byte
	lastConfig DialConfig
	rosterPeer bool // 为 true 时在 Dial 中回调“自己 + 1 个在线 peer”
	roster     []RosterMember
}

func (d *fakeDialer) Dial(_ context.Context, cfg DialConfig) (Session, error) {
	d.mu.Lock()
	if d.err != nil {
		err := d.err
		d.mu.Unlock()
		return nil, err
	}
	s := &fakeSession{memberID: crypto.MemberID(cfg.Identity.Ed25519Pub)}
	d.sessions = append(d.sessions, s)
	d.lastConfig = cfg
	withRoster := d.rosterPeer
	custom := append([]RosterMember(nil), d.roster...)
	d.mu.Unlock()
	if len(custom) > 0 && cfg.OnRoster != nil {
		cfg.OnRoster(custom)
	} else if withRoster && cfg.OnRoster != nil {
		selfID := crypto.MemberID(cfg.Identity.Ed25519Pub)
		selfPub := append([]byte(nil), cfg.Identity.Ed25519Pub...)
		// 有效绑定的在线 peer 身份（MemberID == BLAKE3(Ed25519Pub)[:8]）。
		master := make([]byte, 32)
		for i := range master {
			master[i] = 0x42
		}
		peer, _ := crypto.DeriveIdentity(master)
		cfg.OnRoster([]RosterMember{
			{MemberID: selfID, Ed25519Pub: selfPub, X25519Pub: append([]byte(nil), cfg.Identity.X25519Pub...), Status: 1},
			{MemberID: crypto.MemberID(peer.Ed25519Pub), Ed25519Pub: peer.Ed25519Pub, X25519Pub: peer.X25519Pub, Status: 1},
		})
	}
	return s, nil
}

func (d *fakeDialer) last() *fakeSession {
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.sessions) == 0 {
		return nil
	}
	return d.sessions[len(d.sessions)-1]
}

func (d *fakeDialer) setError(err error) {
	d.mu.Lock()
	d.err = err
	d.mu.Unlock()
}

type testEnv struct {
	core   *Core
	bus    *Bus
	dialer *fakeDialer
	dir    string
	events []string
	mu     sync.Mutex
}

func newTestEnv(t *testing.T) *testEnv {
	t.Helper()
	return newTestEnvWith(t, nil)
}

func newTestEnvWith(t *testing.T, mutate func(*Options)) *testEnv {
	t.Helper()
	dialer := &fakeDialer{}
	bus := NewBus()
	opts := Options{
		Dir:             t.TempDir(),
		Version:         "test",
		RelayAddr:       "127.0.0.1:1",
		Bus:             bus,
		Dialer:          dialer,
		OutboxInterval:  10 * time.Millisecond,
		DialTimeout:     time.Second,
		DisableAutoDial: true,
	}
	if mutate != nil {
		mutate(&opts)
	}
	core := New(opts)
	if err := core.Init(); err != nil {
		t.Fatalf("init: %v", err)
	}
	env := &testEnv{core: core, bus: bus, dialer: dialer, dir: opts.Dir}
	bus.SetSink(func(name string, payload any) {
		env.mu.Lock()
		env.events = append(env.events, name)
		env.mu.Unlock()
	})
	t.Cleanup(func() { core.Close() })
	return env
}

func (e *testEnv) createVault(t *testing.T) {
	t.Helper()
	state, err := e.core.Create(strongPassword, "测试提示词")
	if err != nil {
		t.Fatalf("create vault: %v", err)
	}
	if state.State != StateUnlocked {
		t.Fatalf("state = %q", state.State)
	}
}

func (e *testEnv) eventNames() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]string, len(e.events))
	copy(out, e.events)
	return out
}

func (e *testEnv) hasEvent(name string) bool {
	for _, n := range e.eventNames() {
		if n == name {
			return true
		}
	}
	return false
}

func waitFor(t *testing.T, timeout time.Duration, cond func() bool, message string) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timeout: %s", message)
}

// dtoKeys 返回 JSON 对象的顶层 key（用于断言过桥字段，防止密文/密钥泄漏）。
func dtoKeys(t *testing.T, v any) []string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
