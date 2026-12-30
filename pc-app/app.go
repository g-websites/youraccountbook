package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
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

	// viewerOnly 为 true 时表示这是独立打开的归档只读查看窗口，所有写操作都会被拒绝。
	viewerOnly bool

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

// NewArchiveViewerApp 创建独立归档查看窗口使用的 App（只读，不影响主窗口当前账本）。
func NewArchiveViewerApp(viewer *service.Service, icon []byte) *App {
	return &App{svc: viewer, api: api.New(viewer), viewerOnly: true, icon: icon}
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
	if strings.HasPrefix(path, "/api/archive") {
		return a.handleArchiveAPI(method, path, body)
	}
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

func archiveErrText(err error) string {
	if he, ok := err.(*service.HTTPError); ok {
		return he.Detail
	}
	return err.Error()
}

func (a *App) currentSvc() *service.Service {
	return a.svc
}

func (a *App) isArchiveMode() bool {
	return a.viewerOnly
}

func (a *App) archiveState() service.ArchiveState {
	state := service.ArchiveState{
		ArchivesDir: a.svc.Paths.ArchivesDir(),
		Archives:    service.ListArchives(a.svc.Paths.ArchivesDir()),
		ViewerOnly:  a.viewerOnly,
	}
	if a.viewerOnly {
		state.ArchiveMode = true
		state.ArchivePath = a.svc.Paths.DBPath
		state.ArchiveFile = filepath.Base(a.svc.Paths.DBPath)
	} else {
		state.PendingArchive = a.svc.PendingArchive()
	}
	return state
}

// startArchiveViewerProcess 启动独立归档查看进程；测试中可替换以验证传参。
var startArchiveViewerProcess = func(archivePath string) error {
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("无法定位程序路径：%v", err)
	}
	cmd := exec.Command(exe, "--archive-view", archivePath)
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("打开归档查看窗口失败：%v", err)
	}
	go func() { _ = cmd.Wait() }()
	return nil
}

// OpenArchiveWindow 在新的独立只读窗口中打开归档账本，不切换主窗口当前账本。
func (a *App) OpenArchiveWindow(rawPath string) error {
	if a.viewerOnly {
		return errors.New("归档查看窗口为只读，不能在归档窗口中再次打开归档账本")
	}
	rawPath = strings.TrimSpace(rawPath)
	if rawPath == "" {
		return errors.New("请选择归档数据库文件")
	}
	absPath, absErr := filepath.Abs(rawPath)
	if absErr == nil {
		rawPath = absPath
	}
	if activeAbs, err := filepath.Abs(a.svc.Paths.DBPath); err == nil && strings.EqualFold(filepath.Clean(rawPath), filepath.Clean(activeAbs)) {
		return errors.New("这是当前正在使用的账本数据库，请选择归档数据库文件")
	}
	viewer, err := service.NewArchiveViewer(rawPath, a.svc.Paths, nil)
	if err != nil {
		return errors.New(archiveErrText(err))
	}
	viewer.CloseReadOnly()
	if err := startArchiveViewerProcess(rawPath); err != nil {
		return err
	}
	return nil
}

