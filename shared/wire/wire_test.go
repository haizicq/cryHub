package wire

import (
	"bytes"
	"errors"
	"testing"

	"google.golang.org/protobuf/proto"

	wirepb "cryhub/shared/wire/gen"
)

func TestClientFrameRoundTrip(t *testing.T) {
	in := &wirepb.ClientFrame{
		Seq: 7,
		Body: &wirepb.ClientFrame_Data{Data: &wirepb.Data{
			ChannelId:  "ABCDEFGH01234567",
			SenderId:   bytes.Repeat([]byte{0x01}, 8),
			MsgId:      bytes.Repeat([]byte{0x02}, 16),
			KeyId:      3,
			Kind:       KindText,
			Ts:         1234567890,
			Ciphertext: []byte("ciphertext"),
		}},
	}
	b, err := MarshalClientFrame(in)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	out, err := UnmarshalClientFrame(b)
	if err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if !proto.Equal(in, out) {
		t.Fatalf("round trip mismatch: got %v, want %v", out, in)
	}
}

func TestServerFrameRoundTrip(t *testing.T) {
	in := &wirepb.ServerFrame{
		Seq: 9,
		Body: &wirepb.ServerFrame_Joined{Joined: &wirepb.Joined{
			ChannelId:      "ABCDEFGH01234567",
			SelfMemberId:   bytes.Repeat([]byte{0x03}, 8),
			Roster:         []*wirepb.RosterMember{{MemberId: bytes.Repeat([]byte{0x03}, 8), Status: 1}},
			ChannelCreated: true,
			ServerTime:     42,
			MaxFrameBytes:  MaxFrameBytes,
		}},
	}
	b, err := MarshalServerFrame(in)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	out, err := UnmarshalServerFrame(b)
	if err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if !proto.Equal(in, out) {
		t.Fatalf("round trip mismatch: got %v, want %v", out, in)
	}
}

func TestEmptyBodyRejected(t *testing.T) {
	if _, err := MarshalClientFrame(nil); !errors.Is(err, ErrEmptyBody) {
		t.Fatalf("MarshalClientFrame(nil) err = %v, want ErrEmptyBody", err)
	}
	if _, err := MarshalClientFrame(&wirepb.ClientFrame{}); !errors.Is(err, ErrEmptyBody) {
		t.Fatalf("MarshalClientFrame(empty) err = %v, want ErrEmptyBody", err)
	}
	if _, err := MarshalServerFrame(&wirepb.ServerFrame{}); !errors.Is(err, ErrEmptyBody) {
		t.Fatalf("MarshalServerFrame(empty) err = %v, want ErrEmptyBody", err)
	}
	if _, err := UnmarshalClientFrame(nil); !errors.Is(err, ErrEmptyBody) {
		t.Fatalf("UnmarshalClientFrame(nil) err = %v, want ErrEmptyBody", err)
	}
	if _, err := UnmarshalServerFrame(nil); !errors.Is(err, ErrEmptyBody) {
		t.Fatalf("UnmarshalServerFrame(nil) err = %v, want ErrEmptyBody", err)
	}
}

func TestFrameSizeBoundary(t *testing.T) {
	// 恰为 MaxFrameBytes 的帧允许序列化。
	var atLimit *wirepb.ClientFrame
	for n := MaxFrameBytes - 256; n <= MaxFrameBytes; n++ {
		f := &wirepb.ClientFrame{Body: &wirepb.ClientFrame_Data{Data: &wirepb.Data{
			ChannelId:  "ABCDEFGH01234567",
			Ciphertext: bytes.Repeat([]byte{0xAB}, n),
		}}}
		size := proto.Size(f)
		if size == MaxFrameBytes {
			atLimit = f
			break
		}
		if size > MaxFrameBytes {
			break
		}
	}
	if atLimit == nil {
		t.Fatal("failed to construct a frame of exactly MaxFrameBytes")
	}
	if _, err := MarshalClientFrame(atLimit); err != nil {
		t.Fatalf("marshal exact limit: %v", err)
	}

	// 超 1 字节即拒绝。
	over := &wirepb.ClientFrame{Body: &wirepb.ClientFrame_Data{Data: &wirepb.Data{
		ChannelId:  "ABCDEFGH01234567",
		Ciphertext: bytes.Repeat([]byte{0xAB}, MaxFrameBytes),
	}}}
	if proto.Size(over) <= MaxFrameBytes {
		t.Fatal("test frame unexpectedly within limit")
	}
	if _, err := MarshalClientFrame(over); !errors.Is(err, ErrFrameTooLarge) {
		t.Fatalf("marshal over limit err = %v, want ErrFrameTooLarge", err)
	}
	if _, err := UnmarshalClientFrame(make([]byte, MaxFrameBytes+1)); !errors.Is(err, ErrFrameTooLarge) {
		t.Fatalf("unmarshal over limit err = %v, want ErrFrameTooLarge", err)
	}
	if _, err := UnmarshalServerFrame(make([]byte, MaxFrameBytes+1)); !errors.Is(err, ErrFrameTooLarge) {
		t.Fatalf("unmarshal server over limit err = %v, want ErrFrameTooLarge", err)
	}
}

