package main

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"accountbook/internal/api"
	"accountbook/internal/config"
	"accountbook/internal/models"
	"accountbook/internal/service"
)

func newTestApp(t *testing.T) *App {
	t.Helper()
	base := t.TempDir()
	paths := config.Paths{
		DataDir:    base,
		ConfigDir:  filepath.Join(base, "config"),
		LogsDir:    filepath.Join(base, "logs"),
		DataSubdir: filepath.Join(base, "data"),
	}
	paths.DBPath = filepath.Join(paths.DataSubdir, "account.db")
	paths.ConfigPath = filepath.Join(paths.ConfigDir, "app_config.json")
	paths.LogPath = filepath.Join(paths.LogsDir, "app.log")
	svc, err := service.New(paths, nil)
	if err != nil {
		t.Fatalf("service.New: %v", err)
	}
	t.Cleanup(func() { svc.Close() })
	return &App{svc: svc, api: api.New(svc)}
}

func TestArchiveOpensInSeparateReadOnlyViewerWindow(t *testing.T) {
	a := newTestApp(t)
	if _, err := a.svc.CreateAsset(models.AssetIn{Name: "现金", Kind: "现金", Balance: 100}); err != nil {
		t.Fatalf("CreateAsset: %v", err)
	}
	if _, err := a.svc.CreateTransaction(models.TransactionIn{
		Kind: "expense", Category: "餐饮", Channel: "现金", Amount: 10, Date: "2026-08-01", Time: "10:00:00",
	}); err != nil {
		t.Fatalf("CreateTransaction: %v", err)
	}
	res, err := a.svc.ArchiveLedger()
	if err != nil {
		t.Fatalf("ArchiveLedger: %v", err)
	}

	// 主窗口点击查看归档：启动独立查看进程，但主窗口当前账本保持不变。
	var launchedPath string
	oldLauncher := startArchiveViewerProcess
	startArchiveViewerProcess = func(p string) error {
		launchedPath = p
		return nil
	}
	t.Cleanup(func() { startArchiveViewerProcess = oldLauncher })

	body, _ := json.Marshal(map[string]string{"path": res.Path})
	stateJSON, err := a.Api("POST", "/api/archive/open", string(body))
	if err != nil {
		t.Fatalf("open archive window: %v", err)
	}
	if launchedPath != res.Path {
		t.Fatalf("launched path = %q, want %q", launchedPath, res.Path)
	}
	var state service.ArchiveState
	if err := json.Unmarshal([]byte(stateJSON), &state); err != nil {
		t.Fatalf("decode state: %v", err)
	}
	if state.ArchiveMode || state.ViewerOnly {
		t.Fatalf("main window should stay on current ledger, got %+v", state)
	}
	currentJSON, err := a.Api("GET", "/api/transactions", "")
	if err != nil {
		t.Fatalf("list current transactions: %v", err)
	}
	if !strings.Contains(currentJSON, "餐饮") {
		t.Fatalf("current ledger should stay unchanged before manual initialize, got %s", currentJSON)
	}
	stateJSON, err = a.Api("GET", "/api/archive/state", "")
	if err != nil {
		t.Fatalf("archive state: %v", err)
	}
	if err := json.Unmarshal([]byte(stateJSON), &state); err != nil {
		t.Fatalf("decode archive state: %v", err)
	}
	if state.PendingArchive == nil || state.PendingArchive.Path != res.Path {
		t.Fatalf("pending archive missing from state: %+v", state)
	}
	if err := a.OpenArchiveWindow(a.svc.Paths.DBPath); err == nil {
		t.Fatalf("opening current database as archive should fail")
	}

	// 独立归档窗口：只读查看归档数据，不修改主窗口。
	viewer, err := service.NewArchiveViewer(res.Path, a.svc.Paths, nil)
	if err != nil {
		t.Fatalf("NewArchiveViewer: %v", err)
	}
	t.Cleanup(func() { viewer.CloseReadOnly() })
	va := NewArchiveViewerApp(viewer, nil)

	viewerStateJSON, err := va.Api("GET", "/api/archive/state", "")
	if err != nil {
		t.Fatalf("viewer archive state: %v", err)
	}
	var viewerState service.ArchiveState
	if err := json.Unmarshal([]byte(viewerStateJSON), &viewerState); err != nil {
		t.Fatalf("decode viewer state: %v", err)
	}
	if !viewerState.ArchiveMode || !viewerState.ViewerOnly || viewerState.ArchivePath != res.Path {
		t.Fatalf("unexpected viewer state: %+v", viewerState)
	}
	archivedJSON, err := va.Api("GET", "/api/transactions", "")
	if err != nil {
		t.Fatalf("list archived transactions: %v", err)
	}
	if !strings.Contains(archivedJSON, "餐饮") {
		t.Fatalf("archived transaction missing: %s", archivedJSON)
	}
	if _, err := va.Api("GET", "/api/sync/state", ""); err != nil {
		t.Fatalf("viewer sync state should not panic or fail: %v", err)
	}
	if _, err := va.Api("POST", "/api/transactions", `{"kind":"expense","category":"餐饮","channel":"现金","amount":1,"date":"2026-08-02","time":"10:00:00"}`); err == nil {
		t.Fatalf("viewer window must reject writes")
	}
	if _, err := va.Api("POST", "/api/archive", ""); err == nil {
		t.Fatalf("viewer window must reject archiving")
	}
	if _, err := va.Api("POST", "/api/archive/initialize", ""); err == nil {
		t.Fatalf("viewer window must reject initializing")
	}
	if _, err := va.Api("POST", "/api/archive/close", ""); err != nil {
		t.Fatalf("viewer archive close endpoint should return state: %v", err)
	}
	if a.isArchiveMode() {
		t.Fatalf("main app should not enter archive mode")
	}

	// 主窗口手动确认初始化后，当前账本才清空；独立归档窗口仍能读取归档版本。
	if _, err := a.Api("POST", "/api/archive/initialize", ""); err != nil {
		t.Fatalf("initialize archive: %v", err)
	}
	afterInitJSON, err := a.Api("GET", "/api/transactions", "")
	if err != nil {
		t.Fatalf("list transactions after initialize: %v", err)
	}
	if strings.Contains(afterInitJSON, "餐饮") {
		t.Fatalf("current ledger should be cleared after initialize, got %s", afterInitJSON)
	}
	archivedAgainJSON, err := va.Api("GET", "/api/transactions", "")
	if err != nil {
		t.Fatalf("viewer list after main initialize: %v", err)
	}
	if !strings.Contains(archivedAgainJSON, "餐饮") {
		t.Fatalf("archived ledger changed after main initialize: %s", archivedAgainJSON)
	}
}