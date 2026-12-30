package service

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/xuri/excelize/v2"

	"accountbook/internal/models"
)

func writeWechatTestXLSX(t *testing.T, rows [][]any) string {
	t.Helper()
	f := excelize.NewFile()
	defer f.Close()
	sheet := f.GetSheetName(0)
	values := make([][]any, 0, len(rows))
	values = append(values, []any{"微信支付账单明细列表"})
	values = append(values, []any{"导出说明"})
	values = append(values, []any{"交易时间", "交易类型", "交易对方", "商品", "收/支", "金额(元)", "支付方式", "当前状态", "交易单号", "商户单号", "备注"})
	values = append(values, rows...)
	for r, row := range values {
		for c, val := range row {
			cell, _ := excelize.CoordinatesToCellName(c+1, r+1)
			if err := f.SetCellValue(sheet, cell, val); err != nil {
				t.Fatalf("SetCellValue: %v", err)
			}
		}
	}
	path := filepath.Join(t.TempDir(), "微信支付账单流水文件.xlsx")
	if err := f.SaveAs(path); err != nil {
		t.Fatalf("SaveAs: %v", err)
	}
	return path
}

func TestParseWechatDateTime(t *testing.T) {
	date, txTime, ok := parseWechatDateTime("46384.76167824074")
	if !ok || date != "2026-12-28" || txTime != "18:16:49" {
		t.Fatalf("parse serial = %q %q %v", date, txTime, ok)
	}
	date, txTime, ok = parseWechatDateTime("2026/12/30 08:09:10")
	if !ok || date != "2026-12-30" || txTime != "08:09:10" {
		t.Fatalf("parse text = %q %q %v", date, txTime, ok)
	}
}

