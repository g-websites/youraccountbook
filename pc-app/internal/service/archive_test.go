package service_test

import (
	"encoding/json"
	"net"
	"path/filepath"
	"strings"
	"testing"

	"accountbook/internal/api"
	"accountbook/internal/config"
	"accountbook/internal/models"
	"accountbook/internal/service"
)

func newTestService(t *testing.T) (*service.Service, config.Paths) {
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
	return svc, paths
}

func TestArchiveLedgerCopiesDatabaseAndResetsCurrentLedger(t *testing.T) {
	svc, _ := newTestService(t)
	asset, err := svc.CreateAsset(models.AssetIn{Name: "现金", Kind: "现金", Balance: 1000})
	if err != nil {
		t.Fatalf("CreateAsset: %v", err)
	}
	if _, err := svc.CreateTransaction(models.TransactionIn{
		Kind: "expense", Category: "餐饮", Channel: "现金", Amount: 100, Date: "2026-08-01", Time: "09:30:15",
	}); err != nil {
		t.Fatalf("CreateTransaction 1: %v", err)
	}
	if _, err := svc.CreateTransaction(models.TransactionIn{
		Kind: "expense", Category: "交通", Channel: "现金", Amount: 50.5, Date: "2026-12-31", Time: "23:59:59",
	}); err != nil {
		t.Fatalf("CreateTransaction 2: %v", err)
	}

	beforeAssets, err := svc.ListAssets()
	if err != nil {
		t.Fatalf("ListAssets before: %v", err)
	}
	if len(beforeAssets) != 1 || beforeAssets[0].Balance != 849.5 {
		t.Fatalf("unexpected balance before archive: %+v", beforeAssets)
	}

	res, err := svc.ArchiveLedger()
	if err != nil {
		t.Fatalf("ArchiveLedger: %v", err)
	}
	wantFile := "account-from-2026-08-01-09-30-15-to-2026-12-31-23-59-59.db"
	if res.File != wantFile {
		t.Fatalf("archive filename = %q, want %q", res.File, wantFile)
	}
	if res.Transactions != 2 || res.Assets != 1 || res.Ledgers != 1 {
		t.Fatalf("unexpected archive result: %+v", res)
	}
	if svc.PendingArchive() == nil || svc.PendingArchive().Path != res.Path {
		t.Fatalf("pending archive not recorded: %+v", svc.PendingArchive())
	}

	// 第一阶段：只生成归档副本，当前账本明细、余额与流水均保持不变。
	beforeInitTxs, err := svc.ListTransactions(service.TransactionFilter{})
	if err != nil {
		t.Fatalf("ListTransactions before init: %v", err)
	}
	if len(beforeInitTxs) != 2 {
		t.Fatalf("current transactions before initialize = %d, want 2", len(beforeInitTxs))
	}
	beforeInitLedgers, err := svc.GetAssetLedger(asset.ID, "", "")
	if err != nil || len(beforeInitLedgers) != 3 {
		t.Fatalf("current ledgers before initialize = %d err=%v, want 3", len(beforeInitLedgers), err)
	}

	// 第二阶段：用户确认归档版本正常后手动初始化当前账本。
	initRes, err := svc.InitializeArchivedLedger()
	if err != nil {
		t.Fatalf("InitializeArchivedLedger: %v", err)
	}
	if initRes.File != wantFile || initRes.Ledgers != 1 {
		t.Fatalf("unexpected initialize result: %+v", initRes)
	}
	if svc.PendingArchive() != nil {
		t.Fatalf("pending archive should be cleared after initialize")
	}

	// 归档副本保留归档前的历史明细。
	viewer, err := service.NewArchiveViewer(res.Path, svc.Paths, nil)
	if err != nil {
		t.Fatalf("NewArchiveViewer: %v", err)
	}
	defer viewer.CloseReadOnly()
	archivedTxs, err := viewer.ListTransactions(service.TransactionFilter{})
	if err != nil {
		t.Fatalf("viewer ListTransactions: %v", err)
	}
	if len(archivedTxs) != 2 {
		t.Fatalf("archived transactions = %d, want 2", len(archivedTxs))
	}
	archivedAssets, err := viewer.ListAssets()
	if err != nil || len(archivedAssets) != 1 || archivedAssets[0].Balance != 849.5 {
		t.Fatalf("archived assets = %+v err=%v", archivedAssets, err)
	}
	archivedLedgers, err := viewer.GetAssetLedger(archivedAssets[0].ID, "", "")
	if err != nil {
		t.Fatalf("viewer ledger: %v", err)
	}
	if len(archivedLedgers) != 3 {
		t.Fatalf("archived ledgers = %d, want 3", len(archivedLedgers))
	}

	// 当前账本：明细清空、余额不变、仅剩一条期初流水。
	curTxs, err := svc.ListTransactions(service.TransactionFilter{})
	if err != nil {
		t.Fatalf("ListTransactions after: %v", err)
	}
	if len(curTxs) != 0 {
		t.Fatalf("current transactions = %d, want 0", len(curTxs))
	}
	curAssets, err := svc.ListAssets()
	if err != nil || len(curAssets) != 1 || curAssets[0].Balance != 849.5 {
		t.Fatalf("current assets = %+v err=%v", curAssets, err)
	}
	ledgers, err := svc.GetAssetLedger(asset.ID, "", "")
	if err != nil {
		t.Fatalf("current ledger: %v", err)
	}
	if len(ledgers) != 1 {
		t.Fatalf("current ledgers = %d, want 1: %+v", len(ledgers), ledgers)
	}
	l := ledgers[0]
	if l.Reason != "初始余额" || l.ChangeAmount != 849.5 || l.BalanceBefore != 0 || l.BalanceAfter != 849.5 {
		t.Fatalf("unexpected opening ledger: %+v", l)
	}

	// 资产同步基线对齐为归档后的期初余额。
	var opening, manual float64
	var assetUUID string
	if err := svc.DB.QueryRow(`SELECT sync_uuid, sync_opening_balance, sync_manual_delta FROM assets WHERE id = ?`, asset.ID).Scan(&assetUUID, &opening, &manual); err != nil {
		t.Fatalf("query asset sync baseline: %v", err)
	}
	if opening != 849.5 || manual != 0 {
		t.Fatalf("asset sync baseline opening=%v manual=%v, want 849.5/0", opening, manual)
	}
	var payloadRaw string
	if err := svc.DB.QueryRow(`SELECT payload_json FROM sync_records WHERE entity_type = 'asset' AND entity_uuid = ?`, assetUUID).Scan(&payloadRaw); err != nil {
		t.Fatalf("query asset sync record: %v", err)
	}
	var payload service.SyncAssetPayload
	if err := json.Unmarshal([]byte(payloadRaw), &payload); err != nil {
		t.Fatalf("unmarshal asset payload: %v", err)
	}
	if payload.OpeningBalance == nil || *payload.OpeningBalance != 849.5 || payload.ManualDelta != 0 {
		t.Fatalf("unexpected asset sync payload: %+v", payload)
	}

	// 明细同步记录应转为 delete 墓碑，pending=0，保留旧 op_uuid。
	rows, err := svc.DB.Query(`SELECT action, pending FROM sync_records WHERE entity_type = 'transaction'`)
	if err != nil {
		t.Fatalf("query transaction sync records: %v", err)
	}
	count := 0
	for rows.Next() {
		var action string
		var pending int
		if err := rows.Scan(&action, &pending); err != nil {
			t.Fatalf("scan transaction sync record: %v", err)
		}
		count++
		if action != "delete" || pending != 0 {
			t.Fatalf("transaction sync record action=%q pending=%d, want delete/0", action, pending)
		}
	}
	rows.Close()
	if count != 2 {
		t.Fatalf("transaction sync records = %d, want 2", count)
	}

	// 归档查看实例只读：直接写库和写接口都应被拒绝。
	if _, err := viewer.DB.Exec(`UPDATE assets SET balance = 1`); err == nil {
		t.Fatalf("readonly archive DB accepted a write")
	}
	viewerAPI := api.New(viewer)
	status, body := viewerAPI.Call("GET", "/api/transactions", "")
	if status != 200 {
		t.Fatalf("viewer GET transactions status=%d body=%s", status, body)
	}
	status, body = viewerAPI.Call("POST", "/api/transactions", `{"kind":"expense","category":"餐饮","channel":"现金","amount":1,"date":"2026-08-02"}`)
	if status != 403 || !strings.Contains(string(body), "只读") {
		t.Fatalf("viewer POST transactions status=%d body=%s, want 403 readonly", status, body)
	}
}

