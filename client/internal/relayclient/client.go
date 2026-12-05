// Package relayclient 实现 CryHub 客户端的 gRPC 会话与消息收发。
package relayclient

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"

	"cryhub/client/internal/transfer"
	"cryhub/shared/crypto"
	"cryhub/shared/ids"
	"cryhub/shared/wire"
	wirepb "cryhub/shared/wire/gen"
)

// Config 是连接参数。
type Config struct {
	Addr       string
	Insecure   bool
	TLSCAFile  string
	ServerName string
	ChannelID  string
	ChannelKey []byte
	Identity   *crypto.Identity
	KeyID      uint32
	Logger     *slog.Logger

	OnMessage  func(senderID string, keyID uint32, msgID []byte, ts int64, body []byte)
	OnPresence func(memberID []byte, status uint32)
	OnError    func(code uint32, msg string)
	// OnData 是 OnMessage 的扩展版本：额外携带 kind（docs/03 §4），用于区分
	// RECALL/READ/ROTATE 等控制帧。设置后优先于 OnMessage。
	OnData func(senderID string, keyID, kind uint32, msgID []byte, ts int64, body []byte)
	// KeyLookup 返回指定 keyID 的信道密钥（轮换后历史版本）。
	// 返回 32 字节才会被用于解密；nil 时只认当前 KeyID。
	KeyLookup func(keyID uint32) []byte
}

// Client 是一条已注册的信道会话。
type Client struct {
	cfg      Config
	conn     *grpc.ClientConn
	stream   wirepb.Relay_SessionClient
	seq      atomic.Uint32
	memberID []byte
	deviceID [16]byte
	pubs     map[string][]byte
	mu       sync.RWMutex
	closed   chan struct{}
	closeOne sync.Once
	log      *slog.Logger
	// onFileData 由 SetInboundFileDataHandler 注入（transfer 状态机），受 mu 保护。
	onFileData func(transfer.Inbound)
}

// Dial 建立连接并完成 Challenge→Hello 准入。
func Dial(ctx context.Context, cfg Config) (*Client, error) {
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	if len(cfg.ChannelKey) != 32 || cfg.Identity == nil {
		return nil, errors.New("relayclient: missing channel key or identity")
	}
	var creds credentials.TransportCredentials
	if cfg.Insecure {
		creds = insecure.NewCredentials()
	} else {
		if cfg.TLSCAFile == "" {
			return nil, errors.New("relayclient: tls_ca_file required when insecure=false")
		}
		pem, err := os.ReadFile(cfg.TLSCAFile)
		if err != nil {
			return nil, fmt.Errorf("relayclient: read ca: %w", err)
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(pem) {
			return nil, errors.New("relayclient: invalid CA pem")
		}
		creds = credentials.NewTLS(&tls.Config{RootCAs: pool, ServerName: cfg.ServerName, MinVersion: tls.VersionTLS13})
	}
	conn, err := grpc.NewClient(cfg.Addr, grpc.WithTransportCredentials(creds))
	if err != nil {
		return nil, err
	}
	c := &Client{cfg: cfg, conn: conn, pubs: map[string][]byte{}, closed: make(chan struct{}), log: cfg.Logger}
	c.memberID = crypto.MemberID(cfg.Identity.Ed25519Pub)
	if _, err := rand.Read(c.deviceID[:]); err != nil {
		conn.Close()
		return nil, err
	}
	if err := c.join(ctx, true); err != nil {
		// 已存在的信道要求 join_verifier 置空（docs/03 §3.1）；首建者才提交 seed。
		if strings.Contains(err.Error(), "1001") {
			if err2 := c.join(ctx, false); err2 == nil {
				go c.recvLoop()
				return c, nil
			} else {
				conn.Close()
				return nil, err2
			}
		}
		conn.Close()
		return nil, err
	}
	go c.recvLoop()
	return c, nil
}

func (c *Client) join(ctx context.Context, withSeed bool) error {
	stream, err := wirepb.NewRelayClient(c.conn).Session(ctx)
	if err != nil {
		return err
	}
	c.stream = stream
	if err := c.send(&wirepb.ClientFrame{Seq: c.nextSeq(), Body: &wirepb.ClientFrame_HelloRequest{HelloRequest: &wirepb.HelloRequest{
		ChannelId: c.cfg.ChannelID, ProtoVersion: wire.ProtoVersion,
	}}}); err != nil {
		return err
	}
	frame, err := stream.Recv()
	if err != nil {
		return err
	}
	ch := frame.GetChallenge()
	if ch == nil {
		if e := frame.GetError(); e != nil {
			return fmt.Errorf("relayclient: %s (%d)", e.Message, e.Code)
		}
		return errors.New("relayclient: expected challenge")
	}
	seed := crypto.VerifierSeed(c.cfg.ChannelKey)
	var joinVerifier []byte
	if withSeed {
		joinVerifier = seed
	}
	ts := time.Now().UnixMilli()
	helloSeq := c.nextSeq()
	sig := crypto.SignHello(c.cfg.Identity.Ed25519Priv, helloSeq, c.cfg.ChannelID, c.memberID, c.deviceID[:], c.cfg.Identity.Ed25519Pub, c.cfg.Identity.X25519Pub, ch.Nonce, ts)
	if err := c.send(&wirepb.ClientFrame{Seq: helloSeq, Body: &wirepb.ClientFrame_Hello{Hello: &wirepb.Hello{
		ChannelId:     c.cfg.ChannelID,
		MemberId:      c.memberID,
		DeviceId:      c.deviceID[:],
		Ed25519Pub:    c.cfg.Identity.Ed25519Pub,
		X25519Pub:     c.cfg.Identity.X25519Pub,
		JoinVerifier:  joinVerifier,
		Ts:            ts,
		ProtoVersion:  wire.ProtoVersion,
		ClientVersion: "cryhub-client/0.1",
		NonceEcho:     ch.Nonce,
		Proof:         crypto.JoinProof(seed, c.cfg.ChannelID, c.memberID, ch.Nonce),
		Sig:           sig,
	}}}); err != nil {
		return err
	}
	for {
		frame, err := stream.Recv()
		if err != nil {
			return err
		}
		if e := frame.GetError(); e != nil {
			return fmt.Errorf("relayclient: %s (%d)", e.Message, e.Code)
		}
		if j := frame.GetJoined(); j != nil {
			c.mu.Lock()
			for _, m := range j.Roster {
				c.pubs[string(m.MemberId)] = m.Ed25519Pub
			}
			c.mu.Unlock()
			return nil
		}
	}
}

func (c *Client) nextSeq() uint32 { return c.seq.Add(1) }

func (c *Client) send(f *wirepb.ClientFrame) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.stream.Send(f)
}

