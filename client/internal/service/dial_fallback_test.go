package service

import (
	"strings"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// 复现：先保存远程中继网络配置（信道 ID 尚未绑定本地信道），再新建信道；
// 浏览新信道会按需触发文件管理器建连，必须使用已保存的远程配置，而不是回落到 127.0.0.1 默认地址。
func TestNewChannelDialsConfiguredRemoteProfile(t *testing.T) {
	env := newTestEnv(t)
	env.createVault(t)

	relay := NewRelay(env.core)
	profile, err := relay.UpsertNetwork(NetworkProfileInput{
		Name:      "远程中继",
		Host:      "192.168.3.200",
		Port:      9443,
		ChannelID: "ABCDEFGH12345678",
		Insecure:  true,
	})
	if err != nil {
		t.Fatalf("upsert network: %v", err)
	}

	ch, err := NewChannels(env.core).Create("远程新信道")
	if err != nil {
		t.Fatalf("create channel: %v", err)
	}
	if _, err := env.core.dialChannel(ch.ID); err != nil {
		t.Fatalf("dial new channel: %v", err)
	}

	env.dialer.mu.Lock()
	cfg := env.dialer.lastConfig
	env.dialer.mu.Unlock()
	if cfg.Addr != "192.168.3.200:9443" || !cfg.Insecure {
		t.Fatalf("new channel dialed %q insecure=%v, want configured remote profile", cfg.Addr, cfg.Insecure)
	}
	rs, _ := relay.Status()
	if rs.State != "active" || rs.Addr != "192.168.3.200:9443" || rs.NetworkID == "" || rs.NetworkName != "远程中继" {
		t.Fatalf("relay state = %+v", rs)
	}
	networks, _ := relay.Networks()
	if len(networks) != 1 || rs.NetworkID != profile.ID {
		t.Fatalf("networks = %+v relay = %+v", networks, rs)
	}

	list, err := NewChannels(env.core).List()
	if err != nil || len(list) != 1 || list[0].RelayAddr != "192.168.3.200:9443" {
		t.Fatalf("channel relay addr = %+v err=%v", list, err)
	}
}

// 活动网络优先于“最近更新的网络配置”：即使信道尚未绑定配置，也走用户当前选中的网络。
func TestActiveProfileWinsForUnboundChannel(t *testing.T) {
	env := newTestEnv(t)
	env.createVault(t)

	channels := NewChannels(env.core)
	chActive, err := channels.Create("活动信道")
	if err != nil {
		t.Fatalf("create active channel: %v", err)
	}
	relay := NewRelay(env.core)
	profileA, err := relay.UpsertNetwork(NetworkProfileInput{
		Name: "活动网络", Host: "10.0.0.1", Port: 9443, ChannelID: chActive.ID, Insecure: true,
	})
	if err != nil {
		t.Fatalf("upsert A: %v", err)
	}
	if _, err := relay.SwitchNetwork(profileA.ID); err != nil {
		t.Fatalf("switch A: %v", err)
	}
	// 后保存的配置更新时间更晚，但活动网络仍然是 A。
	if _, err := relay.UpsertNetwork(NetworkProfileInput{
		Name: "备用网络", Host: "10.0.0.2", Port: 9443, ChannelID: "ABCDEFGH12345678", Insecure: true,
	}); err != nil {
		t.Fatalf("upsert B: %v", err)
	}

	chNew, err := channels.Create("未绑定信道")
	if err != nil {
		t.Fatalf("create unbound channel: %v", err)
	}
	if _, err := env.core.dialChannel(chNew.ID); err != nil {
		t.Fatalf("dial unbound channel: %v", err)
	}
	env.dialer.mu.Lock()
	addr := env.dialer.lastConfig.Addr
	env.dialer.mu.Unlock()
	if addr != "10.0.0.1:9443" {
		t.Fatalf("unbound channel dialed %q, want active profile 10.0.0.1:9443", addr)
	}
}

// 中继不可达时不把英文 rpc error 原文抛给界面。
func TestDialErrorIsUserFriendly(t *testing.T) {
	env := newTestEnv(t)
	env.createVault(t)
	ch, err := NewChannels(env.core).Create("不可达信道")
	if err != nil {
		t.Fatalf("create channel: %v", err)
	}
	env.dialer.setError(status.Error(codes.Unavailable,
		`connection error: desc = "transport: Error while dialing: dial tcp 127.0.0.1:9443: connectex: No connection could be made"`))

	if _, err := env.core.dialChannel(ch.ID); err == nil {
		t.Fatal("dial must fail")
	} else {
		appErr := AsAppError(err)
		if appErr == nil {
			t.Fatalf("error type = %T, want *AppError", err)
		}
		if strings.Contains(appErr.Message, "rpc error") || strings.Contains(appErr.Message, "desc =") {
			t.Fatalf("raw grpc error leaked: %q", appErr.Message)
		}
		if !strings.Contains(appErr.Message, "无法连接中继服务器") || !strings.Contains(appErr.Message, "127.0.0.1:1") {
			t.Fatalf("unexpected friendly message: %q", appErr.Message)
		}
	}
}
