package service

import (
	"bytes"
	"encoding/base64"
	"strings"
	"testing"
	"time"

	"cryhub/shared/crypto"
	"cryhub/shared/wire"
)

func TestRosterTerminalTypePersistsToMembers(t *testing.T) {
	env := newTestEnv(t)
	env.createVault(t)
	channels := NewChannels(env.core)
	ch, err := channels.Create("终端类型信道")
	if err != nil {
		t.Fatalf("create channel: %v", err)
	}
	selfIdent := env.core.vault.Identity
	bob, err := crypto.DeriveIdentity(bytes.Repeat([]byte{0x37}, 32))
	if err != nil {
		t.Fatalf("derive identity: %v", err)
	}
	bobID := crypto.MemberID(bob.Ed25519Pub)
	env.core.applyRoster(ch.ID, []RosterMember{
		{
			MemberID:     crypto.MemberID(selfIdent.Ed25519Pub),
			Ed25519Pub:   selfIdent.Ed25519Pub,
			X25519Pub:    selfIdent.X25519Pub,
			Status:       wire.PresenceOnline,
			TerminalType: wire.TerminalDesktop,
		},
		{
			MemberID:     bobID,
			Ed25519Pub:   bob.Ed25519Pub,
			X25519Pub:    bob.X25519Pub,
			Status:       wire.PresenceOnline,
			TerminalType: wire.TerminalMobile,
		},
	})

	members, err := channels.Members(ch.ID)
	if err != nil {
		t.Fatalf("members: %v", err)
	}
	var bobDTO, selfDTO *Member
	selfHex := env.core.selfMemberID()
	for i := range members {
		item := &members[i]
		if item.ID == selfHex {
			selfDTO = item
		}
		if bytes.Equal(mustHex(item.ID), bobID) {
			bobDTO = item
		}
	}
	if bobDTO == nil || bobDTO.TerminalType != wire.TerminalMobile {
		t.Fatalf("bob member = %+v, want terminalType=mobile", bobDTO)
	}
	if selfDTO == nil || selfDTO.TerminalType != wire.TerminalDesktop {
		t.Fatalf("self member = %+v, want terminalType=desktop", selfDTO)
	}

	// 旧服务端未携带 terminal_type 时保留已存值，不把手机端抹回桌面端。
	env.core.applyRoster(ch.ID, []RosterMember{{
		MemberID:   bobID,
		Ed25519Pub: bob.Ed25519Pub,
		X25519Pub:  bob.X25519Pub,
		Status:     wire.PresenceOnline,
	}})
	members, err = channels.Members(ch.ID)
	if err != nil {
		t.Fatalf("members after legacy roster: %v", err)
	}
	for _, item := range members {
		if item.ID == bobDTO.ID && item.TerminalType != wire.TerminalMobile {
			t.Fatalf("terminal type lost after legacy roster: %+v", item)
		}
	}
}

func TestDebugCiphertextSwitchDefaultsOffAndPersists(t *testing.T) {
	env := newTestEnv(t)
	sys := NewSystem(env.core)
	state, err := sys.DebugCiphertext()
	if err != nil || state.Enabled {
		t.Fatalf("default debug state = %+v, err=%v", state, err)
	}
	if _, err := sys.SetDebugCiphertext(true); err != nil {
		t.Fatalf("enable debug: %v", err)
	}
	core2 := New(Options{Dir: env.dir, Bus: NewBus(), Dialer: &fakeDialer{}})
	if err := core2.Init(); err != nil {
		t.Fatalf("re-init: %v", err)
	}
	defer core2.Close()
	reloaded, err := NewSystem(core2).DebugCiphertext()
	if err != nil || !reloaded.Enabled {
		t.Fatalf("debug state after restart = %+v, err=%v", reloaded, err)
	}
}

func TestDebugCiphertextEventsOutgoingAndIncoming(t *testing.T) {
	env := newTestEnv(t)
	ch, _, messages := setupChannel(t, env)
	sys := NewSystem(env.core)
	if _, err := sys.SetDebugCiphertext(true); err != nil {
		t.Fatalf("enable debug: %v", err)
	}

	var order []string
	var debugEvents []MessageDebug
	env.bus.Subscribe(EventMessageNew, func(any) {
		order = append(order, EventMessageNew)
	})
	env.bus.Subscribe(EventMessageDebug, func(payload any) {
		order = append(order, EventMessageDebug)
		if entry, ok := payload.(MessageDebug); ok {
			debugEvents = append(debugEvents, entry)
		}
	})

	sent, err := messages.Send(ch.ID, "密文调试测试", nil)
	if err != nil {
		t.Fatalf("send: %v", err)
	}
	if len(order) < 2 || order[0] != EventMessageNew || order[1] != EventMessageDebug {
		t.Fatalf("outgoing event order = %v, want message:new then message:debug", order)
	}
	if len(debugEvents) != 1 {
		t.Fatalf("outgoing debug events = %+v", debugEvents)
	}
	out := debugEvents[0]
	if out.Direction != "out" || out.PeerID != nil || out.MessageID != sent.ID {
		t.Fatalf("outgoing debug = %+v", out)
	}
	if strings.Contains(out.Ciphertext, "密文调试测试") {
		t.Fatal("debug ciphertext must not contain plaintext")
	}
	decoded, err := base64.StdEncoding.DecodeString(out.Ciphertext)
	if err != nil || !crypto.IsChatEnvelope(decoded) {
		t.Fatalf("outgoing ciphertext is not a chat envelope: %v", err)
	}

	// 模拟收到对方消息：服务层先发 message:debug，再发 message:new。
	order = nil
	debugEvents = nil
	st := env.store(t)
	wireBody, err := env.core.encryptChatBody(st, ch.ID, []byte("来自对方"))
	if err != nil {
		t.Fatalf("encrypt incoming body: %v", err)
	}
	msgID := bytes.Repeat([]byte{0xAB}, 16)
	senderID := "0000000000000001"
	env.core.handleData(ch.ID, senderID, env.core.mustKeyID(ch.ID), wire.KindText, msgID, time.Now().UnixMilli(), nil, wireBody)
	if len(order) < 2 || order[0] != EventMessageDebug || order[1] != EventMessageNew {
		t.Fatalf("incoming event order = %v, want message:debug then message:new", order)
	}
	if len(debugEvents) != 1 {
		t.Fatalf("incoming debug events = %+v", debugEvents)
	}
	in := debugEvents[0]
	if in.Direction != "in" || in.PeerID != nil || in.SenderID != senderID {
		t.Fatalf("incoming debug = %+v", in)
	}
	if in.Ciphertext != base64.StdEncoding.EncodeToString(wireBody) {
		t.Fatal("incoming debug ciphertext should equal the transmitted chat envelope")
	}

	// 关闭开关后不再产生密文事件。
	if _, err := sys.SetDebugCiphertext(false); err != nil {
		t.Fatalf("disable debug: %v", err)
	}
	order = nil
	debugEvents = nil
	if _, err := messages.Send(ch.ID, "关闭后不显示密文", nil); err != nil {
		t.Fatalf("send with debug off: %v", err)
	}
	if len(debugEvents) != 0 {
		t.Fatalf("debug events should be empty when disabled: %+v", debugEvents)
	}
	for _, name := range order {
		if name == EventMessageDebug {
			t.Fatal("message:debug emitted while debug disabled")
		}
	}
}
