package api

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"accountbook/internal/config"
	"accountbook/internal/database"
	"accountbook/internal/service"
)

// ---------- 测试脚手架（对应 1.0 tests/conftest.py 的 client fixture） ----------

type env struct {
	t   *testing.T
	srv *Server
}

func newEnv(t *testing.T) *env {
	t.Helper()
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
	svc, err := service.New(p, config.NewLogger(p.LogPath))
	if err != nil {
		t.Fatalf("service.New: %v", err)
	}
	t.Cleanup(svc.Close)
	return &env{t: t, srv: New(svc)}
}

func (e *env) call(method, path, body string) (int, []byte) {
	e.t.Helper()
	return e.srv.Call(method, path, body)
}

func (e *env) ok(method, path, body string) []byte {
	e.t.Helper()
	code, out := e.call(method, path, body)
	if code != 200 {
		e.t.Fatalf("%s %s => %d: %s", method, path, code, out)
	}
	return out
}

func (e *env) status(method, path, body string) int {
	e.t.Helper()
	code, _ := e.call(method, path, body)
	return code
}

func decodeMap(t *testing.T, b []byte) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("not a json object: %v: %s", err, b)
	}
	return m
}

func decodeList(t *testing.T, b []byte) []any {
	t.Helper()
	var l []any
	if err := json.Unmarshal(b, &l); err != nil {
		t.Fatalf("not a json array: %v: %s", err, b)
	}
	return l
}

func (e *env) makeAsset(name, kind string, balance float64) int64 {
	e.t.Helper()
	body, _ := json.Marshal(map[string]any{"name": name, "kind": kind, "balance": balance, "note": ""})
	out := decodeMap(e.t, e.ok(http.MethodPost, "/api/assets", string(body)))
	return int64(out["id"].(float64))
}

func (e *env) assetBalance(name string) float64 {
	e.t.Helper()
	for _, it := range decodeList(e.t, e.ok(http.MethodGet, "/api/assets", "")) {
		a := it.(map[string]any)
		if a["name"] == name {
			return a["balance"].(float64)
		}
	}
	e.t.Fatalf("asset %q not found", name)
	return 0
}

func (e *env) assetID(name string) int64 {
	e.t.Helper()
	for _, it := range decodeList(e.t, e.ok(http.MethodGet, "/api/assets", "")) {
		a := it.(map[string]any)
		if a["name"] == name {
			return int64(a["id"].(float64))
		}
	}
	e.t.Fatalf("asset %q not found", name)
	return 0
}

