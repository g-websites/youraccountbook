package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/wailsapp/wails/v2/pkg/runtime"

	"accountbook/internal/api"
	"accountbook/internal/config"
	"accountbook/internal/models"
	"accountbook/internal/service"
)

// App 是暴露给前端（Wails 绑定）的方法集合。
type App struct {
	svc *service.Service
	api *api.Server

	ctxMu  sync.RWMutex
	ctx    context.Context
	cancel context.CancelFunc

	forceQuit atomic.Bool

	icon []byte

	tickMu      sync.Mutex
	lastWinKey  string
	tickerStart bool
}

func NewApp(svc *service.Service, icon []byte) *App {
	a := &App{svc: svc, api: api.New(svc), icon: icon}
	svc.QuitHook = func(reason string) {
		a.QuitApp(reason)
	}
	return a
}

func (a *App) setCtx(ctx context.Context) {
	a.ctxMu.Lock()
	// 包装一层可取消信号：Wails 的 ctx 不带取消，这里派生一个供后台协程判断退出
	a.ctx, a.cancel = context.WithCancel(ctx)
	a.ctxMu.Unlock()
}

func (a *App) getCtx() context.Context {
	a.ctxMu.RLock()
	defer a.ctxMu.RUnlock()
	return a.ctx
}

// Api 前端统一桥接：把 1.0 的 HTTP 请求 (method, path, body) 转为进程内 Go 调用，
// 与 1.0 FastAPI 接口路径、请求体、响应体、错误 detail 完全一致。
func (a *App) Api(method string, path string, body string) (string, error) {
	status, resp := a.api.Call(method, path, body)
	if status >= 400 {
		var payload struct {
			Detail any `json:"detail"`
		}
		if err := json.Unmarshal(resp, &payload); err == nil {
			if s, ok := payload.Detail.(string); ok {
				return "", errors.New(s)
			}
			if payload.Detail != nil {
				return "", errors.New(fmt.Sprint(payload.Detail))
			}
		}
		if len(resp) > 0 {
			return "", errors.New(string(resp))
		}
		return "", fmt.Errorf("请求失败（%d）", status)
	}
	return string(resp), nil
}

// ExportLedger 导出 Excel：按查询条件生成工作簿，弹出系统保存对话框并写入文件。
// 返回保存路径；用户取消时返回空串。
func (a *App) ExportLedger(query string) (string, error) {
	ctx := a.getCtx()
	if ctx == nil {
		return "", errors.New("应用尚未就绪")
	}
	q, _ := url.ParseQuery(query)
	filter := service.TransactionFilter{
		Kind: q.Get("kind"), Category: q.Get("category"), Channel: q.Get("channel"),
		Start: q.Get("start"), End: q.Get("end"), Keyword: q.Get("keyword"),
		Period: q.Get("period"), DateKey: q.Get("date_key"),
	}
	data, filename, err := a.svc.ExportLedgerWorkbook(filter)
	if err != nil {
		return "", err
	}
	savePath, err := runtime.SaveFileDialog(ctx, runtime.SaveDialogOptions{
		Title:           "导出 Excel",
		DefaultFilename: filename,
		Filters: []runtime.FileFilter{
			{DisplayName: "Excel 工作簿 (*.xlsx)", Pattern: "*.xlsx"},
		},
	})
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(savePath) == "" {
		return "", nil
	}
	if !strings.HasSuffix(strings.ToLower(savePath), ".xlsx") {
		savePath += ".xlsx"
	}
	if err := os.WriteFile(savePath, data, 0o644); err != nil {
		return "", fmt.Errorf("写入文件失败：%v", err)
	}
	if a.svc.Log != nil {
		a.svc.Log.Infof("[export] 导出 %d 字节 -> %s", len(data), savePath)
	}
	return savePath, nil
}

// PickDBFile 选择要恢复的 SQLite 备份文件。
func (a *App) PickDBFile() (string, error) {
	ctx := a.getCtx()
	if ctx == nil {
		return "", errors.New("应用尚未就绪")
	}
	return runtime.OpenFileDialog(ctx, runtime.OpenDialogOptions{
		Title: "选择数据库备份文件",
		Filters: []runtime.FileFilter{
			{DisplayName: "SQLite 数据库 (*.db;*.sqlite;*.sqlite3)", Pattern: "*.db;*.sqlite;*.sqlite3"},
		},
	})
}