func TestArchiveLedgerRestartsSyncServer(t *testing.T) {
	svc, _ := newTestService(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("find free port: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	if _, err := svc.Cfg.Update(func(c *config.SystemConfig) error {
		c.SyncPort = port
		return nil
	}); err != nil {
		t.Fatalf("set sync port: %v", err)
	}
	if _, err := svc.SyncToggle(); err != nil {
		t.Fatalf("SyncToggle: %v", err)
	}
	if _, err := svc.CreateAsset(models.AssetIn{Name: "现金", Kind: "现金", Balance: 100}); err != nil {
		t.Fatalf("CreateAsset: %v", err)
	}
	if _, err := svc.CreateTransaction(models.TransactionIn{
		Kind: "expense", Category: "餐饮", Channel: "现金", Amount: 10, Date: "2026-08-01", Time: "10:00:00",
	}); err != nil {
		t.Fatalf("CreateTransaction: %v", err)
	}
	if _, err := svc.ArchiveLedger(); err != nil {
		t.Fatalf("ArchiveLedger: %v", err)
	}
	if !svc.Sync.Enabled() {
		t.Fatalf("sync server was not restarted after archive copy")
	}
	if _, err := svc.InitializeArchivedLedger(); err != nil {
		t.Fatalf("InitializeArchivedLedger: %v", err)
	}
	if !svc.Sync.Enabled() {
		t.Fatalf("sync server was not restarted after initialize")
	}
}

