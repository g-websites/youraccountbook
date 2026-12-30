package service

import (
	"bytes"
	"database/sql"
	"encoding/csv"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/transform"

	"accountbook/internal/models"
)

const (
	alipayAccountBalance = "支付宝账户余额"
	alipayImportNote     = "支付宝账单导入自动创建"
)

type alipayRawRow struct {
	OccurredAt   string
	Category     string
	Counterparty string
	Product      string
	Direction    string
	Amount       string
	Payment      string
	Status       string
	OrderNo      string
}

type alipayImportRow struct {
	Date     string
	Time     string
	Kind     string
	Category string
	Channel  string
	Amount   float64
	Note     string
	OrderNo  string
}

func decodeAlipayCSV(data []byte) (string, error) {
	data = bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF})
	if utf8.Valid(data) {
		return string(data), nil
	}
	decoded, _, err := transform.Bytes(simplifiedchinese.GB18030.NewDecoder(), data)
	if err != nil {
		return "", err
	}
	decoded = bytes.TrimPrefix(decoded, []byte{0xEF, 0xBB, 0xBF})
	return string(decoded), nil
}

func headerColumnIndex(header []string, names ...string) int {
	normalized := map[string]int{}
	for i, h := range header {
		key := strings.ReplaceAll(strings.TrimSpace(strings.TrimPrefix(h, "\ufeff")), " ", "")
		normalized[key] = i
	}
	for _, name := range names {
		if idx, ok := normalized[name]; ok {
			return idx
		}
	}
	return -1
}

func csvField(record []string, idx int) string {
	if idx < 0 || idx >= len(record) {
		return ""
	}
	return strings.TrimSpace(record[idx])
}

// parseAlipayCSVRows 读取支付宝导出的交易明细 CSV（GBK/GB18030 或 UTF-8），
// 自动跳过导出说明行并定位表头，返回原始数据行。
func parseAlipayCSVRows(raw []byte) ([]alipayRawRow, error) {
	text, err := decodeAlipayCSV(raw)
	if err != nil {
		return nil, fmt.Errorf("无法识别账单文件编码")
	}
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	lines := strings.Split(text, "\n")
	headerLine := -1
	for i, line := range lines {
		clean := strings.TrimSpace(strings.TrimPrefix(line, "\ufeff"))
		if strings.Contains(clean, "交易时间") && strings.Contains(clean, "金额") && strings.Contains(clean, "交易订单号") {
			headerLine = i
			break
		}
	}
	if headerLine < 0 {
		return nil, fmt.Errorf("未找到支付宝账单表头，请确认选择的是支付宝导出的交易明细 CSV")
	}

	reader := csv.NewReader(strings.NewReader(strings.Join(lines[headerLine:], "\n")))
	reader.FieldsPerRecord = -1
	reader.LazyQuotes = true
	reader.TrimLeadingSpace = false
	header, err := reader.Read()
	if err != nil {
		return nil, fmt.Errorf("读取表头失败：%v", err)
	}
	timeIdx := headerColumnIndex(header, "交易时间")
	categoryIdx := headerColumnIndex(header, "交易分类")
	counterpartyIdx := headerColumnIndex(header, "交易对方")
	productIdx := headerColumnIndex(header, "商品说明")
	directionIdx := headerColumnIndex(header, "收/支", "收支")
	amountIdx := headerColumnIndex(header, "金额")
	paymentIdx := headerColumnIndex(header, "收/付款方式", "收付款方式")
	statusIdx := headerColumnIndex(header, "交易状态")
	orderIdx := headerColumnIndex(header, "交易订单号")
	if timeIdx < 0 || categoryIdx < 0 || counterpartyIdx < 0 || productIdx < 0 || directionIdx < 0 ||
		amountIdx < 0 || paymentIdx < 0 || statusIdx < 0 || orderIdx < 0 {
		return nil, fmt.Errorf("账单表头缺少必要列，请使用支付宝导出的交易明细 CSV")
	}

	out := []alipayRawRow{}
	for {
		record, readErr := reader.Read()
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return nil, fmt.Errorf("CSV 解析失败：%v", readErr)
		}
		row := alipayRawRow{
			OccurredAt:   csvField(record, timeIdx),
			Category:     csvField(record, categoryIdx),
			Counterparty: csvField(record, counterpartyIdx),
			Product:      csvField(record, productIdx),
			Direction:    csvField(record, directionIdx),
			Amount:       csvField(record, amountIdx),
			Payment:      csvField(record, paymentIdx),
			Status:       csvField(record, statusIdx),
			OrderNo:      csvField(record, orderIdx),
		}
		if row.OccurredAt == "" && row.OrderNo == "" && row.Amount == "" {
			continue
		}
		out = append(out, row)
	}
	return out, nil
}

