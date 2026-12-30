//go:build windows

package main

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"runtime/debug"
	"sync"
	"sync/atomic"
	"time"

	"checkinpulse/internal/core"
	"checkinpulse/internal/trae"
	"checkinpulse/internal/workbuddy"
	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
	"github.com/wailsapp/wails/v2/pkg/options/windows"
	"github.com/wailsapp/wails/v2/pkg/runtime"
	win "golang.org/x/sys/windows"
)

var (
	version = "0.1.0"
	commit  = "dev"
)

//go:embed all:assets
var resources embed.FS

// Desktop 暴露给 Wails 前端调用的桥接方法集合。
type Desktop struct {
	svc         *core.Service
	tray        *Tray
	closeToTray atomic.Bool
	quitting    atomic.Bool
	dataDir     string
	ctx         context.Context
	mu          sync.Mutex
	initialized chan struct{}
}

func (d *Desktop) State() core.StateSnapshot {
	<-d.initialized
	return d.svc.State()
}

func (d *Desktop) Command(raw string) (any, error) {
	<-d.initialized
	var req core.Request
	if len(raw) > 1<<20 || json.Unmarshal([]byte(raw), &req) != nil {
		return nil, errors.New("请求格式或大小无效")
	}
	if req.Op == "open-data-dir" {
		d.OpenDataDir()
		return map[string]any{"ok": true}, nil
	}
	res, err := d.svc.Command(d.ctx, req)
	if req.Op == "save-settings" && err == nil {
		if cfg, ok := res.(core.Settings); ok {
			d.closeToTray.Store(cfg.CloseToTray)
		}
	}
	return res, err
}

func (d *Desktop) SetTheme(mode string) {
	<-d.initialized
	switch mode {
	case "dark":
		runtime.WindowSetDarkTheme(d.ctx)
		runtime.WindowSetBackgroundColour(d.ctx, 17, 17, 19, 255)
	case "light":
		runtime.WindowSetLightTheme(d.ctx)
		runtime.WindowSetBackgroundColour(d.ctx, 243, 245, 248, 255)
	default:
		runtime.WindowSetSystemDefaultTheme(d.ctx)
	}
}

func (d *Desktop) SetCloseToTray(enabled bool) {
	<-d.initialized
	d.closeToTray.Store(enabled)
}

func (d *Desktop) OpenDataDir() {
	if d.dataDir != "" {
		_ = exec.Command("explorer.exe", d.dataDir).Start()
	}
}

func (d *Desktop) showWindow() {
	d.mu.Lock()
	ctx := d.ctx
	d.mu.Unlock()
	if ctx == nil {
		return
	}
	runtime.WindowUnminimise(ctx)
	runtime.WindowShow(ctx)
}

func fail(message string) {
	title, _ := win.UTF16PtrFromString("CheckinPulse")
	body, _ := win.UTF16PtrFromString(message)
	win.MessageBox(0, body, title, win.MB_ICONERROR|win.MB_OK)
	os.Exit(1)
}

var (
	kernel32Trim              = win.NewLazySystemDLL("kernel32.dll")
	procSetProcessWorkingSize = kernel32Trim.NewProc("SetProcessWorkingSetSize")
)

func trimWorkingSet() {
	goruntime.GC()
	debug.FreeOSMemory()
	_, _, _ = procSetProcessWorkingSize.Call(uintptr(win.CurrentProcess()), ^uintptr(0), ^uintptr(0))
}

