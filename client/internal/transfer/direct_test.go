package transfer

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"cryhub/shared/wire"
)

func TestSendDirectCarriesPeerIDAndDeliversToTarget(t *testing.T) {
	p := newPair(t)
	peerB := selfIDHex(p.b.cfg.Transport.SelfMemberID())
	peerA := selfIDHex(p.a.cfg.Transport.SelfMemberID())
	src := writeFile(t, t.TempDir(), "dm.bin", []byte("direct payload"))

	created, err := p.a.SendDirect(peerB, []string{src})
	if err != nil {
		t.Fatal(err)
	}
	if len(created) != 1 {
		t.Fatalf("created = %d, want 1", len(created))
	}
	if created[0].PeerID == nil || *created[0].PeerID != peerB {
		t.Fatalf("out peerId = %v, want %s", created[0].PeerID, peerB)
	}
	id := created[0].ID
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		p.a.WaitSenders()
		p.bus.pump()
		tr, err := p.b.Get(id)
		if err == nil && tr.State == StateDone {
			break
		}
		time.Sleep(2 * time.Millisecond)
	}
	in, err := p.b.Get(id)
	if err != nil || in.State != StateDone {
		t.Fatalf("receiver transfer = %+v err=%v", in, err)
	}
	if in.PeerID == nil || *in.PeerID != peerA {
		t.Fatalf("in peerId = %v, want %s", in.PeerID, peerA)
	}
	listed, err := p.b.List()
	if err != nil || len(listed) != 1 || listed[0].PeerID == nil || *listed[0].PeerID != peerA {
		t.Fatalf("receiver list = %+v err=%v", listed, err)
	}
}

func TestSendDirectNonTargetIgnoresOffer(t *testing.T) {
	p := newPair(t)
	wrongPeer := []byte{0x0a, 0x0b, 0x0c, 0x0d, 0x0e, 0x0f, 0x10, 0x11}
	src := writeFile(t, t.TempDir(), "not-for-b.bin", []byte("ignored"))

	created, err := p.a.SendDirect(selfIDHex(wrongPeer), []string{src})
	if err != nil {
		t.Fatal(err)
	}
	if len(created) != 1 {
		t.Fatalf("sender created = %d, want 1", len(created))
	}
	p.a.WaitSenders()
	p.bus.pump()

	if list, err := p.b.List(); err != nil || len(list) != 0 {
		t.Fatalf("non-target must ignore offer: list=%+v err=%v", list, err)
	}
	// 非目标不得回发任何拒绝/忙响应（否则发送方会误以为需要重试）。
	if got := p.bus.countKind(wire.KindFileCtrl); got != 0 {
		t.Fatalf("non-target sent %d file ctrl frames", got)
	}
}

func TestSendDirectGroupTransferHasNilPeerID(t *testing.T) {
	p := newPair(t)
	src := writeFile(t, t.TempDir(), "group.bin", []byte("group payload"))
	created, err := p.a.Send([]string{src})
	if err != nil {
		t.Fatal(err)
	}
	if created[0].PeerID != nil {
		t.Fatalf("group peerId = %v, want nil", *created[0].PeerID)
	}
	if _, err := p.a.SendDirect("not-hex", []string{src}); err == nil {
		t.Fatal("invalid peer id must fail")
	}
	if _, err := p.a.SendDirect(peerHexForTest(), nil); err == nil {
		t.Fatal("empty paths must fail")
	}
}

func peerHexForTest() string { return "0011223344556677" }

func TestDirectRecordPeerIDPersistsInStore(t *testing.T) {
	p := newPair(t)
	peerB := selfIDHex(p.b.cfg.Transport.SelfMemberID())
	src := filepath.Join(t.TempDir(), "persist.bin")
	if err := os.WriteFile(src, []byte("persist"), 0o600); err != nil {
		t.Fatal(err)
	}
	created, err := p.a.SendDirect(peerB, []string{src})
	if err != nil {
		t.Fatal(err)
	}
	rec, err := p.a.cfg.Store.GetFile(selfIDHex(p.a.cfg.Transport.SelfMemberID()), mustFileID(created[0].ID))
	if err != nil {
		t.Fatal(err)
	}
	if rec.PeerID != peerB {
		t.Fatalf("stored peer_id = %q, want %s", rec.PeerID, peerB)
	}
}
