package service

import (
	"encoding/json"
	"strings"
	"testing"

	"cryhub/shared/crypto"
)

func TestChannelsCreateListRenameRotateLeave(t *testing.T) {
	env := newTestEnv(t)
	env.createVault(t)
	channels := NewChannels(env.core)

	ch, err := channels.Create("  研发信道  ")
	if err != nil {
		t.Fatalf("create channel: %v", err)
	}
	if ch.Name != "研发信道" || ch.Role != "owner" || len(ch.KeyID) != 8 {
		t.Fatalf("unexpected channel: %+v", ch)
	}
	if ch.MemberCount != 1 {
		t.Fatalf("member count = %d, want self only", ch.MemberCount)
	}
	if keys := strings.Join(dtoKeys(t, ch), ","); keys != "archived,createdAt,id,keyId,lastActiveAt,lastMessage,memberCount,muted,name,onlineCount,relayAddr,role,unread" {
		t.Fatalf("channel dto keys drifted: %s", keys)
	}

	list, err := channels.List()
	if err != nil || len(list) != 1 || list[0].ID != ch.ID {
		t.Fatalf("list: %v %+v", err, list)
	}

	members, err := channels.Members(ch.ID)
	if err != nil || len(members) != 1 || !members[0].IsSelf {
		t.Fatalf("members: %v %+v", err, members)
	}
	if members[0].Fingerprint == "" {
		t.Fatal("self member should expose fingerprint")
	}

	renamed, err := channels.Rename(ch.ID, "新名字")
	if err != nil || renamed.Name != "新名字" {
		t.Fatalf("rename: %v %+v", err, renamed)
	}
	if _, err := channels.Rename(ch.ID, ""); err == nil {
		t.Fatal("empty name must be rejected")
	}

	rotated, err := channels.RotateKey(ch.ID)
	if err != nil {
		t.Fatalf("rotate: %v", err)
	}
	if rotated.KeyID == ch.KeyID {
		t.Fatal("rotate should change key id")
	}
	if !env.hasEvent(EventKeyRotated) {
		t.Fatal("key:rotated event missing")
	}

	if err := channels.Leave(ch.ID); err != nil {
		t.Fatalf("leave: %v", err)
	}
	list, _ = channels.List()
	if len(list) != 0 {
		t.Fatalf("after leave list = %+v", list)
	}
	if !env.hasEvent(EventChannelRemoved) {
		t.Fatal("channel:removed event missing")
	}
}

func TestChannelsImportInviteLinkAndFile(t *testing.T) {
	key, err := crypto.NewChannelKey()
	if err != nil {
		t.Fatal(err)
	}
	inv := crypto.Invite{
		RelayAddr:        "127.0.0.1:9443",
		ChannelID:        crypto.ChannelID(key),
		ChannelKey:       key,
		ExpiresAt:        0,
		OwnerFingerprint: "ABCD-EFGH",
	}
	link, err := crypto.EncodeInviteLink(inv)
	if err != nil {
		t.Fatal(err)
	}

	env := newTestEnv(t)
	env.createVault(t)
	channels := NewChannels(env.core)

	ch, err := channels.ImportInvite(link)
	if err != nil {
		t.Fatalf("import link: %v", err)
	}
	if ch.ID != inv.ChannelID || ch.Role != "member" || ch.KeyID != keyIDString(inv.ChannelKey) {
		t.Fatalf("imported channel: %+v", ch)
	}
	if _, err := channels.ImportInvite(link); err == nil {
		t.Fatal("duplicate import must fail")
	} else if appErr := AsAppError(err); appErr == nil || appErr.Code != CodeAlreadyJoined {
		t.Fatalf("duplicate import code = %v", err)
	}

	// .cryhub 文件内容（同一邀请包的另一种载体）
	key2, _ := crypto.NewChannelKey()
	inv2 := crypto.Invite{RelayAddr: "127.0.0.1:9443", ChannelID: crypto.ChannelID(key2), ChannelKey: key2}
	fileBody, err := crypto.MarshalInviteFile(inv2)
	if err != nil {
		t.Fatal(err)
	}
	ch2, err := channels.ImportInvite(string(fileBody))
	if err != nil || ch2.ID != inv2.ChannelID {
		t.Fatalf("import file: %v %+v", err, ch2)
	}

	if _, err := channels.ImportInvite("cryhub://invite/notbase64"); err == nil {
		t.Fatal("invalid invite must fail")
	} else if appErr := AsAppError(err); appErr == nil || appErr.Code != CodeChannelInvalid {
		t.Fatalf("invalid invite code = %v", err)
	}

	list, _ := channels.List()
	if len(list) != 2 {
		t.Fatalf("list len = %d", len(list))
	}
}

func TestChannelsLocked(t *testing.T) {
	env := newTestEnv(t)
	channels := NewChannels(env.core)
	if _, err := channels.Create("x"); err == nil {
		t.Fatal("create before unlock must fail")
	}
	if list, err := channels.List(); err != nil || len(list) != 0 {
		t.Fatalf("list while locked: %v %+v", err, list)
	}
}

func keyIDString(key []byte) string {
	id := crypto.KeyID(key)
	return strings.ToLower(hexUint32(id))
}

func hexUint32(v uint32) string {
	const digits = "0123456789abcdef"
	out := make([]byte, 8)
	for i := 7; i >= 0; i-- {
		out[i] = digits[v&0xf]
		v >>= 4
	}
	return string(out)
}

// 断言 DTO 序列化后不含密钥字段（防止未来加字段时把秘密带过桥）。
func TestChannelDTOHasNoSecrets(t *testing.T) {
	env := newTestEnv(t)
	env.createVault(t)
	ch, err := NewChannels(env.core).Create("secret-check")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(ch)
	lower := strings.ToLower(string(b))
	for _, banned := range []string{"channelkey", "masterkey", "dek", "ciphertext", "priv"} {
		if strings.Contains(lower, banned) {
			t.Fatalf("channel dto leaks %q: %s", banned, lower)
		}
	}
}
