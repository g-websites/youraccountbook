package service

import (
	"database/sql"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/xuri/excelize/v2"

	"accountbook/internal/models"
)

const (
	wechatZeroWallet = "微信零钱"
	wechatImportNote = "微信账单导入自动创建"
)

type wechatRawRow struct {
	OccurredAt   string
	Counterparty string
	Product      string
	Direction    string
	Amount       string
	Payment      string
	OrderNo      string
}

type wechatImportRow struct {
	Date     string
	Time     string
	Kind     string
	Category string
	Channel  string
	Amount   float64
	Note     string
	OrderNo  string
}

// parseWechatDateTime 支持微信 xlsx 导出的 Excel 日期序列号（基准 1899-12-30）
// 以及常见的文本日期时间格式。
func parseWechatDateTime(raw string) (string, string, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", "", false
	}
	if v, err := strconv.ParseFloat(s, 64); err == nil {
		if math.IsNaN(v) || math.IsInf(v, 0) || v <= 0 {
			return "", "", false
		}
		days := int(math.Floor(v))
		frac := v - float64(days)
		sec := int(math.Round(frac * 86400))
		t := time.Date(1899, 12, 30, 0, 0, 0, 0, time.Local).
			AddDate(0, 0, days).
			Add(time.Duration(sec) * time.Second)
		return t.Format("2006-01-02"), t.Format("15:04:05"), true
	}
	return parseAlipayDateTime(s)
}

// normalizeWechatChannel 微信支付方式映射：
// 零钱 -> 微信零钱；所有收入统一计入微信零钱。
func normalizeWechatChannel(raw, kind string) string {
	if kind == "income" {
		return wechatZeroWallet
	}
	s := strings.TrimSpace(raw)
	if s == "" || s == "/" {
		return wechatZeroWallet
	}
	switch s {
	case "零钱", wechatZeroWallet:
		return wechatZeroWallet
	}
	return truncateRunes(s, 30)
}

func wechatKind(direction string) (string, bool) {
	switch strings.TrimSpace(direction) {
	case "支出":
		return "expense", true
	case "收入":
		return "income", true
	default:
		return "", false
	}
}

// parseWechatXLSXRows 读取微信支付账单 xlsx（账户明细导出），自动跳过前部的导出说明并定位表头行。
func parseWechatXLSXRows(path string) ([]wechatRawRow, error) {
	f, err := excelize.OpenFile(path)
	if err != nil {
		return nil, fmt.Errorf("无法读取微信账单文件，请确认选择的是微信导出的支付账单 xlsx：%v", err)
	}
	defer f.Close()

	var header []string
	var allRows [][]string
	for _, sheet := range f.GetSheetList() {
		rows, rowErr := f.GetRows(sheet, excelize.Options{RawCellValue: true})
		if rowErr != nil {
			continue
		}
		for idx, row := range rows {
			timeIdx := headerColumnIndex(row, "交易时间")
			orderIdx := headerColumnIndex(row, "交易单号")
			amountIdx := headerColumnIndex(row, "金额(元)", "金额")
			if timeIdx >= 0 && orderIdx >= 0 && amountIdx >= 0 {
				header = row
				allRows = rows[idx+1:]
				break
			}
		}
		if header != nil {
			break
		}
	}
	if header == nil {
		return nil, fmt.Errorf("未找到微信账单表头，请确认选择的是微信导出的支付账单 xlsx")
	}

	timeIdx := headerColumnIndex(header, "交易时间")
	counterpartyIdx := headerColumnIndex(header, "交易对方")
	productIdx := headerColumnIndex(header, "商品")
	directionIdx := headerColumnIndex(header, "收/支", "收支")
	amountIdx := headerColumnIndex(header, "金额(元)", "金额")
	paymentIdx := headerColumnIndex(header, "支付方式")
	orderIdx := headerColumnIndex(header, "交易单号")
	if timeIdx < 0 || counterpartyIdx < 0 || productIdx < 0 || directionIdx < 0 ||
		amountIdx < 0 || paymentIdx < 0 || orderIdx < 0 {
		return nil, fmt.Errorf("微信账单表头缺少必要列，请使用微信导出的支付账单 xlsx")
	}

	out := make([]wechatRawRow, 0, len(allRows))
	for _, record := range allRows {
		row := wechatRawRow{
			OccurredAt:   csvField(record, timeIdx),
			Counterparty: csvField(record, counterpartyIdx),
			Product:      csvField(record, productIdx),
			Direction:    csvField(record, directionIdx),
			Amount:       csvField(record, amountIdx),
			Payment:      csvField(record, paymentIdx),
			OrderNo:      csvField(record, orderIdx),
		}
		if row.OccurredAt == "" && row.OrderNo == "" && row.Amount == "" && row.Direction == "" {
			continue
		}
		out = append(out, row)
	}
	return out, nil
}

// ImportWechatBillFile 导入微信支付账单 xlsx。
// 交易单号作为唯一标识，重复行自动跳过；分类留空供用户后续补全；
// 支付方式「零钱」记为「微信零钱」，所有收入统一计入「微信零钱」。
// 对应资产账户不存在时自动创建并保持待设置余额状态。
func (s *Service) ImportWechatBillFile(path string) (*models.BillImportResult, error) {
	if s.ReadOnly {
		return nil, httpErr(403, "归档账本为只读，不能修改数据")
	}
	path = strings.TrimSpace(path)
	if path == "" {
		return nil, httpErr(400, "请选择微信支付账单 xlsx 文件")
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, httpErr(400, fmt.Sprintf("读取账单文件失败：%v", err))
	}
	if info.IsDir() {
		return nil, httpErr(400, "请选择微信支付账单 xlsx 文件")
	}
	rows, err := parseWechatXLSXRows(path)
	if err != nil {
		return nil, httpErr(400, err.Error())
	}

	result := &models.BillImportResult{
		Provider: "wechat", FileName: filepath.Base(path), Total: len(rows),
		CreatedAccounts: []string{}, ExistingAccounts: []string{},
	}
	if len(rows) == 0 {
		return result, nil
	}

	prepared := make([]wechatImportRow, 0, len(rows))
	seenOrders := map[string]bool{}
	for _, row := range rows {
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

		date, txTime, ok := parseWechatDateTime(row.OccurredAt)
		if !ok {
			result.InvalidCount++
			continue
		}
		amount, ok := parseAlipayAmount(row.Amount)
		if !ok {
			result.InvalidCount++
			continue
		}
		kind, ok := wechatKind(row.Direction)
		if !ok {
			result.InvalidCount++
			continue
		}
		prepared = append(prepared, wechatImportRow{
			Date: date, Time: txTime, Kind: kind, Category: "",
			Channel: normalizeWechatChannel(row.Payment, kind),
			Amount:  amount, Note: buildAlipayNote(row.Counterparty, row.Product),
			OrderNo: orderNo,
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
				row.Channel, inferAssetKind(row.Channel), wechatImportNote, now, assetUUID)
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
		_, err = tx.Exec(`INSERT INTO transactions
			(kind, category, channel, amount, note, date, time, created_at, sync_uuid, sync_derived, external_order_no)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 0, ?)`,
			row.Kind, row.Category, row.Channel, row.Amount, row.Note, row.Date, row.Time, occurredAt, txUUID, row.OrderNo)
		if err != nil {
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