func parseAlipayAmount(raw string) (float64, bool) {
	s := strings.TrimSpace(raw)
	s = strings.NewReplacer(",", "", "，", "", "¥", "", "￥", "", " ", "", "\t", "").Replace(s)
	if s == "" {
		return 0, false
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v <= 0 {
		return 0, false
	}
	return round2(v), true
}

func parseAlipayDateTime(raw string) (string, string, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", "", false
	}
	for _, layout := range []string{"2006-01-02 15:04:05", "2006/01/02 15:04:05", "2006-01-02 15:04", "2006/01/02 15:04"} {
		if t, err := time.ParseInLocation(layout, s, time.Local); err == nil {
			return t.Format("2006-01-02"), t.Format("15:04:05"), true
		}
	}
	for _, layout := range []string{"2006-01-02", "2006/01/02"} {
		if t, err := time.ParseInLocation(layout, s, time.Local); err == nil {
			return t.Format("2006-01-02"), "00:00:00", true
		}
	}
	return "", "", false
}

// normalizeAlipayChannel 只截取收/付款方式中 & 之前的账户名：
// 余额宝写死等同支付宝账户余额；账户余额也映射为支付宝账户余额。
func normalizeAlipayChannel(raw string) string {
	s := strings.TrimSpace(raw)
	if idx := strings.IndexAny(s, "&＆"); idx >= 0 {
		s = strings.TrimSpace(s[:idx])
	}
	switch s {
	case "", "账户余额", "余额宝", alipayAccountBalance:
		return alipayAccountBalance
	}
	if strings.HasPrefix(s, "余额宝") {
		return alipayAccountBalance
	}
	return truncateRunes(s, 30)
}

func alipayKind(direction, status, category, product string) (string, bool) {
	direction = strings.TrimSpace(direction)
	switch direction {
	case "支出":
		return "expense", true
	case "收入":
		return "income", true
	case "不计收支":
		// 小荷包等账户的消费在支付宝账单中标记为「不计收支」，应作为支出；
		// 退款成功作为收入冲回，余额宝收益发放也作为收入。
		if strings.TrimSpace(status) == "退款成功" || strings.HasPrefix(strings.TrimSpace(product), "退款") ||
			strings.TrimSpace(category) == "退款" || strings.Contains(product, "收益发放") {
			return "income", true
		}
		return "expense", true
	default:
		return "", false
	}
}

func buildAlipayNote(counterparty, product string) string {
	parts := make([]string, 0, 2)
	if v := strings.TrimSpace(counterparty); v != "" {
		parts = append(parts, v)
	}
	if v := strings.TrimSpace(product); v != "" {
		parts = append(parts, v)
	}
	return truncateRunes(strings.Join(parts, " "), 300)
}