func TestImportWechatBillCreatesAccountsAndMapsChannels(t *testing.T) {
	svc := newLicenseTestService(t)
	path := writeWechatTestXLSX(t, [][]any{
		{46384.76167824074, "商户消费", "便利店", "矿泉水", "支出", 5.5, "零钱", "支付成功", "W1", "M1", "/"},
		{46384.770833333336, "扫二维码付款", "餐厅", "晚饭", "支出", 30.0, "招商银行储蓄卡(5308)", "支付成功", "W2", "M2", "/"},
		{46385.1, "转账", "张三", "转账", "收入", 100.0, "零钱", "已存入零钱", "W3", "M3", "/"},
		{46385.2, "二维码收款", "李四", "收款", "收入", 20.0, "/", "已收钱", "W4", "M4", "/"},
		{46385.3, "商户消费", "超市", "退款", "支出", 30.0, "招商银行储蓄卡(5308)", "已全额退款", "W2", "M5", "/"},
	})

	res, err := svc.ImportWechatBillFile(path)
	if err != nil {
		t.Fatalf("ImportWechatBillFile: %v", err)
	}
	if res.Provider != "wechat" || res.Total != 5 || res.Imported != 4 || res.ExpenseCount != 2 || res.IncomeCount != 2 ||
		res.DuplicateCount != 1 || res.InvalidCount != 0 {
		t.Fatalf("unexpected import result: %+v", res)
	}
	if len(res.CreatedAccounts) != 2 || len(res.ExistingAccounts) != 0 {
		t.Fatalf("unexpected account lists: %+v", res)
	}
	var pending int
	if err := svc.DB.QueryRow(`SELECT COUNT(*) FROM assets WHERE balance_pending = 1 AND balance = 0`).Scan(&pending); err != nil || pending != 2 {
		t.Fatalf("pending assets = %d, err=%v", pending, err)
	}
	var category, channel, note, date, txTime string
	var amount float64
	if err := svc.DB.QueryRow(`SELECT category, channel, amount, note, date, time FROM transactions WHERE external_order_no = 'W1'`).
		Scan(&category, &channel, &amount, &note, &date, &txTime); err != nil {
		t.Fatalf("query W1: %v", err)
	}
	if category != "" || channel != "微信零钱" || round2(amount) != 5.5 || note != "便利店 矿泉水" || date != "2026-12-28" || txTime != "18:16:49" {
		t.Fatalf("unexpected W1: category=%q channel=%q amount=%.2f note=%q date=%q time=%q", category, channel, amount, note, date, txTime)
	}
	if err := svc.DB.QueryRow(`SELECT channel FROM transactions WHERE external_order_no = 'W2'`).Scan(&channel); err != nil || channel != "招商银行储蓄卡(5308)" {
		t.Fatalf("W2 channel=%q err=%v", channel, err)
	}
	if err := svc.DB.QueryRow(`SELECT channel FROM transactions WHERE external_order_no = 'W3'`).Scan(&channel); err != nil || channel != "微信零钱" {
		t.Fatalf("W3 channel=%q err=%v", channel, err)
	}
	if err := svc.DB.QueryRow(`SELECT channel FROM transactions WHERE external_order_no = 'W4'`).Scan(&channel); err != nil || channel != "微信零钱" {
		t.Fatalf("W4 channel=%q err=%v", channel, err)
	}
	stats, err := svc.Stats("month", "2026-12")
	if err != nil {
		t.Fatalf("Stats: %v", err)
	}
	if round2(stats.Categories["未分类"]) != 35.5 || round2(stats.IncomeCategories["未分类"]) != 120 {
		t.Fatalf("uncategorized stats: expense=%v income=%v", stats.Categories, stats.IncomeCategories)
	}

	// 重复导入全部按交易单号跳过，不重复创建账户。
	again, err := svc.ImportWechatBillFile(path)
	if err != nil {
		t.Fatalf("second import: %v", err)
	}
	if again.Imported != 0 || again.DuplicateCount != 5 || len(again.CreatedAccounts) != 0 {
		t.Fatalf("unexpected repeat result: %+v", again)
	}

	// 给已有账户填写余额后应重建流水。
	var assetID int64
	if err := svc.DB.QueryRow(`SELECT id FROM assets WHERE name = '微信零钱'`).Scan(&assetID); err != nil {
		t.Fatal(err)
	}
	out, err := svc.UpdateAsset(assetID, models.AssetIn{Name: "微信零钱", Kind: "电子钱包", Balance: 500, Note: wechatImportNote})
	if err != nil {
		t.Fatalf("UpdateAsset: %v", err)
	}
	if out.BalancePending || round2(out.Balance) != 500 {
		t.Fatalf("unexpected updated asset: %+v", out)
	}
	assertLedgerChain(t, svc, "微信零钱", 500, []ledgerExpect{
		{change: -5.5, refType: "transaction"},
		{change: 100, refType: "transaction"},
		{change: 20, refType: "transaction"},
	})
}

func TestImportWechatTemplateIntoService(t *testing.T) {
	path := filepath.Join("..", "..", "..", "assets", "微信支付账单流水文件(20251231-20261230)_20261230200755.xlsx")
	if _, err := os.Stat(path); err != nil {
		t.Skipf("模板账单不存在，跳过：%v", err)
	}
	svc := newLicenseTestService(t)
	res, err := svc.ImportWechatBillFile(path)
	if err != nil {
		t.Fatalf("ImportWechatBillFile: %v", err)
	}
	if res.Total != 140 || res.Imported != 140 || res.ExpenseCount != 122 || res.IncomeCount != 18 ||
		res.DuplicateCount != 0 || res.InvalidCount != 0 {
		t.Fatalf("unexpected template result: %+v", res)
	}
	if len(res.CreatedAccounts) != 2 {
		t.Fatalf("expected 2 auto-created accounts, got %+v", res.CreatedAccounts)
	}
	var emptyCategory int
	if err := svc.DB.QueryRow(`SELECT COUNT(*) FROM transactions WHERE category = ''`).Scan(&emptyCategory); err != nil || emptyCategory != 140 {
		t.Fatalf("empty category count = %d, err=%v", emptyCategory, err)
	}
}
