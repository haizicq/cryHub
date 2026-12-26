// Package bridge 把 Wails v3 的 Call/Events/Window 运行时适配成 docs/09 §7 约定的
// window.__CRYHUB_BRIDGE__（App/Vault/Channels/Messages/Transfers/Relay/System + Events）
// 以及自定义窗口控制使用的 window.__CRYHUB_WINDOW__。
//
// 为什么不用 wails3 generate bindings：
//   - 契约 §7 要求宿主注入全局对象，适配层只认 __CRYHUB_BRIDGE__；
//   - 生成物会把 bindings 目录写进前端源码树，属于构建期产物；
//   - 直接使用运行时 Call.ByName(FQN) 可避免绑定 ID 漂移，且不引入前端构建依赖。
package bridge

import (
	"bytes"
	"io"
	"net/http"
	"strings"
)

// Global 是契约约定的宿主全局对象名。
const Global = "__CRYHUB_BRIDGE__"

// ScriptPath 是桥接脚本的 HTTP 路径。
const ScriptPath = "/__cryhub_bridge.js"

// PackagePath 必须与 Wails 绑定的 FQN 前缀一致（namedType.PkgPath()）。
const PackagePath = "cryhub/client/internal/service"

const scriptTemplate = `// CryHub bridge —— 由Go注入，不要在源码中手改。
import { Call, Events, Window } from "/wails/runtime.js";

const PKG = "__PKG__";

function call(svc, method, args) {
  return Call.ByName(PKG + "." + svc + "." + method, ...args);
}

// 把 Go 侧 JSON AppError 字符串还原成对象，供 wails.ts 的 parseAppError 归一化。
function toAppError(err) {
  const raw = err && err.message !== undefined ? err.message : err;
  if (typeof raw === "string") {
    const text = raw.trim();
    if (text.startsWith("{")) {
      let parsed = null;
      try { parsed = JSON.parse(text); } catch (_) { parsed = null; }
      if (parsed && typeof parsed.code === "string") return parsed;
    }
    return { code: "INTERNAL", message: text || "未知错误", retryable: true, retryAfterMs: null };
  }
  if (raw && typeof raw === "object" && typeof raw.code === "string") return raw;
  return { code: "INTERNAL", message: "未知错误", retryable: true, retryAfterMs: null };
}

function api(svc, methods) {
  const group = {};
  for (const name of Object.keys(methods)) {
    group[name] = (...args) => call(svc, methods[name], args).catch((err) => { throw toAppError(err); });
  }
  return group;
}

const subscriptions = new Map();

const bus = {
  on(name, handler) {
    if (typeof name !== "string" || typeof handler !== "function") return () => {};
    const off = Events.On(name, (event) => {
      const payload = event && typeof event === "object" && "data" in event ? event.data : event;
      try { handler(payload); } catch (e) { console.error("[bridge] event handler failed", name, e); }
    });
    let set = subscriptions.get(name);
    if (!set) { set = new Set(); subscriptions.set(name, set); }
    const entry = { handler, off };
    set.add(entry);
    return () => {
      if (set.delete(entry)) { try { off(); } catch (_) {} }
    };
  },
  once(name, handler) {
    const unsubscribe = bus.on(name, (payload) => { unsubscribe(); handler(payload); });
    return unsubscribe;
  },
  off(name, handler) {
    const set = subscriptions.get(name);
    if (!set) return;
    for (const entry of Array.from(set)) {
      if (entry.handler === handler) {
        set.delete(entry);
        try { entry.off(); } catch (_) {}
      }
    }
  },
};

const bridge = {
  App: api("App", { info: "Info", bootstrap: "Bootstrap" }),
  Vault: api("Vault", {
    status: "Status", create: "Create", unlock: "Unlock", lock: "Lock",
    changePassword: "ChangePassword", setAutoLock: "SetAutoLock",
    exportBackup: "ExportBackup", importBackup: "ImportBackup",
    listSpaces: "ListSpaces", createSpace: "CreateSpace", switchSpace: "SwitchSpace",
    createWithOptions: "CreateWithOptions", setupDefaults: "SetupDefaults",
    storageSettings: "StorageSettings", migrateStorage: "MigrateStorage",
  }),
  Channels: api("Channels", {
    list: "List", create: "Create", createWithNetwork: "CreateWithNetwork", createWithOptions: "CreateWithOptions", generateRSAKeys: "GenerateChatRSAKeys", importInvite: "ImportInvite", exportInvite: "ExportInvite", exportInviteFile: "ExportInviteFile", leave: "Leave",
    members: "Members", rotateKey: "RotateKey", rename: "Rename",
    removeMember: "RemoveMember", sas: "SAS", verifySas: "VerifySAS", setWatermark: "SetWatermark",
  }),
  Messages: api("Messages", {
    history: "History", dmHistory: "DMHistory", send: "Send", sendDirect: "SendDirect",
    sendEphemeral: "SendEphemeral", sendDirectEphemeral: "SendDirectEphemeral",
    recall: "Recall", markRead: "MarkRead", search: "Search", searchInConversation: "SearchInConversation",
    failed: "Failed", deleteFailed: "DeleteFailed", clearFailed: "ClearFailed",
  }),
  Transfers: api("Transfers", {
    send: "Send", sendDirect: "SendDirect", list: "List", accept: "Accept", reject: "Reject",
    cancel: "Cancel", saveAs: "SaveAs", forward: "Forward",
    attachments: "Attachments", allAttachments: "AllAttachments", previewContent: "PreviewContent", openLocal: "OpenLocal",
    cleanupPreviewCache: "CleanupPreviewCache",
  }),
  Relay: api("Relay", {
    status: "Status", reconnect: "Reconnect",
    networks: "Networks", upsertNetwork: "UpsertNetwork", removeNetwork: "RemoveNetwork", switchNetwork: "SwitchNetwork",
    testNetwork: "TestNetwork",
  }),
  System: api("System", {
    clipboardCopy: "ClipboardCopy", clipboardCancel: "ClipboardCancel", clipboardState: "ClipboardState",
    screenshotProtection: "ScreenshotProtection", setScreenshotProtection: "SetScreenshotProtection",
    notify: "Notify", notifications: "Notifications", setNotificationsEnabled: "SetNotificationsEnabled",
    setAttention: "SetAttention",
    language: "Language", setLanguage: "SetLanguage",
    pickFiles: "PickFiles", pickSaveFile: "PickSaveFile", pickDirectory: "PickDirectory",
    savePastedImage: "SavePastedImage",
    profile: "Profile", setProfile: "SetProfile", setChannelNickname: "SetChannelNickname",
    checkUpdate: "CheckUpdate", downloadUpdate: "DownloadUpdate",
    debugCiphertext: "DebugCiphertext", setDebugCiphertext: "SetDebugCiphertext",
    autoReceiveLimit: "AutoReceiveLimit", setAutoReceiveLimit: "SetAutoReceiveLimit",
  }),
  PersonalFiles: api("PersonalFiles", {
    dirs: "Dirs", createDir: "CreateDir", renameDir: "RenameDir", moveDir: "MoveDir", deleteDir: "DeleteDir",
    listFiles: "ListFiles", uploadFiles: "UploadFiles", renameFile: "RenameFile", moveFile: "MoveFile",
    deleteFile: "DeleteFile", previewFile: "PreviewFile", importAttachment: "ImportAttachment",
  }),
  Events: bus,
};

// 自定义标题栏 / 锁屏使用：与 Wails 窗口 API 对齐，避免前端直接读 Wails 生成物。
window.__CRYHUB_WINDOW__ = {
  minimize: () => Window.Minimise(),
  toggleMaximize: () => Window.ToggleMaximise(),
  close: () => Window.Close(),
};

window.__CRYHUB_BRIDGE__ = bridge;
`