// ImportAlipayBillFile 导入支付宝导出的交易明细 CSV。
// 交易订单号作为唯一标识，重复行自动跳过；对应资产账户不存在时自动创建，
// 自动创建的账户余额保持待设置状态，用户后续手动填写当前余额时再倒推期初余额与完整流水。
func (s *Service) ImportAlipayBillFile(path string) (*models.BillImportResult, error) {
	if s.ReadOnly {
		return nil, httpErr(403, "归档账本为只读，不能修改数据")
	}
	path = strings.TrimSpace(path)
	if path == "" {
		return nil, httpErr(400, "请选择支付宝账单 CSV 文件")
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, httpErr(400, fmt.Sprintf("读取账单文件失败：%v", err))
	}
	if info.IsDir() {
		return nil, httpErr(400, "请选择支付宝账单 CSV 文件")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, httpErr(400, fmt.Sprintf("读取账单文件失败：%v", err))
	}
	rows, err := parseAlipayCSVRows(raw)
	if err != nil {
		return nil, httpErr(400, err.Error())
	}

	result := &models.BillImportResult{
		Provider: "alipay", FileName: filepath.Base(path), Total: len(rows),
		CreatedAccounts: []string{}, ExistingAccounts: []string{},
	}
	if len(rows) == 0 {
		result.InvalidCount = 0
		return result, nil
	}

	prepared := make([]alipayImportRow, 0, len(rows))
	seenOrders := map[string]bool{}
	for _, row := range rows {
		// 余额宝-自动转入在支付宝规则里属于资产内部划转；余额宝与支付宝账户余额已归为同一账户，跳过避免虚增收支。
		if strings.Contains(strings.TrimSpace(row.Product), "余额宝-自动转入") {
			result.InternalCount++
			continue
		}
		orderNo := strings.TrimSpace(row.OrderNo)
		if orderNo == "" {
			result.InvalidCount++
			continue
		}
		if seenOrders[orderNo] {
			result.DuplicateCount++
			continue
		}
		seenOrders[orderNo] = true

		date, txTime, ok := parseAlipayDateTime(row.OccurredAt)
		if !ok {
			result.InvalidCount++
			continue
		}
		amount, ok := parseAlipayAmount(row.Amount)
		if !ok {
			result.InvalidCount++
			continue
		}
		kind, ok := alipayKind(row.Direction, row.Status, row.Category, row.Product)
		if !ok {
			result.InvalidCount++
			continue
		}
		category := strings.TrimSpace(row.Category)
		if category == "" {
			category = "其他"
		}
		category = truncateRunes(category, 30)
		channel := normalizeAlipayChannel(row.Payment)
		prepared = append(prepared, alipayImportRow{
			Date: date, Time: txTime, Kind: kind, Category: category, Channel: channel,
			Amount: amount, Note: buildAlipayNote(row.Counterparty, row.Product), OrderNo: orderNo,
		})
	}
	if len(prepared) == 0 {
		return result, nil
	}

	tx, err := s.DB.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	type assetRef struct {
		id   int64
		uuid string
	}
	assetMap := map[string]assetRef{}
	arows, err := tx.Query(`SELECT id, name, COALESCE(sync_uuid, '') FROM assets ORDER BY id`)
	if err != nil {
		return nil, err
	}
	for arows.Next() {
		var id int64
		var name, uuid string
		if err := arows.Scan(&id, &name, &uuid); err != nil {
			arows.Close()
			return nil, err
		}
		if _, exists := assetMap[name]; !exists {
			assetMap[name] = assetRef{id: id, uuid: uuid}
		}
	}
	arows.Close()
	if err := arows.Err(); err != nil {
		return nil, err
	}

	createdSet := map[string]bool{}
	existingSet := map[string]bool{}
	rebuildIDs := map[string]int64{}

	for _, row := range prepared {
		var existingID int64
		err := tx.QueryRow(`SELECT id FROM transactions WHERE external_order_no = ? LIMIT 1`, row.OrderNo).Scan(&existingID)
		if err == nil {
			result.DuplicateCount++
			continue
		}
		if err != sql.ErrNoRows {
			return nil, err
		}

		asset, exists := assetMap[row.Channel]
		if !exists {
			now := models.NowDB()
			assetUUID := newUUID()
			res, err := tx.Exec(`INSERT INTO assets
				(name, kind, balance, note, created_at, sync_uuid, sync_opening_balance, sync_manual_delta, balance_pending)
				VALUES (?, ?, 0, ?, ?, ?, 0, 0, 1)`,
				row.Channel, inferAssetKind(row.Channel), alipayImportNote, now, assetUUID)
			if err != nil {
				return nil, err
			}
			id, err := res.LastInsertId()
			if err != nil {
				return nil, err
			}
			if _, err := tx.Exec(`INSERT INTO asset_ledgers
				(asset_id, asset_name, change_amount, balance_before, balance_after, reason, ref_type, ref_id, created_at)
				VALUES (?, ?, 0, 0, 0, '登记资产初始余额', 'asset', ?, ?)`, id, row.Channel, id, now); err != nil {
				return nil, err
			}
			if err := recordAssetLocal(tx, assetUUID); err != nil {
				return nil, err
			}
			asset = assetRef{id: id, uuid: assetUUID}
			assetMap[row.Channel] = asset
			if !createdSet[row.Channel] {
				createdSet[row.Channel] = true
				result.CreatedAccounts = append(result.CreatedAccounts, row.Channel)
			}
		} else if !existingSet[row.Channel] && !createdSet[row.Channel] {
			existingSet[row.Channel] = true
			result.ExistingAccounts = append(result.ExistingAccounts, row.Channel)
			rebuildIDs[row.Channel] = asset.id
		}

		txUUID := newUUID()
		occurredAt := row.Date + " " + row.Time
		res, err := tx.Exec(`INSERT INTO transactions
			(kind, category, channel, amount, note, date, time, created_at, sync_uuid, sync_derived, external_order_no)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 0, ?)`,
			row.Kind, row.Category, row.Channel, row.Amount, row.Note, row.Date, row.Time, occurredAt, txUUID, row.OrderNo)
		if err != nil {
			return nil, err
		}
		if _, err := res.LastInsertId(); err != nil {
			return nil, err
		}
		if err := recordTransactionLocal(tx, txUUID, "upsert"); err != nil {
			return nil, err
		}
		result.Imported++
		if row.Kind == "income" {
			result.IncomeCount++
		} else {
			result.ExpenseCount++
		}
	}

	for _, id := range rebuildIDs {
		if err := rebuildAssetLedger(tx, id); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return result, nil
}
