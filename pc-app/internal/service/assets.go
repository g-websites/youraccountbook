package service

import (
	"database/sql"
	"strings"
	"time"

	"accountbook/internal/models"
)

func scanAsset(row interface{ Scan(...any) error }) (*models.Asset, error) {
	var a models.Asset
	var note sql.NullString
	var pending int
	if err := row.Scan(&a.ID, &a.Name, &a.Kind, &a.Balance, &note, &a.CreatedAt, &a.SyncUUID, &pending); err != nil {
		return nil, err
	}
	a.Note = models.NullStr(note)
	a.BalancePending = pending != 0
	return &a, nil
}

func assetOut(a models.Asset) models.AssetOut {
	return models.AssetOut{
		Name: a.Name, Kind: a.Kind, Balance: a.Balance, Note: a.Note,
		ID: a.ID, CreatedAt: models.DBToISO(a.CreatedAt), BalancePending: a.BalancePending,
	}
}

func validateAssetIn(in models.AssetIn) error {
	if err := validateStrLen("name", in.Name, 1, 50); err != nil {
		return err
	}
	if err := validateStrLen("kind", in.Kind, 1, 30); err != nil {
		return err
	}
	if err := validateStrLen("note", in.Note, 0, 300); err != nil {
		return err
	}
	return nil
}

// ListAssets 对应 GET /api/assets（按类型、名称排序）。
func (s *Service) ListAssets() ([]models.AssetOut, error) {
	rows, err := s.DB.Query(`SELECT id, name, kind, balance, COALESCE(note, ''), COALESCE(created_at, ''), COALESCE(sync_uuid, ''), COALESCE(balance_pending, 0)
		FROM assets ORDER BY kind, name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []models.AssetOut{}
	for rows.Next() {
		a, err := scanAsset(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, assetOut(*a))
	}
	return out, rows.Err()
}

// AssetNames 返回全部资产账户名（按名称排序，供 AI 记账提示词/校验用）。
func (s *Service) AssetNames(q querier) ([]string, error) {
	rows, err := q.Query(`SELECT name FROM assets ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	names := []string{}
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return nil, err
		}
		names = append(names, n)
	}
	return names, rows.Err()
}

// GetAssetLedger 对应 GET /api/assets/{id}/ledger。
func (s *Service) GetAssetLedger(assetID int64, start, end string) ([]models.AssetLedgerOut, error) {
	var exists int64
	err := s.DB.QueryRow(`SELECT id FROM assets WHERE id = ?`, assetID).Scan(&exists)
	if err == sql.ErrNoRows {
		return nil, httpErr(404, "资产不存在")
	}
	if err != nil {
		return nil, err
	}

	query := `SELECT id, asset_id, asset_name, change_amount, balance_before, balance_after, reason, ref_type, ref_id, COALESCE(created_at, '')
		FROM asset_ledgers WHERE asset_id = ?`
	args := []any{assetID}
	if start != "" {
		t, err := time.ParseInLocation("2006-01-02", start, time.Local)
		if err != nil {
			return nil, httpErr(400, "开始日期格式错误")
		}
		query += ` AND created_at >= ?`
		args = append(args, t.Format("2006-01-02")+" 00:00:00")
	}
	if end != "" {
		t, err := time.ParseInLocation("2006-01-02", end, time.Local)
		if err != nil {
			return nil, httpErr(400, "结束日期格式错误")
		}
		query += ` AND created_at < ?`
		args = append(args, t.AddDate(0, 0, 1).Format("2006-01-02")+" 00:00:00")
	}
	query += ` ORDER BY created_at DESC, id DESC`
	rows, err := s.DB.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []models.AssetLedgerOut{}
	for rows.Next() {
		var l models.AssetLedger
		var refID sql.NullInt64
		if err := rows.Scan(&l.ID, &l.AssetID, &l.AssetName, &l.ChangeAmount, &l.BalanceBefore, &l.BalanceAfter,
			&l.Reason, &l.RefType, &refID, &l.CreatedAt); err != nil {
			return nil, err
		}
		if refID.Valid {
			v := refID.Int64
			l.RefID = &v
		}
		out = append(out, models.AssetLedgerOut{
			ID: l.ID, AssetID: l.AssetID, AssetName: l.AssetName,
			ChangeAmount: l.ChangeAmount, BalanceBefore: l.BalanceBefore, BalanceAfter: l.BalanceAfter,
			Reason: l.Reason, RefType: l.RefType, RefID: l.RefID, CreatedAt: models.DBToISO(l.CreatedAt),
		})
	}
	return out, rows.Err()
}