func TestValidChannelID(t *testing.T) {
	valid := []string{
		"ABCDEFGH01234567",
		"abcdefgh01234567",
		"0123456789ABCDEF",
		"ZZZZZZZZZZZZZZZZ",
	}
	for _, s := range valid {
		if !ValidChannelID(s) {
			t.Errorf("ValidChannelID(%q) = false, want true", s)
		}
	}
	invalid := []string{
		"",
		"ABCDEFGH0123456",   // 15
		"ABCDEFGH012345678", // 17
		"ABCDEFGH0123456I",  // 禁用 I
		"ABCDEFGH0123456L",  // 禁用 L
		"ABCDEFGH0123456O",  // 禁用 O
		"ABCDEFGH0123456U",  // 禁用 U
		"ABCDEFGH0123456-",  // 非字母数字
	}
	for _, s := range invalid {
		if ValidChannelID(s) {
			t.Errorf("ValidChannelID(%q) = true, want false", s)
		}
	}
}

func TestSupportedProtoVersion(t *testing.T) {
	if !SupportedProtoVersion(ProtoVersion) {
		t.Fatalf("SupportedProtoVersion(%d) = false", ProtoVersion)
	}
	for _, v := range []uint32{0, 2, 99} {
		if SupportedProtoVersion(v) {
			t.Errorf("SupportedProtoVersion(%d) = true, want false", v)
		}
	}
}

func TestTargetAllowed(t *testing.T) {
	allowed := map[uint32]bool{
		KindFileCtrl:   true,
		KindRecall:     true,
		KindRead:       true,
		KindRotate:     true,
		KindDirectText: true,
	}
	for kind := KindText; kind <= KindMax; kind++ {
		if got := TargetAllowed(kind); got != allowed[kind] {
			t.Errorf("TargetAllowed(%d) = %v, want %v", kind, got, allowed[kind])
		}
		wantReq := kind == KindDirectText
		if got := TargetRequired(kind); got != wantReq {
			t.Errorf("TargetRequired(%d) = %v, want %v", kind, got, wantReq)
		}
	}
	if KindMax != 12 || KindDirectText != 12 {
		t.Fatalf("KindDirectText=%d KindMax=%d, want 12", KindDirectText, KindMax)
	}
}

func TestValidateTarget(t *testing.T) {
	sender := bytes.Repeat([]byte{0x01}, 8)
	target := bytes.Repeat([]byte{0x02}, 8)
	short := bytes.Repeat([]byte{0x02}, 7)

	// 普通广播 kind 不带 target 合法；白名单 kind 带 8B target 合法。
	if err := ValidateTarget(KindText, sender, nil); err != nil {
		t.Fatalf("text without target: %v", err)
	}
	if err := ValidateTarget(KindRead, sender, target); err != nil {
		t.Fatalf("read with target: %v", err)
	}
	// 单聊必须带 8B target，且不得等于 sender。
	if err := ValidateTarget(KindDirectText, sender, target); err != nil {
		t.Fatalf("direct with target: %v", err)
	}
	for name, tc := range map[string]struct {
		kind   uint32
		target []byte
	}{
		"direct missing target":  {KindDirectText, nil},
		"direct short target":    {KindDirectText, short},
		"direct self target":     {KindDirectText, sender},
		"text with target":       {KindText, target},
		"file offer with target": {KindFileOffer, target},
		"file chunk with target": {KindFileChunk, target},
		"file end with target":   {KindFileEnd, target},
		"typing with target":     {KindTyping, target},
		"read short target":      {KindRead, short},
	} {
		if err := ValidateTarget(tc.kind, sender, tc.target); !errors.Is(err, ErrTargetForbidden) {
			t.Errorf("%s: err = %v, want ErrTargetForbidden", name, err)
		}
	}
}
