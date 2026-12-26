package service

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/xuri/excelize/v2"

	"accountbook/internal/models"
)

var (
	exportHeaderStyle  int
	exportBoldStyle    int
	exportFillStyle    int
	exportMoneyFillSty int
)

func initExportStyles(f *excelize.File) error {
	var err error
	exportHeaderStyle, err = f.NewStyle(&excelize.Style{
		Fill:      excelize.Fill{Type: "pattern", Pattern: 1, Color: []string{"3F725D"}},
		Font:      &excelize.Font{Bold: true, Color: "FFFFFF"},
		Alignment: &excelize.Alignment{Horizontal: "center"},
		Border: []excelize.Border{
			{Type: "bottom", Color: "DDE4DF", Style: 1},
		},
	})
	if err != nil {
		return err
	}
	exportBoldStyle, err = f.NewStyle(&excelize.Style{Font: &excelize.Font{Bold: true}})
	if err != nil {
		return err
	}
	exportFillStyle, err = f.NewStyle(&excelize.Style{
		Fill: excelize.Fill{Type: "pattern", Pattern: 1, Color: []string{"F2F5F3"}},
	})
	if err != nil {
		return err
	}
	exportMoneyFillSty, err = f.NewStyle(&excelize.Style{
		NumFmt: 4, // #,##0.00
		Fill:   excelize.Fill{Type: "pattern", Pattern: 1, Color: []string{"F2F5F3"}},
	})
	return err
}

func moneyStyle(f *excelize.File) (int, error) {
	return f.NewStyle(&excelize.Style{NumFmt: 4})
}

func writeStatSheet(f *excelize.File, name string, headers []string, rows [][]any, moneyStyleID int) error {
	if _, err := f.NewSheet(name); err != nil {
		return err
	}
	for i, h := range headers {
		cell, _ := excelize.CoordinatesToCellName(i+1, 1)
		if err := f.SetCellValue(name, cell, h); err != nil {
			return err
		}
		if err := f.SetCellStyle(name, cell, cell, exportHeaderStyle); err != nil {
			return err
		}
	}
	for r, row := range rows {
		for c, val := range row {
			cell, _ := excelize.CoordinatesToCellName(c+1, r+2)
			if err := f.SetCellValue(name, cell, val); err != nil {
				return err
			}
		}
	}
	lastCol, _ := excelize.ColumnNumberToName(len(headers))
	lastRow := len(rows) + 1
	if lastRow < 1 {
		lastRow = 1
	}
	if len(rows) > 0 && len(headers) > 1 {
		startCell, _ := excelize.CoordinatesToCellName(2, 2)
		endCell, _ := excelize.CoordinatesToCellName(len(headers), lastRow)
		if err := f.SetCellStyle(name, startCell, endCell, moneyStyleID); err != nil {
			return err
		}
	}
	if err := f.SetPanes(name, &excelize.Panes{
		Freeze: true, Split: false, XSplit: 0, YSplit: 1,
		TopLeftCell: "A2", ActivePane: "bottomLeft",
	}); err != nil {
		return err
	}
	if err := f.AutoFilter(name, fmt.Sprintf("A1:%s%d", lastCol, lastRow), nil); err != nil {
		return err
	}
	for i, h := range headers {
		col, _ := excelize.ColumnNumberToName(i + 1)
		w := len([]rune(h)) + 4
		if w < 14 {
			w = 14
		}
		if w > 28 {
			w = 28
		}
		if err := f.SetColWidth(name, col, col, float64(w)); err != nil {
			return err
		}
	}
	return nil
}

type statBucket struct {
	Income  float64
	Expense float64
	Balance float64
	Count   int
}

