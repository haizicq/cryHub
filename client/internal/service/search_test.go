package service

import (
	"strings"
	"testing"
	"time"

	"cryhub/client/internal/store"
)

func newClockTestEnv(t *testing.T, start time.Time) (*testEnv, *time.Time) {
	t.Helper()
	now := start
	env := newTestEnvWith(t, func(o *Options) {
		o.Now = func() time.Time { return now }
	})
	return env, &now
}

func TestSearchInConversationIsolationFieldsAndValidation(t *testing.T) {
	env, clock := newClockTestEnv(t, time.UnixMilli(1700000000000))
	env.createVault(t)
	channels := NewChannels(env.core)
	ch1, err := channels.Create("研发群")
	if err != nil {
		t.Fatal(err)
	}
	markTestPeerOnline(env, ch1.ID)
	bob := newTestIdentity(t)
	bobID := env.addMember(t, ch1.ID, bob)
	carol := newTestIdentity(t)
	carolID := env.addMember(t, ch1.ID, carol)
	chRow, _ := env.core.st.GetChannel(ch1.ID)
	if err := env.core.st.PutMember(chRow.PK, store.Member{
		MemberID: bobID, PubEd: bob.Ed25519Pub, PubX: bob.X25519Pub, Alias: "小B",
	}); err != nil {
		t.Fatal(err)
	}
	if err := env.core.st.PutMember(chRow.PK, store.Member{
		MemberID: carolID, PubEd: carol.Ed25519Pub, PubX: carol.X25519Pub, Alias: "小C",
	}); err != nil {
		t.Fatal(err)
	}
	markOnline(env, ch1.ID, bobID)
	markOnline(env, ch1.ID, carolID)
	messages := NewMessages(env.core)

	*clock = clock.Add(time.Second)
	m1, err := messages.Send(ch1.ID, "Alpha 第一条群消息", nil)
	if err != nil {
		t.Fatal(err)
	}
	*clock = clock.Add(time.Second)
	m2, err := messages.SendDirect(ch1.ID, bobID, "alpha 单聊给 B", nil)
	if err != nil {
		t.Fatal(err)
	}
	*clock = clock.Add(time.Second)
	m3, err := messages.SendDirect(ch1.ID, carolID, "ALPHA 单聊给 C 私密词", nil)
	if err != nil {
		t.Fatal(err)
	}
	*clock = clock.Add(time.Second)
	recalled, err := messages.Send(ch1.ID, "要撤回 alpha 消息", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := messages.Recall(ch1.ID, recalled.ID); err != nil {
		t.Fatalf("recall: %v", err)
	}

	// 群聊隔离：只命中群聊、不命中单聊；撤回消息跳过。
	hits, err := messages.SearchInConversation(ch1.ID, nil, "alpha", 50)
	if err != nil {
		t.Fatalf("search group: %v", err)
	}
	if len(hits) != 1 || hits[0].Message.ID != m1.ID {
		t.Fatalf("group hits = %+v", hits)
	}
	hit := hits[0]
	if hit.Conversation != "group" || hit.PeerID != nil || hit.PeerName != nil || hit.ChannelName != "研发群" {
		t.Fatalf("group hit fields = %+v", hit)
	}
	if !strings.Contains(strings.ToLower(hit.Snippet), "alpha") {
		t.Fatalf("snippet = %q", hit.Snippet)
	}
	if keys := strings.Join(dtoKeys(t, hit), ","); keys != "channelName,conversation,message,peerId,peerName,snippet" {
		t.Fatalf("MessageHit keys = %s", keys)
	}

	// 指定 peer 单聊隔离与字段（alias→peerName，TargetID 为对端）。
	bobHits, err := messages.SearchInConversation(ch1.ID, &bobID, "ALPHA", 50)
	if err != nil {
		t.Fatalf("search bob: %v", err)
	}
	if len(bobHits) != 1 || bobHits[0].Message.ID != m2.ID {
		t.Fatalf("bob hits = %+v", bobHits)
	}
	bh := bobHits[0]
	if bh.Conversation != "direct" || bh.PeerID == nil || *bh.PeerID != bobID ||
		bh.PeerName == nil || *bh.PeerName != "小B" || bh.ChannelName != "研发群" {
		t.Fatalf("bob hit fields = %+v", bh)
	}
	if bh.Message.TargetID == nil || *bh.Message.TargetID != bobID {
		t.Fatalf("bob hit target = %+v", bh.Message.TargetID)
	}
	// 其他 peer 的关键词在 bob 会话里不可见；群聊里也不可见。
	if other, err := messages.SearchInConversation(ch1.ID, &bobID, "私密词", 50); err != nil || len(other) != 0 {
		t.Fatalf("bob cross-peer hits = %+v err=%v", other, err)
	}
	if group, err := messages.SearchInConversation(ch1.ID, nil, "私密词", 50); err != nil || len(group) != 0 {
		t.Fatalf("group cross-peer hits = %+v err=%v", group, err)
	}
	// carol 会话命中自己的消息，peerName=小C。
	carolHits, err := messages.SearchInConversation(ch1.ID, &carolID, "alpha", 50)
	if err != nil || len(carolHits) != 1 || carolHits[0].Message.ID != m3.ID ||
		carolHits[0].PeerName == nil || *carolHits[0].PeerName != "小C" {
		t.Fatalf("carol hits = %+v err=%v", carolHits, err)
	}
	// limit 截断 + ts 降序（群聊增加第二条命中）。
	*clock = clock.Add(time.Second)
	newer, err := messages.Send(ch1.ID, "alpha 第二条群消息", nil)
	if err != nil {
		t.Fatal(err)
	}
	limited, err := messages.SearchInConversation(ch1.ID, nil, "alpha", 1)
	if err != nil || len(limited) != 1 || limited[0].Message.ID != newer.ID {
		t.Fatalf("limited hits = %+v err=%v", limited, err)
	}
	all, err := messages.SearchInConversation(ch1.ID, nil, "alpha", 10)
	if err != nil || len(all) != 2 || all[0].Message.ID != newer.ID || all[1].Message.ID != m1.ID {
		t.Fatalf("ordered group hits = %+v err=%v", all, err)
	}

	// 空查询/空白查询返回空非 nil 切片。
	empty, err := messages.SearchInConversation(ch1.ID, nil, "   ", 10)
	if err != nil || empty == nil || len(empty) != 0 {
		t.Fatalf("empty query = %#v err=%v", empty, err)
	}

	// 错误分支。
	if _, err := messages.SearchInConversation("BAD", nil, "alpha", 10); err == nil || AsAppError(err).Code != CodeChannelInvalid {
		t.Fatalf("invalid channel err = %v", err)
	}
	if _, err := messages.SearchInConversation("ABCDEFGH12345678", nil, "alpha", 10); err == nil || !strings.Contains(err.Error(), "信道不存在") {
		t.Fatalf("missing channel err = %v", err)
	}
	badPeer := "not-a-member"
	if _, err := messages.SearchInConversation(ch1.ID, &badPeer, "alpha", 10); err == nil || !strings.Contains(err.Error(), "成员 ID 无效") {
		t.Fatalf("bad peer err = %v", err)
	}
}

func TestGlobalSearchCoversChannelsAndDirectSortedAndLimited(t *testing.T) {
	env, clock := newClockTestEnv(t, time.UnixMilli(1700000000000))
	env.createVault(t)
	channels := NewChannels(env.core)
	ch1, err := channels.Create("信道甲")
	if err != nil {
		t.Fatal(err)
	}
	ch2, err := channels.Create("信道乙")
	if err != nil {
		t.Fatal(err)
	}
	markTestPeerOnline(env, ch1.ID)
	markTestPeerOnline(env, ch2.ID)
	bob := newTestIdentity(t)
	bobID := env.addMember(t, ch1.ID, bob)
	chRow, _ := env.core.st.GetChannel(ch1.ID)
	if err := env.core.st.PutMember(chRow.PK, store.Member{
		MemberID: bobID, PubEd: bob.Ed25519Pub, PubX: bob.X25519Pub, Alias: "小B",
	}); err != nil {
		t.Fatal(err)
	}
	markOnline(env, ch1.ID, bobID)
	messages := NewMessages(env.core)

	*clock = clock.Add(time.Second)
	m1, err := messages.Send(ch1.ID, "Alpha 群聊一", nil)
	if err != nil {
		t.Fatal(err)
	}
	*clock = clock.Add(time.Second)
	m2, err := messages.SendDirect(ch1.ID, bobID, "alpha 单聊", nil)
	if err != nil {
		t.Fatal(err)
	}
	*clock = clock.Add(time.Second)
	m3, err := messages.Send(ch2.ID, "alpha 信道乙", nil)
	if err != nil {
		t.Fatal(err)
	}
	*clock = clock.Add(time.Second)
	recalled, err := messages.Send(ch2.ID, "alpha 将被撤回", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := messages.Recall(ch2.ID, recalled.ID); err != nil {
		t.Fatal(err)
	}

	hits, err := messages.Search("alpha", 50)
	if err != nil {
		t.Fatalf("global search: %v", err)
	}
	if len(hits) != 3 {
		t.Fatalf("global hits = %d: %+v", len(hits), hits)
	}
	// 全局 ts DESC：m3(信道乙) > m2(单聊) > m1(群聊)。
	if hits[0].Message.ID != m3.ID || hits[1].Message.ID != m2.ID || hits[2].Message.ID != m1.ID {
		t.Fatalf("global order = %+v", hits)
	}
	if hits[0].Conversation != "group" || hits[0].PeerID != nil || hits[0].PeerName != nil || hits[0].ChannelName != "信道乙" {
		t.Fatalf("ch2 group hit = %+v", hits[0])
	}
	if hits[1].Conversation != "direct" || hits[1].PeerID == nil || *hits[1].PeerID != bobID ||
		hits[1].PeerName == nil || *hits[1].PeerName != "小B" || hits[1].ChannelName != "信道甲" {
		t.Fatalf("ch1 direct hit = %+v", hits[1])
	}
	if hits[2].Conversation != "group" || hits[2].PeerID != nil || hits[2].PeerName != nil || hits[2].ChannelName != "信道甲" {
		t.Fatalf("ch1 group hit = %+v", hits[2])
	}
	// limit 截断。
	limited, err := messages.Search("alpha", 2)
	if err != nil || len(limited) != 2 || limited[0].Message.ID != m3.ID || limited[1].Message.ID != m2.ID {
		t.Fatalf("global limited = %+v err=%v", limited, err)
	}
	// 全局空查询返回空非 nil。
	empty, err := messages.Search("  ", 10)
	if err != nil || empty == nil || len(empty) != 0 {
		t.Fatalf("global empty = %#v err=%v", empty, err)
	}
	// 大写/小写不敏感 + 中文子串。
	cn, err := messages.Search("信道乙", 10)
	if err != nil || len(cn) != 1 || cn[0].Message.ID != m3.ID {
		t.Fatalf("global chinese search = %+v err=%v", cn, err)
	}
}
