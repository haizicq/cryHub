package service

import (
	"net"
	"strings"
	"testing"

	"cryhub/shared/crypto"
)

func TestNetworkProfilesCRUDSwitchAndRoster(t *testing.T) {
	env := newTestEnv(t)
	env.createVault(t)
	ch, err := NewChannels(env.core).Create("网络测试信道")
	if err != nil {
		t.Fatalf("create channel: %v", err)
	}
	env.dialer.mu.Lock()
	env.dialer.rosterPeer = true
	env.dialer.mu.Unlock()

	relay := NewRelay(env.core)
	networks, err := relay.Networks()
	if err != nil || len(networks) != 1 || networks[0].ID != ch.NetworkID {
		t.Fatalf("initial bound network = %+v channel=%+v err=%v", networks, ch, err)
	}
	defaultNetworkID := networks[0].ID

	profile, err := relay.UpsertNetwork(NetworkProfileInput{
		Name:      "本地中继",
		Host:      "127.0.0.1",
		Port:      9443,
		ChannelID: ch.ID,
		Insecure:  true,
	})
	if err != nil {
		t.Fatalf("upsert: %v", err)
	}
	if profile.ID == "" || profile.ChannelID != ch.ID {
		t.Fatalf("profile = %+v", profile)
	}

	result, err := relay.SwitchNetwork(profile.ID)
	if err != nil {
		t.Fatalf("switch: %v", err)
	}
	if result.Relay.State != "active" || result.Relay.NetworkID != profile.ID || result.Relay.ChannelID != ch.ID {
		t.Fatalf("relay = %+v", result.Relay)
	}
	if result.Channel.RelayAddr != "127.0.0.1:9443" {
		t.Fatalf("channel relay addr = %q", result.Channel.RelayAddr)
	}
	if len(result.Members) != 2 || result.Channel.OnlineCount != 2 {
		t.Fatalf("members = %+v channel = %+v", result.Members, result.Channel)
	}
	env.dialer.mu.Lock()
	addr := env.dialer.lastConfig.Addr
	env.dialer.mu.Unlock()
	if addr != "127.0.0.1:9443" {
		t.Fatalf("dial addr = %q", addr)
	}

	messages := NewMessages(env.core)
	if _, err := messages.Send(ch.ID, "在线可发", nil); err != nil {
		t.Fatalf("send with online peer: %v", err)
	}

	// 服务端快照只剩自己：应把对端置离线；文本消息仍可发送，以待接收状态等待对方上线后重发。
	self := RosterMember{
		MemberID:   crypto.MemberID(env.core.vault.Identity.Ed25519Pub),
		Ed25519Pub: env.core.vault.Identity.Ed25519Pub,
		X25519Pub:  env.core.vault.Identity.X25519Pub,
	}
	env.core.applyRoster(ch.ID, []RosterMember{self})
	pendingMsg, err := messages.Send(ch.ID, "离线也可发", nil)
	if err != nil {
		t.Fatalf("send with offline peer: %v", err)
	}
	if pendingMsg.State != MessageStatePending {
		t.Fatalf("offline send state = %s, want pending", pendingMsg.State)
	}
	// 离线附件不再以 NOT_REGISTERED 拒绝（由专用测试覆盖入队与上线重发）。
	if _, err := NewTransfers(env.core).Send(ch.ID, []string{"not-used.bin"}); err == nil {
		t.Fatal("unsupported fake session must still fail explicitly")
	} else if appErr := AsAppError(err); appErr != nil && appErr.Code == CodeNotRegistered {
		t.Fatalf("offline file send must not be rejected by online gate: %v", err)
	}

	// 编辑配置并校验不合法端口被拒绝。
	updated, err := relay.UpsertNetwork(NetworkProfileInput{
		ID: profile.ID, Name: "改名后", Host: "10.1.2.3", Port: 9444, ChannelID: ch.ID, Insecure: true,
	})
	if err != nil || updated.Name != "改名后" || updated.CreatedAt != profile.CreatedAt {
		t.Fatalf("update = %+v err=%v", updated, err)
	}
	if _, err := relay.UpsertNetwork(NetworkProfileInput{Name: "bad", Host: "127.0.0.1", Port: 70000, ChannelID: ch.ID, Insecure: true}); err == nil {
		t.Fatal("invalid port must fail")
	}
	if _, err := relay.UpsertNetwork(NetworkProfileInput{Name: "bad", Host: "127.0.0.1", Port: 1, ChannelID: "not-a-channel", Insecure: true}); err == nil {
		t.Fatal("invalid channel must fail")
	}

	extra, err := relay.UpsertNetwork(NetworkProfileInput{Name: "临时网络", Host: "127.0.0.1", Port: 9444, Insecure: true})
	if err != nil {
		t.Fatalf("upsert extra network: %v", err)
	}
	if err := relay.RemoveNetwork(extra.ID); err != nil {
		t.Fatalf("remove unbound network: %v", err)
	}
	// 已被信道绑定的网络不得删除。
	if err := relay.RemoveNetwork(profile.ID); err == nil || !strings.Contains(err.Error(), "该网络已绑定信道") {
		t.Fatalf("remove bound network err = %v", err)
	}
	if err := relay.RemoveNetwork(defaultNetworkID); err != nil {
		t.Fatalf("remove unbound default network: %v", err)
	}
	networks, _ = relay.Networks()
	if len(networks) != 1 || networks[0].ID != profile.ID {
		t.Fatalf("networks after remove = %+v", networks)
	}
	if status, _ := relay.Status(); status.State != "active" {
		t.Fatalf("relay should stay active: %+v", status)
	}
}

func TestNetworkTestConnectivity(t *testing.T) {
	env := newTestEnv(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()
	port := ln.Addr().(*net.TCPAddr).Port

	relay := NewRelay(env.core)
	result, err := relay.TestNetwork(NetworkProfileInput{
		Name: "local", Host: "127.0.0.1", Port: port, ChannelID: "ABCDEFGH12345678", Insecure: true,
	})
	if err != nil || !result.OK || result.LatencyMs < 0 || result.Message != "连接成功" {
		t.Fatalf("test result = %+v err=%v", result, err)
	}

	if _, err := relay.TestNetwork(NetworkProfileInput{
		Name: "secure", Host: "127.0.0.1", Port: port, ChannelID: "ABCDEFGH12345678", Insecure: false,
	}); err == nil {
		t.Fatal("secure test without CA must fail validation")
	}
}

func TestSwitchNetworkRejectsUnknownChannel(t *testing.T) {
	env := newTestEnv(t)
	env.createVault(t)
	relay := NewRelay(env.core)
	profile, err := relay.UpsertNetwork(NetworkProfileInput{Name: "x", Host: "127.0.0.1", Port: 1, ChannelID: "ABCDEFGH12345678", Insecure: true})
	if err != nil {
		t.Fatalf("profile should be saved before the invite is imported: %v", err)
	}
	if _, err := relay.SwitchNetwork(profile.ID); err == nil || AsAppError(err).Code != CodeChannelInvalid {
		t.Fatalf("switch unknown channel err = %v", err)
	}
	if _, err := relay.SwitchNetwork("missing"); err == nil || !strings.Contains(err.Error(), "不存在") {
		t.Fatalf("switch missing err = %v", err)
	}
}
