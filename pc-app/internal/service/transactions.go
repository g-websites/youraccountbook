package service

import (
	"database/sql"
	"fmt"
	"strings"
	"time"

	"accountbook/internal/models"
)

// adjustAssetBalance 对应 1.0 adjust_asset_balance：变更资产余额并写入一条资产流水。
// reason 为空串等价于 Python None；note 非空时拼到流水原因里。
func adjustAssetBalance(q querier, channel, kind string, amount float64, reverse bool,
	reason, refType string, refID *int64, note string) error {
	var id int64
	var name string
	var balance float64
	err := q.QueryRow(`SELECT id, name, balance FROM assets WHERE name = ?`, channel).Scan(&id, &name, &balance)
	if err == sql.ErrNoRows {
		return httpErr(400, fmt.Sprintf("资产账户“%s”不存在，请先在资产台账登记该账户", channel))
	}
	if err != nil {
		return err
	}
	before := round2(balance)
	delta := amount
	if kind != "income" {
		delta = -amount
	}
	if reverse {
		delta = -delta
	}
	delta = round2(delta)
	after := round2(before + delta)
	if _, err := q.Exec(`UPDATE assets SET balance = ? WHERE id = ?`, after, id); err != nil {
		return err
	}
	action := reason
	if action == "" {
		if kind == "income" {
			action = "收入记账"
		} else {
			action = "支出记账"
		}
	}
	if note != "" {
		action = fmt.Sprintf("%s（%s）", action, note)
	}
	if reverse {
		action = "撤销" + action
	}
	_, err = q.Exec(`INSERT INTO asset_ledgers
		(asset_id, asset_name, change_amount, balance_before, balance_after, reason, ref_type, ref_id, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, name, delta, before, after, action, refType, refID, models.NowDB())
	return err
}

// adjustAssetAmount 对应 1.0 adjust_asset_amount：按增量调整资产并记流水（ref_id 为空）。
func adjustAssetAmount(q querier, assetName string, delta float64, reason, refType string) error {
	var id int64
	var name string
	var balance float64
	err := q.QueryRow(`SELECT id, name, balance FROM assets WHERE name = ?`, assetName).Scan(&id, &name, &balance)
	if err == sql.ErrNoRows {
		return httpErr(400, fmt.Sprintf("资产账户“%s”不存在", assetName))
	}
	if err != nil {
		return err
	}
	before := round2(balance)
	delta = round2(delta)
	after := round2(before + delta)
	if _, err := q.Exec(`UPDATE assets SET balance = ? WHERE id = ?`, after, id); err != nil {
		return err
	}
	_, err = q.Exec(`INSERT INTO asset_ledgers
		(asset_id, asset_name, change_amount, balance_before, balance_after, reason, ref_type, ref_id, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, name, delta, before, after, reason, refType, nil, models.NowDB())
	return err
}

func validateTransactionIn(in models.TransactionIn) error {
	if err := validatePattern("kind", in.Kind, "^(income|expense)$"); err != nil {
		return err
	}
	if err := validateStrLen("category", in.Category, 1, 30); err != nil {
		return err
	}
	if err := validateStrLen("channel", in.Channel, 1, 30); err != nil {
		return err
	}
	if !(in.Amount > 0) {
		return httpErr(422, "amount: 必须大于 0")
	}
	if err := validateStrLen("note", in.Note, 0, 300); err != nil {
		return err
	}
	if in.Date == "" {
		return httpErr(422, "date: 字段必填")
	}
	if strings.TrimSpace(in.Time) != "" {
		if _, ok := models.NormalizeTimeOfDay(in.Time); !ok {
			return httpErr(422, "time: 格式应为 HH:mm:ss")
		}
	}
	return nil
}

func resolveTransactionTime(inTime, date, oldDate, oldTime, oldCreatedAt string) string {
	if strings.TrimSpace(inTime) != "" {
		if t, ok := models.NormalizeTimeOfDay(inTime); ok {
			return t
		}
	}
	if strings.TrimSpace(oldTime) != "" {
		if t, ok := models.NormalizeTimeOfDay(oldTime); ok && t != "" {
			return t
		}
	}
	if strings.TrimSpace(oldCreatedAt) != "" {
		return models.TimePartDB(oldCreatedAt)
	}
	if strings.TrimSpace(date) == todayISO() {
		return models.NowTimeDB()
	}
	return "00:00:00"
}

func requireAssetChannel(q querier, channel string) error {
	var id int64
	err := q.QueryRow(`SELECT id FROM assets WHERE name = ?`, channel).Scan(&id)
	if err == sql.ErrNoRows {
		return httpErr(400, fmt.Sprintf("资产账户“%s”不存在，请先在资产台账登记该账户", channel))
	}
	return err
}

// CreateTransaction 对应 POST /api/transactions。
func (s *Service) CreateTransaction(in models.TransactionIn) (*models.TransactionOut, error) {
	if err := validateTransactionIn(in); err != nil {
		return nil, err
	}
	tx, err := s.DB.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if err := requireAssetChannel(tx, in.Channel); err != nil {
		return nil, err
	}
	now := models.NowDB()
	txUUID := newUUID()
	txTime := resolveTransactionTime(in.Time, in.Date, "", "", "")
	res, err := tx.Exec(`INSERT INTO transactions (kind, category, channel, amount, note, date, time, created_at, sync_uuid)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		in.Kind, in.Category, in.Channel, in.Amount, in.Note, in.Date, txTime, now, txUUID)
	if err != nil {
		return nil, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return nil, err
	}
	if err := rebuildAssetLedgerByName(tx, in.Channel); err != nil {
		return nil, err
	}
	if err := recordTransactionLocal(tx, txUUID, "upsert"); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return &models.TransactionOut{
		Kind: in.Kind, Category: in.Category, Channel: in.Channel, Amount: in.Amount,
		Note: in.Note, Date: in.Date, Time: txTime, ID: id, CreatedAt: models.DBToISO(now),
		Attachments: []models.AttachmentOut{},
	}, nil
}

// TransactionFilter 对应 GET /api/transactions 的查询参数。
type TransactionFilter struct {
	Kind     string
	Category string
	Channel  string
	Start    string
	End      string
	Keyword  string
	Period   string
	DateKey  string
}

func monthRange(dateKey string) (string, string, bool) {
	// dateKey 形如 YYYY-MM 或 YYYY-MM-DD，取前 7 位
	if len(dateKey) < 7 {
		return "", "", false
	}
	start := dateKey[:7] + "-01"
	t, err := time.ParseInLocation("2006-01-02", start, time.Local)
	if err != nil {
		return "", "", false
	}
	endObj := time.Date(t.Year(), t.Month()+1, 1, 0, 0, 0, 0, time.Local).AddDate(0, 0, -1)
	return start, endObj.Format("2006-01-02"), true
}

func buildTransactionWhere(f TransactionFilter) (string, []any) {
	conds := []string{}
	args := []any{}
	if f.Kind != "" && f.Kind != "all" {
		conds = append(conds, "kind = ?")
		args = append(args, f.Kind)
	}
	if f.Category != "" && f.Category != "all" {
		conds = append(conds, "category = ?")
		args = append(args, f.Category)
	}
	if f.Channel != "" && f.Channel != "all" {
		conds = append(conds, "channel = ?")
		args = append(args, f.Channel)
	}
	if f.Start != "" {
		conds = append(conds, "date >= ?")
		args = append(args, f.Start)
	}
	if f.End != "" {
		conds = append(conds, "date <= ?")
		args = append(args, f.End)
	}
	if f.Keyword != "" {
		conds = append(conds, "note LIKE ?")
		args = append(args, "%"+f.Keyword+"%")
	}
	if (f.Period == "day" || f.Period == "month" || f.Period == "year") && f.DateKey != "" {
		var rs, re string
		switch f.Period {
		case "day":
			rs, re = f.DateKey, f.DateKey
		case "month":
			var ok bool
			rs, re, ok = monthRange(f.DateKey)
			if !ok {
				rs, re = "", ""
			}
		default:
			rs, re = f.DateKey[:minInt(4, len(f.DateKey))]+"-01-01", f.DateKey[:minInt(4, len(f.DateKey))]+"-12-31"
		}
		if rs != "" {
			conds = append(conds, "date >= ?", "date <= ?")
			args = append(args, rs, re)
		}
	}
	if len(conds) == 0 {
		return "", args
	}
	return " WHERE " + strings.Join(conds, " AND "), args
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func scanTransactions(q querier, where string, args ...any) ([]models.Transaction, error) {
	rows, err := q.Query(`SELECT id, kind, category, channel, amount, note, date, COALESCE(time, ''), COALESCE(created_at, ''), COALESCE(sync_uuid, '')
		FROM transactions`+where+` ORDER BY date DESC, COALESCE(time, '') DESC, id DESC`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []models.Transaction{}
	for rows.Next() {
		var t models.Transaction
		var note sql.NullString
		if err := rows.Scan(&t.ID, &t.Kind, &t.Category, &t.Channel, &t.Amount, &note, &t.Date, &t.Time, &t.CreatedAt, &t.SyncUUID); err != nil {
			return nil, err
		}
		t.Note = models.NullStr(note)
		items = append(items, t)
	}
	return items, rows.Err()
}

func transactionOut(t models.Transaction, atts []models.AttachmentOut) models.TransactionOut {
	if atts == nil {
		atts = []models.AttachmentOut{}
	}
	return models.TransactionOut{
		Kind: t.Kind, Category: t.Category, Channel: t.Channel, Amount: t.Amount,
		Note: t.Note, Date: t.Date, Time: t.Time, ID: t.ID, CreatedAt: models.DBToISO(t.CreatedAt),
		Attachments: atts,
	}
}

// ListTransactions 对应 GET /api/transactions。
func (s *Service) ListTransactions(f TransactionFilter) ([]models.TransactionOut, error) {
	where, args := buildTransactionWhere(f)
	items, err := scanTransactions(s.DB, where, args...)
	if err != nil {
		return nil, err
	}
	attMap, err := allAttachments(s.DB)
	if err != nil {
		return nil, err
	}
	out := make([]models.TransactionOut, 0, len(items))
	for _, it := range items {
		out = append(out, transactionOut(it, attMap[it.ID]))
	}
	return out, nil
}

// ListTransactionRows 返回筛选后的原始行（供导出复用）。
func (s *Service) ListTransactionRows(f TransactionFilter) ([]models.Transaction, error) {
	where, args := buildTransactionWhere(f)
	return scanTransactions(s.DB, where, args...)
}

func getTransaction(q querier, id int64) (*models.Transaction, error) {
	var t models.Transaction
	var note sql.NullString
	err := q.QueryRow(`SELECT id, kind, category, channel, amount, note, date, COALESCE(time, ''), COALESCE(created_at, ''), COALESCE(sync_uuid, '')
		FROM transactions WHERE id = ?`, id).
		Scan(&t.ID, &t.Kind, &t.Category, &t.Channel, &t.Amount, &note, &t.Date, &t.Time, &t.CreatedAt, &t.SyncUUID)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	t.Note = models.NullStr(note)
	return &t, nil
}

// UpdateTransaction 对应 PUT /api/transactions/{id}。
func (s *Service) UpdateTransaction(id int64, in models.TransactionIn) (*models.TransactionOut, error) {
	if err := validateTransactionIn(in); err != nil {
		return nil, err
	}
	tx, err := s.DB.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	item, err := getTransaction(tx, id)
	if err != nil {
		return nil, err
	}
	if item == nil {
		return nil, httpErr(404, "记录不存在")
	}
	if err := requireAssetChannel(tx, in.Channel); err != nil {
		return nil, err
	}
	txTime := resolveTransactionTime(in.Time, in.Date, item.Date, item.Time, item.CreatedAt)
	if _, err := tx.Exec(`UPDATE transactions SET kind = ?, category = ?, channel = ?, amount = ?, note = ?, date = ?, time = ? WHERE id = ?`,
		in.Kind, in.Category, in.Channel, in.Amount, in.Note, in.Date, txTime, id); err != nil {
		return nil, err
	}
	if err := rebuildAssetLedgersForNames(tx, item.Channel, in.Channel); err != nil {
		return nil, err
	}
	if err := recordTransactionLocal(tx, item.SyncUUID, "upsert"); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	updated := &models.Transaction{
		ID: item.ID, Kind: in.Kind, Category: in.Category, Channel: in.Channel,
		Amount: in.Amount, Note: in.Note, Date: in.Date, Time: txTime, CreatedAt: item.CreatedAt, SyncUUID: item.SyncUUID,
	}
	atts, err := listAttachments(s.DB, id)
	if err != nil {
		return nil, err
	}
	out := transactionOut(*updated, atts)
	return &out, nil
}

// DeleteTransaction 对应 DELETE /api/transactions/{id}。
func (s *Service) DeleteTransaction(id int64) error {
	tx, err := s.DB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	item, err := getTransaction(tx, id)
	if err != nil {
		return err
	}
	if item == nil {
		return httpErr(404, "记录不存在")
	}
	storedAtts, err := deleteAttachmentsForTransaction(tx, id)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM transactions WHERE id = ?`, id); err != nil {
		return err
	}
	if err := rebuildAssetLedgerByName(tx, item.Channel); err != nil {
		return err
	}
	if err := recordTransactionLocal(tx, item.SyncUUID, "delete"); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.removeAttachmentFiles(storedAtts)
	return nil
}
