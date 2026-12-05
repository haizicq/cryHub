package service

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestVaultLifecycle(t *testing.T) {
	env := newTestEnv(t)
	core := env.core

	if got := core.State().State; got != StateUninitialized {
		t.Fatalf("initial state = %q", got)
	}
	if _, err := core.Create("password123"); err == nil {
		t.Fatal("weak password must be rejected")
	}
	if got := core.State().State; got != StateUninitialized {
		t.Fatalf("weak create changed state: %q", got)
	}

	state, err := core.Create(strongPassword)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if state.State != StateUnlocked || state.AutoLockMinutes != 10 || state.VaultVersion != 1 {
		t.Fatalf("unexpected state: %+v", state)
	}
	if _, err := os.Stat(filepath.Join(env.dir, "vault.head")); err != nil {
		t.Fatalf("vault.head missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(env.dir, "store.db")); err != nil {
		t.Fatalf("store.db missing: %v", err)
	}

	core.Lock()
	if got := core.State().State; got != StateLocked {
		t.Fatalf("after lock state = %q", got)
	}
	if _, err := core.Unlock("wrong password here"); err == nil {
		t.Fatal("unlock with wrong password must fail")
	}
	if core.State().LastError == nil {
		t.Fatal("lastError should be reported after failed unlock")
	}
	if _, err := core.Unlock(strongPassword); err != nil {
		t.Fatalf("unlock: %v", err)
	}

	if err := core.ChangePassword("wrong old password", "N3w-Vault!Zx9q"); err == nil {
		t.Fatal("change with wrong old password must fail")
	}
	if err := core.ChangePassword(strongPassword, "N3w-Vault!Zx9q"); err != nil {
		t.Fatalf("change password: %v", err)
	}
	core.Lock()
	if _, err := core.Unlock(strongPassword); err == nil {
		t.Fatal("old password should stop working")
	}
	if _, err := core.Unlock("N3w-Vault!Zx9q"); err != nil {
		t.Fatalf("unlock with new password: %v", err)
	}

	if _, err := core.SetAutoLock(7); err == nil {
		t.Fatal("7 minutes must be rejected")
	}
	if state, err := core.SetAutoLock(5); err != nil || state.AutoLockMinutes != 5 {
		t.Fatalf("set auto lock: %+v %v", state, err)
	}
	if env.hasEvent(EventVaultState) == false {
		t.Fatal("vault:state event not emitted")
	}
}

func TestAutoLockOnIdle(t *testing.T) {
	env := newTestEnv(t)
	env.createVault(t)

	env.core.locker.start(80 * time.Millisecond)
	waitFor(t, 3*time.Second, func() bool {
		return env.core.State().State == StateLocked
	}, "vault should auto-lock when idle")

	if env.core.vault != nil || env.core.st != nil {
		t.Fatal("auto lock must clear vault/store handles")
	}
}

func TestAutoLockTouchResets(t *testing.T) {
	env := newTestEnv(t)
	env.createVault(t)

	env.core.locker.start(200 * time.Millisecond)
	time.Sleep(80 * time.Millisecond)
	env.core.Touch()
	time.Sleep(150 * time.Millisecond)
	if got := env.core.State().State; got != StateUnlocked {
		t.Fatalf("touch should postpone lock, state=%q", got)
	}
	waitFor(t, 3*time.Second, func() bool {
		return env.core.State().State == StateLocked
	}, "vault should lock after idle window")
}

func TestPasswordPolicy(t *testing.T) {
	cases := []struct {
		name     string
		password string
		ok       bool
	}{
		{"too short", "Ab1!xyz", false},
		{"common", "password123", false},
		{"digits only", "1234567890123", false},
		{"sequential", "abcdefghijkl", false},
		{"repeated", "aaaaaaaaaaaa", false},
		{"three classes", "Cryhub2026!", true},
		{"four classes long", "CryHub-Str0ng!Pass", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := CheckPassword(tc.password)
			if tc.ok && err != nil {
				t.Fatalf("want ok, got %v", err)
			}
			if !tc.ok && err == nil {
				t.Fatalf("want reject for %q", tc.password)
			}
		})
	}
}
