package service

import (
	"testing"

	"accountbook/internal/models"
)

func TestTransactionTimeRebuildsAssetLedger(t *testing.T) {
	svc := newLicenseTestService(t)
	if _, err := svc.CreateAsset(models.AssetIn{Name: "现金", Kind: "现金", Balance: 1000}); err != nil {
		t.Fatalf("CreateAsset: %v", err)
	}
	lunch, err := svc.CreateTransaction(models.TransactionIn{Kind: "expense", Category: "餐饮", Channel: "现金", Amount: 100, Date: "2026-12-28", Time: "12:00:00", Note: "午餐"})
	if err != nil {
		t.Fatalf("CreateTransaction lunch: %v", err)
	}
	if lunch.Time != "12:00:00" {
		t.Fatalf("lunch.Time = %q", lunch.Time)
	}
	if _, err := svc.CreateTransaction(models.TransactionIn{Kind: "expense", Category: "餐饮", Channel: "现金", Amount: 50, Date: "2026-12-28", Time: "18:00:00", Note: "晚餐"}); err != nil {
		t.Fatalf("CreateTransaction dinner: %v", err)
	}
	// 补记当天更早的一笔：该时间之后的午餐、晚餐流水都应重新计算。
	if _, err := svc.CreateTransaction(models.TransactionIn{Kind: "expense", Category: "餐饮", Channel: "现金", Amount: 30, Date: "2026-12-28", Time: "09:00:00", Note: "早餐"}); err != nil {
		t.Fatalf("CreateTransaction breakfast: %v", err)
	}
	assertLedgerChain(t, svc, "现金", 820, []ledgerExpect{
		{change: 1000, before: 0, after: 1000, refType: "asset"},
		{change: -30, before: 1000, after: 970, refType: "transaction"},
		{change: -100, before: 970, after: 870, refType: "transaction"},
		{change: -50, before: 870, after: 820, refType: "transaction"},
	})

	// 把午餐改到早餐之前并改金额：顺序、余额和流水条数都应保持正确且不残留撤销行。
	if _, err := svc.UpdateTransaction(lunch.ID, models.TransactionIn{Kind: "expense", Category: "餐饮", Channel: "现金", Amount: 120, Date: "2026-12-28", Time: "08:00:00", Note: "午餐"}); err != nil {
		t.Fatalf("UpdateTransaction lunch: %v", err)
	}
	assertLedgerChain(t, svc, "现金", 800, []ledgerExpect{
		{change: 1000, before: 0, after: 1000, refType: "asset"},
		{change: -120, before: 1000, after: 880, refType: "transaction"},
		{change: -30, before: 880, after: 850, refType: "transaction"},
		{change: -50, before: 850, after: 800, refType: "transaction"},
	})

	if err := svc.DeleteTransaction(lunch.ID); err != nil {
		t.Fatalf("DeleteTransaction: %v", err)
	}
	assertLedgerChain(t, svc, "现金", 920, []ledgerExpect{
		{change: 1000, before: 0, after: 1000, refType: "asset"},
		{change: -30, before: 1000, after: 970, refType: "transaction"},
		{change: -50, before: 970, after: 920, refType: "transaction"},
	})
}

type ledgerExpect struct {
	change  float64
	before  float64
	after   float64
	refType string
}

func assertLedgerChain(t *testing.T, svc *Service, asset string, wantBalance float64, want []ledgerExpect) {
	t.Helper()
	var balance float64
	if err := svc.DB.QueryRow(`SELECT balance FROM assets WHERE name = ?`, asset).Scan(&balance); err != nil {
		t.Fatalf("query asset balance: %v", err)
	}
	if round2(balance) != wantBalance {
		t.Fatalf("asset balance = %.2f, want %.2f", balance, wantBalance)
	}
	rows, err := svc.DB.Query(`SELECT l.change_amount, l.balance_before, l.balance_after, COALESCE(l.ref_type, '')
		FROM asset_ledgers l JOIN assets a ON a.id = l.asset_id
		WHERE a.name = ? ORDER BY l.id`, asset)
	if err != nil {
		t.Fatalf("query ledgers: %v", err)
	}
	defer rows.Close()
	got := []ledgerExpect{}
	for rows.Next() {
		var e ledgerExpect
		if err := rows.Scan(&e.change, &e.before, &e.after, &e.refType); err != nil {
			t.Fatalf("scan ledger: %v", err)
		}
		got = append(got, e)
	}
	if len(got) != len(want) {
		t.Fatalf("ledger count = %d, want %d: %+v", len(got), len(want), got)
	}
	for i := range want {
		if round2(got[i].change) != want[i].change || round2(got[i].before) != want[i].before ||
			round2(got[i].after) != want[i].after || got[i].refType != want[i].refType {
			t.Fatalf("ledger[%d] = %+v, want %+v", i, got[i], want[i])
		}
	}
}