func TestInitializeArchiveRequiresPendingArchive(t *testing.T) {
	svc, _ := newTestService(t)
	if _, err := svc.InitializeArchivedLedger(); err == nil || !strings.Contains(err.Error(), "没有待初始化的归档版本") {
		t.Fatalf("initialize without pending err = %v, want pending error", err)
	}
	if _, err := svc.InitializeArchivedLedger(); err == nil {
		t.Fatalf("initialize without pending should fail")
	}
}

func TestArchiveLedgerRejectsEmptyAndConflict(t *testing.T) {
	svc, _ := newTestService(t)
	if _, err := svc.ArchiveLedger(); err == nil || !strings.Contains(err.Error(), "没有可归档") {
		t.Fatalf("empty archive err = %v, want no data error", err)
	}

	if _, err := svc.CreateAsset(models.AssetIn{Name: "现金", Kind: "现金", Balance: 100}); err != nil {
		t.Fatalf("CreateAsset: %v", err)
	}
	if _, err := svc.CreateTransaction(models.TransactionIn{
		Kind: "expense", Category: "餐饮", Channel: "现金", Amount: 10, Date: "2026-08-01", Time: "10:00:00",
	}); err != nil {
		t.Fatalf("CreateTransaction: %v", err)
	}
	if _, err := svc.DB.Exec(`INSERT INTO sync_conflicts (entity_type, entity_uuid, pc_action, pc_op_uuid, pc_payload, android_action, android_op_uuid, android_payload, resolution, detected_at)
		VALUES ('transaction','u1','upsert','p1','{}','upsert','a1','{}','','2026-08-01 10:00:00')`); err != nil {
		t.Fatalf("insert conflict: %v", err)
	}
	if _, err := svc.ArchiveLedger(); err == nil || !strings.Contains(err.Error(), "同步冲突") {
		t.Fatalf("conflict archive err = %v, want conflict error", err)
	}
	if _, err := svc.DB.Exec(`DELETE FROM sync_conflicts`); err != nil {
		t.Fatalf("delete conflict: %v", err)
	}
	if _, err := svc.ArchiveLedger(); err != nil {
		t.Fatalf("archive after clearing conflict: %v", err)
	}
}