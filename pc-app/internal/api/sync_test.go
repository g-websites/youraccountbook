package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"accountbook/internal/config"
	"accountbook/internal/database"
	"accountbook/internal/models"
	"accountbook/internal/service"
)

// newSyncEnv 构造隔离库并把同步端口指向本机临时空闲端口（不占用 1.0 的 8765）。
func newSyncEnv(t *testing.T) (*env, int) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()

	dir := t.TempDir()
	p := config.Paths{
		DataDir:    dir,
		ConfigDir:  filepath.Join(dir, "config"),
		LogsDir:    filepath.Join(dir, "logs"),
		DataSubdir: filepath.Join(dir, "data"),
	}
	p.DBPath = filepath.Join(p.DataSubdir, "account.db")
	p.ConfigPath = filepath.Join(p.ConfigDir, "app_config.json")
	p.LogPath = filepath.Join(p.LogsDir, "app.log")
	cfg := config.DefaultSystemConfig()
	cfg.SyncPort = port
	if err := config.Save(p.ConfigPath, cfg); err != nil {
		t.Fatal(err)
	}
	svc, err := service.New(p, config.NewLogger(p.LogPath))
	if err != nil {
		t.Fatalf("service.New: %v", err)
	}
	t.Cleanup(svc.Close)
	return &env{t: t, srv: New(svc)}, port
}

func (e *env) enableSync(port int) map[string]any {
	e.t.Helper()
	code, out := e.call(http.MethodPost, "/api/sync/toggle", "")
	if code != 200 {
		e.t.Fatalf("toggle sync => %d: %s", code, out)
	}
	return decodeMap(e.t, out)
}

func (e *env) pair(port int, state map[string]any, deviceID string) string {
	e.t.Helper()
	body, _ := json.Marshal(map[string]any{"device_id": deviceID, "device_name": "测试机", "pairing_code": state["pairing_code"]})
	code, out := lanCall(port, http.MethodPost, "/sync/handshake", body, "")
	if code != 200 {
		e.t.Fatalf("handshake => %d: %s", code, out)
	}
	return decodeMap(e.t, out)["device_token"].(string)
}

func lanCall(port int, method, path string, body []byte, token string) (int, []byte) {
	var rdr io.Reader
	if body != nil {
		rdr = bytes.NewReader(body)
	}
	req, _ := http.NewRequest(method, fmt.Sprintf("http://127.0.0.1:%d%s", port, path), rdr)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, []byte(err.Error())
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, data
}

func (e *env) push(port int, token string, events any, deviceID string) []any {
	e.t.Helper()
	body, _ := json.Marshal(map[string]any{"device_id": deviceID, "batch_id": "test-batch", "events": events})
	code, out := lanCall(port, http.MethodPost, "/sync/push", body, token)
	if code != 200 {
		e.t.Fatalf("push => %d: %s", code, out)
	}
	return decodeMap(e.t, out)["results"].([]any)
}

func syncEvent(uuid, typ, occurred string, payload map[string]any) map[string]any {
	return map[string]any{"uuid": uuid, "type": typ, "occurred_at": occurred, "payload": payload}
}

