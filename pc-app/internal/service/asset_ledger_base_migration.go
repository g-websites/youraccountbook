package service

import (
	"database/sql"

	"accountbook/internal/models"
)

const assetLedgerTableDroppedKey = "asset_ledger_table_dropped_v1"

// migrateAssetLedgerBaseV1 兼容旧版本：
// 新版本资产流水直接由 transactions 实时查询，不再维护 asset_ledgers 表。
// 升级时把旧表中非明细流水（转账/还款本金等）的净额并入资产期初基准，
// 保证资产余额不变，然后删除 asset_ledgers 表。
func (s *Service) migrateAssetLedgerBaseV1() error {
	tx, err := s.DB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var tableName string
	err = tx.QueryRow(`SELECT name FROM sqlite_master WHERE type = 'table' AND name = 'asset_ledgers'`).Scan(&tableName)
	if err == sql.ErrNoRows {
		_ = upsertSetting(tx, assetLedgerTableDroppedKey, "1")
		return tx.Commit()
	}
	if err != nil {
		return err
	}

	type assetRow struct {
		id      int64
		name    string
		balance float64
		manual  float64
		pending int
	}
	rows, err := tx.Query(`SELECT id, name, balance, COALESCE(sync_manual_delta, 0), COALESCE(balance_pending, 0) FROM assets ORDER BY id`)
	if err != nil {
		return err
	}
	list := []assetRow{}
	for rows.Next() {
		var a assetRow
		if err := rows.Scan(&a.id, &a.name, &a.balance, &a.manual, &a.pending); err != nil {
			rows.Close()
			return err
		}
		list = append(list, a)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, a := range list {
		if a.pending != 0 {
			continue
		}
		txNet, err := transactionNet(tx, a.name)
		if err != nil {
			return err
		}
		// 旧余额包含了明细净变动以及转账/还款等非明细影响，扣掉明细净变动即为新的期初基准。
		opening := round2(round2(a.balance) - txNet)
		if _, err := tx.Exec(`UPDATE assets SET sync_opening_balance = ?, sync_manual_delta = 0 WHERE id = ?`, opening, a.id); err != nil {
			return err
		}
	}

	if _, err := tx.Exec(`DROP TABLE IF EXISTS asset_ledgers`); err != nil {
		return err
	}
	if err := rebuildAllAssetLedgers(tx); err != nil {
		return err
	}
	if err := upsertSetting(tx, assetLedgerTableDroppedKey, "1"); err != nil {
		return err
	}
	return tx.Commit()
}

// migrateBalanceAnchorV1 为旧账户建立「余额设置时间」锚点：
// 当前余额视为此刻的余额快照，此后只有记账时间晚于此刻的明细才影响余额；
// 过去补记的明细不再改变余额，旧余额保持不变。
func (s *Service) migrateBalanceAnchorV1() error {
	tx, err := s.DB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := normalizeBalanceAnchor(models.NowDB())
	res, err := tx.Exec(`UPDATE assets SET sync_opening_balance = balance, sync_manual_delta = 0, balance_set_at = ?
		WHERE COALESCE(balance_pending, 0) = 0 AND (balance_set_at IS NULL OR TRIM(balance_set_at) = '')`, now)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n > 0 {
		if err := rebuildAllAssetLedgers(tx); err != nil {
			return err
		}
	}
	return tx.Commit()
}
