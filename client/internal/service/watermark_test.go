package service

import (
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"cryhub/shared/crypto"
)

const wantWatermarkVector = "F20407CC"

func TestWatermarkCodeFixedVector(t *testing.T) {
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i)
	}
	got := deriveWatermarkCode(key, "ABCDEFGH01234567", "0123456789abcdef")
	t.Logf("watermark vector = %s", got)
	if len(got) != 8 || strings.ToUpper(got) != got {
		t.Fatalf("watermark vector format = %q", got)
	}
	if got := deriveWatermarkCode(key, "ABCDEFGH01234567", "0123456789abcdef"); got != wantWatermarkVector {
		t.Fatalf("watermark vector = %s, want %s", got, wantWatermarkVector)
	}
	if deriveWatermarkCode(key[:31], "ABCDEFGH01234567", "0123456789abcdef") != "" {
		t.Fatal("short key must yield empty code")
	}
}

func TestChannelWatermarkDefaultsSetAndRotation(t *testing.T) {
	env := newTestEnv(t)
	env.createVault(t)
	channels := NewChannels(env.core)
	ch, err := channels.Create("水印信道")
	if err != nil {
		t.Fatal(err)
	}
	if !ch.WatermarkEnabled {
		t.Fatalf("new channel watermark should default true: %+v", ch)
	}
	if len(ch.WatermarkCode) != 8 || strings.ToUpper(ch.WatermarkCode) != ch.WatermarkCode {
		t.Fatalf("watermark code format = %q", ch.WatermarkCode)
	}
	if _, err := hex.DecodeString(ch.WatermarkCode); err != nil {
		t.Fatalf("watermark code not hex: %q", ch.WatermarkCode)
	}
	if _, err := env.store(t).GetMeta(watermarkMetaKey(ch.ID)); err == nil {
		t.Fatal("default watermark should not require meta row")
	}

	var updates []Channel
	env.bus.Subscribe(EventChannelUpdate, func(p any) {
		if c, ok := p.(Channel); ok {
			updates = append(updates, c)
		}
	})
	set, err := channels.SetWatermark(ch.ID, false)
	if err != nil || set.WatermarkEnabled || set.WatermarkCode != ch.WatermarkCode {
		t.Fatalf("set false = %+v err=%v", set, err)
	}
	if len(updates) != 1 || updates[0].WatermarkEnabled {
		t.Fatalf("channel:update after setWatermark = %+v", updates)
	}
	raw, err := env.store(t).GetMeta(watermarkMetaKey(ch.ID))
	if err != nil || string(raw) != "0" {
		t.Fatalf("meta = %q err=%v", raw, err)
	}
	list, _ := channels.List()
	if len(list) != 1 || list[0].WatermarkEnabled {
		t.Fatalf("list after disable = %+v", list)
	}
	if _, err := channels.SetWatermark("bad", true); err == nil || AsAppError(err).Code != CodeChannelInvalid {
		t.Fatalf("invalid channel id err = %v", err)
	}
	if _, err := channels.SetWatermark("BBBBBBBBBBBBBBBB", true); err == nil {
		t.Fatal("unknown channel must fail")
	}

	lockedEnv := newTestEnv(t)
	if _, err := NewChannels(lockedEnv.core).SetWatermark("ABCDEFGH12345678", true); err == nil || AsAppError(err).Code != CodeInternal {
		t.Fatalf("locked setWatermark err = %v", err)
	}

	set, err = channels.SetWatermark(ch.ID, true)
	if err != nil || !set.WatermarkEnabled {
		t.Fatalf("set true = %+v err=%v", set, err)
	}
	// 找不到当前密钥时 watermarkCode 为空。
	chRow, _ := env.store(t).GetChannel(ch.ID)
	wrong := *chRow
	wrong.KeyID = 99999
	if code := env.core.channelWatermarkCode(env.store(t), &wrong, env.selfID(t)); code != "" {
		t.Fatalf("missing key code = %q", code)
	}
	// 密钥轮换后追溯码随新密钥变化。
	before := set.WatermarkCode
	rotated, err := channels.RotateKey(ch.ID)
	if err != nil {
		t.Fatalf("rotate: %v", err)
	}
	if rotated.WatermarkCode == before || len(rotated.WatermarkCode) != 8 {
		t.Fatalf("rotated watermark code = %q (before %q)", rotated.WatermarkCode, before)
	}
}