// CreateAsset 对应 POST /api/assets。
func (s *Service) CreateAsset(in models.AssetIn) (*models.AssetOut, error) {
	if err := validateAssetIn(in); err != nil {
		return nil, err
	}
	name := TrimSpace(in.Name)
	if name == "" {
		return nil, httpErr(400, "账户名称不能为空")
	}
	tx, err := s.DB.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var dup int64
	err = tx.QueryRow(`SELECT id FROM assets WHERE name = ? LIMIT 1`, name).Scan(&dup)
	if err == nil {
		return nil, httpErr(400, "资产账户名称已存在")
	}
	if err != sql.ErrNoRows {
		return nil, err
	}
	now := models.NowDB()
	initial := round2(in.Balance)
	assetUUID := newUUID()
	res, err := tx.Exec(`INSERT INTO assets (name, kind, balance, note, created_at, sync_uuid, sync_opening_balance, sync_manual_delta) VALUES (?, ?, ?, ?, ?, ?, ?, 0)`,
		name, in.Kind, in.Balance, in.Note, now, assetUUID, initial)
	if err != nil {
		return nil, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return nil, err
	}
	if _, err := tx.Exec(`INSERT INTO asset_ledgers
		(asset_id, asset_name, change_amount, balance_before, balance_after, reason, ref_type, ref_id, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, name, initial, 0.0, initial, "登记资产初始余额", "asset", id, now); err != nil {
		return nil, err
	}
	if err := recordAssetLocal(tx, assetUUID); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	out := models.AssetOut{Name: name, Kind: in.Kind, Balance: in.Balance, Note: in.Note, ID: id, CreatedAt: models.DBToISO(now)}
	return &out, nil
}

// UpdateAsset 对应 PUT /api/assets/{id}。
func (s *Service) UpdateAsset(id int64, in models.AssetIn) (*models.AssetOut, error) {
	if err := validateAssetIn(in); err != nil {
		return nil, err
	}
	tx, err := s.DB.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	item, err := scanAsset(tx.QueryRow(`SELECT id, name, kind, balance, COALESCE(note, ''), COALESCE(created_at, ''), COALESCE(sync_uuid, ''), COALESCE(balance_pending, 0)
		FROM assets WHERE id = ?`, id))
	if err == sql.ErrNoRows {
		return nil, httpErr(404, "资产不存在")
	}
	if err != nil {
		return nil, err
	}
	name := TrimSpace(in.Name)
	if name == "" {
		return nil, httpErr(400, "账户名称不能为空")
	}
	var dup int64
	err = tx.QueryRow(`SELECT id FROM assets WHERE name = ? AND id != ? LIMIT 1`, name, id).Scan(&dup)
	if err == nil {
		return nil, httpErr(400, "资产账户名称已存在")
	}
	if err != sql.ErrNoRows {
		return nil, err
	}
	oldName := item.Name
	oldBalance := round2(item.Balance)
	newBalance := round2(in.Balance)
	// 与 1.0 一致：模型字段原样落库（名称以去空格后的值做级联判断）
	if _, err := tx.Exec(`UPDATE assets SET name = ?, kind = ?, balance = ?, note = ? WHERE id = ?`,
		in.Name, in.Kind, in.Balance, in.Note, id); err != nil {
		return nil, err
	}
	if name != oldName {
		if _, err := tx.Exec(`UPDATE transactions SET channel = ? WHERE channel = ?`, name, oldName); err != nil {
			return nil, err
		}
		if _, err := tx.Exec(`UPDATE asset_ledgers SET asset_name = ? WHERE asset_id = ?`, name, id); err != nil {
			return nil, err
		}
		if err := renameTransactionPayloadChannels(tx, oldName, name); err != nil {
			return nil, err
		}
	}
	balancePending := item.BalancePending
	if balancePending {
		// 账单导入自动建的账户首次填写当前余额：倒推期初余额并重建完整资产流水。
		if err := reversePendingAssetBalance(tx, id, name, newBalance); err != nil {
			return nil, err
		}
		balancePending = false
	} else if oldBalance != newBalance {
		if _, err := tx.Exec(`INSERT INTO asset_ledgers
			(asset_id, asset_name, change_amount, balance_before, balance_after, reason, ref_type, ref_id, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			id, name, round2(newBalance-oldBalance), oldBalance, newBalance, "手动调整余额", "asset", id, models.NowDB()); err != nil {
			return nil, err
		}
		if _, err := tx.Exec(`UPDATE assets SET sync_manual_delta = COALESCE(sync_manual_delta, 0) + ? WHERE id = ?`,
			round2(newBalance-oldBalance), id); err != nil {
			return nil, err
		}
	}
	if err := recordAssetLocal(tx, item.SyncUUID); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	out := models.AssetOut{Name: in.Name, Kind: in.Kind, Balance: in.Balance, Note: in.Note, ID: id, CreatedAt: models.DBToISO(item.CreatedAt), BalancePending: balancePending}
	return &out, nil
}

