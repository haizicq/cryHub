package notify

import (
	"runtime"
	"strings"
	"testing"
)

func TestSupportedMatchesPlatform(t *testing.T) {
	want := runtime.GOOS == "linux" || runtime.GOOS == "darwin"
	if Supported() != want {
		t.Fatalf("Supported() = %v on %s", Supported(), runtime.GOOS)
	}
}

func TestSanitizeStripsControlCharsAndTruncates(t *testing.T) {
	got := sanitize("标题\n正文\r\t\x00注入")
	if strings.ContainsAny(got, "\n\r\t\x00") {
		t.Fatalf("control chars remain: %q", got)
	}
	long := sanitize(strings.Repeat("a", 400))
	if len(long) > 200 {
		t.Fatalf("length = %d", len(long))
	}
	if appleQuote(`a"b\c`) != `"a\"b\\c"` {
		t.Fatalf("appleQuote = %s", appleQuote(`a"b\c`))
	}
}

func TestSendOnlyOnSupportedPlatforms(t *testing.T) {
	if Supported() {
		t.Skip("platform has native notify; sends a real notification")
	}
	if Send("CryHub", "test") {
		t.Fatal("Send must be false on unsupported platforms")
	}
}
