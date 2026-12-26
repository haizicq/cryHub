// CryHub 桌面入口（Wails v3）。
//
// 职责边界：
//   - 只做「宿主组装」：创建 Core、把服务绑定到 Wails、创建窗口/托盘、注入 bridge 脚本；
//   - 业务与加密全部在 internal/service（不在此文件出现任何密钥/密文/SQLite 行）；
//   - 过桥错误统一走 service.MarshalError，保证前端拿到 JSON AppError。
package main

import (
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"

	"cryhub/client/internal/bridge"
	"cryhub/client/internal/notify"
	"cryhub/client/internal/redact"
	"cryhub/client/internal/service"
	"cryhub/client/internal/taskbar"
)

// version 可在构建时用 -ldflags "-X main.version=..." 覆盖。
var version = "0.1.0"

// openWithDefaultApp 调用系统默认软件异步打开文件（Start 后异步 Wait，不阻塞请求）。
func openWithDefaultApp(path string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", path)
	case "darwin":
		cmd = exec.Command("open", path)
	default:
		cmd = exec.Command("xdg-open", path)
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}

func main() {
	// 日志脱敏必须最先安装：后续任何包用 slog.Default() 都受保护（docs/00 §6）。
	logger := slog.New(redact.Wrap(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo})))
	slog.SetDefault(logger)

	var app *application.App
	var mainWindow *application.WebviewWindow
	var core *service.Core
	var tb *taskbar.Highlighter

	contentProtectionSupported := runtime.GOOS == "windows" || runtime.GOOS == "darwin"
	core = service.New(service.Options{
		Version:    version,
		RelayAddr:  envOr("CRYHUB_RELAY_ADDR", "127.0.0.1:9443"),
		Insecure:   envOr("CRYHUB_INSECURE", "1") == "1",
		TLSCAFile:  os.Getenv("CRYHUB_CA"),
		ServerName: envOr("CRYHUB_SERVER_NAME", "localhost"),
		Logger:     logger,

		// 剪贴板自动清除（docs/06 §13：普通 30s / 敏感 60s）。
		ClipboardRead: func() (string, bool) {
			if app == nil {
				return "", false
			}
			return app.Clipboard.Text()
		},
		ClipboardWrite: func(text string) bool {
			if app == nil {
				return false
			}
			return app.Clipboard.SetText(text)
		},
		// 通知：窗口未聚焦才打断；原生通道不可用时由 service 发 notify:show 降级。
		ShouldNotify: func() bool { return mainWindow != nil && !mainWindow.IsFocused() },
		NativeNotify: func(title, body string) bool { return notify.Send(title, body) },
		// 任务栏注意态（Windows 黄色高亮/叠加黄点；其他平台安全降级）。
		SetAttention: func(active bool, unread int) {
			if tb != nil {
				tb.SetAttention(active, unread)
			}
		},
		// 截屏防护（Windows WDA_EXCLUDEFROMCAPTURE / macOS NSWindowSharingNone，尽力而为）。
		ContentProtectionSupported: contentProtectionSupported,
		SetContentProtection: func(enabled bool) bool {
			if mainWindow == nil || !contentProtectionSupported {
				return false
			}
			mainWindow.SetContentProtection(enabled)
			return true
		},
		// 原生文件选择/保存对话框（Wails v3 DialogManager）。
		PickFiles: func() ([]service.PickedFile, error) {
			if app == nil {
				return nil, errors.New("file dialog unavailable")
			}
			pickTitle := "选择文件"
			if core.Language() == service.LanguageEN {
				pickTitle = "Select files"
			}
			opts := &application.OpenFileDialogOptions{
				CanChooseFiles:          true,
				CanChooseDirectories:    false,
				AllowsMultipleSelection: true,
				Title:                   pickTitle,
			}
			if mainWindow != nil {
				opts.Window = mainWindow
			}
			paths, err := app.Dialog.OpenFileWithOptions(opts).PromptForMultipleSelection()
			if err != nil {
				return nil, err
			}
			files := make([]service.PickedFile, 0, len(paths))
			for _, p := range paths {
				files = append(files, service.PickedFile{Path: p})
			}
			return files, nil
		},
		PickSaveFile: func(defaultName string) (string, bool) {
			if app == nil {
				return "", false
			}
			saveTitle := "保存文件"
			if core.Language() == service.LanguageEN {
				saveTitle = "Save file"
			}
			opts := &application.SaveFileDialogOptions{
				Title:    saveTitle,
				Filename: defaultName,
			}
			if mainWindow != nil {
				opts.Window = mainWindow
			}
			path, err := app.Dialog.SaveFileWithOptions(opts).PromptForSingleSelection()
			if err != nil {
				return "", false
			}
			path = strings.TrimSpace(path)
			if path == "" {
				return "", false
			}
			return path, true
		},
		// 原生目录选择对话框（首次设密/设置页的聊天与文件目录）。
		PickDirectory: func(initialDir string) (string, bool) {
			if app == nil {
				return "", false
			}
			dirTitle := "选择目录"
			if core.Language() == service.LanguageEN {
				dirTitle = "Select directory"
			}
			opts := &application.OpenFileDialogOptions{
				CanChooseFiles:       false,
				CanChooseDirectories: true,
				Title:                dirTitle,
			}
			if mainWindow != nil {
				opts.Window = mainWindow
			}
			path, err := app.Dialog.OpenFileWithOptions(opts).PromptForSingleSelection()
			if err != nil {
				return "", false
			}
			path = strings.TrimSpace(path)
			if path == "" {
				return "", false
			}
			return path, true
		},
		// 用系统默认软件打开临时解密文件/原始源文件。
		OpenLocalFile: openWithDefaultApp,
		// 自动更新下载完成后退出当前进程，由安装程序替换并重启。
		QuitApp: func() {
			if app != nil {
				app.Quit()
			}
		},
	})
	if err := core.Init(); err != nil {
		application.Fatal("初始化失败: %v", err)
	}

	// 产品名随设置里的语言变化：中文归墟，英文 CryHub。
	uiLang := core.Language()
	appName := "归墟"
	description := "归墟 - 端到端加密团队消息与文件传输"
	showLabel := "显示 归墟"
	lockLabel := "锁定保险库"
	quitLabel := "退出"
	if uiLang == service.LanguageEN {
		appName = "CryHub"
		description = "CryHub - end-to-end encrypted team messaging and file transfer"
		showLabel = "Show CryHub"
		lockLabel = "Lock vault"
		quitLabel = "Quit"
	}

	// 事件总线 → Wails：app 创建前的事件直接丢弃（此时还没有前端可通知）。
	core.Bus().SetSink(func(name string, payload any) {
		if app != nil {
			app.Event.Emit(name, payload)
		}
	})

	transfers := service.NewTransfersWithWrapper(core, func(err error) error { return service.WrapError(err) })

	app = application.New(application.Options{
		Name:        "CryHub",
		Description: description,
		Icon:        appIconPNG,
		Logger:      logger,
		Services: []application.Service{
			application.NewService(service.NewApp(core)),
			application.NewService(service.NewVault(core)),
			application.NewService(service.NewChannels(core)),
			application.NewService(service.NewMessages(core)),
			application.NewService(transfers),
			application.NewService(service.NewRelay(core)),
			application.NewService(service.NewSystem(core)),
			application.NewService(service.NewPersonalFiles(core)),
		},
		MarshalError: service.MarshalError,
		Assets: application.AssetOptions{
			Handler: bridge.Inject(assetHandler()),
		},
		OnShutdown: func() {
			core.Close()
			if tb != nil {
				tb.Close()
			}
		},
		Mac: application.MacOptions{
			ApplicationShouldTerminateAfterLastWindowClosed: false,
		},
	})

	win := app.Window.NewWithOptions(application.WebviewWindowOptions{
		Name:                       "main",
		Title:                      appName,
		Width:                      1180,
		Height:                     780,
		MinWidth:                   960,
		MinHeight:                  640,
		Frameless:                  true,
		BackgroundColour:           application.RGBA{Red: 15, Green: 18, Blue: 24, Alpha: 255},
		ContentProtectionEnabled:   false,
		DefaultContextMenuDisabled: true,
		EnableFileDrop:             true,
		URL:                        "/",
	})
	mainWindow = win
	tb = taskbar.New(func() uintptr {
		if win == nil {
			return 0
		}
		return uintptr(win.NativeWindow())
	})
	// 窗口聚焦即清除任务栏注意态（前端 window focus 也会按公式重算并调用 setAttention）。
	win.OnWindowEvent(events.Common.WindowFocus, func(_ *application.WindowEvent) {
		core.SetAttention(false, 0)
	})
	// 原生文件拖放：把真实绝对路径转为 PickedFile 并广播 files:dropped（前端只挂载待发区，不自动发送）。
	win.OnWindowEvent(events.Common.WindowFilesDropped, func(event *application.WindowEvent) {
		if event == nil || event.Context() == nil {
			return
		}
		paths := event.Context().DroppedFiles()
		files := make([]service.PickedFile, 0, len(paths))
		for _, p := range paths {
			info, err := os.Stat(p)
			if err != nil || !info.Mode().IsRegular() {
				continue
			}
			files = append(files, service.PickedFile{Path: p, Name: filepath.Base(p), Size: info.Size()})
		}
		if len(files) > 0 {
			core.Bus().Emit("files:dropped", files)
		}
	})
	// 恢复上次的截屏防护开关（设置页改过则立即生效）。
	if state, err := service.NewSystem(core).ScreenshotProtection(); err == nil && state.Enabled && state.Supported {
		win.SetContentProtection(true)
	}

	// 托盘基础能力（docs/00 §6 E1 / A2）：常驻、显示主窗口、锁定、退出。
	tray := app.SystemTray.New()
	tray.SetIcon(appIconPNG)
	tray.SetTooltip(appName)
	trayMenu := app.NewMenu()
	trayMenu.Add(showLabel).OnClick(func(*application.Context) {
		win.Show()
		win.Focus()
		core.SetAttention(false, 0)
	})
	trayMenu.Add(lockLabel).OnClick(func(*application.Context) {
		core.Lock()
	})
	trayMenu.AddSeparator()
	trayMenu.Add(quitLabel).OnClick(func(*application.Context) {
		app.Quit()
	})
	tray.SetMenu(trayMenu)
	tray.OnClick(func() {
		win.Show()
		win.Focus()
		core.SetAttention(false, 0)
	})

	startWindowIconEnforcer()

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