// Script 返回注入到页面的桥接脚本（模块脚本，需 type="module"）。
func Script() string {
	return strings.ReplaceAll(scriptTemplate, "__PKG__", PackagePath)
}

// Inject 把桥接脚本注入到 index.html，并在同一路径上提供脚本本体。
//
// 只处理 "/" 与 "/index.html" 的 HTML 响应；其它请求原样透传，
// 因此对前端静态资源、Wails runtime 与 dev server 代理都无副作用。
func Inject(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == ScriptPath {
			w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
			w.Header().Set("Cache-Control", "no-store")
			_, _ = io.WriteString(w, Script())
			return
		}
		if r.URL.Path != "/" && r.URL.Path != "/index.html" {
			next.ServeHTTP(w, r)
			return
		}
		rec := &bufferedResponse{header: http.Header{}, status: http.StatusOK}
		next.ServeHTTP(rec, r)
		body := rec.body.Bytes()
		if strings.Contains(strings.ToLower(rec.header.Get("Content-Type")), "text/html") {
			body = insertScript(body)
		}
		for k, vals := range rec.header {
			for _, v := range vals {
				w.Header().Add(k, v)
			}
		}
		status := rec.status
		if status == 0 {
			status = http.StatusOK
		}
		w.WriteHeader(status)
		_, _ = w.Write(body)
	})
}

// insertScript 把模块脚本插到 <head> 之后（先于应用入口脚本），
// 保证 bridge/index.ts 在被求值时已经能看到 window.__CRYHUB_BRIDGE__。
func insertScript(html []byte) []byte {
	tag := []byte(`<script type="module" src="` + ScriptPath + `"></script>`)
	lower := bytes.ToLower(html)
	idx := -1
	if head := bytes.Index(lower, []byte("<head")); head >= 0 {
		if close := bytes.IndexByte(lower[head:], '>'); close >= 0 {
			idx = head + close + 1
		}
	}
	if idx < 0 {
		if first := bytes.Index(lower, []byte("<script")); first >= 0 {
			idx = first
		} else if head := bytes.Index(lower, []byte("</head>")); head >= 0 {
			idx = head
		}
	}
	if idx < 0 {
		return append(append(append([]byte{}, html...), '\n'), tag...)
	}
	out := make([]byte, 0, len(html)+len(tag)+1)
	out = append(out, html[:idx]...)
	out = append(out, tag...)
	out = append(out, '\n')
	out = append(out, html[idx:]...)
	return out
}

type bufferedResponse struct {
	header http.Header
	body   bytes.Buffer
	status int
}

func (b *bufferedResponse) Header() http.Header { return b.header }

func (b *bufferedResponse) Write(p []byte) (int, error) { return b.body.Write(p) }

func (b *bufferedResponse) WriteHeader(status int) { b.status = status }
