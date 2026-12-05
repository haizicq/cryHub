package service

import "sync"

// 事件名（docs/09 §4），只发「已提交到本地库/已进入状态机」的结果。
const (
	EventVaultState     = "vault:state"
	EventChannelUpdate  = "channel:update"
	EventChannelRemoved = "channel:removed"
	EventMessageNew     = "message:new"
	EventMessageState   = "message:state"
	EventTransferProg   = "transfer:progress"
	EventRelayState     = "relay:state"
	EventMemberPresence = "member:presence"
	EventErrorToast     = "error:toast"
	EventKeyRotated     = "key:rotated"
	EventTypingUpdate   = "typing:update"
	EventReadUpdate     = "read:update"
	EventMemberRemoved  = "member:removed"
	EventSASState       = "sas:state"
)

// Bus 是 Go 侧事件分发点：
//   - 生产环境通过 SetSink 把事件转给 Wails（app.Event.Emit）；
//   - 单元测试通过 Subscribe 断言事件序列。
//
// Emit 不阻塞、不 panic：任何订阅方故障不影响状态机。
type Bus struct {
	mu     sync.RWMutex
	sink   func(name string, payload any)
	subs   map[string]map[int]func(payload any)
	nextID int
}

// NewBus 创建事件总线。
func NewBus() *Bus {
	return &Bus{subs: map[string]map[int]func(payload any){}}
}

// SetSink 设置宿主投递函数（Wails / 测试记录器）。传 nil 取消。
func (b *Bus) SetSink(fn func(name string, payload any)) {
	if b == nil {
		return
	}
	b.mu.Lock()
	b.sink = fn
	b.mu.Unlock()
}

// Emit 投递一个事件；payload 必须只含可 JSON 序列化的 DTO。
func (b *Bus) Emit(name string, payload any) {
	if b == nil {
		return
	}
	b.mu.RLock()
	sink := b.sink
	handlers := make([]func(payload any), 0, len(b.subs[name]))
	for _, fn := range b.subs[name] {
		handlers = append(handlers, fn)
	}
	b.mu.RUnlock()
	if sink != nil {
		sink(name, payload)
	}
	for _, fn := range handlers {
		fn(payload)
	}
}

// Subscribe 订阅事件，返回解绑函数（幂等）。
func (b *Bus) Subscribe(name string, fn func(payload any)) func() {
	if b == nil || fn == nil {
		return func() {}
	}
	b.mu.Lock()
	b.nextID++
	id := b.nextID
	if b.subs[name] == nil {
		b.subs[name] = map[int]func(payload any){}
	}
	b.subs[name][id] = fn
	b.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			b.mu.Lock()
			delete(b.subs[name], id)
			b.mu.Unlock()
		})
	}
}
