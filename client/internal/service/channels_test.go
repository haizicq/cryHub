package service

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"cryhub/client/internal/store"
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
	if keys := strings.Join(dtoKeys(t, ch), ","); keys != "archived,createdAt,dmUnread,id,keyId,lastActiveAt,lastMessage,memberCount,muted,name,networkId,networkName,onlineCount,relayAddr,role,unread,watermarkCode,watermarkEnabled" {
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
	networks, _ := NewRelay(env.core).Networks()
	if len(networks) != 1 {
		t.Fatalf("legacy invites with same endpoint should reuse network: %+v", networks)
	}
	for _, chItem := range list {
		if chItem.NetworkID != networks[0].ID {
			t.Fatalf("imported channel not bound to network: %+v", chItem)
		}
	}
	if networks[0].Host == "" || networks[0].Port <= 0 {
		t.Fatalf("network config incomplete: %+v", networks[0])
	}
}

func TestCreateWithNetworkBindsAndInviteCarriesNetwork(t *testing.T) {
	env := newTestEnv(t)
	env.createVault(t)
	channels := NewChannels(env.core)
	relay := NewRelay(env.core)

	// 未选择已有网络时不能创建信道（也不能留下半成品）。
	if _, err := channels.CreateWithNetwork("坏网络", "net-missing"); err == nil {
		t.Fatal("missing network must be rejected")
	}
	if list, _ := channels.List(); len(list) != 0 {
		t.Fatalf("failed create left channel: %+v", list)
	}
	net, err := relay.UpsertNetwork(NetworkProfileInput{
		Name: "家中中继", Host: "10.1.2.3", Port: 9444, Insecure: true, ServerName: "relay.local",
	})
	if err != nil {
		t.Fatalf("upsert network: %v", err)
	}

	ch, err := channels.CreateWithNetwork("绑定信道", net.ID)
	if err != nil {
		t.Fatalf("create with network: %v", err)
	}
	if ch.NetworkID != net.ID || ch.NetworkName != "家中中继" || ch.RelayAddr != "10.1.2.3:9444" {
		t.Fatalf("channel network fields = %+v", ch)
	}
	networks, _ := relay.Networks()
	if len(networks) != 1 || networks[0].ID != ch.NetworkID {
		t.Fatalf("bound networks = %+v", networks)
	}

	exp, err := channels.ExportInvite(ch.ID)
	if err != nil {
		t.Fatalf("export invite: %v", err)
	}
	if exp.Network.Name != "家中中继" || exp.Network.Host != "10.1.2.3" || exp.Network.Port != 9444 || !exp.Network.Insecure {
		t.Fatalf("export network = %+v", exp.Network)
	}
	rawLink, err := crypto.OpenChannelExport(strings.TrimPrefix(exp.Link, inviteLinkPrefix))
	if err != nil {
		t.Fatalf("decrypt invite link: %v", err)
	}
	var linkBundle channelExportBundle
	if err := json.Unmarshal(rawLink, &linkBundle); err != nil || linkBundle.Network.Host != "10.1.2.3" || linkBundle.Network.Port != 9444 {
		t.Fatalf("invite link bundle = %+v err=%v", linkBundle, err)
	}
	if linkBundle.ChatKeys.PrivateKey == "" || linkBundle.ChatKeys.PublicKey == "" {
		t.Fatalf("invite link chat keys missing")
	}
	rawFile, err := crypto.OpenChannelExport(exp.File)
	if err != nil {
		t.Fatalf("decrypt invite file: %v", err)
	}
	var fileBundle channelExportBundle
	if err := json.Unmarshal(rawFile, &fileBundle); err != nil || fileBundle.Network.Name != "家中中继" {
		t.Fatalf("invite file bundle = %+v err=%v", fileBundle, err)
	}

	// 另一台设备导入：本地没有对应网络，新增信道的同时新增绑定网络。
	envB := newTestEnv(t)
	envB.createVault(t)
	chB, err := NewChannels(envB.core).ImportInvite(exp.Link)
	if err != nil {
		t.Fatalf("import invite: %v", err)
	}
	if chB.NetworkID == "" || chB.NetworkName != "家中中继" || chB.RelayAddr != "10.1.2.3:9444" {
		t.Fatalf("imported channel network = %+v", chB)
	}
	networksB, _ := NewRelay(envB.core).Networks()
	if len(networksB) != 1 || networksB[0].ID != chB.NetworkID ||
		networksB[0].Host != "10.1.2.3" || networksB[0].Port != 9444 {
		t.Fatalf("imported networks = %+v", networksB)
	}
	privA, pubA, err := env.core.channelChatKeys(env.store(t), ch.ID)
	if err != nil {
		t.Fatal(err)
	}
	privB, pubB, err := envB.core.channelChatKeys(envB.store(t), chB.ID)
	if err != nil {
		t.Fatal(err)
	}
	if privA != privB || pubA != pubB {
		t.Fatal("imported channel should keep the same chat RSA key pair from export")
	}
	// 重复导入失败且不重复创建网络。
	if _, err := NewChannels(envB.core).ImportInvite(exp.File); err == nil {
		t.Fatal("duplicate import must fail")
	}
	networksB, _ = NewRelay(envB.core).Networks()
	if len(networksB) != 1 {
		t.Fatalf("duplicate import duplicated networks: %+v", networksB)
	}

	// 本地已有对应端点网络时直接复用，不新增重复网络。
	envC := newTestEnv(t)
	envC.createVault(t)
	pre, err := NewRelay(envC.core).UpsertNetwork(NetworkProfileInput{
		Name: "家中中继", Host: "10.1.2.3", Port: 9444, Insecure: true, ServerName: "relay.local",
	})
	if err != nil {
		t.Fatalf("pre upsert: %v", err)
	}
	if _, err := NewChannels(envC.core).ImportInvite(exp.Link); err != nil {
		t.Fatalf("import onto existing network: %v", err)
	}
	networksC, _ := NewRelay(envC.core).Networks()
	if len(networksC) != 1 || networksC[0].ID != pre.ID || networksC[0].Host != "10.1.2.3" {
		t.Fatalf("existing network should be reused: %+v", networksC)
	}
}

