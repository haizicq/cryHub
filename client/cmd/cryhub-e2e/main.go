// cryhub-e2e 用三个本地 Vault 对真实中继跑同信道加入、SAS 一致性与群聊/单聊隔离。
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"cryhub/client/internal/service"
)

const e2ePassword = "CryHub-E2E-Str0ng!Pass"

type collector struct {
	mu       sync.Mutex
	messages []service.Message
	reads    []map[string]any
	toasts   []*service.AppError
}

func (c *collector) onMessage(payload any) {
	m, ok := payload.(service.Message)
	if !ok {
		return
	}
	c.mu.Lock()
	c.messages = append(c.messages, m)
	c.mu.Unlock()
}

func (c *collector) onRead(payload any) {
	m, ok := payload.(map[string]any)
	if !ok {
		return
	}
	cp := make(map[string]any, len(m))
	for k, v := range m {
		cp[k] = v
	}
	c.mu.Lock()
	c.reads = append(c.reads, cp)
	c.mu.Unlock()
}

func (c *collector) onToast(payload any) {
	if e, ok := payload.(*service.AppError); ok {
		c.mu.Lock()
		c.toasts = append(c.toasts, e)
		c.mu.Unlock()
	}
}

func (c *collector) snapshot() []service.Message {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]service.Message(nil), c.messages...)
}

func (c *collector) hasRead(memberID, messageID string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, r := range c.reads {
		if r["memberId"] == memberID && r["messageId"] == messageID {
			return true
		}
	}
	return false
}

func (c *collector) hasMessage(pred func(service.Message) bool) bool {
	for _, m := range c.snapshot() {
		if pred(m) {
			return true
		}
	}
	return false
}

func textOf(m service.Message) string {
	if m.Text == nil {
		return ""
	}
	return *m.Text
}

type clientEnv struct {
	name      string
	core      *service.Core
	bus       *service.Bus
	channels  *service.Channels
	messages  *service.Messages
	collector *collector
}

func newClientEnv(dir, relayAddr string, insecure bool, caFile, serverName string) (*clientEnv, error) {
	bus := service.NewBus()
	col := &collector{}
	bus.Subscribe(service.EventMessageNew, col.onMessage)
	bus.Subscribe(service.EventReadUpdate, col.onRead)
	bus.Subscribe(service.EventErrorToast, col.onToast)
	core := service.New(service.Options{
		Dir:            dir,
		Version:        "e2e",
		RelayAddr:      relayAddr,
		Insecure:       insecure,
		TLSCAFile:      caFile,
		ServerName:     serverName,
		Bus:            bus,
		OutboxInterval: 100 * time.Millisecond,
		RosterInterval: 500 * time.Millisecond,
		DialTimeout:    5 * time.Second,
	})
	if err := core.Init(); err != nil {
		return nil, err
	}
	if _, err := core.Create(e2ePassword, "e2e hint"); err != nil {
		core.Close()
		return nil, err
	}
	return &clientEnv{
		core:      core,
		bus:       bus,
		channels:  service.NewChannels(core),
		messages:  service.NewMessages(core),
		collector: col,
	}, nil
}

func (e *clientEnv) close() {
	if e != nil && e.core != nil {
		e.core.Close()
	}
}

func waitFor(timeout time.Duration, cond func() bool) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return true
		}
		time.Sleep(50 * time.Millisecond)
	}
	return cond()
}

// waitSASConverged 等待两端/三端 SAS 收敛且字符串一致（state=unverified，code 非空）。
func waitSASConverged(timeout time.Duration, envs []*clientEnv, channelID string) (string, error) {
	var code string
	ok := waitFor(timeout, func() bool {
		var first string
		for _, env := range envs {
			sas, err := env.channels.SAS(channelID)
			if err != nil || !sas.Ready || sas.State != "unverified" || sas.Code == "" {
				return false
			}
			if first == "" {
				first = sas.Code
			} else if sas.Code != first {
				return false
			}
		}
		code = first
		return true
	})
	if !ok {
		for _, env := range envs {
			sas, err := env.channels.SAS(channelID)
			fmt.Fprintf(os.Stderr, "  SAS[%s] = %+v err=%v\n", env.name, sas, err)
		}
		return "", fmt.Errorf("SAS did not converge to a shared code within %s", timeout)
	}
	return code, nil
}