// reversePendingAssetBalance 在用户为账单导入自动创建的账户填写当前余额后，
// 用「当前余额 - 全部明细净变动 - 其他已保留流水净变动」倒推期初余额，
// 重建初始余额流水与按记账时间排序的全部明细流水，使最终余额正好等于用户输入值。
func reversePendingAssetBalance(q querier, assetID int64, name string, targetBalance float64) error {
	txNet := 0.0
	trows, err := q.Query(`SELECT kind, amount FROM transactions WHERE channel = ?`, name)
	if err != nil {
		return err
	}
	for trows.Next() {
		var kind string
		var amount float64
		if err := trows.Scan(&kind, &amount); err != nil {
			trows.Close()
			return err
		}
		if kind == "income" {
			txNet += amount
		} else {
			txNet -= amount
		}
	}
	trows.Close()
	if err := trows.Err(); err != nil {
		return err
	}

	otherNet := 0.0
	lrows, err := q.Query(`SELECT COALESCE(ref_type, ''), COALESCE(reason, ''), change_amount FROM asset_ledgers WHERE asset_id = ?`, assetID)
	if err != nil {
		return err
	}
	for lrows.Next() {
		var refType, reason string
		var change float64
		if err := lrows.Scan(&refType, &reason, &change); err != nil {
			lrows.Close()
			return err
		}
		if !isTransactionLedgerRef(refType) && !strings.Contains(reason, "初始余额") {
			otherNet += change
		}
	}
	lrows.Close()
	if err := lrows.Err(); err != nil {
		return err
	}

	opening := round2(targetBalance - round2(txNet) - round2(otherNet))
	var initialID int64
	err = q.QueryRow(`SELECT id FROM asset_ledgers WHERE asset_id = ? AND COALESCE(ref_type, '') = 'asset' AND COALESCE(reason, '') LIKE '%初始余额%' ORDER BY id LIMIT 1`, assetID).Scan(&initialID)
	if err == sql.ErrNoRows {
		var createdAt string
		_ = q.QueryRow(`SELECT COALESCE(created_at, '') FROM assets WHERE id = ?`, assetID).Scan(&createdAt)
		if _, err := q.Exec(`INSERT INTO asset_ledgers
			(asset_id, asset_name, change_amount, balance_before, balance_after, reason, ref_type, ref_id, created_at)
			VALUES (?, ?, ?, 0, ?, '登记资产初始余额', 'asset', ?, ?)`,
			assetID, name, opening, opening, assetID, createdAt); err != nil {
			return err
		}
	} else if err != nil {
		return err
	} else if _, err := q.Exec(`UPDATE asset_ledgers SET change_amount = ? WHERE id = ?`, opening, initialID); err != nil {
		return err
	}
	if _, err := q.Exec(`UPDATE assets SET balance = ?, balance_pending = 0, sync_opening_balance = ?, sync_manual_delta = 0 WHERE id = ?`,
		targetBalance, opening, assetID); err != nil {
		return err
	}
	return rebuildAssetLedger(q, assetID)
}

// DeleteAsset 对应 DELETE /api/assets/{id}。
func (s *Service) DeleteAsset(id int64) error {
	tx, err := s.DB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var name, assetUUID string
	err = tx.QueryRow(`SELECT name, COALESCE(sync_uuid, '') FROM assets WHERE id = ?`, id).Scan(&name, &assetUUID)
	if err == sql.ErrNoRows {
		return httpErr(404, "资产不存在")
	}
	if err != nil {
		return err
	}
	var used int64
	err = tx.QueryRow(`SELECT id FROM transactions WHERE channel = ? LIMIT 1`, name).Scan(&used)
	if err == nil {
		return httpErr(400, "该资产账户已有记账记录，不能删除；请先修改或删除相关记录")
	}
	if err != sql.ErrNoRows {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM asset_ledgers WHERE asset_id = ?`, id); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM assets WHERE id = ?`, id); err != nil {
		return err
	}
	if err := recordAssetDeleted(tx, assetUUID); err != nil {
		return err
	}
	return tx.Commit()
}
