package service

import (
	"database/sql"
	"strings"

	"accountbook/internal/models"
)

func normalizeBalanceAnchor(s string) string {
	s = strings.TrimSpace(strings.ReplaceAll(s, "T", " "))
	if s == "" {
		return ""
	}
	if t, ok := models.ParseDB(s); ok {
		return t.Format("2006-01-02 15:04:05")
	}
	if len(s) >= 19 {
		return s[:19]
	}
	return s
}

// transactionNet 计算某资产账户下全部明细的净变动（收入为正、支出为负）。
func transactionNet(q querier, assetName string) (float64, error) {
	rows, err := q.Query(`SELECT kind, amount FROM transactions WHERE channel = ?`, assetName)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	net := 0.0
	for rows.Next() {
		var kind string
		var amount float64
		if err := rows.Scan(&kind, &amount); err != nil {
			return 0, err
		}
		if kind == "income" {
			net = round2(net + round2(amount))
		} else {
			net = round2(net - round2(amount))
		}
	}
	return net, rows.Err()
}

// transactionNetAfter 只统计记账时间严格晚于 anchor 的明细净变动。
// 设置余额之前的明细视为已被余额快照吸收，不影响后续余额。
func transactionNetAfter(q querier, assetName, anchor string) (float64, error) {
	rows, err := q.Query(`SELECT kind, amount, date, COALESCE(time, ''), COALESCE(created_at, '') FROM transactions WHERE channel = ?`, assetName)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	net := 0.0
	for rows.Next() {
		var kind, date, txTime, createdAt string
		var amount float64
		if err := rows.Scan(&kind, &amount, &date, &txTime, &createdAt); err != nil {
			return 0, err
		}
		occurred := normalizeBalanceAnchor(models.TxOccurredAt(date, txTime, createdAt))
		if occurred <= anchor {
			continue
		}
		if kind == "income" {
			net = round2(net + round2(amount))
		} else {
			net = round2(net - round2(amount))
		}
	}
	return net, rows.Err()
}

// rebuildAssetLedger 按余额锚点与锚点之后的明细重新计算资产余额。
// 资产流水直接查询 transactions；这里只校准 assets.balance。
func rebuildAssetLedger(q querier, assetID int64) error {
	var assetName string
	var assetBalance float64
	var balancePending int
	var opening sql.NullFloat64
	var anchorRaw sql.NullString
	err := q.QueryRow(`SELECT name, balance, COALESCE(balance_pending, 0), sync_opening_balance, balance_set_at FROM assets WHERE id = ?`, assetID).
		Scan(&assetName, &assetBalance, &balancePending, &opening, &anchorRaw)
	if err == sql.ErrNoRows {
		return nil
	}
	if err != nil {
		return err
	}
	if balancePending != 0 {
		return nil
	}
	anchor := normalizeBalanceAnchor(anchorRaw.String)
	if !anchorRaw.Valid || anchor == "" {
		// 尚未记录的旧账户：以当前余额和当前时刻建立锚点，余额保持不变。
		anchor = normalizeBalanceAnchor(models.NowDB())
		if _, err := q.Exec(`UPDATE assets SET sync_opening_balance = ?, sync_manual_delta = 0, balance_set_at = ? WHERE id = ?`,
			round2(assetBalance), anchor, assetID); err != nil {
			return err
		}
		return nil
	}
	txNet, err := transactionNetAfter(q, assetName, anchor)
	if err != nil {
		return err
	}
	base := round2(opening.Float64)
	if !opening.Valid {
		base = round2(round2(assetBalance) - txNet)
	}
	finalBalance := round2(base + txNet)
	if round2(assetBalance) != finalBalance || !opening.Valid || round2(opening.Float64) != base || anchorRaw.String != anchor {
		if _, err := q.Exec(`UPDATE assets SET balance = ?, sync_opening_balance = ?, sync_manual_delta = 0, balance_set_at = ? WHERE id = ?`,
			finalBalance, base, anchor, assetID); err != nil {
			return err
		}
	}
	return nil
}

// fillMissingAssetOpeningBalances 为尚无余额锚点的非待设置资产以当前余额建立锚点（余额不变）。
func fillMissingAssetOpeningBalances(q querier) error {
	now := normalizeBalanceAnchor(models.NowDB())
	_, err := q.Exec(`UPDATE assets SET sync_opening_balance = balance, sync_manual_delta = 0, balance_set_at = ? `+
		`WHERE COALESCE(balance_pending, 0) = 0 AND (balance_set_at IS NULL OR TRIM(balance_set_at) = '')`, now)
	return err
}

func rebuildAssetLedgerByName(q querier, name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil
	}
	var id int64
	err := q.QueryRow(`SELECT id FROM assets WHERE name = ?`, name).Scan(&id)
	if err == sql.ErrNoRows {
		return nil
	}
	if err != nil {
		return err
	}
	return rebuildAssetLedger(q, id)
}

func rebuildAssetLedgersForNames(q querier, names ...string) error {
	seen := map[string]bool{}
	for _, name := range names {
		name = strings.TrimSpace(name)
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		if err := rebuildAssetLedgerByName(q, name); err != nil {
			return err
		}
	}
	return nil
}

func rebuildAllAssetLedgers(q querier) error {
	rows, err := q.Query(`SELECT id FROM assets ORDER BY id`)
	if err != nil {
		return err
	}
	ids := []int64{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, id := range ids {
		if err := rebuildAssetLedger(q, id); err != nil {
			return err
		}
	}
	return nil
}
