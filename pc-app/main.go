package main

import (
	"embed"
	"os"

	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
	"github.com/wailsapp/wails/v2/pkg/options/windows"

	"accountbook/internal/config"
	"accountbook/internal/service"
)

//go:embed all:frontend
var assets embed.FS

// trayIcon 复用 1.0 图标（编译进 exe，供托盘使用）。
//go:embed build/icon.ico
var trayIcon []byte

const (
	appTitle   = "只为你记账"
	minWidth   = 980
	minHeight  = 850
)

func main() {
	paths := config.ResolvePaths()
	_ = paths.EnsureDirs()
	logger := config.NewLogger(paths.LogPath)
	defer logger.Close()

	svc, err := service.New(paths, logger)
	if err != nil {
		logger.Errorf("初始化失败: %v", err)
		showErrorBox("只为你记账启动失败：\n" + err.Error())
		os.Exit(1)
	}
	app := NewApp(svc, trayIcon)

	cfg := svc.Cfg.Get()
	screenW, screenH := getScreenSize()
	winW := int(float64(screenW) * 0.8)
	winH := int(float64(screenH) * 0.8)
	if cfg.Window.Width != nil && *cfg.Window.Width >= minWidth {
		winW = *cfg.Window.Width
	}
	if cfg.Window.Height != nil && *cfg.Window.Height >= minHeight {
		winH = *cfg.Window.Height
	}
	if winW > screenW {
		winW = screenW
	}
	if winH > screenH {
		winH = screenH
	}
	if winW < minWidth {
		winW = minWidth
	}
	if winH < minHeight {
		winH = minHeight
	}

	startState := options.Normal
	if cfg.Window.Maximized {
		startState = options.Maximised
	}

	err = wails.Run(&options.App{
		Title:            appTitle,
		Width:            winW,
		Height:           winH,
		MinWidth:         minWidth,
		MinHeight:        minHeight,
		StartHidden:      false,
		WindowStartState: startState,
		AssetServer: &assetserver.Options{
			Assets: assets,
		},
		BackgroundColour: &options.RGBA{R: 245, G: 247, B: 244, A: 255},
		OnStartup:        app.startup,
		OnBeforeClose:    app.beforeClose,
		OnShutdown:       app.shutdown,
		Bind:             []any{app},
		Windows: &windows.Options{
			WebviewIsTransparent: false,
			WindowIsTranslucent:  false,
			// 与 1.0 WEBVIEW2_EXTRA_ARGS 中的 --disable-gpu 对齐，兼容虚拟桌面/远程会话
			WebviewGpuIsDisabled: true,
		},
	})
	if err != nil {
		logger.Errorf("wails.Run 失败: %v", err)
		showErrorBox("只为你记账运行失败：\n" + err.Error())
		os.Exit(1)
	}
}