package transfer

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestServiceForwardRoutesSourceAndTarget(t *testing.T) {
	p := newPair(t)
	data := randBytes(t, 2*ChunkSize+9)
	src := writeFile(t, t.TempDir(), "svc-forward.bin", data)
	created, err := p.a.Send([]string{src})
	if err != nil {
		t.Fatal(err)
	}
	firstID := created[0].ID
	waitDone(t, p, firstID, 5*time.Second)

	svc := NewService(ServiceConfig{
		ByChannel: func(id string) (*Manager, error) {
			if id == p.a.cfg.ChannelID {
				return p.a, nil
			}
			return nil, ErrNoManager
		},
		ByTransfer: func(id string) (*Manager, error) {
			if _, err := p.b.Get(id); err == nil {
				return p.b, nil
			}
			return nil, ErrNoManager
		},
	})
	fwd, err := svc.Forward(firstID, p.a.cfg.ChannelID)
	if err != nil {
		t.Fatalf("forward: %v", err)
	}
	if fwd.ID == firstID || fwd.Direction != "out" || fwd.ChannelID != p.a.cfg.ChannelID {
		t.Fatalf("forward dto: %+v", fwd)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		p.a.WaitSenders()
		p.bus.pump()
		if tr, err := p.a.Get(fwd.ID); err == nil && tr.State == StateDone {
			break
		}
		time.Sleep(2 * time.Millisecond)
	}
	if tr, err := p.a.Get(fwd.ID); err != nil || tr.State != StateDone {
		t.Fatalf("forwarded transfer not done: %+v err=%v", tr, err)
	}
}

func TestServiceRoutesToManager(t *testing.T) {
	p := newPair(t)
	var wrapped []error
	svc := NewService(ServiceConfig{
		ByChannel: func(id string) (*Manager, error) {
			if id != "0123456789ABCDEF" {
				return nil, ErrNoManager
			}
			return p.a, nil
		},
		ByTransfer: func(id string) (*Manager, error) { return p.a, nil },
		WrapError: func(err error) error {
			wrapped = append(wrapped, err)
			return err
		},
	})
	src := filepath.Join(t.TempDir(), "svc.bin")
	if err := os.WriteFile(src, []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	created, err := svc.Send("0123456789ABCDEF", []string{src})
	if err != nil || len(created) != 1 {
		t.Fatalf("send: %v %d", err, len(created))
	}
	list, err := svc.List("0123456789ABCDEF")
	if err != nil || len(list) != 1 {
		t.Fatalf("list: %v %d", err, len(list))
	}
	if err := svc.Cancel(created[0].ID); err != nil {
		t.Fatalf("cancel: %v", err)
	}
	if _, err := svc.Send("FFFFFFFFFFFFFFFF", []string{src}); !errors.Is(err, ErrNoManager) {
		t.Fatalf("unknown channel must fail with ErrNoManager, got %v", err)
	}
	if len(wrapped) != 1 {
		t.Fatalf("WrapError calls = %d, want 1 (only the failing Send)", len(wrapped))
	}
}
