package service

import (
	"database/sql"
	"time"

	"accountbook/internal/models"
)

func scanAsset(row interface{ Scan(...any) error }) (*models.Asset, error) {
	var a models.Asset
	var note sql.NullString
	var pending int
	var setAt sql.NullString
	if err := row.Scan(&a.ID, &a.Name, &a.Kind, &a.Balance, &note, &a.CreatedAt, &a.SyncUUID, &pending, &setAt); err != nil {
		return nil, err
	}
	a.Note = models.NullStr(note)
	a.BalancePending = pending != 0
	if setAt.Valid {
		a.BalanceSetAt = normalizeBalanceAnchor(setAt.String)
	}
	return &a, nil
}

func assetOut(a models.Asset) models.AssetOut {
	setAt := ""
	if a.BalanceSetAt != "" {
		setAt = models.DBToSpace(a.BalanceSetAt)
	}
	return models.AssetOut{
		Name: a.Name, Kind: a.Kind, Balance: a.Balance, Note: a.Note,
		ID: a.ID, CreatedAt: models.DBToISO(a.CreatedAt), BalancePending: a.BalancePending,
		BalanceSetAt: setAt,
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
	rows, err := s.DB.Query(`SELECT id, name, kind, balance, COALESCE(note, ''), COALESCE(created_at, ''), COALESCE(sync_uuid, ''), COALESCE(balance_pending, 0), balance_set_at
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

// GetAssetLedger 对应 GET /api/assets/{id}/ledger：直接查询明细账本，不单独维护资产流水表。
func (s *Service) GetAssetLedger(assetID int64, start, end string) ([]models.AssetLedgerOut, error) {
	var assetName string
	err := s.DB.QueryRow(`SELECT name FROM assets WHERE id = ?`, assetID).Scan(&assetName)
	if err == sql.ErrNoRows {
		return nil, httpErr(404, "资产不存在")
	}
	if err != nil {
		return nil, err
	}

	query := `SELECT id, kind, amount, COALESCE(note, ''), date, COALESCE(time, ''), COALESCE(created_at, '')
		FROM transactions WHERE channel = ?`
	args := []any{assetName}
	if start != "" {
		t, err := time.ParseInLocation("2006-01-02", start, time.Local)
		if err != nil {
			return nil, httpErr(400, "开始日期格式错误")
		}
		query += ` AND date >= ?`
		args = append(args, t.Format("2006-01-02"))
	}
	if end != "" {
		t, err := time.ParseInLocation("2006-01-02", end, time.Local)
		if err != nil {
			return nil, httpErr(400, "结束日期格式错误")
		}
		query += ` AND date <= ?`
		args = append(args, t.Format("2006-01-02"))
	}
	query += ` ORDER BY date DESC, COALESCE(time, '') DESC, id DESC`
	rows, err := s.DB.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []models.AssetLedgerOut{}
	for rows.Next() {
		var txID int64
		var kind, note, date, txTime, createdAt string
		var amount float64
		if err := rows.Scan(&txID, &kind, &amount, &note, &date, &txTime, &createdAt); err != nil {
			return nil, err
		}
		change := round2(amount)
		if kind != "income" {
			change = round2(-change)
		}
		occurred := models.TxOccurredAt(date, txTime, createdAt)
		refID := txID
		out = append(out, models.AssetLedgerOut{
			ID: txID, AssetID: assetID, AssetName: assetName,
			ChangeAmount: change, Reason: note,
			RefType: "transaction", RefID: &refID, CreatedAt: models.DBToISO(occurred),
		})
	}
	return out, rows.Err()
}

// GetAssetLedgerPage 返回分页后的资产流水以及筛选范围内的变动合计。
func (s *Service) GetAssetLedgerPage(assetID int64, start, end string, page, pageSize int) (*models.AssetLedgerPageOut, error) {
	var assetName string
	err := s.DB.QueryRow(`SELECT name FROM assets WHERE id = ?`, assetID).Scan(&assetName)
	if err == sql.ErrNoRows {
		return nil, httpErr(404, "资产不存在")
	}
	if err != nil {
		return nil, err
	}
	where := ` WHERE channel = ?`
	args := []any{assetName}
	if start != "" {
		if _, err := time.ParseInLocation("2006-01-02", start, time.Local); err != nil {
			return nil, httpErr(400, "开始日期格式错误")
		}
		where += ` AND date >= ?`
		args = append(args, start)
	}
	if end != "" {
		if _, err := time.ParseInLocation("2006-01-02", end, time.Local); err != nil {
			return nil, httpErr(400, "结束日期格式错误")
		}
		where += ` AND date <= ?`
		args = append(args, end)
	}
	var total int
	var changeTotal float64
	if err := s.DB.QueryRow(`SELECT COUNT(*), COALESCE(SUM(CASE WHEN kind = 'income' THEN amount ELSE -amount END), 0) FROM transactions`+where, args...).
		Scan(&total, &changeTotal); err != nil {
		return nil, err
	}
	page, pageSize = normalizePage(page, pageSize, defaultTxPageSize)
	rows, err := s.DB.Query(`SELECT id, kind, amount, COALESCE(note, ''), date, COALESCE(time, ''), COALESCE(created_at, '')
		FROM transactions`+where+` ORDER BY date DESC, COALESCE(time, '') DESC, id DESC LIMIT ? OFFSET ?`, append(args, pageSize, (page-1)*pageSize)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []models.AssetLedgerOut{}
	for rows.Next() {
		var txID int64
		var kind, note, date, txTime, createdAt string
		var amount float64
		if err := rows.Scan(&txID, &kind, &amount, &note, &date, &txTime, &createdAt); err != nil {
			return nil, err
		}
		change := round2(amount)
		if kind != "income" {
			change = round2(-change)
		}
		occurred := models.TxOccurredAt(date, txTime, createdAt)
		refID := txID
		out = append(out, models.AssetLedgerOut{
			ID: txID, AssetID: assetID, AssetName: assetName,
			ChangeAmount: change, Reason: note,
			RefType: "transaction", RefID: &refID, CreatedAt: models.DBToISO(occurred),
		})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return &models.AssetLedgerPageOut{
		Items: out, Total: total, Page: page, PageSize: pageSize,
		TotalPages: pageCount(total, pageSize), ChangeTotal: round2(changeTotal),
	}, nil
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
	pending := in.BalancePending
	initial := round2(in.Balance)
	balance := in.Balance
	var anchor any
	if pending {
		balance = 0
		initial = 0
		anchor = nil
	} else {
		anchor = normalizeBalanceAnchor(now)
	}
	assetUUID := newUUID()
	res, err := tx.Exec(`INSERT INTO assets (name, kind, balance, note, created_at, sync_uuid, sync_opening_balance, sync_manual_delta, balance_pending, balance_set_at) VALUES (?, ?, ?, ?, ?, ?, ?, 0, ?, ?)`,
		name, in.Kind, balance, in.Note, now, assetUUID, initial, boolInt(pending), anchor)
	if err != nil {
		return nil, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return nil, err
	}
	if err := recordAssetLocal(tx, assetUUID); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	out := models.AssetOut{Name: name, Kind: in.Kind, Balance: balance, Note: in.Note, ID: id, CreatedAt: models.DBToISO(now), BalancePending: pending}
	if !pending {
		out.BalanceSetAt = models.DBToSpace(normalizeBalanceAnchor(now))
	}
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
	var oldOpening sql.NullFloat64
	var oldManual float64
	item, err := scanAsset(tx.QueryRow(`SELECT id, name, kind, balance, COALESCE(note, ''), COALESCE(created_at, ''), COALESCE(sync_uuid, ''), COALESCE(balance_pending, 0), balance_set_at
		FROM assets WHERE id = ?`, id))
	if err == nil {
		err = tx.QueryRow(`SELECT sync_opening_balance, COALESCE(sync_manual_delta, 0) FROM assets WHERE id = ?`, id).Scan(&oldOpening, &oldManual)
	}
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
	oldPending := item.BalancePending
	newPending := in.BalancePending
	nowAnchor := normalizeBalanceAnchor(models.NowDB())
	// 与 1.0 一致：模型字段原样落库（名称以去空格后的值做级联判断）
	if _, err := tx.Exec(`UPDATE assets SET name = ?, kind = ?, balance = ?, note = ? WHERE id = ?`,
		in.Name, in.Kind, in.Balance, in.Note, id); err != nil {
		return nil, err
	}
	if name != oldName {
		if _, err := tx.Exec(`UPDATE transactions SET channel = ? WHERE channel = ?`, name, oldName); err != nil {
			return nil, err
		}
		if err := renameTransactionPayloadChannels(tx, oldName, name); err != nil {
			return nil, err
		}
	}
	balancePending := oldPending
	if newPending {
		// 用户选择暂不设置余额：清空余额锚点。
		if _, err := tx.Exec(`UPDATE assets SET balance = 0, balance_pending = 1, sync_opening_balance = 0, sync_manual_delta = 0, balance_set_at = NULL WHERE id = ?`, id); err != nil {
			return nil, err
		}
		balancePending = true
	} else if oldPending || oldBalance != newBalance || item.BalanceSetAt == "" {
		// 首次设置余额或手动调整余额：记录余额锚点时间，此前明细视为已被余额吸收。
		if _, err := tx.Exec(`UPDATE assets SET balance = ?, balance_pending = 0, sync_opening_balance = ?, sync_manual_delta = 0, balance_set_at = ? WHERE id = ?`,
			newBalance, newBalance, nowAnchor, id); err != nil {
			return nil, err
		}
		balancePending = false
		if err := rebuildAssetLedger(tx, id); err != nil {
			return nil, err
		}
	}
	if err := recordAssetLocal(tx, item.SyncUUID); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	finalBalance := newBalance
	if balancePending {
		finalBalance = 0
	}
	out := models.AssetOut{Name: in.Name, Kind: in.Kind, Balance: finalBalance, Note: in.Note, ID: id, CreatedAt: models.DBToISO(item.CreatedAt), BalancePending: balancePending}
	if !balancePending {
		var setAt sql.NullString
		if err := s.DB.QueryRow(`SELECT balance_set_at FROM assets WHERE id = ?`, id).Scan(&setAt); err == nil && setAt.Valid {
			out.BalanceSetAt = models.DBToSpace(normalizeBalanceAnchor(setAt.String))
		}
	}
	return &out, nil
}

// reversePendingAssetBalance 在用户为账单导入自动创建的账户填写当前余额后，
// 用「当前余额 - 全部明细净变动 - 其他已保留流水净变动」倒推期初基准，
// 再按记账时间排序重建全部明细流水，使最终余额正好等于用户输入值。
func reversePendingAssetBalance(q querier, assetID int64, name string, targetBalance float64) error {
	targetBalance = round2(targetBalance)
	anchor := normalizeBalanceAnchor(models.NowDB())
	if _, err := q.Exec(`UPDATE assets SET balance = ?, balance_pending = 0, sync_opening_balance = ?, sync_manual_delta = 0, balance_set_at = ? WHERE id = ?`,
		targetBalance, targetBalance, anchor, assetID); err != nil {
		return err
	}
	return rebuildAssetLedger(q, assetID)
}

func boolInt(v bool) int {
	if v {
		return 1
	}
	return 0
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
	if _, err := tx.Exec(`DELETE FROM assets WHERE id = ?`, id); err != nil {
		return err
	}
	if err := recordAssetDeleted(tx, assetUUID); err != nil {
		return err
	}
	return tx.Commit()
}
