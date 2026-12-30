package service

import (
	"testing"

	"accountbook/internal/models"
)

func ledgerByAssetName(svc *Service, asset string) ([]models.AssetLedgerOut, error) {
	var id int64
	if err := svc.DB.QueryRow(`SELECT id FROM assets WHERE name = ?`, asset).Scan(&id); err != nil {
		return nil, err
	}
	rows, err := svc.GetAssetLedger(id, "0000-01-01", "9999-12-31")
	if err != nil {
		return nil, err
	}
	// GetAssetLedger returns newest first; tests assert chronological order.
	for i, j := 0, len(rows)-1; i < j; i, j = i+1, j-1 {
		rows[i], rows[j] = rows[j], rows[i]
	}
	return rows, nil
}

func TestTransactionTimeRebuildsAssetLedger(t *testing.T) {
	svc := newLicenseTestService(t)
	if _, err := svc.CreateAsset(models.AssetIn{Name: "现金", Kind: "现金", Balance: 1000}); err != nil {
		t.Fatalf("CreateAsset: %v", err)
	}
	lunch, err := svc.CreateTransaction(models.TransactionIn{Kind: "expense", Category: "餐饮", Channel: "现金", Amount: 100, Date: "2099-12-28", Time: "12:00:00", Note: "午餐"})
	if err != nil {
		t.Fatalf("CreateTransaction lunch: %v", err)
	}
	if lunch.Time != "12:00:00" {
		t.Fatalf("lunch.Time = %q", lunch.Time)
	}
	if _, err := svc.CreateTransaction(models.TransactionIn{Kind: "expense", Category: "餐饮", Channel: "现金", Amount: 50, Date: "2099-12-28", Time: "18:00:00", Note: "晚餐"}); err != nil {
		t.Fatalf("CreateTransaction dinner: %v", err)
	}
	// 补记当天更早的一笔：该时间之后的午餐、晚餐流水都应重新计算。
	if _, err := svc.CreateTransaction(models.TransactionIn{Kind: "expense", Category: "餐饮", Channel: "现金", Amount: 30, Date: "2099-12-28", Time: "09:00:00", Note: "早餐"}); err != nil {
		t.Fatalf("CreateTransaction breakfast: %v", err)
	}
	assertLedgerChain(t, svc, "现金", 820, []ledgerExpect{
		{change: -30, refType: "transaction"},
		{change: -100, refType: "transaction"},
		{change: -50, refType: "transaction"},
	})

	// 修改金额/时间：流水直接来自明细，条数与对应明细 ID 不变，余额重算。
	idsBefore := map[int64]int64{}
	collectLedgerIDs(t, svc, "现金", idsBefore)
	if _, err := svc.UpdateTransaction(lunch.ID, models.TransactionIn{Kind: "expense", Category: "餐饮", Channel: "现金", Amount: 120, Date: "2099-12-28", Time: "08:00:00", Note: "午餐"}); err != nil {
		t.Fatalf("UpdateTransaction lunch: %v", err)
	}
	idsAfter := map[int64]int64{}
	collectLedgerIDs(t, svc, "现金", idsAfter)
	if len(idsAfter) != len(idsBefore) {
		t.Fatalf("ledger count changed after amount edit: before=%d after=%d", len(idsBefore), len(idsAfter))
	}
	for refID, ledgerID := range idsBefore {
		if idsAfter[refID] != ledgerID {
			t.Fatalf("ledger id changed for transaction %d: before=%d after=%d", refID, ledgerID, idsAfter[refID])
		}
	}
	assertLedgerChain(t, svc, "现金", 800, []ledgerExpect{
		{change: -120, refType: "transaction"},
		{change: -30, refType: "transaction"},
		{change: -50, refType: "transaction"},
	})

	// 仅修改备注/分类：流水条数不变，原因直接读取明细备注。
	if _, err := svc.UpdateTransaction(lunch.ID, models.TransactionIn{Kind: "expense", Category: "餐饮", Channel: "现金", Amount: 120, Date: "2099-12-28", Time: "08:00:00", Note: "午餐改"}); err != nil {
		t.Fatalf("UpdateTransaction lunch note: %v", err)
	}
	idsNote := map[int64]int64{}
	collectLedgerIDs(t, svc, "现金", idsNote)
	if len(idsNote) != len(idsBefore) {
		t.Fatalf("ledger count changed after note edit: before=%d after=%d", len(idsBefore), len(idsNote))
	}
	for refID, ledgerID := range idsBefore {
		if idsNote[refID] != ledgerID {
			t.Fatalf("ledger id changed for transaction %d after note edit: before=%d after=%d", refID, ledgerID, idsNote[refID])
		}
	}
	ledgers, err := ledgerByAssetName(svc, "现金")
	if err != nil {
		t.Fatalf("query ledger: %v", err)
	}
	noteReason := ""
	for _, row := range ledgers {
		if row.ID == lunch.ID {
			noteReason = row.Reason
		}
	}
	if noteReason != "午餐改" {
		t.Fatalf("ledger reason = %q, want note %q", noteReason, "午餐改")
	}
	if _, err := svc.UpdateTransaction(lunch.ID, models.TransactionIn{Kind: "expense", Category: "交通", Channel: "现金", Amount: 120, Date: "2099-12-28", Time: "08:00:00", Note: "午餐改"}); err != nil {
		t.Fatalf("UpdateTransaction lunch category: %v", err)
	}
	ledgers, err = ledgerByAssetName(svc, "现金")
	if err != nil {
		t.Fatalf("query ledger after category: %v", err)
	}
	noteReason = ""
	for _, row := range ledgers {
		if row.ID == lunch.ID {
			noteReason = row.Reason
		}
	}
	if noteReason != "午餐改" {
		t.Fatalf("ledger reason after category = %q, want note %q", noteReason, "午餐改")
	}

	if err := svc.DeleteTransaction(lunch.ID); err != nil {
		t.Fatalf("DeleteTransaction: %v", err)
	}
	assertLedgerChain(t, svc, "现金", 920, []ledgerExpect{
		{change: -30, refType: "transaction"},
		{change: -50, refType: "transaction"},
	})
}

// collectLedgerIDs 记录「明细 ID -> 资产流水 ID」映射；新架构下流水直接由明细派生，ID 即明细 ID。
func collectLedgerIDs(t *testing.T, svc *Service, asset string, out map[int64]int64) {
	t.Helper()
	rows, err := svc.DB.Query(`SELECT id FROM transactions WHERE channel = ?`, asset)
	if err != nil {
		t.Fatalf("query ledger ids: %v", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			t.Fatalf("scan ledger id: %v", err)
		}
		out[id] = id
	}
}

type ledgerExpect struct {
	change  float64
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
	rows, err := ledgerByAssetName(svc, asset)
	if err != nil {
		t.Fatalf("query ledgers: %v", err)
	}
	got := make([]ledgerExpect, 0, len(rows))
	for _, row := range rows {
		got = append(got, ledgerExpect{change: row.ChangeAmount, refType: row.RefType})
	}
	if len(got) != len(want) {
		t.Fatalf("ledger count = %d, want %d: %+v", len(got), len(want), got)
	}
	for i := range want {
		if round2(got[i].change) != want[i].change || got[i].refType != want[i].refType {
			t.Fatalf("ledger[%d] = %+v, want %+v", i, got[i], want[i])
		}
	}
}
