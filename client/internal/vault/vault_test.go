package vault

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCreateOpenChangePassword(t *testing.T) {
	dir := t.TempDir()
	v, err := Create(dir, "correct horse battery")
	if err != nil {
		t.Fatal(err)
	}
	if len(v.Master) != 32 || v.Identity == nil {
		t.Fatal("bad vault state")
	}
	v.Lock()
	if v.Master != nil {
		t.Fatal("lock should clear keys")
	}

	if _, err := Open(dir, "wrong password"); err != ErrPassword {
		t.Fatalf("wrong password err = %v", err)
	}
	v2, err := Open(dir, "correct horse battery")
	if err != nil {
		t.Fatal(err)
	}
	if err := v2.ChangePassword("new password 123"); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(dir, "correct horse battery"); err != ErrPassword {
		t.Fatal("old password should fail after change")
	}
	if _, err := Open(dir, "new password 123"); err != nil {
		t.Fatalf("new password: %v", err)
	}
}

func TestHeaderTamper(t *testing.T) {
	dir := t.TempDir()
	if _, err := Create(dir, "password 12345"); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, FileName)
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	b[150] ^= 0xff
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(dir, "password 12345"); err != ErrCorrupt {
		t.Fatalf("tamper err = %v", err)
	}
}