// SendText 加密并发送一条文本消息，返回 msgID。
func (c *Client) SendText(text string) ([]byte, error) {
	if len([]byte(text)) > wire.MaxMessageBytes {
		return nil, errors.New("relayclient: message too large")
	}
	msgID, err := ids.UUIDv7()
	if err != nil {
		return nil, err
	}
	ts := time.Now().UnixMilli()
	h := crypto.DataHeader{
		ChannelID: c.cfg.ChannelID,
		SenderID:  c.memberID,
		MsgID:     msgID[:],
		KeyID:     c.cfg.KeyID,
		Kind:      wire.KindText,
		TS:        ts,
	}
	key := crypto.MsgKey(c.cfg.ChannelKey, c.cfg.KeyID)
	ct, err := crypto.Seal(key, []byte(text), crypto.DataAAD(h))
	if err != nil {
		return nil, err
	}
	sig := crypto.SignData(c.cfg.Identity.Ed25519Priv, h, ct)
	if err := c.send(&wirepb.ClientFrame{Seq: c.nextSeq(), Body: &wirepb.ClientFrame_Data{Data: &wirepb.Data{
		ChannelId:  c.cfg.ChannelID,
		SenderId:   c.memberID,
		MsgId:      msgID[:],
		KeyId:      c.cfg.KeyID,
		Kind:       wire.KindText,
		Ts:         ts,
		Ciphertext: ct,
		Sig:        sig,
	}}}); err != nil {
		return nil, err
	}
	return msgID[:], nil
}

func (c *Client) recvLoop() {
	defer c.closeOne.Do(func() { close(c.closed) })
	for {
		frame, err := c.stream.Recv()
		if err != nil {
			return
		}
		switch body := frame.Body.(type) {
		case *wirepb.ServerFrame_Data:
			c.handleData(body.Data)
		case *wirepb.ServerFrame_Presence:
			if c.cfg.OnPresence != nil {
				c.cfg.OnPresence(body.Presence.MemberId, body.Presence.Status)
			}
		case *wirepb.ServerFrame_Error:
			if c.cfg.OnError != nil {
				c.cfg.OnError(body.Error.Code, body.Error.Message)
			}
		}
	}
}

func (c *Client) handleData(d *wirepb.Data) {
	if d == nil {
		return
	}
	// 文件类帧（OFFER/CHUNK/END/CTRL）交给 transfer 状态机，先于文本消息处理。
	if c.handleInboundFileData(d) {
		return
	}
	if len(d.Ciphertext) == 0 {
		return
	}
	if len(d.TargetId) > 0 && !bytes.Equal(d.TargetId, c.memberID) {
		return // 定向帧只处理发给本机的
	}
	c.mu.RLock()
	pub := c.pubs[string(d.SenderId)]
	c.mu.RUnlock()
	h := crypto.DataHeader{
		ChannelID: d.ChannelId,
		SenderID:  d.SenderId,
		MsgID:     d.MsgId,
		KeyID:     d.KeyId,
		Kind:      d.Kind,
		TS:        d.Ts,
		TargetID:  d.TargetId,
	}
	if pub != nil && len(d.Sig) > 0 && !crypto.VerifyData(pub, h, d.Ciphertext, d.Sig) {
		c.log.Warn("message signature verification failed", "sender", fmt.Sprintf("%x", d.SenderId))
		return
	}
	key := c.keyFor(d.KeyId)
	if key == nil {
		return
	}
	pt, err := crypto.Open(key, d.Ciphertext, crypto.DataAAD(h))
	if err != nil {
		c.log.Warn("message decrypt failed", "sender", fmt.Sprintf("%x", d.SenderId))
		return
	}
	if c.cfg.OnData != nil {
		c.cfg.OnData(fmt.Sprintf("%x", d.SenderId), d.KeyId, d.Kind, d.MsgId, d.Ts, pt)
		return
	}
	if c.cfg.OnMessage != nil {
		c.cfg.OnMessage(fmt.Sprintf("%x", d.SenderId), d.KeyId, d.MsgId, d.Ts, pt)
	}
}

func (c *Client) keyFor(keyID uint32) []byte {
	if c.cfg.KeyLookup != nil {
		if key := c.cfg.KeyLookup(keyID); len(key) == 32 {
			return crypto.MsgKey(key, keyID)
		}
	}
	if keyID == c.cfg.KeyID {
		return crypto.MsgKey(c.cfg.ChannelKey, keyID)
	}
	return nil
}

// MemberID 返回自身成员 ID。
func (c *Client) MemberID() []byte { return c.memberID }

// Close 关闭会话。
func (c *Client) Close() error {
	c.closeOne.Do(func() { close(c.closed) })
	return c.conn.Close()
}

// WaitClosed 阻塞到会话结束。
func (c *Client) WaitClosed() { <-c.closed }