func TestLeaveKeepsIndependentNetwork(t *testing.T) {
	env := newTestEnv(t)
	env.createVault(t)
	net, err := NewRelay(env.core).UpsertNetwork(NetworkProfileInput{
		Name: "临时中继", Host: "10.0.0.8", Port: 9443, Insecure: true,
	})
	if err != nil {
		t.Fatalf("upsert: %v", err)
	}
	ch, err := NewChannels(env.core).CreateWithNetwork("离开信道", net.ID)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if err := NewChannels(env.core).Leave(ch.ID); err != nil {
		t.Fatalf("leave: %v", err)
	}
	networks, _ := NewRelay(env.core).Networks()
	if len(networks) != 1 || networks[0].ID != net.ID {
		t.Fatalf("independent network should remain after leave: %+v", networks)
	}
}

func TestChannelsExportInviteAndMismatchProtection(t *testing.T) {
	env := newTestEnv(t)
	env.createVault(t)
	channels := NewChannels(env.core)
	ch, err := channels.Create("导出邀请测试")
	if err != nil {
		t.Fatal(err)
	}
	exp, err := channels.ExportInvite(ch.ID)
	if err != nil {
		t.Fatalf("export invite: %v", err)
	}
	if exp.ChannelID != ch.ID || exp.Link == "" || exp.File == "" || exp.RelayAddr == "" || exp.OwnerFingerprint == "" || exp.ExpiresAt == nil {
		t.Fatalf("invite export = %+v", exp)
	}
	if keys := strings.Join(dtoKeys(t, exp), ","); keys != "channelId,expiresAt,file,link,network,ownerFingerprint,relayAddr" {
		t.Fatalf("invite dto keys drifted: %s", keys)
	}
	if exp.Network.ID == "" || exp.Network.ChannelID != "" || exp.Network.Host == "" || exp.Network.Port <= 0 {
		t.Fatalf("invite network = %+v", exp.Network)
	}
	rawLink, err := crypto.OpenChannelExport(strings.TrimPrefix(exp.Link, inviteLinkPrefix))
	if err != nil {
		t.Fatalf("decrypt exported link: %v", err)
	}
	var linkBundle channelExportBundle
	if err := json.Unmarshal(rawLink, &linkBundle); err != nil || linkBundle.Channel.ID != ch.ID || len(linkBundle.Channel.ChannelKey) != 32 {
		t.Fatalf("exported link bundle: %v %+v", err, linkBundle)
	}
	rawFile, err := crypto.OpenChannelExport(exp.File)
	if err != nil {
		t.Fatalf("decrypt exported file: %v", err)
	}
	var fileBundle channelExportBundle
	if err := json.Unmarshal(rawFile, &fileBundle); err != nil || fileBundle.Channel.ID != ch.ID ||
		!bytes.Equal(fileBundle.Channel.ChannelKey, linkBundle.Channel.ChannelKey) {
		t.Fatalf("export file mismatch: %v %+v", err, fileBundle)
	}
	// 同一邀请另一台设备应可导入同一 channelID/keyID。
	envB := newTestEnv(t)
	envB.createVault(t)
	chB, err := NewChannels(envB.core).ImportInvite(exp.Link)
	if err != nil {
		t.Fatalf("import exported link: %v", err)
	}
	if chB.ID != ch.ID || chB.KeyID != ch.KeyID {
		t.Fatalf("imported channel = %+v, want same id/keyId", chB)
	}
	// 同一邀请重复导入返回 ALREADY_JOINED。
	if _, err := NewChannels(envB.core).ImportInvite(exp.File); err == nil || AsAppError(err).Code != CodeAlreadyJoined {
		t.Fatalf("duplicate import err = %v", err)
	}

	// 同一 channelID 但本地密钥与邀请不一致：拒绝且不覆盖。
	envC := newTestEnv(t)
	envC.createVault(t)
	invKey, _ := crypto.NewChannelKey()
	// 让邀请的 channelID 等于预先写入的 channelID，但本地存的是另一把密钥。
	wrongKey, _ := crypto.NewChannelKey()
	keyID := crypto.KeyID(invKey)
	st := envC.store(t)
	pk, err := st.PutChannel(store.Channel{ID: crypto.ChannelID(invKey), Name: "冲突信道", Role: 0, KeyID: keyID})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.PutChannelKey(pk, keyID, wrongKey); err != nil {
		t.Fatal(err)
	}
	inv := crypto.Invite{RelayAddr: "127.0.0.1:1", ChannelID: crypto.ChannelID(invKey), ChannelKey: invKey}
	badLink, err := crypto.EncodeInviteLink(inv)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := NewChannels(envC.core).ImportInvite(badLink); err == nil {
		t.Fatal("mismatched invite key must be rejected")
	} else if appErr := AsAppError(err); appErr == nil || appErr.Code != CodeChannelInvalid || appErr.Message != "邀请密钥与本地信道不一致" {
		t.Fatalf("mismatch err = %v", err)
	}
	// 本地密钥未被覆盖。
	gotKey, err := st.GetChannelKey(pk, keyID)
	if err != nil || !bytes.Equal(gotKey, wrongKey) {
		t.Fatalf("local key must not be overwritten: %v", err)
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
