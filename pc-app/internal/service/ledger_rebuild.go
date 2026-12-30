package service

import (
	"database/sql"
	"fmt"
	"sort"
	"strings"

	"accountbook/internal/models"
)

// 明细记账产生的资产流水（含转账/还款手续费派生明细）统一按明细当前状态重建。
func isTransactionLedgerRef(refType string) bool {
	switch strings.ToLower(strings.TrimSpace(refType)) {
	case "transaction", "transfer_fee", "repayment_fee", "sync_fee":
		return true
	}
	return false
}

func normalizeLedgerTimestamp(v string) string {
	v = strings.TrimSpace(strings.ReplaceAll(v, "T", " "))
	if len(v) >= 19 {
		return v[:19]
	}
	if len(v) == 16 {
		return v + ":00"
	}
	if len(v) == 10 {
		return v + " 00:00:00"
	}
	return v
}

func txLedgerRefReason(id int64, delta float64) string {
	return fmt.Sprintf("%d|%.2f", id, round2(delta))
}

// rebuildAssetLedger 按明细记账时间（日期+时分秒）重建指定资产的完整流水：
//   - 保留登记余额、手动调整、转账/还款本金、同步校准等非明细流水；
//   - 清理旧的明细流水（含历史撤销/修改行），按每条明细当前的日期+时间生成一条流水；
//   - 按时间升序重新串联 balance_before / balance_after，并把最终余额回写到 assets.balance。
//
// 补记过去时间的明细后，该时间之后的全部流水余额都会按新顺序重新计算。
func rebuildAssetLedger(q querier, assetID int64) error {
	var assetName, assetCreated string
	var assetBalance float64
	var balancePending int
	err := q.QueryRow(`SELECT name, balance, COALESCE(created_at, ''), COALESCE(balance_pending, 0) FROM assets WHERE id = ?`, assetID).
		Scan(&assetName, &assetBalance, &assetCreated, &balancePending)
	if err == sql.ErrNoRows {
		return nil
	}
	if err != nil {
		return err
	}
	// 账单导入自动创建、尚未填写当前余额的账户：保持余额待设置状态，不生成临时流水；
	// 用户填写余额后由 reversePendingAssetBalance 倒推期初余额并统一重建。
	if balancePending != 0 {
		return nil
	}

	type ledgerEvent struct {
		time        string
		priority    int // 0=初始余额 1=明细 2=其他保留流水
		seq         int64
		preservedID int64
		txID        int64
		change      float64
		reason      string
	}

	oldReason := map[string]string{}
	events := []ledgerEvent{}
	deleteIDs := []int64{}
	lrows, err := q.Query(`SELECT id, COALESCE(ref_type, ''), ref_id, change_amount, COALESCE(reason, ''), COALESCE(created_at, '')
		FROM asset_ledgers WHERE asset_id = ? ORDER BY id`, assetID)
	if err != nil {
		return err
	}
	for lrows.Next() {
		var id int64
		var refType, reason, createdAt string
		var refID sql.NullInt64
		var change float64
		if err := lrows.Scan(&id, &refType, &refID, &change, &reason, &createdAt); err != nil {
			lrows.Close()
			return err
		}
		if isTransactionLedgerRef(refType) {
			if refID.Valid {
				oldReason[txLedgerRefReason(refID.Int64, change)] = reason
			}
			deleteIDs = append(deleteIDs, id)
			continue
		}
		evTime := normalizeLedgerTimestamp(createdAt)
		if evTime == "" {
			evTime = normalizeLedgerTimestamp(assetCreated)
		}
		priority := 2
		if strings.Contains(reason, "初始余额") {
			priority = 0
		}
		events = append(events, ledgerEvent{
			time: evTime, priority: priority, seq: id,
			preservedID: id, change: round2(change), reason: reason,
		})
	}
	lrows.Close()
	if err := lrows.Err(); err != nil {
		return err
	}
	for _, id := range deleteIDs {
		if _, err := q.Exec(`DELETE FROM asset_ledgers WHERE id = ?`, id); err != nil {
			return err
		}
	}

	trows, err := q.Query(`SELECT id, kind, amount, category, COALESCE(note, ''), date, COALESCE(time, ''), COALESCE(created_at, ''), COALESCE(sync_derived, 0)
		FROM transactions WHERE channel = ? ORDER BY date, COALESCE(time, ''), id`, assetName)
	if err != nil {
		return err
	}
	for trows.Next() {
		var id int64
		var kind, category, note, date, txTime, createdAt string
		var amount float64
		var derived int
		if err := trows.Scan(&id, &kind, &amount, &category, &note, &date, &txTime, &createdAt, &derived); err != nil {
			trows.Close()
			return err
		}
		change := round2(amount)
		if kind != "income" {
			change = round2(-change)
		}
		reason, ok := oldReason[txLedgerRefReason(id, change)]
		if !ok || strings.TrimSpace(reason) == "" {
			if derived != 0 && strings.TrimSpace(note) != "" {
				reason = note
			} else {
				reason = category
				if strings.TrimSpace(note) != "" {
					reason = fmt.Sprintf("%s（%s）", reason, note)
				}
				if strings.TrimSpace(reason) == "" {
					if kind == "income" {
						reason = "收入记账"
					} else {
						reason = "支出记账"
					}
				}
			}
		}
		events = append(events, ledgerEvent{
			time: models.TxOccurredAt(date, txTime, createdAt), priority: 1, seq: id,
			txID: id, change: change, reason: reason,
		})
	}
	trows.Close()
	if err := trows.Err(); err != nil {
		return err
	}

	sort.SliceStable(events, func(i, j int) bool {
		a, b := events[i], events[j]
		// 初始余额是流水链起点，始终排在最前（补记更早时间的明细也不改变这一点）。
		if a.priority == 0 || b.priority == 0 {
			if a.priority != b.priority {
				return a.priority < b.priority
			}
			return a.seq < b.seq
		}
		if a.time != b.time {
			return a.time < b.time
		}
		if a.priority != b.priority {
			return a.priority < b.priority
		}
		return a.seq < b.seq
	})

	running := 0.0
	for _, ev := range events {
		before := round2(running)
		after := round2(running + ev.change)
		running = after
		if ev.preservedID > 0 {
			if _, err := q.Exec(`UPDATE asset_ledgers SET asset_name = ?, balance_before = ?, balance_after = ? WHERE id = ?`,
				assetName, before, after, ev.preservedID); err != nil {
				return err
			}
			continue
		}
		if _, err := q.Exec(`INSERT INTO asset_ledgers
			(asset_id, asset_name, change_amount, balance_before, balance_after, reason, ref_type, ref_id, created_at)
			VALUES (?, ?, ?, ?, ?, ?, 'transaction', ?, ?)`,
			assetID, assetName, ev.change, before, after, ev.reason, ev.txID, ev.time); err != nil {
			return err
		}
	}
	if round2(assetBalance) != round2(running) {
		if _, err := q.Exec(`UPDATE assets SET balance = ? WHERE id = ?`, round2(running), assetID); err != nil {
			return err
		}
	}
	return nil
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
