package service

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestAppInfoAndBootstrapShape(t *testing.T) {
	env := newTestEnv(t)
	app := NewApp(env.core)

	info, err := app.Info()
	if err != nil {
		t.Fatal(err)
	}
	if info.ContractVersion != ContractVersion || info.Version != "test" || info.Platform == "" {
		t.Fatalf("info = %+v", info)
	}
	b, _ := json.Marshal(info)
	for _, banned := range []string{"key", "path", "secret"} {
		if strings.Contains(strings.ToLower(string(b)), banned) {
			t.Fatalf("AppInfo leaks %q: %s", banned, b)
		}
	}

	boot, err := app.Bootstrap()
	if err != nil {
		t.Fatal(err)
	}
	if boot.Vault.State != StateUninitialized || boot.Channels == nil || len(boot.Channels) != 0 {
		t.Fatalf("locked bootstrap = %+v", boot)
	}
	if boot.Relay.State != "disconnected" {
		t.Fatalf("relay = %+v", boot.Relay)
	}

	env.createVault(t)
	boot, err = app.Bootstrap()
	if err != nil {
		t.Fatal(err)
	}
	if boot.Vault.State != StateUnlocked || len(boot.Channels) != 0 {
		t.Fatalf("unlocked bootstrap = %+v", boot)
	}
}

func TestRelayServiceStatus(t *testing.T) {
	env := newTestEnv(t)
	relay := NewRelay(env.core)
	status, err := relay.Status()
	if err != nil {
		t.Fatal(err)
	}
	if status.State != "disconnected" || status.Addr != "127.0.0.1:1" {
		t.Fatalf("status = %+v", status)
	}
	if err := relay.Reconnect(); err == nil {
		t.Fatal("reconnect without vault/channel must fail")
	} else if AsAppError(err).Code != CodeInternal {
		t.Fatalf("reconnect err = %v", err)
	}
}

func TestAppErrorJSON(t *testing.T) {
	err := NewAppError(CodeRateLimited, "太快了").WithRetryAfter(1500)
	var decoded map[string]any
	if uErr := json.Unmarshal([]byte(err.Error()), &decoded); uErr != nil {
		t.Fatalf("Error() is not JSON: %v (%s)", uErr, err.Error())
	}
	if decoded["code"] != CodeRateLimited || decoded["retryable"] != true || decoded["retryAfterMs"] != float64(1500) {
		t.Fatalf("decoded = %+v", decoded)
	}

	if got := NewAppError("NOT_A_CODE", "x").Code; got != CodeInternal {
		t.Fatalf("unknown code = %q", got)
	}
	if got := FromWire(1006, "locked"); got.Code != CodeChannelLocked || !got.Retryable {
		t.Fatalf("wire map = %+v", got)
	}
	if got := FromWire(9999, ""); got.Code != CodeInternal {
		t.Fatalf("unknown wire = %+v", got)
	}
}

func TestMarshalError(t *testing.T) {
	if MarshalError(nil) != nil {
		t.Fatal("nil error must marshal to nil")
	}
	raw := MarshalError(errors.New("boom"))
	var decoded AppError
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("marshal error: %v (%s)", err, raw)
	}
	if decoded.Code != CodeInternal || decoded.Message != "boom" {
		t.Fatalf("decoded = %+v", decoded)
	}

	raw = MarshalError(NewAppError(CodeChannelInvalid, "邀请无效"))
	_ = json.Unmarshal(raw, &decoded)
	if decoded.Code != CodeChannelInvalid || decoded.Retryable {
		t.Fatalf("decoded = %+v", decoded)
	}
}

func TestVaultStateNullFields(t *testing.T) {
	state := VaultState{State: StateLocked, AutoLockMinutes: 10, VaultVersion: 1}
	b, err := json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"lastError":null`) {
		t.Fatalf("lastError must be null, got %s", b)
	}
	if !strings.Contains(string(b), `"autoLockMinutes":10`) {
		t.Fatalf("camelCase tags missing: %s", b)
	}
}