func (e *env) postFile(path, filename string, content []byte) (int, []byte) {
	e.t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, err := mw.CreateFormFile("file", filename)
	if err != nil {
		e.t.Fatal(err)
	}
	_, _ = fw.Write(content)
	_ = mw.Close()
	req := httptest.NewRequest(http.MethodPost, path, &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rec := httptest.NewRecorder()
	e.srv.Handler().ServeHTTP(rec, req)
	return rec.Code, rec.Body.Bytes()
}

// createSQLite 用真实驱动建一个只含给定 SQL 的 sqlite 文件，返回文件字节。
func createSQLite(t *testing.T, name string, stmts ...string) []byte {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	db, err := database.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range stmts {
		if _, err := db.Exec(s); err != nil {
			db.Close()
			t.Fatalf("exec %q: %v", s, err)
		}
	}
	db.Close()
	data, err := readFileBytes(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// ---------- assets ----------

func TestCreateAssetWritesInitialLedger(t *testing.T) {
	e := newEnv(t)
	id := e.makeAsset("微信", "电子钱包", 500)
	led := decodeList(t, e.ok(http.MethodGet, "/api/assets/"+itoa(id)+"/ledger", ""))
	if len(led) != 0 {
		t.Fatalf("want no initial ledger row, got %d: %v", len(led), led)
	}
}

func TestDuplicateAssetNameRejected(t *testing.T) {
	e := newEnv(t)
	e.makeAsset("微信", "电子钱包", 1000)
	body := `{"name":"微信","kind":"电子钱包","balance":1000,"note":""}`
	if code := e.status(http.MethodPost, "/api/assets", body); code != 400 {
		t.Fatalf("want 400, got %d", code)
	}
}

func TestUpdateAssetBalanceWritesAdjustmentLedger(t *testing.T) {
	e := newEnv(t)
	id := e.makeAsset("微信", "电子钱包", 100)
	e.ok(http.MethodPost, "/api/transactions", `{"kind":"expense","category":"餐饮","channel":"微信","amount":20,"note":"lunch","date":"2026-11-08","time":"12:00:00"}`)
	e.ok(http.MethodPut, "/api/assets/"+itoa(id), `{"name":"微信","kind":"电子钱包","balance":180,"note":""}`)
	led := decodeList(t, e.ok(http.MethodGet, "/api/assets/"+itoa(id)+"/ledger", ""))
	if len(led) != 1 {
		t.Fatalf("want only transaction ledger row, got %v", led)
	}
	row := led[0].(map[string]any)
	if row["change_amount"] != -20.0 || row["reason"] != "lunch" || row["ref_type"] != "transaction" {
		t.Fatalf("asset flow should come from transaction note, got: %v", row)
	}
	if _, hasBefore := row["balance_before"]; hasBefore {
		t.Fatalf("asset flow should not expose balance_before: %v", row)
	}
	if got := e.assetBalance("微信"); got != 180 {
		t.Fatalf("want balance 180, got %v", got)
	}
}

func TestDeleteAssetBlockedWhenUsedByTransaction(t *testing.T) {
	e := newEnv(t)
	id := e.makeAsset("微信", "电子钱包", 1000)
	e.ok(http.MethodPost, "/api/transactions", `{"kind":"expense","category":"餐饮","channel":"微信","amount":20,"note":"lunch","date":"2026-11-08"}`)
	if code := e.status(http.MethodDelete, "/api/assets/"+itoa(id), ""); code != 400 {
		t.Fatalf("want 400, got %d", code)
	}
}

// ---------- transactions ----------

func TestCreateTransactionAdjustsAssetBalance(t *testing.T) {
	e := newEnv(t)
	e.makeAsset("微信", "电子钱包", 1000)
	// 余额设置之前补记的历史明细不改变当前余额。
	e.ok(http.MethodPost, "/api/transactions", `{"kind":"expense","category":"餐饮","channel":"微信","amount":30,"note":"补记","date":"2026-11-08"}`)
	if got := e.assetBalance("微信"); got != 1000 {
		t.Fatalf("backdated transaction should not change balance, got %v", got)
	}
	// 余额设置之后记账的明细才会影响余额。
	e.ok(http.MethodPost, "/api/transactions", `{"kind":"expense","category":"餐饮","channel":"微信","amount":60,"note":"午餐","date":"2099-11-08"}`)
	if got := e.assetBalance("微信"); got != 940 {
		t.Fatalf("want 940, got %v", got)
	}
}

func TestUpdateTransactionReversesOldBalance(t *testing.T) {
	e := newEnv(t)
	e.makeAsset("微信", "电子钱包", 1000)
	out := decodeMap(t, e.ok(http.MethodPost, "/api/transactions", `{"kind":"expense","category":"餐饮","channel":"微信","amount":60,"note":"lunch","date":"2099-11-08"}`))
	tid := int64(out["id"].(float64))
	e.ok(http.MethodPut, "/api/transactions/"+itoa(tid), `{"kind":"expense","category":"餐饮","channel":"微信","amount":80,"note":"lunch upgraded","date":"2099-11-08"}`)
	if got := e.assetBalance("微信"); got != 920 {
		t.Fatalf("want 920, got %v", got)
	}
}

func TestDeleteTransactionRestoresBalance(t *testing.T) {
	e := newEnv(t)
	e.makeAsset("微信", "电子钱包", 1000)
	out := decodeMap(t, e.ok(http.MethodPost, "/api/transactions", `{"kind":"expense","category":"餐饮","channel":"微信","amount":60,"note":"lunch","date":"2099-11-08"}`))
	tid := int64(out["id"].(float64))
	if got := e.assetBalance("微信"); got != 940 {
		t.Fatalf("want 940 after create, got %v", got)
	}
	e.ok(http.MethodDelete, "/api/transactions/"+itoa(tid), "")
	if got := e.assetBalance("微信"); got != 1000 {
		t.Fatalf("want 1000, got %v", got)
	}
}

func TestTransactionValidationRejectsBadKind(t *testing.T) {
	e := newEnv(t)
	e.makeAsset("微信", "电子钱包", 1000)
	code := e.status(http.MethodPost, "/api/transactions", `{"kind":"gift","category":"餐饮","channel":"微信","amount":10,"note":"","date":"2026-11-08"}`)
	if code != 422 {
		t.Fatalf("want 422, got %d", code)
	}
}

func TestTransactionUnknownChannelRejected(t *testing.T) {
	e := newEnv(t)
	code := e.status(http.MethodPost, "/api/transactions", `{"kind":"expense","category":"餐饮","channel":"不存在的账户","amount":10,"note":"","date":"2026-11-08"}`)
	if code != 400 {
		t.Fatalf("want 400, got %d", code)
	}
}

func TestTransactionNoteAppearsInAssetLedger(t *testing.T) {
	e := newEnv(t)
	id := e.makeAsset("微信", "电子钱包", 1000)
	e.ok(http.MethodPost, "/api/transactions", `{"kind":"expense","category":"餐饮","channel":"微信","amount":60,"note":"和朋友吃饭","date":"2026-11-08"}`)
	led := decodeList(t, e.ok(http.MethodGet, "/api/assets/"+itoa(id)+"/ledger", ""))
	found := false
	for _, r := range led {
		if strings.Contains(r.(map[string]any)["reason"].(string), "和朋友吃饭") {
			found = true
		}
	}
	if !found {
		t.Fatalf("ledger reason should mention note: %v", led)
	}
}

func TestUpdateOnlyNoteDoesNotTouchLedger(t *testing.T) {
	e := newEnv(t)
	e.makeAsset("微信", "电子钱包", 1000)
	out := decodeMap(t, e.ok(http.MethodPost, "/api/transactions", `{"kind":"expense","category":"餐饮","channel":"微信","amount":60,"note":"lunch","date":"2099-11-08"}`))
	tid := int64(out["id"].(float64))
	aid := e.assetID("微信")
	before := decodeList(t, e.ok(http.MethodGet, "/api/assets/"+itoa(aid)+"/ledger", ""))
	e.ok(http.MethodPut, "/api/transactions/"+itoa(tid), `{"kind":"expense","category":"餐饮","channel":"微信","amount":60,"note":"lunch upgraded","date":"2099-11-08"}`)
	after := decodeList(t, e.ok(http.MethodGet, "/api/assets/"+itoa(aid)+"/ledger", ""))
	if len(after) != len(before) {
		t.Fatalf("ledger grew from %d to %d", len(before), len(after))
	}
	if got := e.assetBalance("微信"); got != 940 {
		t.Fatalf("want 940, got %v", got)
	}
}

// ---------- config ----------

func TestConfigDefaults(t *testing.T) {
	e := newEnv(t)
	cfg := decodeMap(t, e.ok(http.MethodGet, "/api/config", ""))
	if !containsAny(cfg["expense_categories"], "购物") {
		t.Fatalf("expense_categories missing 购物: %v", cfg["expense_categories"])
	}
	if !containsAny(cfg["income_categories"], "工资") {
		t.Fatalf("income_categories missing 工资: %v", cfg["income_categories"])
	}
	if s, _ := cfg["ai_base_url"].(string); s == "" {
		t.Fatalf("ai_base_url should have default: %v", cfg)
	}
}

func TestConfigRoundtrip(t *testing.T) {
	e := newEnv(t)
	out := decodeMap(t, e.ok(http.MethodPut, "/api/config", `{"expense_categories":["餐饮","其他"],"income_categories":["工资"],"ai_base_url":"https://api.example.com/v1","ai_api_key":"sk-test","ai_model":"gpt-test"}`))
	if !equalStrs(out["expense_categories"], []string{"餐饮", "其他"}) || out["ai_api_key"] != "sk-test" {
		t.Fatalf("unexpected config: %v", out)
	}
}

// ---------- system config ----------

func TestSystemConfigDefaults(t *testing.T) {
	e := newEnv(t)
	d := decodeMap(t, e.ok(http.MethodGet, "/api/system/config", ""))
	if d["close_to_tray"] != true || d["start_minimized"] != false || d["autostart"] != false {
		t.Fatalf("unexpected defaults: %v", d)
	}
}

func TestSystemConfigPutRoundtrip(t *testing.T) {
	e := newEnv(t)
	d := decodeMap(t, e.ok(http.MethodPut, "/api/system/config", `{"close_to_tray":false,"start_minimized":true,"autostart":false}`))
	if d["close_to_tray"] != false || d["start_minimized"] != true {
		t.Fatalf("unexpected: %v", d)
	}
}

func TestSystemConfigRefreshesRuntimeSnapshot(t *testing.T) {
	e := newEnv(t)
	e.ok(http.MethodPut, "/api/system/config", `{"close_to_tray":false,"start_minimized":false,"autostart":false}`)
	if cfg := e.srv.Svc.Cfg.Get(); cfg.CloseToTray || cfg.StartMinimized {
		t.Fatalf("snapshot not refreshed: %+v", cfg)
	}
	e.ok(http.MethodPut, "/api/system/config", `{"close_to_tray":true,"start_minimized":true,"autostart":false}`)
	if cfg := e.srv.Svc.Cfg.Get(); !cfg.CloseToTray || !cfg.StartMinimized {
		t.Fatalf("snapshot not refreshed: %+v", cfg)
	}
}

// ---------- AI parse（仅校验分支） ----------

func TestAIParseWithoutModelConfigReturns400(t *testing.T) {
	e := newEnv(t)
	e.makeAsset("微信", "电子钱包", 1000)
	if code := e.status(http.MethodPost, "/api/ai/parse", `{"message":"午餐花了20元"}`); code != 400 {
		t.Fatalf("want 400, got %d", code)
	}
}

// ---------- stats ----------

func TestDateRangeEmpty(t *testing.T) {
	e := newEnv(t)
	d := decodeMap(t, e.ok(http.MethodGet, "/api/date-range", ""))
	if d["min_month"] != nil {
		t.Fatalf("min_month should be nil: %v", d)
	}
}

func TestStatsEmptyMonth(t *testing.T) {
	e := newEnv(t)
	d := decodeMap(t, e.ok(http.MethodGet, "/api/stats?period=month&date_key=2026-11", ""))
	if d["income"] != 0.0 || d["expense"] != 0.0 {
		t.Fatalf("unexpected stats: %v", d)
	}
}

func TestStatsChannelSplitByKind(t *testing.T) {
	e := newEnv(t)
	e.makeAsset("微信", "电子钱包", 1000)
	e.makeAsset("支付宝", "电子钱包", 1000)
	e.ok(http.MethodPost, "/api/transactions", `{"kind":"expense","category":"餐饮","channel":"微信","amount":60,"note":"午餐","date":"2026-11-08"}`)
	e.ok(http.MethodPost, "/api/transactions", `{"kind":"expense","category":"交通","channel":"微信","amount":40,"note":"打车","date":"2026-11-09"}`)
	e.ok(http.MethodPost, "/api/transactions", `{"kind":"expense","category":"购物","channel":"支付宝","amount":100,"note":"日用品","date":"2026-11-10"}`)
	e.ok(http.MethodPost, "/api/transactions", `{"kind":"income","category":"工资","channel":"支付宝","amount":500,"note":"兼职","date":"2026-11-11"}`)
	d := decodeMap(t, e.ok(http.MethodGet, "/api/stats?period=month&date_key=2026-11", ""))
	ec, ok := d["expense_channels"].(map[string]any)
	if !ok || ec["微信"] != 100.0 || ec["支付宝"] != 100.0 || len(ec) != 2 {
		t.Fatalf("unexpected expense_channels: %v", d["expense_channels"])
	}
	ic, ok := d["income_channels"].(map[string]any)
	if !ok || ic["支付宝"] != 500.0 || len(ic) != 1 {
		t.Fatalf("unexpected income_channels: %v", d["income_channels"])
	}
}

// ---------- restore db ----------

func TestRestoreDBRejectsNonSQLite(t *testing.T) {
	e := newEnv(t)
	code, _ := e.postFile("/api/system/restore-db", "fake.db", []byte("this is not a sqlite file"))
	if code != 400 {
		t.Fatalf("want 400, got %d", code)
	}
}

func TestRestoreDBAcceptsLegacyDBMissingTables(t *testing.T) {
	e := newEnv(t)
	src := createSQLite(t, "legacy.db", `CREATE TABLE transactions (id INTEGER PRIMARY KEY, note TEXT)`)
	code, out := e.postFile("/api/system/restore-db", "legacy.db", src)
	if code != 200 {
		t.Fatalf("want 200, got %d: %s", code, out)
	}
	accounts := decodeList(t, e.ok(http.MethodGet, "/api/accounts", ""))
	if len(accounts) != 0 {
		t.Fatalf("accounts should be empty, got %v", accounts)
	}
}

func TestRestoreDBAcceptsValidDB(t *testing.T) {
	e := newEnv(t)
	src := createSQLite(t, "src.db",
		`CREATE TABLE transactions (id INTEGER PRIMARY KEY, kind TEXT, category TEXT, channel TEXT, amount REAL, note TEXT, date TEXT, created_at TEXT)`,
		`CREATE TABLE assets (id INTEGER PRIMARY KEY, name TEXT, kind TEXT, balance REAL, note TEXT, created_at TEXT)`,
		`CREATE TABLE asset_ledgers (id INTEGER PRIMARY KEY, asset_id INTEGER, asset_name TEXT, change_amount REAL, balance_before REAL, balance_after REAL, reason TEXT, ref_type TEXT, ref_id INTEGER, created_at TEXT)`,
		`CREATE TABLE app_settings (key TEXT PRIMARY KEY, value TEXT)`,
		`CREATE TABLE ai_chat_messages (id INTEGER PRIMARY KEY, session TEXT, role TEXT, content TEXT, created_at TEXT)`,
		`CREATE TABLE account_infos (id INTEGER PRIMARY KEY, platform TEXT, url TEXT, account TEXT, password TEXT, note TEXT, created_at TEXT, updated_at TEXT)`,
		`INSERT INTO assets (name, kind, balance, note, created_at) VALUES ('备份账户', '银行卡', 1234.5, '', '2026-11-08 12:00:00')`,
	)
	code, out := e.postFile("/api/system/restore-db", "src.db", src)
	if code != 200 {
		t.Fatalf("want 200, got %d: %s", code, out)
	}
	res := decodeMap(t, out)
	if _, ok := res["backup"]; !ok {
		t.Fatalf("restore result should include backup: %s", out)
	}
	found := false
	for _, it := range decodeList(t, e.ok(http.MethodGet, "/api/assets", "")) {
		a := it.(map[string]any)
		if a["name"] == "备份账户" && a["balance"] == 1234.5 {
			found = true
		}
	}
	if !found {
		t.Fatalf("restored asset not visible")
	}
}

func TestRestoreKeepsCurrentSchema(t *testing.T) {
	e := newEnv(t)
	src := createSQLite(t, "old.db",
		`CREATE TABLE assets (id INTEGER PRIMARY KEY, name TEXT, kind TEXT, balance REAL, note TEXT, created_at TEXT)`,
		`INSERT INTO assets (name, kind, balance, note, created_at) VALUES ('旧账户', '银行卡', 88.0, '', '2026-11-01 10:00:00')`,
	)
	if code, out := e.postFile("/api/system/restore-db", "old.db", src); code != 200 {
		t.Fatalf("want 200, got %d: %s", code, out)
	}
	db := e.srv.Svc.DB
	var planCount int
	if err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='plans'`).Scan(&planCount); err != nil || planCount != 1 {
		t.Fatalf("plans table missing after restore: %v %d", err, planCount)
	}
	rows, err := db.Query(`PRAGMA table_info(ai_chat_messages)`)
	if err != nil {
		t.Fatal(err)
	}
	hasMeta := false
	for rows.Next() {
		var cid int
		var name, ctype string
		var notnull, pk int
		var dflt any
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
			t.Fatal(err)
		}
		if name == "meta" {
			hasMeta = true
		}
	}
	rows.Close()
	if !hasMeta {
		t.Fatalf("ai_chat_messages.meta column missing after restore")
	}
	found := false
	for _, it := range decodeList(t, e.ok(http.MethodGet, "/api/assets", "")) {
		a := it.(map[string]any)
		if a["name"] == "旧账户" && a["balance"] == 88.0 {
			found = true
		}
	}
	if !found {
		t.Fatalf("restored legacy asset not imported")
	}
}

func TestRestoreDBRestoresAIConfig(t *testing.T) {
	e := newEnv(t)
	src := createSQLite(t, "backup.db",
		`CREATE TABLE app_settings (key TEXT PRIMARY KEY, value TEXT)`,
		`INSERT INTO app_settings (key, value) VALUES ('ai_base_url', 'https://custom.example/v1')`,
		`INSERT INTO app_settings (key, value) VALUES ('ai_api_key', 'sk-test-123')`,
		`INSERT INTO app_settings (key, value) VALUES ('ai_model', 'custom-model')`,
	)
	if code, out := e.postFile("/api/system/restore-db", "backup.db", src); code != 200 {
		t.Fatalf("want 200, got %d: %s", code, out)
	}
	cfg := decodeMap(t, e.ok(http.MethodGet, "/api/config", ""))
	if cfg["ai_base_url"] != "https://custom.example/v1" || cfg["ai_api_key"] != "sk-test-123" || cfg["ai_model"] != "custom-model" {
		t.Fatalf("ai config not restored: %v", cfg)
	}
}

// ---------- account vault ----------

func TestCreateAndListAccount(t *testing.T) {
	e := newEnv(t)
	out := decodeMap(t, e.ok(http.MethodPost, "/api/accounts", `{"platform":"淘宝","url":"https://www.taobao.com","account":"138****0000","password":"pw123","note":"主号"}`))
	if out["platform"] != "淘宝" {
		t.Fatalf("unexpected: %v", out)
	}
	items := decodeList(t, e.ok(http.MethodGet, "/api/accounts", ""))
	if len(items) != 1 {
		t.Fatalf("want 1 account, got %d", len(items))
	}
	it := items[0].(map[string]any)
	if it["password"] != "pw123" || it["note"] != "主号" {
		t.Fatalf("unexpected account: %v", it)
	}
}

func TestUpdateAccount(t *testing.T) {
	e := newEnv(t)
	out := decodeMap(t, e.ok(http.MethodPost, "/api/accounts", `{"platform":"淘宝","url":"","account":"a1","password":"p","note":""}`))
	aid := int64(out["id"].(float64))
	d := decodeMap(t, e.ok(http.MethodPut, "/api/accounts/"+itoa(aid), `{"platform":"京东","url":"https://jd.com","account":"a2","password":"p2","note":"改了备注"}`))
	if d["platform"] != "京东" || d["account"] != "a2" || d["password"] != "p2" || d["note"] != "改了备注" {
		t.Fatalf("unexpected: %v", d)
	}
}

func TestDeleteAccount(t *testing.T) {
	e := newEnv(t)
	out := decodeMap(t, e.ok(http.MethodPost, "/api/accounts", `{"platform":"美团","url":"","account":"m1","password":"x","note":""}`))
	aid := int64(out["id"].(float64))
	e.ok(http.MethodDelete, "/api/accounts/"+itoa(aid), "")
	if len(decodeList(t, e.ok(http.MethodGet, "/api/accounts", ""))) != 0 {
		t.Fatalf("account should be deleted")
	}
}

func TestAccountValidationRejectsEmptyAccount(t *testing.T) {
	e := newEnv(t)
	if code := e.status(http.MethodPost, "/api/accounts", `{"platform":"淘宝","url":"","account":"","password":"p","note":""}`); code != 422 {
		t.Fatalf("want 422, got %d", code)
	}
}

// ---------- plans ----------

func planBody(over map[string]any) string {
	p := map[string]any{
		"title": "季度储蓄目标", "category": "财务", "priority": 2,
		"start_date": "2026-11-01", "due_date": "2026-12-31",
		"actual_start": "", "actual_done": "", "status": "todo", "note": "存够 3 万",
	}
	for k, v := range over {
		p[k] = v
	}
	b, _ := json.Marshal(p)
	return string(b)
}

func TestCreateAndListPlan(t *testing.T) {
	e := newEnv(t)
	d := decodeMap(t, e.ok(http.MethodPost, "/api/plans", planBody(nil)))
	if d["title"] != "季度储蓄目标" || d["priority"] != 2.0 {
		t.Fatalf("unexpected: %v", d)
	}
	items := decodeList(t, e.ok(http.MethodGet, "/api/plans", ""))
	if len(items) != 1 {
		t.Fatalf("want 1 plan, got %d", len(items))
	}
	it := items[0].(map[string]any)
	if it["start_date"] != "2026-11-01" || it["actual_start"] != "" {
		t.Fatalf("unexpected plan: %v", it)
	}
}

func TestPlanStatusFillsActualDates(t *testing.T) {
	e := newEnv(t)
	d := decodeMap(t, e.ok(http.MethodPost, "/api/plans", planBody(map[string]any{"status": "doing"})))
	if s, _ := d["actual_start"].(string); s == "" {
		t.Fatalf("actual_start should be filled: %v", d)
	}
	d2 := decodeMap(t, e.ok(http.MethodPost, "/api/plans", planBody(map[string]any{"title": "完成体检", "status": "done"})))
	if s, _ := d2["actual_done"].(string); s == "" {
		t.Fatalf("actual_done should be filled: %v", d2)
	}
}

func TestPlanUpdateLocksScheduleDates(t *testing.T) {
	e := newEnv(t)
	d := decodeMap(t, e.ok(http.MethodPost, "/api/plans", planBody(nil)))
	pid := int64(d["id"].(float64))
	body := `{"title":"改标题","category":"生活","priority":4,"start_date":"2026-01-01","due_date":"2026-02-02","actual_start":"","actual_done":"","status":"doing","note":""}`
	d2 := decodeMap(t, e.ok(http.MethodPut, "/api/plans/"+itoa(pid), body))
	if d2["start_date"] != "2026-11-01" || d2["due_date"] != "2026-12-31" || d2["title"] != "改标题" {
		t.Fatalf("schedule dates should be locked: %v", d2)
	}
}

func TestPlanRejectsDueBeforeStart(t *testing.T) {
	e := newEnv(t)
	if code := e.status(http.MethodPost, "/api/plans", planBody(map[string]any{"start_date": "2026-12-31", "due_date": "2026-11-01"})); code != 400 {
		t.Fatalf("want 400, got %d", code)
	}
}

func TestPlanValidationRejectsBadPriority(t *testing.T) {
	e := newEnv(t)
	if code := e.status(http.MethodPost, "/api/plans", planBody(map[string]any{"priority": 7})); code != 422 {
		t.Fatalf("want 422, got %d", code)
	}
}

func TestPlanCategoryMustBeInConfig(t *testing.T) {
	e := newEnv(t)
	if code := e.status(http.MethodPost, "/api/plans", planBody(map[string]any{"category": "不存在的分类"})); code != 400 {
		t.Fatalf("want 400, got %d", code)
	}
	e.ok(http.MethodPut, "/api/config", `{"plan_categories":["生活","工作","财务","学习","健身"]}`)
	e.ok(http.MethodPost, "/api/plans", planBody(map[string]any{"category": "健身"}))
}

func TestPlanDelete(t *testing.T) {
	e := newEnv(t)
	d := decodeMap(t, e.ok(http.MethodPost, "/api/plans", planBody(nil)))
	pid := int64(d["id"].(float64))
	e.ok(http.MethodDelete, "/api/plans/"+itoa(pid), "")
	if len(decodeList(t, e.ok(http.MethodGet, "/api/plans", ""))) != 0 {
		t.Fatalf("plan should be deleted")
	}
}

func TestPlanFilterByCategoryAndKeyword(t *testing.T) {
	e := newEnv(t)
	e.ok(http.MethodPost, "/api/plans", planBody(map[string]any{"title": "理财复盘", "category": "财务", "note": "年末总结"}))
	e.ok(http.MethodPost, "/api/plans", planBody(map[string]any{"title": "预约体检", "category": "生活", "note": "健康检查"}))
	finance := decodeList(t, e.ok(http.MethodGet, "/api/plans?category="+escapeQuery("财务"), ""))
	if len(finance) != 1 {
		t.Fatalf("want 1 finance plan, got %d", len(finance))
	}
	hit := decodeList(t, e.ok(http.MethodGet, "/api/plans?keyword="+escapeQuery("体检"), ""))
	if len(hit) != 1 || hit[0].(map[string]any)["category"] != "生活" {
		t.Fatalf("unexpected keyword hit: %v", hit)
	}
}

// ---------- AI 聊天记录（meta 持久化） ----------

func TestAIMessagePersistsToolTraceMeta(t *testing.T) {
	e := newEnv(t)
	meta := `{"tool_trace":[{"tool":"list_plans","arguments":{"keyword":"红楼梦"},"action":null,"status":"已执行","result":{"plans":[]}}]}`
	body, _ := json.Marshal(map[string]any{"session": "assistant", "role": "assistant", "content": "已为你查询计划。", "meta": meta})
	e.ok(http.MethodPost, "/api/ai/messages", string(body))
	rows := decodeList(t, e.ok(http.MethodGet, "/api/ai/messages?session=assistant", ""))
	if len(rows) != 1 {
		t.Fatalf("want 1 message, got %d", len(rows))
	}
	m := rows[0].(map[string]any)["meta"].(map[string]any)
	trace := m["tool_trace"].([]any)
	tc := trace[0].(map[string]any)
	if tc["tool"] != "list_plans" {
		t.Fatalf("unexpected trace: %v", tc)
	}
	if tc["arguments"].(map[string]any)["keyword"] != "红楼梦" {
		t.Fatalf("unexpected trace args: %v", tc)
	}
}

func TestAIMessageWithoutMetaOK(t *testing.T) {
	e := newEnv(t)
	e.ok(http.MethodPost, "/api/ai/messages", `{"session":"assistant","role":"user","content":"你好"}`)
	rows := decodeList(t, e.ok(http.MethodGet, "/api/ai/messages?session=assistant", ""))
	if len(rows) != 1 || rows[0].(map[string]any)["meta"] != nil {
		t.Fatalf("meta should be nil: %v", rows)
	}
}

// ---------- 手动转账 / 还款 ----------

func TestManualTransferAdjustsBothAssetsWithoutPrincipal(t *testing.T) {
	e := newEnv(t)
	e.makeAsset("微信", "电子钱包", 1000)
	e.makeAsset("支付宝", "电子钱包", 200)
	e.ok(http.MethodPost, "/api/transfer", `{"source_asset":"微信","target_asset":"支付宝","amount":300,"fee":0,"date":"2026-11-16","note":"转账"}`)
	if e.assetBalance("微信") != 700 || e.assetBalance("支付宝") != 500 {
		t.Fatalf("unexpected balances: %v %v", e.assetBalance("微信"), e.assetBalance("支付宝"))
	}
	if len(decodeList(t, e.ok(http.MethodGet, "/api/transactions", ""))) != 0 {
		t.Fatalf("principal should not enter ledger")
	}
}

func TestManualTransferFeeRecordedAsExpense(t *testing.T) {
	e := newEnv(t)
	e.makeAsset("微信", "电子钱包", 1000)
	e.makeAsset("支付宝", "电子钱包", 200)
	e.ok(http.MethodPost, "/api/transfer", `{"source_asset":"微信","target_asset":"支付宝","amount":300,"fee":5,"fee_category":"通讯","date":"2099-11-16","note":"转账"}`)
	if e.assetBalance("微信") != 695 || e.assetBalance("支付宝") != 500 {
		t.Fatalf("unexpected balances: %v %v", e.assetBalance("微信"), e.assetBalance("支付宝"))
	}
	ledger := decodeList(t, e.ok(http.MethodGet, "/api/transactions", ""))
	if len(ledger) != 1 {
		t.Fatalf("want 1 fee row, got %d", len(ledger))
	}
	row := ledger[0].(map[string]any)
	if row["kind"] != "expense" || row["amount"] != 5.0 || row["channel"] != "微信" {
		t.Fatalf("unexpected fee row: %v", row)
	}
}

func TestTransferSameAssetRejected(t *testing.T) {
	e := newEnv(t)
	e.makeAsset("微信", "电子钱包", 1000)
	if code := e.status(http.MethodPost, "/api/transfer", `{"source_asset":"微信","target_asset":"微信","amount":100,"fee":0,"date":"2026-11-16","note":""}`); code != 400 {
		t.Fatalf("want 400, got %d", code)
	}
}

func TestTransferNonexistentAssetRejected(t *testing.T) {
	e := newEnv(t)
	e.makeAsset("微信", "电子钱包", 1000)
	if code := e.status(http.MethodPost, "/api/transfer", `{"source_asset":"微信","target_asset":"不存在的账户","amount":100,"fee":0,"date":"2026-11-16","note":""}`); code != 400 {
		t.Fatalf("want 400, got %d", code)
	}
}
