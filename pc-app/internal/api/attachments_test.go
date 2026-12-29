package api

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"accountbook/internal/service"
)

func createTestTransaction(t *testing.T, e *env, channel string) int64 {
	t.Helper()
	body, _ := json.Marshal(map[string]any{
		"kind": "expense", "category": "餐饮", "channel": channel,
		"amount": 12.5, "note": "午餐", "date": "2026-12-28",
	})
	created := decodeMap(t, e.ok(http.MethodPost, "/api/transactions", string(body)))
	return int64(created["id"].(float64))
}

func TestTransactionAttachmentsLifecycle(t *testing.T) {
	e := newEnv(t)
	e.makeAsset("微信", "电子钱包", 500)
	body, _ := json.Marshal(map[string]any{
		"kind": "expense", "category": "餐饮", "channel": "微信",
		"amount": 12.5, "note": "午餐", "date": "2026-12-28",
	})
	created := decodeMap(t, e.ok(http.MethodPost, "/api/transactions", string(body)))
	txID := int64(created["id"].(float64))
	if atts, ok := created["attachments"].([]any); !ok || len(atts) != 0 {
		t.Fatalf("new transaction should return empty attachments array, got %#v", created["attachments"])
	}

	srcDir := t.TempDir()
	imgPath := filepath.Join(srcDir, "receipt.jpg")
	if err := os.WriteFile(imgPath, []byte{0xff, 0xd8, 0xff, 0xd9}, 0o644); err != nil {
		t.Fatal(err)
	}
	pdfPath := filepath.Join(srcDir, "发票.pdf")
	if err := os.WriteFile(pdfPath, []byte("%PDF-1.4\nfake invoice\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	addBody, _ := json.Marshal(map[string]any{"paths": []string{imgPath, pdfPath}})
	added := decodeList(t, e.ok(http.MethodPost, "/api/transactions/"+strconv.FormatInt(txID, 10)+"/attachments", string(addBody)))
	if len(added) != 2 {
		t.Fatalf("want 2 attachments, got %d", len(added))
	}
	first := added[0].(map[string]any)
	second := added[1].(map[string]any)
	if first["file_name"] != "receipt.jpg" {
		t.Fatalf("unexpected first file_name: %#v", first["file_name"])
	}
	if second["file_name"] != "发票.pdf" {
		t.Fatalf("unexpected second file_name: %#v", second["file_name"])
	}
	if first["mime_type"] == "" || second["mime_type"] == "" {
		t.Fatalf("mime type should be detected: %#v / %#v", first["mime_type"], second["mime_type"])
	}
	storedFirst := first["stored_name"].(string)
	storedSecond := second["stored_name"].(string)
	attachDir := e.srv.Svc.Paths.AttachmentsDir()
	if _, err := os.Stat(filepath.Join(attachDir, storedFirst)); err != nil {
		t.Fatalf("copied attachment missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(attachDir, storedSecond)); err != nil {
		t.Fatalf("copied attachment missing: %v", err)
	}

	// 列表与更新接口都应携带附件
	items := decodeList(t, e.ok(http.MethodGet, "/api/transactions", ""))
	if len(items) != 1 {
		t.Fatalf("want 1 transaction, got %d", len(items))
	}
	listAtts, ok := items[0].(map[string]any)["attachments"].([]any)
	if !ok || len(listAtts) != 2 {
		t.Fatalf("list transaction should include 2 attachments, got %#v", items[0].(map[string]any)["attachments"])
	}
	updBody, _ := json.Marshal(map[string]any{
		"kind": "expense", "category": "餐饮", "channel": "微信",
		"amount": 13, "note": "午餐（改）", "date": "2026-12-28",
	})
	updated := decodeMap(t, e.ok(http.MethodPut, "/api/transactions/"+strconv.FormatInt(txID, 10), string(updBody)))
	if updAtts, ok := updated["attachments"].([]any); !ok || len(updAtts) != 2 {
		t.Fatalf("updated transaction should keep attachments, got %#v", updated["attachments"])
	}
	got := decodeList(t, e.ok(http.MethodGet, "/api/transactions/"+strconv.FormatInt(txID, 10)+"/attachments", ""))
	if len(got) != 2 {
		t.Fatalf("GET attachments want 2, got %d", len(got))
	}

	// 删除单个附件同时移除文件
	firstID := int64(first["id"].(float64))
	e.ok(http.MethodDelete, "/api/attachments/"+strconv.FormatInt(firstID, 10), "")
	if _, err := os.Stat(filepath.Join(attachDir, storedFirst)); !os.IsNotExist(err) {
		t.Fatalf("attachment file should be removed, stat err=%v", err)
	}

	// 删除明细同时清理剩余附件与文件
	e.ok(http.MethodDelete, "/api/transactions/"+strconv.FormatInt(txID, 10), "")
	if _, err := os.Stat(filepath.Join(attachDir, storedSecond)); !os.IsNotExist(err) {
		t.Fatalf("remaining attachment file should be removed with transaction, stat err=%v", err)
	}
	if code := e.status(http.MethodGet, "/api/transactions/"+strconv.FormatInt(txID, 10)+"/attachments", ""); code != 404 {
		t.Fatalf("GET attachments after deleting transaction want 404, got %d", code)
	}
}

func TestTransactionAttachmentsRejectInvalidInput(t *testing.T) {
	e := newEnv(t)
	e.makeAsset("微信", "电子钱包", 500)
	txID := createTestTransaction(t, e, "微信")
	txPath := "/api/transactions/" + strconv.FormatInt(txID, 10) + "/attachments"

	if code := e.status(http.MethodPost, "/api/transactions/999999/attachments", `{"paths":["`+filepath.ToSlash("x")+`"]}`); code != 404 {
		t.Fatalf("nonexistent transaction want 404, got %d", code)
	}
	if code := e.status(http.MethodPost, txPath, `{"paths":[]}`); code != 422 {
		t.Fatalf("empty paths want 422, got %d", code)
	}
	missingBody, _ := json.Marshal(map[string]any{"paths": []string{filepath.Join(t.TempDir(), "missing.jpg")}})
	if code := e.status(http.MethodPost, txPath, string(missingBody)); code != 400 {
		t.Fatalf("missing file want 400, got %d", code)
	}

	oversize := filepath.Join(t.TempDir(), "big.pdf")
	f, err := os.Create(oversize)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(service.MaxAttachmentBytes + 1); err != nil {
		f.Close()
		t.Fatal(err)
	}
	_ = f.Close()
	bigBody, _ := json.Marshal(map[string]any{"paths": []string{oversize}})
	if code := e.status(http.MethodPost, txPath, string(bigBody)); code != 422 {
		t.Fatalf("oversized file want 422, got %d", code)
	}

	got := decodeList(t, e.ok(http.MethodGet, txPath, ""))
	if len(got) != 0 {
		t.Fatalf("failed uploads should not leave attachments, got %d", len(got))
	}
	entries, err := os.ReadDir(e.srv.Svc.Paths.AttachmentsDir())
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("failed uploads should not leave files, got %d", len(entries))
	}
}