// ExportLedgerWorkbook 对应 GET /api/export/ledger：生成与 1.0 结构一致的 Excel 工作簿。
func (s *Service) ExportLedgerWorkbook(filter TransactionFilter) ([]byte, string, error) {
	items, err := s.ListTransactionRows(filter)
	if err != nil {
		return nil, "", err
	}
	f := excelize.NewFile()
	defer f.Close()
	if err := initExportStyles(f); err != nil {
		return nil, "", err
	}
	ms, err := moneyStyle(f)
	if err != nil {
		return nil, "", err
	}
	const detail = "明细"
	if err := f.SetSheetName("Sheet1", detail); err != nil {
		return nil, "", err
	}
	headers := []string{"日期", "类型", "分类", "渠道", "金额", "备注"}
	for i, h := range headers {
		cell, _ := excelize.CoordinatesToCellName(i+1, 1)
		if err := f.SetCellValue(detail, cell, h); err != nil {
			return nil, "", err
		}
		if err := f.SetCellStyle(detail, cell, cell, exportHeaderStyle); err != nil {
			return nil, "", err
		}
	}
	var incomeTotal, expenseTotal float64
	typeCount := map[string]int{}
	for idx, t := range items {
		row := idx + 2
		kindText := "支出"
		if t.Kind == "income" {
			kindText = "收入"
			incomeTotal += t.Amount
		} else {
			expenseTotal += t.Amount
		}
		typeCount[kindText]++
		vals := []any{t.Date, kindText, t.Category, t.Channel, t.Amount, t.Note}
		for c, v := range vals {
			cell, _ := excelize.CoordinatesToCellName(c+1, row)
			if err := f.SetCellValue(detail, cell, v); err != nil {
				return nil, "", err
			}
		}
	}
	lastRow := len(items) + 1
	if lastRow < 1 {
		lastRow = 1
	}
	if len(items) > 0 {
		if err := f.SetCellStyle(detail, "E2", fmt.Sprintf("E%d", len(items)+1), ms); err != nil {
			return nil, "", err
		}
	}
	if err := f.SetPanes(detail, &excelize.Panes{
		Freeze: true, Split: false, XSplit: 0, YSplit: 1,
		TopLeftCell: "A2", ActivePane: "bottomLeft",
	}); err != nil {
		return nil, "", err
	}
	if err := f.AutoFilter(detail, fmt.Sprintf("A1:F%d", lastRow), nil); err != nil {
		return nil, "", err
	}
	widths := []float64{18, 15, 21, 21, 21, 48}
	for i, w := range widths {
		col, _ := excelize.ColumnNumberToName(i + 1)
		if err := f.SetColWidth(detail, col, col, w); err != nil {
			return nil, "", err
		}
	}
	totalRow := len(items) + 3
	_ = f.SetCellValue(detail, fmt.Sprintf("A%d", totalRow), "合计")
	_ = f.SetCellStyle(detail, fmt.Sprintf("A%d", totalRow), fmt.Sprintf("A%d", totalRow), exportBoldStyle)
	_ = f.SetCellValue(detail, fmt.Sprintf("A%d", totalRow+1), "记录数")
	_ = f.SetCellValue(detail, fmt.Sprintf("B%d", totalRow+1), len(items))
	_ = f.SetCellStyle(detail, fmt.Sprintf("B%d", totalRow+1), fmt.Sprintf("B%d", totalRow+1), exportFillStyle)
	_ = f.SetCellValue(detail, fmt.Sprintf("A%d", totalRow+2), "收入合计")
	_ = f.SetCellValue(detail, fmt.Sprintf("B%d", totalRow+2), incomeTotal)
	_ = f.SetCellStyle(detail, fmt.Sprintf("B%d", totalRow+2), fmt.Sprintf("B%d", totalRow+2), exportMoneyFillSty)
	_ = f.SetCellValue(detail, fmt.Sprintf("A%d", totalRow+3), "支出合计")
	_ = f.SetCellValue(detail, fmt.Sprintf("B%d", totalRow+3), expenseTotal)
	_ = f.SetCellStyle(detail, fmt.Sprintf("B%d", totalRow+3), fmt.Sprintf("B%d", totalRow+3), exportMoneyFillSty)
	_ = f.SetCellValue(detail, fmt.Sprintf("A%d", totalRow+4), "结余")
	_ = f.SetCellValue(detail, fmt.Sprintf("B%d", totalRow+4), incomeTotal-expenseTotal)
	_ = f.SetCellStyle(detail, fmt.Sprintf("B%d", totalRow+4), fmt.Sprintf("B%d", totalRow+4), exportMoneyFillSty)
	for r := totalRow + 1; r <= totalRow+4; r++ {
		aCell := fmt.Sprintf("A%d", r)
		_ = f.SetCellStyle(detail, aCell, aCell, exportBoldStyle)
	}

	typeRows := [][]any{
		{"收入", typeCount["收入"], incomeTotal},
		{"支出", typeCount["支出"], expenseTotal},
	}
	if err := writeStatSheet(f, "类型统计", []string{"类型", "笔数", "合计金额"}, typeRows, ms); err != nil {
		return nil, "", err
	}

	categoryStats := map[string]*statBucket{}
	channelStats := map[string]*statBucket{}
	monthStats := map[string]*statBucket{}
	yearStats := map[string]*statBucket{}
	bump := func(m map[string]*statBucket, key, kind string, amount float64) {
		b, ok := m[key]
		if !ok {
			b = &statBucket{}
			m[key] = b
		}
		if kind == "income" {
			b.Income += amount
		} else {
			b.Expense += amount
		}
		b.Balance = b.Income - b.Expense
		b.Count++
	}
	for _, t := range items {
		bump(categoryStats, t.Category, t.Kind, t.Amount)
		bump(channelStats, t.Channel, t.Kind, t.Amount)
		date := t.Date
		for len(date) < 7 {
			date += "-"
		}
		bump(monthStats, date[:7], t.Kind, t.Amount)
		for len(date) < 4 {
			date += "-"
		}
		bump(yearStats, date[:4], t.Kind, t.Amount)
	}
	toRows := func(m map[string]*statBucket) [][]any {
		keys := make([]string, 0, len(m))
		for k := range m {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		rows := make([][]any, 0, len(keys))
		for _, k := range keys {
			b := m[k]
			rows = append(rows, []any{k, b.Income, b.Expense, b.Income - b.Expense, b.Count})
		}
		return rows
	}
	if err := writeStatSheet(f, "分类统计", []string{"分类", "收入", "支出", "结余", "笔数"}, toRows(categoryStats), ms); err != nil {
		return nil, "", err
	}
	if err := writeStatSheet(f, "渠道统计", []string{"渠道", "收入", "支出", "结余", "笔数"}, toRows(channelStats), ms); err != nil {
		return nil, "", err
	}
	if err := writeStatSheet(f, "月份统计", []string{"月份", "收入", "支出", "结余", "笔数"}, toRows(monthStats), ms); err != nil {
		return nil, "", err
	}
	if err := writeStatSheet(f, "年份统计", []string{"年份", "收入", "支出", "结余", "笔数"}, toRows(yearStats), ms); err != nil {
		return nil, "", err
	}
	f.SetActiveSheet(0)
	buf, err := f.WriteToBuffer()
	if err != nil {
		return nil, "", err
	}
	filename := "ledger_export_" + time.Now().Format("20060102_150405") + ".xlsx"
	return buf.Bytes(), filename, nil
}

var _ = strings.TrimSpace
var _ = models.Transaction{}