func (a *App) handleArchiveAPI(method string, path string, body string) (string, error) {
	switch {
	case method == http.MethodGet && path == "/api/archive/state":
		data, err := json.Marshal(a.archiveState())
		return string(data), err
	case method == http.MethodPost && path == "/api/archive":
		if a.viewerOnly {
			return "", errors.New("归档账本为只读，不能修改数据")
		}
		res, err := a.svc.ArchiveLedger()
		if err != nil {
			return "", errors.New(archiveErrText(err))
		}
		data, err := json.Marshal(res)
		return string(data), err
	case method == http.MethodPost && path == "/api/archive/initialize":
		if a.viewerOnly {
			return "", errors.New("归档账本为只读，不能修改数据")
		}
		res, err := a.svc.InitializeArchivedLedger()
		if err != nil {
			return "", errors.New(archiveErrText(err))
		}
		data, err := json.Marshal(res)
		return string(data), err
	case method == http.MethodPost && path == "/api/archive/open":
		var in struct {
			Path string `json:"path"`
		}
		if err := json.Unmarshal([]byte(body), &in); err != nil {
			return "", errors.New("请求参数格式错误")
		}
		if err := a.OpenArchiveWindow(in.Path); err != nil {
			return "", err
		}
		data, err := json.Marshal(a.archiveState())
		return string(data), err
	case method == http.MethodPost && path == "/api/archive/close":
		// 主窗口始终停留在当前账本；归档窗口只能通过关闭窗口退出。
		data, err := json.Marshal(a.archiveState())
		return string(data), err
	default:
		return "", errors.New("接口不存在")
	}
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
	data, filename, err := a.currentSvc().ExportLedgerWorkbook(filter)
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

// ImportAlipayBill 选择支付宝交易明细 CSV 并导入。用户取消选择时返回 nil, nil。
func (a *App) ImportAlipayBill() (*models.BillImportResult, error) {
	if a.isArchiveMode() {
		return nil, errors.New("归档账本为只读，不能修改数据")
	}
	ctx := a.getCtx()
	if ctx == nil {
		return nil, errors.New("应用尚未就绪")
	}
	path, err := runtime.OpenFileDialog(ctx, runtime.OpenDialogOptions{
		Title: "选择支付宝交易明细 CSV",
		Filters: []runtime.FileFilter{
			{DisplayName: "支付宝账单 CSV (*.csv)", Pattern: "*.csv"},
			{DisplayName: "所有文件 (*.*)", Pattern: "*.*"},
		},
	})
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(path) == "" {
		return nil, nil
	}
	res, err := a.svc.ImportAlipayBillFile(path)
	if err != nil {
		if he, ok := err.(*service.HTTPError); ok {
			return nil, errors.New(he.Detail)
		}
		return nil, err
	}
	return res, nil
}

// ImportWechatBill 选择微信支付账单 xlsx 并导入。用户取消选择时返回 nil, nil。
func (a *App) ImportWechatBill() (*models.BillImportResult, error) {
	if a.isArchiveMode() {
		return nil, errors.New("归档账本为只读，不能修改数据")
	}
	ctx := a.getCtx()
	if ctx == nil {
		return nil, errors.New("应用尚未就绪")
	}
	path, err := runtime.OpenFileDialog(ctx, runtime.OpenDialogOptions{
		Title: "选择微信支付账单 XLSX",
		Filters: []runtime.FileFilter{
			{DisplayName: "微信支付账单 XLSX (*.xlsx)", Pattern: "*.xlsx"},
			{DisplayName: "所有文件 (*.*)", Pattern: "*.*"},
		},
	})
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(path) == "" {
		return nil, nil
	}
	res, err := a.svc.ImportWechatBillFile(path)
	if err != nil {
		if he, ok := err.(*service.HTTPError); ok {
			return nil, errors.New(he.Detail)
		}
		return nil, err
	}
	return res, nil
}

// PickArchiveDB 选择要查看的归档账本数据库文件。
func (a *App) PickArchiveDB() (string, error) {
	ctx := a.getCtx()
	if ctx == nil {
		return "", errors.New("应用尚未就绪")
	}
	return runtime.OpenFileDialog(ctx, runtime.OpenDialogOptions{
		Title: "选择归档账本数据库",
		Filters: []runtime.FileFilter{
			{DisplayName: "SQLite 数据库 (*.db;*.sqlite;*.sqlite3)", Pattern: "*.db;*.sqlite;*.sqlite3"},
		},
	})
}

// PickAttachmentFiles 打开系统文件选择框（支持多选），返回所选附件的本地路径。
// 用户取消时返回空列表。
func (a *App) PickAttachmentFiles() ([]string, error) {
	ctx := a.getCtx()
	if ctx == nil {
		return nil, errors.New("应用尚未就绪")
	}
	paths, err := runtime.OpenMultipleFilesDialog(ctx, runtime.OpenDialogOptions{
		Title: "选择附件（可多选）",
		Filters: []runtime.FileFilter{
			{DisplayName: "图片与 PDF (*.jpg;*.jpeg;*.png;*.gif;*.webp;*.bmp;*.heic;*.pdf)", Pattern: "*.jpg;*.jpeg;*.png;*.gif;*.webp;*.bmp;*.heic;*.pdf"},
			{DisplayName: "所有文件 (*.*)", Pattern: "*.*"},
		},
	})
	if err != nil {
		return nil, err
	}
	if len(paths) == 0 {
		return []string{}, nil
	}
	return paths, nil
}

// AddTransactionAttachments 把已选本地文件添加到指定明细，返回附件列表 JSON 字符串。
func (a *App) AddTransactionAttachments(txID int64, paths []string) (string, error) {
	if a.isArchiveMode() {
		return "", errors.New("归档账本为只读，不能修改数据")
	}
	atts, err := a.svc.AddTransactionAttachmentsFromFiles(txID, paths)
	if err != nil {
		if he, ok := err.(*service.HTTPError); ok {
			return "", errors.New(he.Detail)
		}
		return "", err
	}
	data, err := json.Marshal(atts)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

// OpenAttachment 用系统默认程序打开指定附件。
func (a *App) OpenAttachment(id int64) error {
	_, path, err := a.currentSvc().AttachmentFile(id)
	if err != nil {
		if he, ok := err.(*service.HTTPError); ok {
			return errors.New(he.Detail)
		}
		return err
	}
	var cmd *exec.Cmd
	switch goruntime.GOOS {
	case "windows":
		cmd = exec.Command("rundll32.exe", "url.dll,FileProtocolHandler", path)
	case "darwin":
		cmd = exec.Command("open", path)
	default:
		cmd = exec.Command("xdg-open", path)
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("无法打开附件：%v", err)
	}
	go func() { _ = cmd.Wait() }()
	return nil
}

// RestoreDB 从选定文件恢复数据（当前库会先自动备份）。
func (a *App) RestoreDB(path string) (*models.RestoreResult, error) {
	if a.isArchiveMode() {
		return nil, errors.New("当前正在查看归档账本，请先返回当前账本后再恢复数据")
	}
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
	if a.viewerOnly {
		runtime.WindowCenter(ctx)
		return
	}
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
	if a.viewerOnly {
		return false
	}
	a.saveWindowState(ctx)
	return false
}

func (a *App) shutdown(ctx context.Context) {
	a.forceQuit.Store(true)
	if a.viewerOnly {
		if a.cancel != nil {
			a.cancel()
		}
		if a.svc != nil {
			a.svc.CloseReadOnly()
		}
		return
	}
	a.saveWindowState(ctx)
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