// RestoreDB 从选定文件恢复数据（当前库会先自动备份）。
func (a *App) RestoreDB(path string) (*models.RestoreResult, error) {
	if strings.TrimSpace(path) == "" {
		return nil, errors.New("请先选择一个 .db 备份文件")
	}
	res, err := a.svc.RestoreFromFile(path)
	if err != nil {
		if he, ok := err.(*service.HTTPError); ok {
			return nil, errors.New(he.Detail)
		}
		return nil, err
	}
	return &models.RestoreResult{OK: res.OK, Backup: res.Backup}, nil
}

// QuitApp 强制退出应用（放行“关闭到托盘”拦截）。
func (a *App) QuitApp(reason string) {
	a.forceQuit.Store(true)
	if a.svc.Log != nil {
		a.svc.Log.Infof("[app] quit requested: %s", reason)
	}
	if ctx := a.getCtx(); ctx != nil {
		runtime.Quit(ctx)
	}
}

// ---------- 生命周期 ----------

func (a *App) startup(ctx context.Context) {
	a.setCtx(ctx)
	cfg := config.Load(a.svc.Paths.ConfigPath)
	// 应用入口已按配置设置初始尺寸/最大化；这里恢复上次位置，无记录时居中
	if cfg.Window.X != nil && cfg.Window.Y != nil {
		runtime.WindowSetPosition(ctx, *cfg.Window.X, *cfg.Window.Y)
	} else {
		runtime.WindowCenter(ctx)
	}
	a.startWindowStateTicker()
	if a.svc.Log != nil {
		a.svc.Log.Infof("[app] started: data_dir=%s start_minimized=%v maximized=%v", a.svc.Paths.DataDir, cfg.StartMinimized, cfg.Window.Maximized)
	}
}

// beforeClose 关闭主窗口直接退出（已取消关闭最小化到托盘）。
func (a *App) beforeClose(ctx context.Context) bool {
	a.saveWindowState(ctx)
	return false
}

func (a *App) shutdown(ctx context.Context) {
	a.saveWindowState(ctx)
	a.forceQuit.Store(true)
	if a.cancel != nil {
		a.cancel()
	}
	if a.svc.Log != nil {
		a.svc.Log.Infof("[app] shutting down")
	}
	a.svc.Close()
}

func (a *App) saveWindowState(ctx context.Context) {
	if ctx == nil {
		return
	}
	w, h := runtime.WindowGetSize(ctx)
	x, y := runtime.WindowGetPosition(ctx)
	if w <= 200 || h <= 200 {
		return
	}
	if runtime.WindowIsMinimised(ctx) {
		return
	}
	maximized := runtime.WindowIsMaximised(ctx)
	a.svc.SaveWindowState(w, h, x, y, maximized)
}

// startWindowStateTicker 定时记录窗口位置/尺寸（节流：变化时才落盘）。
func (a *App) startWindowStateTicker() {
	a.tickMu.Lock()
	if a.tickerStart {
		a.tickMu.Unlock()
		return
	}
	a.tickerStart = true
	a.tickMu.Unlock()
	go func() {
		ticker := time.NewTicker(2 * time.Second)
		defer ticker.Stop()
		for range ticker.C {
			ctx := a.getCtx()
			if ctx == nil || ctx.Err() != nil {
				return
			}
			w, h := runtime.WindowGetSize(ctx)
			x, y := runtime.WindowGetPosition(ctx)
			if w <= 200 || h <= 200 {
				continue
			}
			if runtime.WindowIsMinimised(ctx) {
				continue
			}
			maximized := runtime.WindowIsMaximised(ctx)
			key := fmt.Sprintf("%d,%d,%d,%d,%v", w, h, x, y, maximized)
			a.tickMu.Lock()
			changed := key != a.lastWinKey
			if changed {
				a.lastWinKey = key
			}
			a.tickMu.Unlock()
			if changed {
				a.svc.SaveWindowState(w, h, x, y, maximized)
			}
		}
	}()
}

// ---------- 系统托盘回调 ----------

func (a *App) showMainWindow() {
	ctx := a.getCtx()
	if ctx == nil {
		return
	}
	runtime.WindowShow(ctx)
	runtime.WindowUnminimise(ctx)
}

func (a *App) trayEmit(action string) {
	ctx := a.getCtx()
	if ctx == nil {
		return
	}
	runtime.WindowShow(ctx)
	runtime.WindowUnminimise(ctx)
	runtime.EventsEmit(ctx, "tray-action", action)
}

func (a *App) quitFromTray() {
	a.forceQuit.Store(true)
	if ctx := a.getCtx(); ctx != nil {
		runtime.Quit(ctx)
	}
}