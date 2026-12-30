package service

import (
	"database/sql"
	"fmt"
	"strings"
	"time"

	"accountbook/internal/models"
)

// adjustAssetBalance 兼容旧同步事件：资产余额最终由资产期初基准与明细账本重算，不再单独写流水表。
func adjustAssetBalance(q querier, channel, kind string, amount float64, reverse bool,
	reason, refType string, refID *int64, note string) error {
	return rebuildAssetLedgerByName(q, channel)
}

// adjustAssetAmount 将转账/还款本金等非明细变动并入资产期初基准并同步当前余额。
// 资产流水只展示明细账本，因此这类本金变动不再生成独立流水行，但会保留在余额基线中。
func adjustAssetAmount(q querier, assetName string, delta float64, reason, refType string) error {
	var id int64
	var balance float64
	var opening sql.NullFloat64
	err := q.QueryRow(`SELECT id, balance, sync_opening_balance FROM assets WHERE name = ?`, assetName).Scan(&id, &balance, &opening)
	if err == sql.ErrNoRows {
		return httpErr(400, fmt.Sprintf("资产账户“%s”不存在", assetName))
	}
	if err != nil {
		return err
	}
	before := round2(balance)
	delta = round2(delta)
	base := before
	if opening.Valid {
		base = opening.Float64
	}
	if _, err := q.Exec(`UPDATE assets SET balance = ?, sync_opening_balance = ?, sync_manual_delta = 0 WHERE id = ?`,
		round2(before+delta), round2(base+delta), id); err != nil {
		return err
	}
	return rebuildAssetLedger(q, id)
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

const (
	DefaultPageSize   = 50
	defaultTxPageSize = DefaultPageSize
	maxTxPageSize     = 50
)

func normalizePage(page, pageSize, defaultSize int) (int, int) {
	if page < 1 {
		page = 1
	}
	if pageSize < 1 {
		pageSize = defaultSize
	}
	if pageSize > maxTxPageSize {
		pageSize = maxTxPageSize
	}
	return page, pageSize
}

func pageCount(total, pageSize int) int {
	if total <= 0 || pageSize <= 0 {
		return 0
	}
	return (total + pageSize - 1) / pageSize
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
		conds = append(conds, "(COALESCE(note, '') LIKE ? OR category LIKE ? OR channel LIKE ?)")
		like := "%" + f.Keyword + "%"
		args = append(args, like, like, like)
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

func scanTransactionRows(rows *sql.Rows) ([]models.Transaction, error) {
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

func scanTransactions(q querier, where string, args ...any) ([]models.Transaction, error) {
	rows, err := q.Query(`SELECT id, kind, category, channel, amount, note, date, COALESCE(time, ''), COALESCE(created_at, ''), COALESCE(sync_uuid, '')
		FROM transactions`+where+` ORDER BY date DESC, COALESCE(time, '') DESC, id DESC`, args...)
	if err != nil {
		return nil, err
	}
	return scanTransactionRows(rows)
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

// ListTransactions 对应 GET /api/transactions（未传分页参数时保持全量数组兼容）。
func (s *Service) ListTransactions(f TransactionFilter) ([]models.TransactionOut, error) {
	where, args := buildTransactionWhere(f)
	items, err := scanTransactions(s.DB, where, args...)
	if err != nil {
		return nil, err
	}
	return s.transactionsOut(items)
}

// ListTransactionsPage 返回分页后的明细账本。
func (s *Service) ListTransactionsPage(f TransactionFilter, page, pageSize int) (*models.TransactionPageOut, error) {
	where, args := buildTransactionWhere(f)
	var total int
	var incomeTotal, expenseTotal float64
	if err := s.DB.QueryRow(`SELECT COUNT(*),
		COALESCE(SUM(CASE WHEN kind = 'income' THEN amount ELSE 0 END), 0),
		COALESCE(SUM(CASE WHEN kind = 'expense' THEN amount ELSE 0 END), 0)
		FROM transactions`+where, args...).Scan(&total, &incomeTotal, &expenseTotal); err != nil {
		return nil, err
	}
	page, pageSize = normalizePage(page, pageSize, defaultTxPageSize)
	rows, err := s.DB.Query(`SELECT id, kind, category, channel, amount, note, date, COALESCE(time, ''), COALESCE(created_at, ''), COALESCE(sync_uuid, '')
		FROM transactions`+where+` ORDER BY date DESC, COALESCE(time, '') DESC, id DESC LIMIT ? OFFSET ?`, append(args, pageSize, (page-1)*pageSize)...)
	if err != nil {
		return nil, err
	}
	items, err := scanTransactionRows(rows)
	if err != nil {
		return nil, err
	}
	out, err := s.transactionsOut(items)
	if err != nil {
		return nil, err
	}
	return &models.TransactionPageOut{
		Items: out, Total: total, Page: page, PageSize: pageSize, TotalPages: pageCount(total, pageSize),
		IncomeTotal: round2(incomeTotal), ExpenseTotal: round2(expenseTotal),
	}, nil
}

func (s *Service) transactionsOut(items []models.Transaction) ([]models.TransactionOut, error) {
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
	_ = item.Time == txTime
	// 资产流水直接查询明细账本，明细任何修改只需校准受影响账户余额。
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
