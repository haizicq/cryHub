package relay

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/coder/websocket"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	"cryhub/shared/wire"
	wirepb "cryhub/shared/wire/gen"
)

const (
	// WSPath 是移动 WebSocket 网关的固定端点路径。
	WSPath = "/ws/relay"
	// wsReadLimit 是 WebSocket 单条消息在传输层的硬上限：320 KiB 帧上限 + 64 KiB 余量
	// （= gRPC 默认 max_recv_msg_bytes 384 KiB）。这样 (320 KiB, 384 KiB] 的消息仍进入
	// 共享 session 由帧大小校验回 2001 FRAME_TOO_LARGE；超过 384 KiB 由 WS 层直接
	// 以 1009 StatusMessageTooBig 关闭，避免无界内存分配。
	wsReadLimit = wire.MaxFrameBytes + 64<<10
	// wsWriteTimeout 对齐 docs/03 §8 的单次写超时（15s）。
	wsWriteTimeout = 15 * time.Second
)

var (
	// errWSNotBinary 表示客户端发来文本消息（协议只接受二进制 protobuf 消息）。
	errWSNotBinary = errors.New("relay: websocket message must be binary")
	// errWSBadFrame 表示二进制消息不是合法的 ClientFrame（protobuf 解码失败）。
	errWSBadFrame = errors.New("relay: invalid client frame encoding")
)

// wsTracker 跟踪活动 WebSocket 连接，供停机时强制关闭。
// 只保存连接指针，不保存任何帧/身份/内容。
type wsTracker struct {
	mu    sync.Mutex
	conns map[*websocket.Conn]struct{}
}

func newWSTracker() *wsTracker {
	return &wsTracker{conns: make(map[*websocket.Conn]struct{})}
}

func (t *wsTracker) add(c *websocket.Conn) {
	t.mu.Lock()
	t.conns[c] = struct{}{}
	t.mu.Unlock()
}

func (t *wsTracker) remove(c *websocket.Conn) {
	t.mu.Lock()
	delete(t.conns, c)
	t.mu.Unlock()
}

// closeAll 强制关闭当前所有 WebSocket 连接（幂等：已关闭的连接 CloseNow 是无害的）。
func (t *wsTracker) closeAll() {
	t.mu.Lock()
	conns := make([]*websocket.Conn, 0, len(t.conns))
	for c := range t.conns {
		conns = append(conns, c)
	}
	t.mu.Unlock()
	for _, c := range conns {
		_ = c.CloseNow()
	}
}

// CloseWS 强制关闭所有活动 WebSocket 连接。
// 停机时先 BroadcastAll(SERVER_SHUTDOWN) 并留出写出时间，再调用本方法兜底。
func (r *Relay) CloseWS() {
	if r.ws != nil {
		r.ws.closeAll()
	}
}

// WSHandler 返回只暴露 /ws/relay 的 HTTP 处理器。
// 调用方负责监听与 TLS：非 dev_insecure 下必须用 WSS 承载（同一证书，TLS 1.3）。
func (r *Relay) WSHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc(WSPath, r.ServeWS)
	return mux
}