func lanUploadAttachment(port int, token, attachmentUUID, transactionUUID, fileName, mimeType, createdAt string, data []byte) (int, []byte) {
	req, _ := http.NewRequest(http.MethodPost, fmt.Sprintf("http://127.0.0.1:%d/sync/attachments/upload", port), bytes.NewReader(data))
	req.Header.Set("Content-Type", "application/octet-stream")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	req.Header.Set("X-Attachment-UUID", attachmentUUID)
	req.Header.Set("X-Transaction-UUID", transactionUUID)
	req.Header.Set("X-Attachment-Name", url.QueryEscape(fileName))
	req.Header.Set("X-Attachment-Mime", url.QueryEscape(mimeType))
	if createdAt != "" {
		req.Header.Set("X-Attachment-Created-At", createdAt)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, []byte(err.Error())
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, out
}

func TestSyncAttachmentUploadAndDelete(t *testing.T) {
	e, port := newSyncEnv(t)
	state := e.enableSync(port)
	token := e.pair(port, state, "att-device")

	results := e.push(port, token, []any{
		syncEvent("tx-att-1", "transaction.create", "2026-12-28T10:00:00", map[string]any{
			"kind": "expense", "category": "餐饮", "channel": "微信", "amount": 12.5, "note": "带附件的支出", "date": "2026-12-28",
		}),
	}, "att-device")
	if results[0].(map[string]any)["result"] != "accepted" {
		t.Fatalf("transaction.create should be accepted: %v", results)
	}

	payload := []byte("%PDF-1.4 fake receipt\n")
	if code, _ := lanUploadAttachment(port, "", "att-1", "tx-att-1", "发票.pdf", "application/pdf", "", payload); code != 401 {
		t.Fatalf("upload without token => %d, want 401", code)
	}
	code, out := lanUploadAttachment(port, token, "att-1", "tx-att-1", "发票 收据.pdf", "application/pdf", "2026-12-28 10:01:00", payload)
	if code != 200 {
		t.Fatalf("upload attachment => %d: %s", code, out)
	}
	if m := decodeMap(t, out); m["duplicate"] != false || m["ok"] != true {
		t.Fatalf("unexpected upload result: %v", m)
	}
	// 重复上传应幂等返回 duplicate，不重复插入记录。
	code, out = lanUploadAttachment(port, token, "att-1", "tx-att-1", "发票 收据.pdf", "application/pdf", "", payload)
	if code != 200 || decodeMap(t, out)["duplicate"] != true {
		t.Fatalf("duplicate upload => %d: %s", code, out)
	}
	// 大文件重复上传时，服务端必须先排空请求体再响应，避免 Android 固定长度流写入报 Broken pipe。
	largePayload := bytes.Repeat([]byte("a"), 4<<20)
	code, out = lanUploadAttachment(port, token, "att-1", "tx-att-1", "发票 收据.pdf", "application/pdf", "", largePayload)
	if code != 200 || decodeMap(t, out)["duplicate"] != true {
		t.Fatalf("large duplicate upload => %d: %s", code, out)
	}
	// 关联明细不存在时同样排空请求体，让客户端能拿到明确的 409，而不是连接被重置。
	code, out = lanUploadAttachment(port, token, "att-missing", "tx-missing", "无主.pdf", "application/pdf", "", largePayload)
	if code != 409 {
		t.Fatalf("upload for missing transaction => %d: %s", code, out)
	}

	txs := decodeList(t, e.ok(http.MethodGet, "/api/transactions", ""))
	if len(txs) != 1 {
		t.Fatalf("want 1 transaction, got %d", len(txs))
	}
	tx := txs[0].(map[string]any)
	txID := int64(tx["id"].(float64))
	atts := decodeList(t, e.ok(http.MethodGet, fmt.Sprintf("/api/transactions/%d/attachments", txID), ""))
	if len(atts) != 1 {
		t.Fatalf("want 1 attachment, got %d: %v", len(atts), atts)
	}
	att := atts[0].(map[string]any)
	if att["file_name"] != "发票 收据.pdf" || att["mime_type"] != "application/pdf" || int64(att["size"].(float64)) != int64(len(payload)) {
		t.Fatalf("unexpected attachment: %v", att)
	}
	attachmentsDir := e.srv.Svc.Paths.AttachmentsDir()
	if _, err := readFileBytes(filepath.Join(attachmentsDir, att["stored_name"].(string))); err != nil {
		t.Fatalf("attachment file should exist on disk: %v", err)
	}
	// PC 快照需返回附件元数据，供 Android 连接时比对差异、避免重复上传已存在附件。
	code, out = lanCall(port, http.MethodGet, "/sync/snapshot", nil, token)
	if code != 200 {
		t.Fatalf("snapshot => %d: %s", code, out)
	}
	snapAtts, ok := decodeMap(t, out)["attachments"].([]any)
	if !ok || len(snapAtts) != 1 {
		t.Fatalf("snapshot attachments => %v", decodeMap(t, out)["attachments"])
	}
	if got := snapAtts[0].(map[string]any)["attachment_uuid"]; got != "att-1" {
		t.Fatalf("snapshot attachment uuid = %v, want att-1", got)
	}
	// 全量同步时 Android 端通过下载接口回拉 PC 附件二进制。
	if code, _ := lanCall(port, http.MethodGet, "/sync/attachments/download?uuid=att-1", nil, ""); code != 401 {
		t.Fatalf("download without token => %d, want 401", code)
	}
	code, out = lanCall(port, http.MethodGet, "/sync/attachments/download?uuid=att-1", nil, token)
	if code != 200 || !bytes.Equal(out, payload) {
		t.Fatalf("download attachment => %d: %q", code, out)
	}

	results = e.push(port, token, []any{
		syncEvent("att-del-1", "attachment.delete", "2026-12-28T10:02:00", map[string]any{"attachment_uuid": "att-1"}),
	}, "att-device")
	if results[0].(map[string]any)["result"] != "accepted" {
		t.Fatalf("attachment.delete should be accepted: %v", results)
	}
	atts = decodeList(t, e.ok(http.MethodGet, fmt.Sprintf("/api/transactions/%d/attachments", txID), ""))
	if len(atts) != 0 {
		t.Fatalf("attachment should be deleted, got %v", atts)
	}
	if _, err := readFileBytes(filepath.Join(attachmentsDir, att["stored_name"].(string))); err == nil {
		t.Fatalf("attachment file should be removed from disk")
	}
}

func TestBidirectionalRevisionTracksPcLocalChanges(t *testing.T) {
	e, port := newSyncEnv(t)
	state := e.enableSync(port)
	token := e.pair(port, state, "android-rev")
	readRev := func() int64 {
		code, out := lanCall(port, http.MethodGet, "/sync/snapshot", nil, token)
		if code != 200 {
			t.Fatalf("snapshot => %d: %s", code, out)
		}
		return int64(decodeMap(t, out)["revision"].(float64))
	}
	r1 := readRev()
	// PC 本机登记资产应触发数据版本递增，Android 心跳据此回拉最新快照。
	e.ok(http.MethodPost, "/api/assets", `{"name":"现金","kind":"现金","balance":100,"note":""}`)
	r2 := readRev()
	if r2 <= r1 {
		t.Fatalf("asset create should bump revision: %d -> %d", r1, r2)
	}
	e.ok(http.MethodPost, "/api/transactions",
		`{"kind":"expense","category":"餐饮","channel":"现金","amount":10,"note":"PC本机记账","date":"2026-12-28"}`)
	r3 := readRev()
	if r3 <= r2 {
		t.Fatalf("transaction create should bump revision: %d -> %d", r2, r3)
	}
	// PC 本机新建明细必须写入 sync_uuid，Android 全量同步后可据此稳定定位并回传修改。
	code, out := lanCall(port, http.MethodGet, "/sync/snapshot", nil, token)
	if code != 200 {
		t.Fatalf("snapshot => %d: %s", code, out)
	}
	txs := decodeMap(t, out)["transactions"].([]any)
	if len(txs) != 1 {
		t.Fatalf("want 1 transaction in snapshot, got %v", txs)
	}
	if su, _ := txs[0].(map[string]any)["sync_uuid"].(string); su == "" {
		t.Fatalf("PC local transaction should have sync_uuid: %v", txs[0])
	}
	if txs[0].(map[string]any)["note"] != "PC本机记账" {
		t.Fatalf("unexpected snapshot tx: %v", txs[0])
	}
}

func TestSyncToggleExposesPairingCode(t *testing.T) {
	e, port := newSyncEnv(t)
	state := e.enableSync(port)
	if state["enabled"] != true {
		t.Fatalf("enabled should be true: %v", state)
	}
	if s, _ := state["lan_ip"].(string); s == "" {
		t.Fatalf("lan_ip missing: %v", state)
	}
	if int(state["port"].(float64)) != port {
		t.Fatalf("port = %v, want %d", state["port"], port)
	}
	code, _ := state["pairing_code"].(string)
	if len(code) != 6 {
		t.Fatalf("pairing_code should be 6 digits: %v", state["pairing_code"])
	}
}

func TestHandshakeWrongCodeForbidden(t *testing.T) {
	e, port := newSyncEnv(t)
	e.enableSync(port)
	body, _ := json.Marshal(map[string]any{"device_id": "x", "device_name": "", "pairing_code": "000000"})
	if code, out := lanCall(port, http.MethodPost, "/sync/handshake", body, ""); code != 403 {
		t.Fatalf("want 403, got %d: %s", code, out)
	}
}

func TestPushUnauthorizedWithoutToken(t *testing.T) {
	e, port := newSyncEnv(t)
	e.enableSync(port)
	body, _ := json.Marshal(map[string]any{"device_id": "x", "events": []any{}})
	if code, out := lanCall(port, http.MethodPost, "/sync/push", body, ""); code != 401 {
		t.Fatalf("want 401, got %d: %s", code, out)
	}
}

func TestTransactionCreateAndIdempotent(t *testing.T) {
	e, port := newSyncEnv(t)
	state := e.enableSync(port)
	token := e.pair(port, state, "android-test")
	ev := syncEvent("u-create-1", "transaction.create", "2026-12-01T10:00:00",
		map[string]any{"kind": "expense", "category": "餐饮", "channel": "支付宝", "amount": 50, "note": "午饭", "date": "2099-12-01"})
	results := e.push(port, token, []any{ev}, "android-test")
	if results[0].(map[string]any)["result"] != "accepted" {
		t.Fatalf("want accepted: %v", results)
	}
	txs := decodeList(t, e.ok(http.MethodGet, "/api/transactions", ""))
	found := false
	for _, it := range txs {
		m := it.(map[string]any)
		if m["channel"] == "支付宝" && m["amount"] == 50.0 {
			found = true
		}
	}
	if !found {
		t.Fatalf("transaction not created: %v", txs)
	}
	if got := e.assetBalance("支付宝"); got != -50.0 {
		t.Fatalf("want -50, got %v", got)
	}
	results2 := e.push(port, token, []any{ev}, "android-test")
	if results2[0].(map[string]any)["result"] != "duplicate" {
		t.Fatalf("want duplicate: %v", results2)
	}
	if len(decodeList(t, e.ok(http.MethodGet, "/api/transactions", ""))) != 1 {
		t.Fatalf("duplicate should not create second transaction")
	}
	if got := e.assetBalance("支付宝"); got != -50.0 {
		t.Fatalf("balance should stay -50, got %v", got)
	}
}

func TestTransactionUpdateMoneyChangeReversesBalance(t *testing.T) {
	e, port := newSyncEnv(t)
	state := e.enableSync(port)
	token := e.pair(port, state, "android-test")
	e.push(port, token, []any{syncEvent("u-up-1", "transaction.create", "2026-12-01T10:00:00",
		map[string]any{"kind": "expense", "category": "餐饮", "channel": "现金", "amount": 100, "note": "", "date": "2099-12-01"})}, "android-test")
	if got := e.assetBalance("现金"); got != -100.0 {
		t.Fatalf("want -100, got %v", got)
	}
	e.push(port, token, []any{syncEvent("u-up-1", "transaction.update", "2026-12-01T10:01:00",
		map[string]any{"kind": "expense", "category": "餐饮", "channel": "现金", "amount": 30, "note": "", "date": "2099-12-01"})}, "android-test")
	if got := e.assetBalance("现金"); got != -30.0 {
		t.Fatalf("want -30, got %v", got)
	}
}

func TestTransactionDeleteReversesBalance(t *testing.T) {
	e, port := newSyncEnv(t)
	state := e.enableSync(port)
	token := e.pair(port, state, "android-test")
	e.push(port, token, []any{syncEvent("u-del-1", "transaction.create", "2026-12-01T10:00:00",
		map[string]any{"kind": "income", "category": "工资", "channel": "银行卡", "amount": 5000, "note": "", "date": "2099-12-01"})}, "android-test")
	if got := e.assetBalance("银行卡"); got != 5000.0 {
		t.Fatalf("want 5000, got %v", got)
	}
	e.push(port, token, []any{syncEvent("u-del-1", "transaction.delete", "2026-12-01T10:02:00",
		map[string]any{"kind": "income", "category": "工资", "channel": "银行卡", "amount": 5000, "note": "", "date": "2099-12-01"})}, "android-test")
	if got := e.assetBalance("银行卡"); got != 0.0 {
		t.Fatalf("want 0, got %v", got)
	}
	if len(decodeList(t, e.ok(http.MethodGet, "/api/transactions", ""))) != 0 {
		t.Fatalf("transaction should be deleted")
	}
}

func TestAssetBalanceFixSetsAbsoluteValue(t *testing.T) {
	e, port := newSyncEnv(t)
	state := e.enableSync(port)
	token := e.pair(port, state, "android-test")
	ev := syncEvent("u-fix-1", "asset.balance_fix", "2026-12-01T10:00:00", map[string]any{"name": "微信", "balance": 888.8})
	e.push(port, token, []any{ev}, "android-test")
	if got := e.assetBalance("微信"); got != 888.8 {
		t.Fatalf("want 888.8, got %v", got)
	}
	r2 := e.push(port, token, []any{ev}, "android-test")
	if r2[0].(map[string]any)["result"] != "duplicate" {
		t.Fatalf("want duplicate: %v", r2)
	}
}

func TestAssetTransferFlowsBothSides(t *testing.T) {
	e, port := newSyncEnv(t)
	state := e.enableSync(port)
	token := e.pair(port, state, "android-test")
	e.push(port, token, []any{
		syncEvent("u-t-a", "asset.balance_fix", "2026-12-01T09:00:00", map[string]any{"name": "支付宝", "balance": 1000}),
		syncEvent("u-t-b", "asset.balance_fix", "2026-12-01T09:00:00", map[string]any{"name": "银行卡", "balance": 0}),
	}, "android-test")
	e.push(port, token, []any{syncEvent("u-tr-1", "asset.transfer", "2026-12-01T10:00:00",
		map[string]any{"source": "支付宝", "target": "银行卡", "amount": 300, "fee": 0, "fee_category": "其他", "date": "2026-12-01", "note": ""})}, "android-test")
	if got := e.assetBalance("支付宝"); got != 700.0 {
		t.Fatalf("want 700, got %v", got)
	}
	if got := e.assetBalance("银行卡"); got != 300.0 {
		t.Fatalf("want 300, got %v", got)
	}
}

func TestSyncStatusReportsCounts(t *testing.T) {
	e, port := newSyncEnv(t)
	state := e.enableSync(port)
	token := e.pair(port, state, "android-test")
	e.push(port, token, []any{syncEvent("u-st-1", "transaction.create", "2026-12-01T10:00:00",
		map[string]any{"kind": "expense", "category": "餐饮", "channel": "现金", "amount": 10, "note": "", "date": "2026-12-01"})}, "android-test")
	code, out := lanCall(port, http.MethodGet, "/sync/status", nil, token)
	if code != 200 {
		t.Fatalf("status => %d: %s", code, out)
	}
	data := decodeMap(t, out)
	if data["ok"] != true || data["accepted_events"].(float64) < 1 {
		t.Fatalf("unexpected status: %v", data)
	}
}

func TestSnapshotReturnsFullLedgerAndRequiresToken(t *testing.T) {
	e, port := newSyncEnv(t)
	state := e.enableSync(port)
	token := e.pair(port, state, "android-test")
	e.push(port, token, []any{
		syncEvent("u-snap-1", "asset.balance_fix", "2026-12-01T09:00:00", map[string]any{"name": "现金", "balance": 1000}),
		syncEvent("u-snap-2", "transaction.create", "2026-12-01T10:00:00",
			map[string]any{"kind": "expense", "category": "餐饮", "channel": "现金", "amount": 66.6, "note": "午饭", "date": "2099-12-01"}),
	}, "android-test")
	if code, _ := lanCall(port, http.MethodGet, "/sync/snapshot", nil, ""); code != 401 {
		t.Fatalf("snapshot without token => %d, want 401", code)
	}
	code, out := lanCall(port, http.MethodGet, "/sync/snapshot", nil, token)
	if code != 200 {
		t.Fatalf("snapshot => %d: %s", code, out)
	}
	data := decodeMap(t, out)
	if data["ok"] != true {
		t.Fatalf("unexpected snapshot: %v", data)
	}
	txs := data["transactions"].([]any)
	if len(txs) != 1 {
		t.Fatalf("want 1 transaction, got %v", txs)
	}
	tx := txs[0].(map[string]any)
	if tx["sync_uuid"] != "u-snap-2" || tx["note"] != "午饭" {
		t.Fatalf("unexpected tx: %v", tx)
	}
	assets := data["assets"].([]any)
	cashOK := false
	for _, it := range assets {
		a := it.(map[string]any)
		if a["name"] == "现金" && a["balance"].(float64) == 933.4 {
			cashOK = true
		}
	}
	if !cashOK {
		t.Fatalf("snapshot 现金 balance should be 933.4: %v", assets)
	}
	if _, hasLedgers := data["asset_ledgers"]; hasLedgers {
		t.Fatalf("snapshot should not sync derived asset_ledgers: %v", data["asset_ledgers"])
	}
	openingOK := false
	for _, it := range assets {
		a := it.(map[string]any)
		if a["name"] == "现金" {
			if ob, ok := a["opening_balance"].(float64); ok && ob == 1000 {
				openingOK = true
			}
		}
	}
	if !openingOK {
		t.Fatalf("snapshot asset should carry opening_balance for recalculation: %v", assets)
	}
	if !containsAny(data["expense_categories"], "餐饮") {
		t.Fatalf("snapshot missing expense_categories: %v", data["expense_categories"])
	}
}

func TestRevokeDeviceBlocksSnapshot(t *testing.T) {
	e, port := newSyncEnv(t)
	state := e.enableSync(port)
	token := e.pair(port, state, "android-test")
	st := decodeMap(t, e.ok(http.MethodGet, "/api/sync/state", ""))
	devID := int64(st["devices"].([]any)[0].(map[string]any)["id"].(float64))
	e.ok(http.MethodDelete, fmt.Sprintf("/api/sync/devices/%d", devID), "")
	if code, _ := lanCall(port, http.MethodGet, "/sync/snapshot", nil, token); code != 401 {
		t.Fatalf("snapshot after revoke => %d, want 401", code)
	}
}

func TestRevokeDeviceBlocksPush(t *testing.T) {
	e, port := newSyncEnv(t)
	state := e.enableSync(port)
	token := e.pair(port, state, "android-test")
	st := decodeMap(t, e.ok(http.MethodGet, "/api/sync/state", ""))
	devID := int64(st["devices"].([]any)[0].(map[string]any)["id"].(float64))
	e.ok(http.MethodDelete, fmt.Sprintf("/api/sync/devices/%d", devID), "")
	body, _ := json.Marshal(map[string]any{"device_id": "android-test", "events": []any{}})
	if code, _ := lanCall(port, http.MethodPost, "/sync/push", body, token); code != 401 {
		t.Fatalf("push after revoke => %d, want 401", code)
	}
}

func TestLegacySyncLogUniqueConstraintIsMigrated(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "legacy.db")
	db, err := database.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE sync_log (
		id INTEGER NOT NULL PRIMARY KEY,
		event_uuid VARCHAR(36) NOT NULL UNIQUE,
		event_type VARCHAR(40) NOT NULL,
		device_id VARCHAR(64) NOT NULL,
		processed_at DATETIME,
		result VARCHAR(20) NOT NULL,
		note VARCHAR(300),
		UNIQUE (event_uuid)
	)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO sync_log (id, event_uuid, event_type, device_id, result)
		VALUES (1, 'uuid-1', 'transaction.create', 'd', 'accepted')`); err != nil {
		t.Fatal(err)
	}
	if err := database.MigrateSyncLogUnique(db); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	var sqlText string
	if err := db.QueryRow(`SELECT sql FROM sqlite_master WHERE type='table' AND name='sync_log'`).Scan(&sqlText); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(strings.ToUpper(sqlText), "UNIQUE") {
		t.Fatalf("UNIQUE constraint still present: %s", sqlText)
	}
	rows, err := db.Query(`SELECT id, event_uuid FROM sync_log`)
	if err != nil {
		t.Fatal(err)
	}
	var gotID int
	var gotUUID string
	count := 0
	for rows.Next() {
		if err := rows.Scan(&gotID, &gotUUID); err != nil {
			t.Fatal(err)
		}
		count++
	}
	rows.Close()
	if count != 1 || gotID != 1 || gotUUID != "uuid-1" {
		t.Fatalf("history rows not preserved: count=%d id=%d uuid=%s", count, gotID, gotUUID)
	}
	if _, err := db.Exec(`INSERT INTO sync_log (id, event_uuid, event_type, device_id, result)
		VALUES (2, 'uuid-1', 'transaction.update', 'd', 'accepted')`); err != nil {
		t.Fatalf("re-insert same uuid should succeed: %v", err)
	}
}
func TestSyncHandshakeRefreshesCodeAndDefaultValidity(t *testing.T) {
	e, port := newSyncEnv(t)
	state := e.enableSync(port)
	if state["default_validity_days"] != 7.0 {
		t.Fatalf("default validity should be 7: %v", state["default_validity_days"])
	}
	oldCode := state["pairing_code"].(string)
	token := e.pair(port, state, "dev-rotate")
	st := decodeMap(t, e.ok(http.MethodGet, "/api/sync/state", ""))
	newCode := st["pairing_code"].(string)
	if newCode == oldCode {
		t.Fatalf("pairing code should refresh after handshake")
	}
	if len(st["devices"].([]any)) != 1 {
		t.Fatalf("device should be listed: %v", st["devices"])
	}
	d := st["devices"].([]any)[0].(map[string]any)
	if d["expires_at"] == "" || d["expired"] == true {
		t.Fatalf("device should have future expiry: %v", d)
	}
	body, _ := json.Marshal(map[string]any{"device_id": "dev-rotate2", "device_name": "第二台", "pairing_code": oldCode})
	if code, _ := lanCall(port, http.MethodPost, "/sync/handshake", body, ""); code != 403 {
		t.Fatalf("old pairing code should be invalid after refresh, got %d", code)
	}
	// 新码可重新配对，且旧设备令牌在有效期内仍可用
	body2, _ := json.Marshal(map[string]any{"device_id": "dev-rotate2", "device_name": "第二台", "pairing_code": newCode})
	if code, out := lanCall(port, http.MethodPost, "/sync/handshake", body2, ""); code != 200 {
		t.Fatalf("new pairing code handshake => %d: %s", code, out)
	}
	if code, _ := lanCall(port, http.MethodGet, "/sync/status", nil, token); code != 200 {
		t.Fatalf("token should stay valid within expiry, got %d", code)
	}
}

func TestSyncValidityAdjustAndExpire(t *testing.T) {
	e, port := newSyncEnv(t)
	state := e.enableSync(port)
	token := e.pair(port, state, "dev-valid")
	st := decodeMap(t, e.ok(http.MethodGet, "/api/sync/state", ""))
	devID := int64(st["devices"].([]any)[0].(map[string]any)["id"].(float64))

	// 修改新设备默认有效期
	st2 := decodeMap(t, e.ok(http.MethodPut, "/api/sync/default-validity", `{"days":15}`))
	if st2["default_validity_days"] != 15.0 {
		t.Fatalf("default validity should update to 15: %v", st2["default_validity_days"])
	}

	// 调整设备有效期
	st3 := decodeMap(t, e.ok(http.MethodPut, fmt.Sprintf("/api/sync/devices/%d/validity", devID), `{"days":30}`))
	d3 := st3["devices"].([]any)[0].(map[string]any)
	if d3["expires_at"] == "" || d3["expired"] == true {
		t.Fatalf("device expiry should be extended: %v", d3)
	}

	// 模拟过期：把 expires_at 改为过去时间后令牌应被拒绝
	if _, err := e.srv.Svc.DB.Exec(`UPDATE sync_devices SET expires_at = '2020-01-01 00:00:00.000000' WHERE id = ?`, devID); err != nil {
		t.Fatal(err)
	}
	if code, _ := lanCall(port, http.MethodGet, "/sync/status", nil, token); code != 401 {
		t.Fatalf("expired token should be rejected with 401, got %d", code)
	}
	st4 := decodeMap(t, e.ok(http.MethodGet, "/api/sync/state", ""))
	if st4["devices"].([]any)[0].(map[string]any)["expired"] != true {
		t.Fatalf("state should report expired device: %v", st4["devices"])
	}
	// 过期设备仍可通过调整有效期恢复连接
	st5 := decodeMap(t, e.ok(http.MethodPut, fmt.Sprintf("/api/sync/devices/%d/validity", devID), `{"days":7}`))
	if st5["devices"].([]any)[0].(map[string]any)["expired"] == true {
		t.Fatalf("device should be active after extending validity")
	}
	if code, _ := lanCall(port, http.MethodGet, "/sync/status", nil, token); code != 200 {
		t.Fatalf("token should work again after extending validity, got %d", code)
	}
}

func TestSyncDeviceGroupedOnlineAndRenew(t *testing.T) {
	e, port := newSyncEnv(t)
	e.enableSync(port)
	// 同一台手机因重装等产生两个 device_id、名称相同：后台记录两条连接日志，前台只显示一条
	for _, devID := range []string{"dev-a", "dev-b"} {
		st := decodeMap(t, e.ok(http.MethodGet, "/api/sync/state", ""))
		body, _ := json.Marshal(map[string]any{"device_id": devID, "device_name": "同型号手机", "pairing_code": st["pairing_code"]})
		if code, out := lanCall(port, http.MethodPost, "/sync/handshake", body, ""); code != 200 {
			t.Fatalf("handshake %s => %d: %s", devID, code, out)
		}
	}
	var logs int
	if err := e.srv.Svc.DB.QueryRow(`SELECT COUNT(*) FROM sync_connection_logs WHERE name = '同型号手机'`).Scan(&logs); err != nil || logs != 2 {
		t.Fatalf("connection logs should be 2, got %d err=%v", logs, err)
	}
	st := decodeMap(t, e.ok(http.MethodGet, "/api/sync/state", ""))
	devs := st["devices"].([]any)
	if len(devs) != 1 {
		t.Fatalf("same device should be grouped to one row, got %d: %v", len(devs), devs)
	}
	d := devs[0].(map[string]any)
	if d["online"] != true {
		t.Fatalf("freshly connected device should be online: %v", d)
	}
	oldExp := d["expires_at"].(string)
	devID := int64(d["id"].(float64))

	// 续期：在原有效期基础上追加 5 天
	st2 := decodeMap(t, e.ok(http.MethodPut, fmt.Sprintf("/api/sync/devices/%d/validity", devID), `{"days":5}`))
	newExp := st2["devices"].([]any)[0].(map[string]any)["expires_at"].(string)
	oldT, err1 := time.Parse("2006-01-02T15:04:05", oldExp[:19])
	newT, err2 := time.Parse("2006-01-02T15:04:05", newExp[:19])
	if err1 != nil || err2 != nil {
		t.Fatalf("parse expiry failed: %q %q", oldExp, newExp)
	}
	diff := newT.Sub(oldT)
	if diff < 5*24*time.Hour-2*time.Second || diff > 5*24*time.Hour+2*time.Second {
		t.Fatalf("renew should append 5 days to old expiry, old=%s new=%s diff=%v", oldExp, newExp, diff)
	}

	// 离线设备不允许断开
	if _, err := e.srv.Svc.DB.Exec(`UPDATE sync_devices SET last_seen = '2020-01-01 00:00:00.000000' WHERE name = '同型号手机'`); err != nil {
		t.Fatal(err)
	}
	st3 := decodeMap(t, e.ok(http.MethodGet, "/api/sync/state", ""))
	d3 := st3["devices"].([]any)[0].(map[string]any)
	if d3["online"] != false {
		t.Fatalf("stale device should be offline: %v", d3)
	}
	if code, _ := e.call(http.MethodDelete, fmt.Sprintf("/api/sync/devices/%d", devID), ""); code != 409 {
		t.Fatalf("offline device revoke should be rejected with 409, got %d", code)
	}

	// 重新上线后允许断开，并且同设备的所有记录一起吊销
	if _, err := e.srv.Svc.DB.Exec(`UPDATE sync_devices SET last_seen = ? WHERE name = '同型号手机'`, models.NowDB()); err != nil {
		t.Fatal(err)
	}
	e.ok(http.MethodDelete, fmt.Sprintf("/api/sync/devices/%d", devID), "")
	st4 := decodeMap(t, e.ok(http.MethodGet, "/api/sync/state", ""))
	if len(st4["devices"].([]any)) != 0 {
		t.Fatalf("all rows of the device should be revoked: %v", st4["devices"])
	}
}

func TestSyncPresenceOnlineOfflinePing(t *testing.T) {
	e, port := newSyncEnv(t)
	state := e.enableSync(port)
	token := e.pair(port, state, "presence-dev")

	// 刚配对：在线
	st := decodeMap(t, e.ok(http.MethodGet, "/api/sync/state", ""))
	d := st["devices"].([]any)[0].(map[string]any)
	if d["online"] != true {
		t.Fatalf("paired device should be online: %v", d)
	}
	devID := int64(d["id"].(float64))

	// APP 主动上报下线：立即变为离线，且不允许断开连接
	body, _ := json.Marshal(map[string]any{"online": false, "status": "offline"})
	code, out := lanCall(port, http.MethodPost, "/sync/status", body, token)
	if code != 200 {
		t.Fatalf("offline ping => %d: %s", code, out)
	}
	if decodeMap(t, out)["online"] != false {
		t.Fatalf("status ping should report online=false: %s", out)
	}
	st = decodeMap(t, e.ok(http.MethodGet, "/api/sync/state", ""))
	d = st["devices"].([]any)[0].(map[string]any)
	if d["online"] != false {
		t.Fatalf("device should be offline after offline ping: %v", d)
	}
	if code, _ := e.call(http.MethodDelete, fmt.Sprintf("/api/sync/devices/%d", devID), ""); code != 409 {
		t.Fatalf("offline device revoke should be rejected with 409, got %d", code)
	}

	// APP 再次打开上报上线：立即恢复在线，允许断开连接
	body, _ = json.Marshal(map[string]any{"online": true, "status": "online"})
	code, out = lanCall(port, http.MethodPost, "/sync/status", body, token)
	if code != 200 {
		t.Fatalf("online ping => %d: %s", code, out)
	}
	if decodeMap(t, out)["online"] != true {
		t.Fatalf("status ping should report online=true: %s", out)
	}
	st = decodeMap(t, e.ok(http.MethodGet, "/api/sync/state", ""))
	d = st["devices"].([]any)[0].(map[string]any)
	if d["online"] != true {
		t.Fatalf("device should be online after online ping: %v", d)
	}
	e.ok(http.MethodDelete, fmt.Sprintf("/api/sync/devices/%d", devID), "")
}

func TestSyncInitFromAndroidReplacesPcData(t *testing.T) {
	e, port := newSyncEnv(t)
	state := e.enableSync(port)
	token := e.pair(port, state, "init-android-dev")

	// PC 端原有数据
	e.ok(http.MethodPost, "/api/assets", `{"name":"PC旧账户","kind":"电子钱包","balance":100,"note":""}`)
	e.ok(http.MethodPost, "/api/transactions", `{"kind":"expense","category":"餐饮","channel":"PC旧账户","amount":20,"note":"旧数据","date":"2026-12-01"}`)
	st := decodeMap(t, e.ok(http.MethodGet, "/api/sync/state", ""))
	devID := int64(st["devices"].([]any)[0].(map[string]any)["id"].(float64))

	// 异步触发 PC「从Android端初始化」，等待 Android 心跳拿到命令
	type initResp struct {
		code int
		body []byte
	}
	done := make(chan initResp, 1)
	go func() {
		code, body := e.srv.Call(http.MethodPost, fmt.Sprintf("/api/sync/devices/%d/init-from-android", devID), "")
		done <- initResp{code, body}
	}()

	var cmdID string
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && cmdID == "" {
		code, out := lanCall(port, http.MethodGet, "/sync/status", nil, token)
		if code == 200 {
			m := decodeMap(t, out)
			if m["command"] == "export_snapshot" {
				cmdID, _ = m["command_id"].(string)
			}
		}
		if cmdID == "" {
			time.Sleep(30 * time.Millisecond)
		}
	}
	if cmdID == "" {
		t.Fatal("android status should receive export_snapshot command")
	}

	// Android 端上传完整快照
	snap := map[string]any{
		"request_id": cmdID,
		"assets": []any{
			map[string]any{"name": "Android钱包", "kind": "电子钱包", "balance": 880.0, "note": "来自手机", "sync_uuid": "a-1"},
		},
		"asset_ledgers": []any{
			map[string]any{"asset_name": "Android钱包", "change_amount": 880.0, "balance_before": 0.0, "balance_after": 880.0, "reason": "登记资产初始余额", "ref_type": "init", "ref_id": nil},
		},
		"transactions": []any{
			map[string]any{"kind": "income", "category": "工资", "channel": "Android钱包", "amount": 880.0, "note": "手机端记录", "date": "2026-12-02", "sync_uuid": "a-txn-1"},
		},
		"expense_categories": []string{"手机餐饮", "手机交通"},
		"income_categories":  []string{"手机工资"},
		"attachments": []any{
			map[string]any{"attachment_uuid": "snap-att-1", "transaction_sync_uuid": "a-txn-1", "file_name": "手机收据.jpg", "mime_type": "image/jpeg", "size": 4},
		},
	}
	body, _ := json.Marshal(snap)
	code, out := lanCall(port, http.MethodPost, "/sync/upload-snapshot", body, token)
	if code != 200 {
		t.Fatalf("upload snapshot => %d: %s", code, out)
	}

	// 等待 PC 端初始化接口返回
	select {
	case r := <-done:
		if r.code != 200 {
			t.Fatalf("init from android => %d: %s", r.code, r.body)
		}
		m := decodeMap(t, r.body)
		if m["transactions"] != 1.0 || m["assets"] != 1.0 {
			t.Fatalf("unexpected init counts: %v", m)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("init from android endpoint did not return")
	}

	// PC 旧数据已被清空，新数据为 Android 快照
	txs := decodeList(t, e.ok(http.MethodGet, "/api/transactions", ""))
	if len(txs) != 1 {
		t.Fatalf("want 1 transaction from android, got %d: %v", len(txs), txs)
	}
	tx := txs[0].(map[string]any)
	if tx["channel"] != "Android钱包" || tx["amount"] != 880.0 || tx["note"] != "手机端记录" {
		t.Fatalf("unexpected transaction: %v", tx)
	}
	assets := decodeList(t, e.ok(http.MethodGet, "/api/assets", ""))
	if len(assets) != 1 || assets[0].(map[string]any)["name"] != "Android钱包" {
		t.Fatalf("PC old assets should be replaced: %v", assets)
	}
	cfg := decodeMap(t, e.ok(http.MethodGet, "/api/config", ""))
	if !containsAny(cfg["expense_categories"], "手机餐饮") || containsAny(cfg["expense_categories"], "餐饮") {
		t.Fatalf("expense categories should come from android: %v", cfg["expense_categories"])
	}
	// 命令已被消费，不会重复下发
	code, out = lanCall(port, http.MethodGet, "/sync/status", nil, token)
	if code != 200 {
		t.Fatalf("status after init => %d: %s", code, out)
	}
	if _, has := decodeMap(t, out)["command"]; has {
		t.Fatalf("export_snapshot command should be cleared: %s", out)
	}

	// Android 快照上传后，客户端会按快照中的附件元数据上传附件二进制。
	code, out = lanUploadAttachment(port, token, "snap-att-1", "a-txn-1", "手机收据.jpg", "image/jpeg", "", []byte("jpeg"))
	if code != 200 {
		t.Fatalf("upload snapshot attachment => %d: %s", code, out)
	}
	txs = decodeList(t, e.ok(http.MethodGet, "/api/transactions", ""))
	txAtts := txs[0].(map[string]any)["attachments"].([]any)
	if len(txAtts) != 1 || txAtts[0].(map[string]any)["file_name"] != "手机收据.jpg" {
		t.Fatalf("snapshot attachment should be linked to transaction: %v", txAtts)
	}
}

func recordsSyncCall(t *testing.T, port int, token string, records []any, resolutions []any) map[string]any {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"device_id": "rec-device", "records": records, "resolutions": resolutions})
	code, out := lanCall(port, http.MethodPost, "/sync/records", body, token)
	if code != 200 {
		t.Fatalf("records sync => %d: %s", code, out)
	}
	return decodeMap(t, out)
}

func toAndroidAsRecords(out map[string]any, pending bool) []any {
	arr, _ := out["to_android"].([]any)
	recs := make([]any, 0, len(arr))
	for _, it := range arr {
		m := it.(map[string]any)
		recs = append(recs, map[string]any{
			"entity_type": m["entity_type"], "entity_uuid": m["entity_uuid"], "action": m["action"],
			"op_uuid": m["op_uuid"], "payload": m["payload"], "pending": pending,
		})
	}
	return recs
}

func mergeAndroidRecords(existing []any, updates []any) []any {
	idx := map[string]int{}
	for i, it := range existing {
		m := it.(map[string]any)
		idx[m["entity_type"].(string)+"\x00"+m["entity_uuid"].(string)] = i
	}
	for _, it := range updates {
		m := it.(map[string]any)
		k := m["entity_type"].(string) + "\x00" + m["entity_uuid"].(string)
		if i, ok := idx[k]; ok {
			existing[i] = m
		} else {
			idx[k] = len(existing)
			existing = append(existing, m)
		}
	}
	return existing
}

func TestSyncRecordsBidirectionalAndConflict(t *testing.T) {
	e, port := newSyncEnv(t)
	state := e.enableSync(port)
	token := e.pair(port, state, "rec-device")

	asset, err := e.srv.Svc.CreateAsset(models.AssetIn{Name: "微信", Kind: "电子钱包", Balance: 100})
	if err != nil {
		t.Fatal(err)
	}
	tx1, err := e.srv.Svc.CreateTransaction(models.TransactionIn{
		Kind: "expense", Category: "餐饮", Channel: "微信", Amount: 10, Note: "午饭", Date: "2099-12-28",
	})
	if err != nil {
		t.Fatal(err)
	}
	var assetUUID, tx1UUID string
	_ = e.srv.Svc.DB.QueryRow(`SELECT sync_uuid FROM assets WHERE id=?`, asset.ID).Scan(&assetUUID)
	_ = e.srv.Svc.DB.QueryRow(`SELECT sync_uuid FROM transactions WHERE id=?`, tx1.ID).Scan(&tx1UUID)
	if assetUUID == "" || tx1UUID == "" {
		t.Fatalf("local records should have sync_uuid")
	}

	// 1) 空 Android 首次同步：PC 下发资产与明细；第二轮 Android 回报后 PC 清 pending。
	out1 := recordsSyncCall(t, port, token, []any{}, nil)
	if len(out1["to_android"].([]any)) != 2 {
		t.Fatalf("expected 2 records to Android, got %v", out1["to_android"])
	}
	androidRecs := toAndroidAsRecords(out1, false)
	out2 := recordsSyncCall(t, port, token, androidRecs, nil)
	if len(out2["to_android"].([]any)) != 0 {
		t.Fatalf("second sync should not resend PC records: %v", out2["to_android"])
	}
	// 2) 两端改不同记录：自动双向合并，无冲突。
	if _, err := e.srv.Svc.CreateAsset(models.AssetIn{Name: "支付宝", Kind: "电子钱包", Balance: 50}); err != nil {
		t.Fatal(err)
	}
	androidNew := []any{
		map[string]any{"entity_type": "asset", "entity_uuid": "and-asset-cash", "action": "upsert", "op_uuid": "and-op-cash", "pending": true,
			"payload": map[string]any{"sync_uuid": "and-asset-cash", "name": "现金", "kind": "现金", "balance": 20, "opening_balance": 20, "manual_delta": 0, "balance_set_at": "2026-12-28 10:00:00", "note": "", "created_at": "2026-12-28 10:00:00"}},
		map[string]any{"entity_type": "transaction", "entity_uuid": "and-tx-1", "action": "upsert", "op_uuid": "and-op-tx1", "pending": true,
			"payload": map[string]any{"sync_uuid": "and-tx-1", "kind": "income", "category": "工资", "channel": "现金", "amount": 8, "note": "红包", "date": "2099-12-28", "created_at": "2026-12-28 10:01:00", "attachments": []any{}}},
	}
	androidRecs = mergeAndroidRecords(androidRecs, androidNew)
	out3 := recordsSyncCall(t, port, token, androidRecs, nil)
	if len(out3["conflicts"].([]any)) != 0 {
		t.Fatalf("non-overlapping changes should not conflict: %v", out3["conflicts"])
	}
	if len(out3["to_android"].([]any)) != 1 {
		t.Fatalf("PC new asset should be sent to Android, got %v", out3["to_android"])
	}
	androidRecs = mergeAndroidRecords(androidRecs, toAndroidAsRecords(out3, false))
	// 模拟 Android 应用 PC 下发的资产记录后清除自己的 pending
	for _, it := range androidRecs {
		m := it.(map[string]any)
		if m["entity_uuid"] == "and-asset-cash" || m["entity_uuid"] == "and-tx-1" {
			m["pending"] = false
		}
	}
	out4 := recordsSyncCall(t, port, token, androidRecs, nil)
	if len(out4["to_android"].([]any)) != 0 || len(out4["conflicts"].([]any)) != 0 {
		t.Fatalf("after merge should converge: to=%v conflicts=%v", out4["to_android"], out4["conflicts"])
	}
	var wechat, cash, alipay float64
	_ = e.srv.Svc.DB.QueryRow(`SELECT balance FROM assets WHERE name='微信'`).Scan(&wechat)
	_ = e.srv.Svc.DB.QueryRow(`SELECT balance FROM assets WHERE name='现金'`).Scan(&cash)
	_ = e.srv.Svc.DB.QueryRow(`SELECT balance FROM assets WHERE name='支付宝'`).Scan(&alipay)
	if wechat != 90 || cash != 28 || alipay != 50 {
		t.Fatalf("balances after merge should be 90/28/50, got %v/%v/%v", wechat, cash, alipay)
	}
	// 3) 同一笔明细两端同时修改 -> 冲突挂起，不自动覆盖。
	pcTx, err := e.srv.Svc.CreateTransaction(models.TransactionIn{
		Kind: "expense", Category: "交通", Channel: "支付宝", Amount: 20, Note: "地铁", Date: "2099-12-28",
	})
	if err != nil {
		t.Fatal(err)
	}
	// 先同步基线给 Android
	var pcTxUUID string
	_ = e.srv.Svc.DB.QueryRow(`SELECT sync_uuid FROM transactions WHERE id=?`, pcTx.ID).Scan(&pcTxUUID)
	outBase := recordsSyncCall(t, port, token, androidRecs, nil)
	androidRecs = mergeAndroidRecords(androidRecs, toAndroidAsRecords(outBase, false))
	recordsSyncCall(t, port, token, androidRecs, nil)
	// PC 改金额
	if _, err := e.srv.Svc.UpdateTransaction(pcTx.ID, models.TransactionIn{
		Kind: "expense", Category: "交通", Channel: "支付宝", Amount: 25, Note: "地铁涨价", Date: "2099-12-28",
	}); err != nil {
		t.Fatal(err)
	}
	// Android 同时改同一笔
	androidRecs = mergeAndroidRecords(androidRecs, []any{
		map[string]any{"entity_type": "transaction", "entity_uuid": pcTxUUID, "action": "upsert", "op_uuid": "android-conflict-op", "pending": true,
			"payload": map[string]any{"sync_uuid": pcTxUUID, "kind": "expense", "category": "交通", "channel": "支付宝", "amount": 30.0, "note": "安卓改", "date": "2099-12-28", "created_at": pcTx.CreatedAt, "attachments": []any{}}},
	})
	outC := recordsSyncCall(t, port, token, androidRecs, nil)
	conflicts := outC["conflicts"].([]any)
	if len(conflicts) != 1 {
		t.Fatalf("expected 1 conflict, got %v", conflicts)
	}
	var pcAmount float64
	_ = e.srv.Svc.DB.QueryRow(`SELECT amount FROM transactions WHERE sync_uuid=?`, pcTxUUID).Scan(&pcAmount)
	if pcAmount != 25 {
		t.Fatalf("conflict should not auto-overwrite PC, got %v", pcAmount)
	}
	// PC 选择 Android 覆盖 PC
	cs, err := e.srv.Svc.ResolveSyncConflict("transaction", pcTxUUID, "android")
	if err != nil {
		t.Fatal(err)
	}
	if len(cs) != 0 {
		t.Fatalf("conflict should be resolved, got %v", cs)
	}
	_ = e.srv.Svc.DB.QueryRow(`SELECT amount FROM transactions WHERE sync_uuid=?`, pcTxUUID).Scan(&pcAmount)
	if pcAmount != 30 {
		t.Fatalf("after Android wins, PC amount should be 30, got %v", pcAmount)
	}
	var pcBal float64
	_ = e.srv.Svc.DB.QueryRow(`SELECT balance FROM assets WHERE name='支付宝'`).Scan(&pcBal)
	if pcBal != 20 { // 50 - 30
		t.Fatalf("after Android wins, alipay balance should be 20, got %v", pcBal)
	}
}

func TestSyncRecordsAttachmentFlow(t *testing.T) {
	e, port := newSyncEnv(t)
	state := e.enableSync(port)
	token := e.pair(port, state, "att-rec-device")
	if _, err := e.srv.Svc.CreateAsset(models.AssetIn{Name: "微信", Kind: "电子钱包", Balance: 100}); err != nil {
		t.Fatal(err)
	}
	tx, err := e.srv.Svc.CreateTransaction(models.TransactionIn{Kind: "expense", Category: "餐饮", Channel: "微信", Amount: 10, Note: "带票", Date: "2026-12-28"})
	if err != nil {
		t.Fatal(err)
	}
	tmp := filepath.Join(t.TempDir(), "receipt.jpg")
	if err := os.WriteFile(tmp, []byte("jpeg-bytes"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := e.srv.Svc.AddTransactionAttachmentsFromFiles(tx.ID, []string{tmp}); err != nil {
		t.Fatal(err)
	}
	out := recordsSyncCall(t, port, token, []any{}, nil)
	foundAtt := false
	for _, it := range out["to_android"].([]any) {
		m := it.(map[string]any)
		if m["entity_type"] == "transaction" {
			p := m["payload"].(map[string]any)
			atts := p["attachments"].([]any)
			if len(atts) == 1 {
				foundAtt = true
			}
		}
	}
	if !foundAtt {
		t.Fatalf("PC transaction record payload should include attachment metadata: %v", out["to_android"])
	}
	if len(out["attachments"].([]any)) != 1 {
		t.Fatalf("PC response should include all attachments meta: %v", out["attachments"])
	}
	// Android 新增一笔带附件的明细：PC 先应用元数据并返回 upload_attachments 清单。
	rec := map[string]any{"entity_type": "transaction", "entity_uuid": "and-tx-att", "action": "upsert", "op_uuid": "and-att-op", "pending": true,
		"payload": map[string]any{"sync_uuid": "and-tx-att", "kind": "expense", "category": "交通", "channel": "微信", "amount": 5, "note": "打车", "date": "2026-12-28", "created_at": "2026-12-28 12:00:00",
			"attachments": []any{map[string]any{"attachment_uuid": "and-att-1", "file_name": "发票.pdf", "mime_type": "application/pdf", "size": 4, "created_at": "2026-12-28 12:00:01"}}}}
	out2 := recordsSyncCall(t, port, token, []any{rec}, nil)
	ups := out2["upload_attachments"].([]any)
	if len(ups) != 1 || ups[0].(map[string]any)["attachment_uuid"] != "and-att-1" {
		t.Fatalf("expected upload list with Android attachment, got %v", ups)
	}
	code, body := lanUploadAttachment(port, token, "and-att-1", "and-tx-att", "发票.pdf", "application/pdf", "2026-12-28 12:00:01", []byte("pdf!"))
	if code != 200 {
		t.Fatalf("upload new sync attachment => %d: %s", code, body)
	}
	out3 := recordsSyncCall(t, port, token, []any{rec}, nil)
	if len(out3["upload_attachments"].([]any)) != 0 {
		t.Fatalf("after upload no pending upload expected: %v", out3["upload_attachments"])
	}
	var stored string
	if err := e.srv.Svc.DB.QueryRow(`SELECT stored_name FROM transaction_attachments WHERE sync_uuid='and-att-1'`).Scan(&stored); err != nil || stored == "" || stored[:7] == "pending" {
		t.Fatalf("attachment should be stored: %q err=%v", stored, err)
	}
}

func TestSyncRecordsBaselineDriftAlignsToPcWithoutConflict(t *testing.T) {
	e, port := newSyncEnv(t)
	state := e.enableSync(port)
	token := e.pair(port, state, "baseline-drift-device")
	if _, err := e.srv.Svc.CreateAsset(models.AssetIn{Name: "微信", Kind: "电子钱包", Balance: 100}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.srv.Svc.CreateTransaction(models.TransactionIn{Kind: "expense", Category: "餐饮", Channel: "微信", Amount: 10, Note: "午饭", Date: "2026-12-23"}); err != nil {
		t.Fatal(err)
	}
	out1 := recordsSyncCall(t, port, token, []any{}, nil)
	androidRecs := toAndroidAsRecords(out1, false)
	if len(androidRecs) == 0 {
		t.Fatal("expected PC baseline records for Android")
	}
	// 模拟旧版 Android 基线：操作号前缀不同且载荷缺字段，但双方都已是非待同步状态。
	for _, it := range androidRecs {
		m := it.(map[string]any)
		m["op_uuid"] = "base:" + m["entity_type"].(string) + ":" + m["entity_uuid"].(string)
		if m["entity_type"] == "asset" {
			p := m["payload"].(map[string]any)
			p["balance"] = -999.0
			p["opening_balance"] = 0.0
		}
	}
	out2 := recordsSyncCall(t, port, token, androidRecs, nil)
	if n := len(out2["conflicts"].([]any)); n != 0 {
		t.Fatalf("baseline drift should not create conflicts, got %d: %v", n, out2["conflicts"])
	}
	if len(out2["to_android"].([]any)) == 0 {
		t.Fatalf("PC should send authoritative records to align drifted Android baseline")
	}
	// Android 应用 PC 下发记录后，下一轮应变一致且不再下发、不产生冲突。
	recs2 := mergeAndroidRecords(androidRecs, toAndroidAsRecords(out2, false))
	out3 := recordsSyncCall(t, port, token, recs2, nil)
	if len(out3["to_android"].([]any)) != 0 || len(out3["conflicts"].([]any)) != 0 {
		t.Fatalf("after alignment should converge: to=%v conflicts=%v", out3["to_android"], out3["conflicts"])
	}
}
