// CryHub 桌面入口（Wails v3）。
//
// 职责边界：
//   - 只做「宿主组装」：创建 Core、把服务绑定到 Wails、创建窗口/托盘、注入 bridge 脚本；
//   - 业务与加密全部在 internal/service（不在此文件出现任何密钥/密文/SQLite 行）；
//   - 过桥错误统一走 service.MarshalError，保证前端拿到 JSON AppError。
package main

import (
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/wailsapp/wails/v3/pkg/application"

	"cryhub/client/internal/bridge"
	"cryhub/client/internal/service"
)

// version 可在构建时用 -ldflags "-X main.version=..." 覆盖。
var version = "0.1.0"

func main() {
	core := service.New(service.Options{
		Version:    version,
		RelayAddr:  envOr("CRYHUB_RELAY_ADDR", "127.0.0.1:9443"),
		Insecure:   envOr("CRYHUB_INSECURE", "1") == "1",
		TLSCAFile:  os.Getenv("CRYHUB_CA"),
		ServerName: envOr("CRYHUB_SERVER_NAME", "localhost"),
	})
	if err := core.Init(); err != nil {
		application.Fatal("初始化失败: %v", err)
	}

	var app *application.App
	// 事件总线 → Wails：app 创建前的事件直接丢弃（此时还没有前端可通知）。
	core.Bus().SetSink(func(name string, payload any) {
		if app != nil {
			app.Event.Emit(name, payload)
		}
	})

	app = application.New(application.Options{
		Name:        "CryHub",
		Description: "CryHub 时迹 - 端到端加密团队消息与文件传输",
		Services: []application.Service{
			application.NewService(service.NewApp(core)),
			application.NewService(service.NewVault(core)),
			application.NewService(service.NewChannels(core)),
			application.NewService(service.NewMessages(core)),
			application.NewService(service.NewRelay(core)),
		},
		MarshalError: service.MarshalError,
		Assets: application.AssetOptions{
			Handler: bridge.Inject(assetHandler()),
		},
		OnShutdown: func() {
			core.Close()
		},
		Mac: application.MacOptions{
			ApplicationShouldTerminateAfterLastWindowClosed: false,
		},
	})

	win := app.Window.NewWithOptions(application.WebviewWindowOptions{
		Name:                       "main",
		Title:                      "CryHub 时迹",
		Width:                      1180,
		Height:                     780,
		MinWidth:                   960,
		MinHeight:                  640,
		Frameless:                  true,
		BackgroundColour:           application.RGBA{Red: 15, Green: 18, Blue: 24, Alpha: 255},
		ContentProtectionEnabled:   false,
		DefaultContextMenuDisabled: true,
		URL:                        "/",
	})

	// 托盘基础能力（docs/00 §6 E1 / A2）：常驻、显示主窗口、锁定、退出。
	tray := app.SystemTray.New()
	tray.SetTooltip("CryHub 时迹")
	trayMenu := app.NewMenu()
	trayMenu.Add("显示 CryHub").OnClick(func(*application.Context) {
		win.Show()
		win.Focus()
	})
	trayMenu.Add("锁定保险库").OnClick(func(*application.Context) {
		core.Lock()
	})
	trayMenu.AddSeparator()
	trayMenu.Add("退出").OnClick(func(*application.Context) {
		app.Quit()
	})
	tray.SetMenu(trayMenu)
	tray.OnClick(func() {
		win.Show()
		win.Focus()
	})

	if err := app.Run(); err != nil {
		application.Fatal("CryHub 启动失败: %v", err)
	}
}

// assetHandler 优先加载已构建的前端产物；未构建时给出可读提示，避免 Wails 白屏。
func assetHandler() http.Handler {
	for _, dir := range candidateDistDirs() {
		if st, err := os.Stat(dir); err == nil && st.IsDir() {
			return application.AssetFileServerFS(os.DirFS(dir))
		}
	}
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, `<!doctype html><html lang="zh-CN"><head><meta charset="utf-8"><title>CryHub</title></head>
<body style="font-family:system-ui;background:#0f1218;color:#e6e8ee;padding:32px">
<h1>CryHub 前端尚未构建</h1>
<p>请在 <code>client/frontend</code> 执行 <code>npm install &amp;&amp; npm run build</code>，或在开发模式下使用 <code>wails3 dev</code>。</p>
</body></html>`)
	})
}

func candidateDistDirs() []string {
	var dirs []string
	if wd, err := os.Getwd(); err == nil {
		dirs = append(dirs, filepath.Join(wd, "frontend", "dist"), filepath.Join(wd, "client", "frontend", "dist"))
	}
	if exe, err := os.Executable(); err == nil {
		base := filepath.Dir(exe)
		dirs = append(dirs, filepath.Join(base, "frontend", "dist"))
	}
	return dirs
}

func envOr(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}