// ServeWS 把一条 WebSocket 连接接入与 gRPC 相同的会话状态机。
// 每条二进制消息恰好是一个序列化的 cryhub.v1.ClientFrame/ServerFrame（没有 gRPC 5 字节前缀）。
// 不落盘、不解析密文；准入/路由/限流全部复用 serve。
func (r *Relay) ServeWS(w http.ResponseWriter, req *http.Request) {
	conn, err := websocket.Accept(w, req, &websocket.AcceptOptions{
		// 移动端 App/H5 webview 的 Origin 与中继地址不同源；认证依赖信道密钥的
		// 挑战-应答（proof/verifier），不依赖浏览器同源策略。生产必须走 WSS。
		InsecureSkipVerify: true,
		// 帧已由应用层加密，禁用压缩以免额外 CPU 与压缩侧信道。
		CompressionMode: websocket.CompressionDisabled,
	})
	if err != nil {
		r.log.Debug("ws accept failed", "err", err)
		return
	}
	// 默认读上限仅 32 KiB，必须显式放开到 320 KiB + 余量。
	conn.SetReadLimit(wsReadLimit)
	r.ws.add(conn)
	defer r.ws.remove(conn)
	// 兜底：任何退出路径都强制释放底层连接与读写协程。
	defer conn.CloseNow()

	ctx, cancel := context.WithCancel(req.Context())
	defer cancel()

	stream := &wsStream{conn: conn, ctx: ctx}
	err = r.serve(stream, remoteIP(req.RemoteAddr))

	// 协议层的 Error 帧/退出路径已由 session 完成；这里只发 WebSocket 关闭帧。
	switch protoErr := stream.protoError(); {
	case errors.Is(protoErr, errWSNotBinary):
		_ = conn.Close(websocket.StatusUnsupportedData, "binary protobuf messages required")
	case errors.Is(protoErr, errWSBadFrame):
		_ = conn.Close(websocket.StatusInvalidFramePayloadData, "invalid client frame")
	case status.Code(err) == codes.ResourceExhausted:
		// 每 IP / 全局连接预算拒绝：与 gRPC 一致不发任何 protobuf 帧，仅关闭连接。
		_ = conn.Close(websocket.StatusTryAgainLater, "connection limit reached")
	default:
		_ = conn.Close(websocket.StatusNormalClosure, "")
	}
}

// wsStream 把一条 WebSocket 连接适配为 frameStream：一条二进制消息 = 一帧 protobuf。
type wsStream struct {
	conn *websocket.Conn
	ctx  context.Context

	mu   sync.Mutex
	perr error
}

func (s *wsStream) setProtoError(err error) error {
	s.mu.Lock()
	s.perr = err
	s.mu.Unlock()
	return err
}

func (s *wsStream) protoError() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.perr
}

// Send 把 ServerFrame 序列化为单条二进制消息写出（无长度前缀、无 gRPC 5 字节前缀）。
// 只由 session 的 writer（或握手阶段同一协程）调用，天然单写者。
func (s *wsStream) Send(f *wirepb.ServerFrame) error {
	b, err := proto.Marshal(f)
	if err != nil {
		return err
	}
	if len(b) > wire.MaxFrameBytes {
		return fmt.Errorf("relay: server frame too large (%d bytes)", len(b))
	}
	ctx, cancel := context.WithTimeout(s.ctx, wsWriteTimeout)
	defer cancel()
	return s.conn.Write(ctx, websocket.MessageBinary, b)
}

// Recv 读取下一条二进制消息并解码为 ClientFrame。
// 文本消息与非法 protobuf 记录为协议错误，由 ServeWS 选择对应的 WebSocket 关闭码。
func (s *wsStream) Recv() (*wirepb.ClientFrame, error) {
	typ, data, err := s.conn.Read(s.ctx)
	if err != nil {
		return nil, err
	}
	if typ != websocket.MessageBinary {
		return nil, s.setProtoError(fmt.Errorf("%w: %v", errWSNotBinary, typ))
	}
	f := &wirepb.ClientFrame{}
	if err := proto.Unmarshal(data, f); err != nil {
		return nil, s.setProtoError(fmt.Errorf("%w: %v", errWSBadFrame, err))
	}
	return f, nil
}

// Context 返回连接生命周期上下文（随 HTTP 请求结束/取消）。
func (s *wsStream) Context() context.Context { return s.ctx }

// remoteIP 从 HTTP RemoteAddr 提取源 IP，作为每 IP 连接限额键（与 streamIP 同口径）。
// 返回值只进日志/指标，不包含任何用户身份。
func remoteIP(addr string) string {
	if addr == "" {
		return unknownIPKey
	}
	if host, _, err := net.SplitHostPort(addr); err == nil && host != "" {
		return host
	}
	return addr
}
