package main

import (
	"embed"
	"os"
	"path/filepath"
	"strings"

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

// archiveViewArg 解析独立归档查看窗口参数：--archive-view <db路径>。
func archiveViewArg(args []string) (string, bool) {
	for i := 0; i < len(args); i++ {
		arg := strings.TrimSpace(args[i])
		if arg == "--archive-view" && i+1 < len(args) {
			return args[i+1], true
		}
		if strings.HasPrefix(arg, "--archive-view=") {
			return strings.TrimPrefix(arg, "--archive-view="), true
		}
	}
	return "", false
}

// runArchiveViewer 以独立只读窗口查看归档账本，关闭窗口不会影响主窗口当前账本。
func runArchiveViewer(archivePath string) {
	paths := config.ResolvePaths()
	viewer, err := service.NewArchiveViewer(archivePath, paths, nil)
	if err != nil {
		showErrorBox("打开归档账本失败：\n" + archiveErrText(err))
		return
	}
	app := NewArchiveViewerApp(viewer, trayIcon)

	screenW, screenH := getScreenSize()
	winW := int(float64(screenW) * 0.8)
	winH := int(float64(screenH) * 0.8)
	if winW > screenW {
		winW = screenW
	}
	if winH > screenH {
		winH = screenH
	}
	if winW < 980 {
		winW = 980
	}
	if winH < 760 {
		winH = 760
	}

	err = wails.Run(&options.App{
		Title:            "只为你记账 - 归档账本（只读） - " + filepath.Base(archivePath),
		Width:            winW,
		Height:           winH,
		MinWidth:         980,
		MinHeight:        760,
		StartHidden:      false,
		WindowStartState: options.Normal,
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
			WebviewGpuIsDisabled: true,
		},
	})
	if err != nil {
		viewer.CloseReadOnly()
		showErrorBox("归档账本查看窗口运行失败：\n" + err.Error())
	}
}

func main() {
	if archivePath, ok := archiveViewArg(os.Args[1:]); ok {
		runArchiveViewer(archivePath)
		return
	}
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