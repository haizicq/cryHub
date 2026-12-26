package bridge

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func htmlHandler(body string, contentType string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", contentType)
		_, _ = io.WriteString(w, body)
	})
}

func TestInjectAddsModuleScript(t *testing.T) {
	h := Inject(htmlHandler(`<html><head><title>x</title><script type="module" src="/assets/app.js"></script></head><body>app</body></html>`, "text/html; charset=utf-8"))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))

	body := rec.Body.String()
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	if !strings.Contains(body, `<script type="module" src="/__cryhub_bridge.js"></script>`) {
		t.Fatalf("script tag missing: %s", body)
	}
	if strings.Index(body, "__cryhub_bridge.js") > strings.Index(body, "</head>") {
		t.Fatalf("script must be injected before </head>: %s", body)
	}
	if strings.Index(body, "__cryhub_bridge.js") > strings.Index(body, "/assets/app.js") {
		t.Fatalf("bridge must load before the app module: %s", body)
	}
	if !strings.Contains(body, "app") {
		t.Fatal("original body lost")
	}
}

func TestInjectFallsBackWhenNoHead(t *testing.T) {
	h := Inject(htmlHandler("<p>fragment</p>", "text/html"))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/index.html", nil))
	if !strings.Contains(rec.Body.String(), ScriptPath) {
		t.Fatalf("script missing: %s", rec.Body.String())
	}
}

func TestInjectServesScript(t *testing.T) {
	h := Inject(htmlHandler("nope", "text/plain"))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, ScriptPath, nil))

	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "javascript") {
		t.Fatalf("content type = %q", ct)
	}
	script := rec.Body.String()
	for _, want := range []string{
		"window.__CRYHUB_BRIDGE__",
		"window.__CRYHUB_WINDOW__",
		`import { Call, Events, Window } from "/wails/runtime.js"`,
		`const PKG = "` + PackagePath + `";`,
		`api("Vault"`,
		`api("Channels"`,
		`api("Messages"`,
		`api("Transfers"`,
		`api("System"`,
		`api("Relay"`,
		`exportBackup: "ExportBackup"`,
		`forward: "Forward"`,
		`removeMember: "RemoveMember"`,
		`createWithNetwork: "CreateWithNetwork"`,
		`exportInvite: "ExportInvite"`,
		`sas: "SAS"`,
		`verifySas: "VerifySAS"`,
		`setWatermark: "SetWatermark"`,
		`dmHistory: "DMHistory"`,
		`sendDirect: "SendDirect"`,
		`sendEphemeral: "SendEphemeral"`,
		`sendDirectEphemeral: "SendDirectEphemeral"`,
		`clipboardCopy: "ClipboardCopy"`,
		`screenshotProtection: "ScreenshotProtection"`,
		`notify: "Notify"`,
		`setAttention: "SetAttention"`,
		`pickFiles: "PickFiles"`,
		`pickSaveFile: "PickSaveFile"`,
		`profile: "Profile"`,
		`setProfile: "SetProfile"`,
		`setChannelNickname: "SetChannelNickname"`,
		`createWithOptions: "CreateWithOptions"`,
		`setupDefaults: "SetupDefaults"`,
		`storageSettings: "StorageSettings"`,
		`migrateStorage: "MigrateStorage"`,
		`attachments: "Attachments"`,
		`previewContent: "PreviewContent"`,
		`openLocal: "OpenLocal"`,
		`cleanupPreviewCache: "CleanupPreviewCache"`,
		`pickDirectory: "PickDirectory"`,
		`checkUpdate: "CheckUpdate"`,
		`downloadUpdate: "DownloadUpdate"`,
		`debugCiphertext: "DebugCiphertext"`,
		`setDebugCiphertext: "SetDebugCiphertext"`,
		"Events.On",
		"toAppError",
	} {
		if !strings.Contains(script, want) {
			t.Fatalf("script missing %q", want)
		}
	}
	// 桥接脚本只能包含方法名，不允许出现任何密钥字段名。
	for _, banned := range []string{"channelKey", "MasterKey", "ciphertext", "DEK"} {
		if strings.Contains(script, banned) {
			t.Fatalf("script leaks %q", banned)
		}
	}
}

func TestInjectPassesThroughNonHTML(t *testing.T) {
	h := Inject(htmlHandler("console.log(1)", "application/javascript"))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/assets/index.js", nil))
	if rec.Body.String() != "console.log(1)" {
		t.Fatalf("body = %q", rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), ScriptPath) {
		t.Fatal("non-html response must not be modified")
	}
}

func TestInjectKeepsStatusAndHeaders(t *testing.T) {
	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("X-Test", "1")
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, "<html><head></head></html>")
	})
	rec := httptest.NewRecorder()
	Inject(next).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusNotFound || rec.Header().Get("X-Test") != "1" {
		t.Fatalf("status/header lost: %d %q", rec.Code, rec.Header().Get("X-Test"))
	}
}