func main() {
	debug.SetGCPercent(30)
	debug.SetMemoryLimit(48 << 20)
	_ = os.Setenv("WEBVIEW2_ADDITIONAL_BROWSER_ARGUMENTS", "--disable-extensions --disable-background-networking --js-flags=--max-old-space-size=96")

	minimized := false
	for _, arg := range os.Args[1:] {
		if arg == "--minimized" {
			minimized = true
		}
	}

	st, err := core.OpenStorage("", core.DefaultCipher())
	if err != nil {
		fail("初始化本地数据目录失败：" + err.Error())
	}

	ui, _ := fs.Sub(resources, "assets")
	if _, err := fs.Stat(ui, "index.html"); err != nil {
		fail("缺少界面资源，请使用 scripts/build-desktop.ps1 重新构建。")
	}

	title := "CheckinPulse"
	desktop := &Desktop{
		dataDir:     st.Dir(),
		initialized: make(chan struct{}),
	}
	desktop.closeToTray.Store(st.Settings().CloseToTray)

	desktop.tray = NewTray(title, TrayCallbacks{
		OnShow: func() {
			<-desktop.initialized
			desktop.showWindow()
		},
		OnCheckinAll: func() {
			<-desktop.initialized
			go func() {
				_, _ = desktop.svc.CheckinAll(desktop.ctx, core.TriggerManual, false)
			}()
		},
		OnOpenData: func() {
			desktop.OpenDataDir()
		},
		OnQuit: func() {
			<-desktop.initialized
			desktop.quitting.Store(true)
			runtime.Quit(desktop.ctx)
		},
	})

	providers := map[core.Platform]core.Provider{
		core.PlatformWorkBuddy: workbuddy.NewProvider(),
		core.PlatformTrae:      trae.NewProvider(),
	}
	svc := core.NewService(core.ServiceOptions{
		Version:   version,
		Storage:   st,
		Providers: providers,
		Notifier:  NewWindowsNotifier(desktop.tray),
		AutoStart: NewRegistryAutoStart(),
	})
	svc.SyncAutoStart()
	desktop.svc = svc

	messages := windows.DefaultMessages()
	messages.Error = "CheckinPulse · 缺少运行环境"
	messages.ContactAdmin = "请安装或更新 Microsoft Edge WebView2 Runtime 后重新启动 CheckinPulse。"
	messages.Webview2NotInstalled = messages.ContactAdmin

	webviewDataDir := filepath.Join(st.Dir(), "webview")

	err = wails.Run(&options.App{
		Title:            title,
		Width:            1120,
		Height:           740,
		MinWidth:         880,
		MinHeight:        580,
		StartHidden:      minimized,
		BackgroundColour: &options.RGBA{R: 17, G: 17, B: 19, A: 255},
		AssetServer:      &assetserver.Options{Assets: ui},
		Windows: &windows.Options{
			Theme: windows.SystemDefault,
			CustomTheme: &windows.ThemeSettings{
				DarkModeTitleBar:           windows.RGB(17, 17, 19),
				DarkModeTitleBarInactive:   windows.RGB(24, 24, 27),
				DarkModeTitleText:          windows.RGB(244, 244, 245),
				DarkModeTitleTextInactive:  windows.RGB(161, 161, 170),
				DarkModeBorder:             windows.RGB(39, 39, 42),
				DarkModeBorderInactive:     windows.RGB(39, 39, 42),
				LightModeTitleBar:          windows.RGB(243, 245, 248),
				LightModeTitleBarInactive:  windows.RGB(235, 238, 243),
				LightModeTitleText:         windows.RGB(15, 23, 42),
				LightModeTitleTextInactive: windows.RGB(100, 116, 139),
				LightModeBorder:            windows.RGB(226, 230, 238),
				LightModeBorderInactive:    windows.RGB(226, 230, 238),
			},
			Messages:             messages,
			WebviewUserDataPath:  webviewDataDir,
			WebviewGpuIsDisabled: true,
		},
		Bind: []any{desktop},
		OnStartup: func(ctx context.Context) {
			desktop.mu.Lock()
			desktop.ctx = ctx
			desktop.mu.Unlock()

			desktop.tray.SetEnabled(true)
			svc.SetOnChange(func() {
				runtime.EventsEmit(ctx, "state-updated")
			})
			close(desktop.initialized)
			svc.StartScheduler(ctx)
			time.AfterFunc(5*time.Second, trimWorkingSet)
		},
		OnBeforeClose: func(ctx context.Context) bool {
			if !desktop.quitting.Load() && desktop.closeToTray.Load() {
				runtime.WindowHide(ctx)
				go trimWorkingSet()
				return true
			}
			return false
		},
		OnShutdown: func(_ context.Context) {
			svc.StopScheduler()
			if desktop.tray != nil {
				desktop.tray.Close()
			}
		},
		SingleInstanceLock: &options.SingleInstanceLock{
			UniqueId: "checkinpulse-single-instance-v1",
			OnSecondInstanceLaunch: func(_ options.SecondInstanceData) {
				<-desktop.initialized
				desktop.showWindow()
			},
		},
	})
	if err != nil {
		fail("桌面窗口启动失败，请检查 WebView2 运行环境及用户缓存目录。")
	}
}
