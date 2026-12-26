package service

import (
	"errors"
	"testing"

	"cryhub/client/internal/transfer"
)

type fakeBackend struct {
	managers map[string]*transfer.Manager
	byID     map[string]*transfer.Manager
	err      error
}

func (f *fakeBackend) TransferManager(channelID string) (*transfer.Manager, error) {
	if f.err != nil {
		return nil, f.err
	}
	if m := f.managers[channelID]; m != nil {
		return m, nil
	}
	return nil, errNoManager
}

func (f *fakeBackend) TransferByID(transferID string) (*transfer.Manager, error) {
	if f.err != nil {
		return nil, f.err
	}
	if m := f.byID[transferID]; m != nil {
		return m, nil
	}
	return nil, errNoManager
}

func (f *fakeBackend) EnsureChannelOnline(string) error { return f.err }

func TestTransfersRoutingAndErrorWrapper(t *testing.T) {
	var wrapped []error
	tr := NewTransfers(&fakeBackend{managers: map[string]*transfer.Manager{}, byID: map[string]*transfer.Manager{}})
	tr.setErrorWrapper(func(err error) error {
		wrapped = append(wrapped, err)
		return err
	})

	if _, err := tr.List("UNKNOWNCHANNEL00"); err == nil {
		t.Fatalf("unknown channel must fail")
	}
	if err := tr.Accept("missing"); err == nil {
		t.Fatalf("unknown transfer must fail")
	}
	if _, err := tr.Forward("missing", "UNKNOWNCHANNEL00"); err == nil {
		t.Fatalf("forward with unknown transfer must fail")
	}
	if len(wrapped) != 3 {
		t.Fatalf("WrapError calls = %d, want 3", len(wrapped))
	}

	// 后端返回错误时保持可识别（供 WrapError 映射 code）。
	tr2 := NewTransfers(&fakeBackend{err: errors.New("boom")})
	if _, err := tr2.List("X"); err == nil || err.Error() != "boom" {
		t.Fatalf("backend error should pass through, got %v", err)
	}
}