func sealRawBundle(t *testing.T, v any) string {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	out, err := crypto.SealChannelExport(raw)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func decryptBundleMap(t *testing.T, sealed string) map[string]any {
	t.Helper()
	raw, err := crypto.OpenChannelExport(strings.TrimPrefix(sealed, inviteLinkPrefix))
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestInviteWatermarkRoundTripAndCompatibility(t *testing.T) {
	envA := newTestEnv(t)
	envA.createVault(t)
	channelsA := NewChannels(envA.core)
	chA, err := channelsA.Create("邀请水印")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := channelsA.SetWatermark(chA.ID, false); err != nil {
		t.Fatal(err)
	}
	expFalse, err := channelsA.ExportInvite(chA.ID)
	if err != nil {
		t.Fatalf("export false: %v", err)
	}
	// link 与 .cryhub 同源同内容。
	if strings.TrimPrefix(expFalse.Link, inviteLinkPrefix) != expFalse.File {
		t.Fatal("invite link and file should use the same sealed bundle")
	}
	rawFalse := decryptBundleMap(t, expFalse.Link)
	if rawFalse["version"].(float64) != 1 {
		t.Fatalf("bundle version = %v", rawFalse["version"])
	}
	chMap := rawFalse["channel"].(map[string]any)
	wm, ok := chMap["watermark"].(map[string]any)
	if !ok || wm["enabled"] != false {
		t.Fatalf("exported watermark = %#v", chMap["watermark"])
	}
	dest := filepath.Join(t.TempDir(), "invite.cryhub")
	fileExp, err := channelsA.ExportInviteFile(chA.ID, dest)
	if err != nil {
		t.Fatalf("export file: %v", err)
	}
	fileBody, _ := os.ReadFile(dest)
	if string(fileBody) != fileExp.File {
		t.Fatal("exportInviteFile content mismatch")
	}

	// B 导入 false。
	envB := newTestEnv(t)
	envB.createVault(t)
	chB, err := NewChannels(envB.core).ImportInvite(expFalse.Link)
	if err != nil || chB.WatermarkEnabled {
		t.Fatalf("import false = %+v err=%v", chB, err)
	}
	rawB, err := envB.store(t).GetMeta(watermarkMetaKey(chB.ID))
	if err != nil || string(rawB) != "0" {
		t.Fatalf("imported meta = %q err=%v", rawB, err)
	}

	// A 改回 true 后导出；B 重复导入 ALREADY_JOINED 不得覆盖本地策略。
	if _, err := channelsA.SetWatermark(chA.ID, true); err != nil {
		t.Fatal(err)
	}
	expTrue, err := channelsA.ExportInvite(chA.ID)
	if err != nil {
		t.Fatalf("export true: %v", err)
	}
	rawTrue := decryptBundleMap(t, expTrue.File)
	wmTrue := rawTrue["channel"].(map[string]any)["watermark"].(map[string]any)
	if wmTrue["enabled"] != true {
		t.Fatalf("exported true watermark = %#v", wmTrue)
	}
	if _, err := NewChannels(envB.core).ImportInvite(expTrue.Link); err == nil || AsAppError(err).Code != CodeAlreadyJoined {
		t.Fatalf("duplicate import err = %v", err)
	}
	listB, _ := NewChannels(envB.core).List()
	if len(listB) != 1 || listB[0].WatermarkEnabled {
		t.Fatalf("already joined must not overwrite watermark: %+v", listB)
	}

	// C 导入 true。
	envC := newTestEnv(t)
	envC.createVault(t)
	chC, err := NewChannels(envC.core).ImportInvite(expTrue.File)
	if err != nil || !chC.WatermarkEnabled {
		t.Fatalf("import true = %+v err=%v", chC, err)
	}

	// 旧包（无 watermark 字段）导入后缺省 true。
	delete(rawTrue["channel"].(map[string]any), "watermark")
	oldSealed := sealRawBundle(t, rawTrue)
	envOld := newTestEnv(t)
	envOld.createVault(t)
	chOld, err := NewChannels(envOld.core).ImportInvite(oldSealed)
	if err != nil || !chOld.WatermarkEnabled {
		t.Fatalf("old bundle default = %+v err=%v", chOld, err)
	}
	if _, err := envOld.store(t).GetMeta(watermarkMetaKey(chOld.ID)); err == nil {
		t.Fatal("old bundle import should leave meta absent")
	}

	// 非法 watermark 类型/值 → CHANNEL_INVALID「邀请中的水印设置无效」，不创建信道。
	invalidCases := []any{"x", map[string]any{"enabled": "yes"}, map[string]any{}, []any{true}}
	for _, bad := range invalidCases {
		base := decryptBundleMap(t, expFalse.Link)
		base["channel"].(map[string]any)["watermark"] = bad
		sealed := sealRawBundle(t, base)
		envBad := newTestEnv(t)
		envBad.createVault(t)
		_, err := NewChannels(envBad.core).ImportInvite(sealed)
		appErr := AsAppError(err)
		if appErr == nil || appErr.Code != CodeChannelInvalid || appErr.Message != "邀请中的水印设置无效" {
			t.Fatalf("invalid watermark %#v err = %v", bad, err)
		}
		list, _ := NewChannels(envBad.core).List()
		if len(list) != 0 {
			t.Fatalf("invalid watermark created channel: %+v", list)
		}
	}

	// null watermark 视为缺省 true。
	baseNull := decryptBundleMap(t, expFalse.Link)
	baseNull["channel"].(map[string]any)["watermark"] = nil
	envNull := newTestEnv(t)
	envNull.createVault(t)
	chNull, err := NewChannels(envNull.core).ImportInvite(sealRawBundle(t, baseNull))
	if err != nil || !chNull.WatermarkEnabled {
		t.Fatalf("null watermark = %+v err=%v", chNull, err)
	}
}