func main() {
	relayAddr := flag.String("relay", "127.0.0.1:9443", "relay gRPC address")
	insecure := flag.Bool("insecure", true, "use h2c (dev); set false with -ca")
	caFile := flag.String("ca", "", "CA pem for TLS")
	serverName := flag.String("server-name", "localhost", "TLS server name")
	baseDir := flag.String("dir", "", "work dir (default: temp)")
	timeout := flag.Duration("timeout", 20*time.Second, "per-step timeout")
	flag.Parse()

	dir := *baseDir
	cleanupDir := false
	if dir == "" {
		var err error
		dir, err = os.MkdirTemp("", "cryhub-e2e-*")
		if err != nil {
			fail("temp dir: %v", err)
		}
		cleanupDir = true
	}
	if cleanupDir {
		defer os.RemoveAll(dir)
	}

	envs := make([]*clientEnv, 0, 3)
	closeAll := func() {
		for _, e := range envs {
			e.close()
		}
	}
	defer closeAll()

	for _, name := range []string{"a", "b", "c"} {
		e, err := newClientEnv(filepath.Join(dir, name), *relayAddr, *insecure, *caFile, *serverName)
		if err != nil {
			fail("init %s: %v", name, err)
		}
		e.name = name
		envs = append(envs, e)
	}
	a, b, c := envs[0], envs[1], envs[2]

	// 1) A 创建信道并导出邀请。
	chA, err := a.channels.Create("e2e-同信道")
	if err != nil {
		fail("A create channel: %v", err)
	}
	inv, err := a.channels.ExportInvite(chA.ID)
	if err != nil {
		fail("A export invite: %v", err)
	}
	if inv.ChannelID != chA.ID || inv.Link == "" || inv.File == "" || inv.RelayAddr == "" || inv.OwnerFingerprint == "" {
		fail("unexpected invite export: %+v", inv)
	}

	// 2) B/C 导入同一邀请加入同一 channelID。
	chB, err := b.channels.ImportInvite(inv.Link)
	if err != nil {
		fail("B import invite: %v", err)
	}
	chC, err := c.channels.ImportInvite(inv.Link)
	if err != nil {
		fail("C import invite: %v", err)
	}
	if chB.ID != chA.ID || chC.ID != chA.ID {
		fail("imported channel mismatch: A=%s B=%s C=%s", chA.ID, chB.ID, chC.ID)
	}

	// 3) 导入收起静默后等待三方 SAS 收敛且一致（waiting → unverified）。
	code, err := waitSASConverged(*timeout, envs, chA.ID)
	if err != nil {
		fail("%v", err)
	}
	sasA, _ := a.channels.SAS(chA.ID)
	sasB, _ := b.channels.SAS(chB.ID)
	sasC, _ := c.channels.SAS(chC.ID)
	if sasA.Code != code || sasB.Code != code || sasC.Code != code || sasA.MemberCount != 3 || sasB.MemberCount != 3 {
		fail("SAS mismatch: A=%+v B=%+v C=%+v", sasA, sasB, sasC)
	}

	// 核对 SAS：A/B 均 verified。
	if verified, err := a.channels.VerifySAS(chA.ID, code); err != nil || verified.State != "verified" {
		fail("A verify SAS: %+v err=%v", verified, err)
	}
	if verified, err := b.channels.VerifySAS(chB.ID, code); err != nil || verified.State != "verified" {
		fail("B verify SAS: %+v err=%v", verified, err)
	}

	membersA, err := a.channels.Members(chA.ID)
	if err != nil {
		fail("A members: %v", err)
	}
	membersB, _ := b.channels.Members(chB.ID)
	membersC, _ := c.channels.Members(chC.ID)
	aID := selfMemberID(membersA)
	bID := selfMemberID(membersB)
	cID := selfMemberID(membersC)
	if aID == "" || bID == "" || cID == "" {
		fail("missing self member id: A=%q B=%q C=%q", aID, bID, cID)
	}

	// 4) 群聊：A 广播，B/C 均可达；B 回复，A 可达。
	if _, err := a.messages.Send(chA.ID, "群聊-来自A", nil); err != nil {
		fail("A group send: %v", err)
	}
	if !waitFor(*timeout, func() bool {
		return b.collector.hasMessage(func(m service.Message) bool { return m.Kind == 1 && textOf(m) == "群聊-来自A" }) &&
			c.collector.hasMessage(func(m service.Message) bool { return m.Kind == 1 && textOf(m) == "群聊-来自A" })
	}) {
		fail("group message not fanned out to B/C: B=%+v C=%+v", b.collector.snapshot(), c.collector.snapshot())
	}
	if _, err := b.messages.Send(chB.ID, "群聊-来自B", nil); err != nil {
		fail("B group send: %v", err)
	}
	if !waitFor(*timeout, func() bool {
		return a.collector.hasMessage(func(m service.Message) bool { return m.Kind == 1 && textOf(m) == "群聊-来自B" }) &&
			c.collector.hasMessage(func(m service.Message) bool { return m.Kind == 1 && textOf(m) == "群聊-来自B" })
	}) {
		fail("B group message not fanned out to A/C")
	}

	// 5) 单聊：A→B 仅 B 可达，C 不得收到；落库进入各自 1:1 会话。
	dmA, err := a.messages.SendDirect(chA.ID, bID, "单聊-A到B", nil)
	if err != nil {
		fail("A send direct to B: %v", err)
	}
	if dmA.TargetID == nil || *dmA.TargetID != bID || dmA.Kind != 12 {
		fail("direct A→B dto = %+v", dmA)
	}
	if !waitFor(*timeout, func() bool {
		return b.collector.hasMessage(func(m service.Message) bool {
			return m.Kind == 12 && textOf(m) == "单聊-A到B"
		})
	}) {
		fail("B did not receive direct message: %+v", b.collector.snapshot())
	}
	// 给 C 足够的误投递暴露时间。
	time.Sleep(600 * time.Millisecond)
	if c.collector.hasMessage(func(m service.Message) bool { return m.Kind == 12 }) {
		fail("C must not receive A→B direct message: %+v", c.collector.snapshot())
	}
	if page, err := c.messages.DMHistory(chC.ID, aID, nil, 50); err != nil || len(page.Items) != 0 {
		fail("C must not have DM history with A: %+v err=%v", page, err)
	}
	dmPageA, err := a.messages.DMHistory(chA.ID, bID, nil, 50)
	if err != nil || len(dmPageA.Items) != 1 || textOf(dmPageA.Items[0]) != "单聊-A到B" {
		fail("A DM history = %+v err=%v", dmPageA, err)
	}
	dmPageB, err := b.messages.DMHistory(chB.ID, aID, nil, 50)
	if err != nil || len(dmPageB.Items) != 1 || textOf(dmPageB.Items[0]) != "单聊-A到B" {
		fail("B DM history = %+v err=%v", dmPageB, err)
	}
	// 群历史不混入单聊消息。
	if groupA, err := a.messages.History(chA.ID, nil, 50); err != nil || len(groupA.Items) != 2 {
		fail("A group history should contain only 2 group messages: %+v err=%v", groupA, err)
	}

	// 6) B→A 单聊，验证方向绑定密钥与入站分流。
	if _, err := b.messages.SendDirect(chB.ID, aID, "单聊-B到A", nil); err != nil {
		fail("B send direct to A: %v", err)
	}
	if !waitFor(*timeout, func() bool {
		return a.collector.hasMessage(func(m service.Message) bool {
			return m.Kind == 12 && textOf(m) == "单聊-B到A"
		})
	}) {
		fail("A did not receive B direct message: %+v", a.collector.snapshot())
	}
	time.Sleep(300 * time.Millisecond)
	if c.collector.hasMessage(func(m service.Message) bool { return textOf(m) == "单聊-B到A" }) {
		fail("C must not receive B→A direct message")
	}

	// 7) 单聊已读：B 标记收到 A 的单聊为已读，A 收到定向 read:update；未读清零。
	var bReceivedDM *service.Message
	for _, m := range b.collector.snapshot() {
		if m.Kind == 12 && textOf(m) == "单聊-A到B" {
			cp := m
			bReceivedDM = &cp
			break
		}
	}
	if bReceivedDM == nil {
		fail("B received direct message missing")
	}
	// 找到对应的 A 发出消息 ID（两端口令一致）。
	if len(dmPageB.Items) == 0 {
		fail("B DM history empty")
	}
	if err := b.messages.MarkRead(chB.ID, bReceivedDM.ID); err != nil {
		fail("B mark read direct: %v", err)
	}
	if !waitFor(*timeout, func() bool { return a.collector.hasRead(bID, bReceivedDM.ID) }) {
		fail("A did not receive direct read receipt from B")
	}
	if chs, err := b.channels.List(); err == nil && len(chs) == 1 && chs[0].DMUnread != 0 {
		fail("B dm unread should be cleared: %+v", chs[0])
	}

	// 8) 独立新建信道 SAS 必然不同（channelId 绑定），且单成员时 waiting。
	ind, err := c.channels.Create("独立信道")
	if err != nil {
		fail("C create independent channel: %v", err)
	}
	if ind.ID == chA.ID {
		fail("independent channel must have different channelId")
	}
	indSAS, err := c.channels.SAS(ind.ID)
	if err != nil || indSAS.State != "waiting" || indSAS.Code != "" || indSAS.Ready {
		fail("single-member channel SAS should be waiting: %+v err=%v", indSAS, err)
	}

	fmt.Printf("PASS channel=%s keyID=%s sas=%s memberA=%s memberB=%s memberC=%s group=A↔B/C direct=A↔B only\n",
		chA.ID, sasA.KeyID, code, aID, bID, cID)
}

func selfMemberID(members []service.Member) string {
	for _, m := range members {
		if m.IsSelf {
			return m.ID
		}
	}
	return ""
}

func fail(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "FAIL: "+format+"\n", args...)
	os.Exit(1)
}
