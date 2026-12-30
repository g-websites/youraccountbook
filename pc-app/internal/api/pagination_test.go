package api

import (
	"fmt"
	"net/http"
	"testing"
)

func TestUpdateAssetWithName(t *testing.T) {
	e := newEnv(t)
	created := decodeMap(t, e.ok(http.MethodPost, "/api/assets", `{"name":"现金","kind":"现金","balance":0}`))
	id := itoa(int64(created["id"].(float64)))
	updated := decodeMap(t, e.ok(http.MethodPut, "/api/assets/"+id, `{"name":"现金账户","kind":"现金","balance":10,"note":"测试"}`))
	if updated["name"] != "现金账户" || updated["balance"].(float64) != 10 || updated["note"] != "测试" {
		t.Fatalf("unexpected updated asset: %v", updated)
	}
}

func TestTransactionChannelDateKeywordFilters(t *testing.T) {
	e := newEnv(t)
	e.ok(http.MethodPost, "/api/assets", `{"name":"现金","kind":"现金","balance":0}`)
	e.ok(http.MethodPost, "/api/assets", `{"name":"银行卡","kind":"银行卡","balance":0}`)
	e.ok(http.MethodPost, "/api/transactions", `{"kind":"expense","category":"餐饮","channel":"现金","amount":10,"note":"早餐","date":"2026-11-01","time":"08:00:00"}`)
	e.ok(http.MethodPost, "/api/transactions", `{"kind":"expense","category":"居住","channel":"银行卡","amount":100,"note":"房租","date":"2026-11-15","time":"09:00:00"}`)
	e.ok(http.MethodPost, "/api/transactions", `{"kind":"expense","category":"餐饮","channel":"现金","amount":20,"note":"晚餐","date":"2026-12-05","time":"18:00:00"}`)

	cases := []struct {
		name      string
		query     string
		wantTotal float64
	}{
		{"channel", "channel=银行卡", 1},
		{"dateRange", "start=2026-11-10&end=2026-12-01", 1},
		{"keywordChannel", "keyword=现金", 2},
		{"keywordNote", "keyword=房租", 1},
	}
	for _, tc := range cases {
		out := decodeMap(t, e.ok(http.MethodGet, "/api/transactions?page=1&page_size=50&"+tc.query, ""))
		if out["total"].(float64) != tc.wantTotal {
			t.Fatalf("%s: want total %v, got %v", tc.name, tc.wantTotal, out["total"])
		}
	}
}

func TestTransactionAndAssetLedgerPagination(t *testing.T) {
	e := newEnv(t)
	e.ok(http.MethodPost, "/api/assets", `{"name":"现金","kind":"现金","balance":0}`)
	for i := 0; i < 55; i++ {
		date := fmt.Sprintf("2026-11-%02d", i%28+1)
		e.ok(http.MethodPost, "/api/transactions", fmt.Sprintf(`{"kind":"expense","category":"餐饮","channel":"现金","amount":1,"note":"p%d","date":"%s","time":"12:00:00"}`, i, date))
	}

	first := decodeMap(t, e.ok(http.MethodGet, "/api/transactions?page=1&page_size=50", ""))
	if len(first["items"].([]any)) != 50 || first["total"].(float64) != 55 || first["total_pages"].(float64) != 2 {
		t.Fatalf("unexpected first page: total=%v pages=%v len=%d", first["total"], first["total_pages"], len(first["items"].([]any)))
	}
	second := decodeMap(t, e.ok(http.MethodGet, "/api/transactions?page=2&page_size=50", ""))
	if len(second["items"].([]any)) != 5 || second["page"].(float64) != 2 {
		t.Fatalf("unexpected second page: page=%v len=%d", second["page"], len(second["items"].([]any)))
	}

	assets := decodeList(t, e.ok(http.MethodGet, "/api/assets", ""))
	assetID := itoa(int64(assets[0].(map[string]any)["id"].(float64)))
	ledger := decodeMap(t, e.ok(http.MethodGet, "/api/assets/"+assetID+"/ledger?page=1&page_size=50", ""))
	if len(ledger["items"].([]any)) != 50 || ledger["total"].(float64) != 55 || ledger["total_pages"].(float64) != 2 {
		t.Fatalf("unexpected ledger page: total=%v pages=%v len=%d", ledger["total"], ledger["total_pages"], len(ledger["items"].([]any)))
	}
}
