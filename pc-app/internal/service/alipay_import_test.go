package service

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/transform"

	"accountbook/internal/models"
)

func encodeGB18030(t *testing.T, s string) []byte {
	t.Helper()
	out, _, err := transform.Bytes(simplifiedchinese.GB18030.NewEncoder(), []byte(s))
	if err != nil {
		t.Fatalf("encode GB18030: %v", err)
	}
	return out
}

const alipayTestHeader = "交易时间,交易分类,交易对方,对方账号,商品说明,收/支,金额,收/付款方式,交易状态,交易订单号,商家订单号,备注,"

func writeAlipayTestCSV(t *testing.T, lines []string) string {
	t.Helper()
	content := strings.Join(lines, "\n")
	path := filepath.Join(t.TempDir(), "支付宝交易明细.csv")
	if err := os.WriteFile(path, encodeGB18030(t, content), 0o644); err != nil {
		t.Fatalf("write csv: %v", err)
	}
	return path
}

func TestParseAlipayTemplateCSV(t *testing.T) {
	path := filepath.Join("..", "..", "..", "assets", "支付宝交易明细(20251231-20261230).csv")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Skipf("模板账单不存在，跳过：%v", err)
	}
	rows, err := parseAlipayCSVRows(raw)
	if err != nil {
		t.Fatalf("parseAlipayCSVRows: %v", err)
	}
	if len(rows) != 592 {
		t.Fatalf("rows = %d, want 592", len(rows))
	}
	cases := map[string]string{
		"账户余额":        "支付宝账户余额",
		"余额宝":         "支付宝账户余额",
		"余额宝&到店支付立减券": "支付宝账户余额",
		"支付宝小荷包(?心愿基金)&支付宝随机立减": "支付宝小荷包(?心愿基金)",
		"支付宝小荷包(?攒亿点钱)&支付宝随机立减": "支付宝小荷包(?攒亿点钱)",
		"招商银行储蓄卡(5308)":         "招商银行储蓄卡(5308)",
	}
	for input, want := range cases {
		if got := normalizeAlipayChannel(input); got != want {
			t.Fatalf("normalizeAlipayChannel(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestImportAlipayBillCreatesAccountsAndReverseLedger(t *testing.T) {
	svc := newLicenseTestService(t)
	path := writeAlipayTestCSV(t, []string{
		"导出信息：",
		"共6笔记录",
		alipayTestHeader,
		"2026-01-01 10:00:00,餐饮美食,张三,/,午餐,支出,25.50,余额宝&到店支付立减券,交易成功,A1,M1,,",
		"2026-01-02 09:00:00,日用百货,超市,/,购物,不计收支,10.00,支付宝小荷包(?攒亿点钱)&支付宝随机立减,交易成功,A2,M2,,",
		"2026-01-03 12:00:00,充值缴费,中国电信,/,话费充值,不计收支,30.00,支付宝小荷包(?心愿基金),交易成功,A3,M3,,",
		"2026-01-04 03:00:00,投资理财,基金公司,/,余额宝-收益发放,不计收支,0.50,余额宝,交易成功,A4,M4,,",
		"2026-01-05 04:00:00,投资理财,基金公司,/,余额宝-自动转入,不计收支,60.00,,交易成功,A5,M5,,",
		"2026-01-06 08:00:00,日用百货,超市,/,退款-商品,不计收支,10.00,支付宝小荷包(?攒亿点钱),退款成功,A6,M6,,",
	})

	res, err := svc.ImportAlipayBillFile(path)
	if err != nil {
		t.Fatalf("ImportAlipayBillFile: %v", err)
	}
	if res.Total != 6 || res.Imported != 5 || res.ExpenseCount != 3 || res.IncomeCount != 2 || res.InternalCount != 1 || res.InvalidCount != 0 {
		t.Fatalf("unexpected import result: %+v", res)
	}
	if len(res.CreatedAccounts) != 3 || len(res.ExistingAccounts) != 0 {
		t.Fatalf("unexpected account lists: %+v", res)
	}
	var pending int
	if err := svc.DB.QueryRow(`SELECT COUNT(*) FROM assets WHERE balance_pending = 1 AND balance = 0`).Scan(&pending); err != nil || pending != 3 {
		t.Fatalf("pending assets = %d, err=%v", pending, err)
	}
	var ledgerCount int
	if err := svc.DB.QueryRow(`SELECT COUNT(*) FROM asset_ledgers l JOIN assets a ON a.id = l.asset_id WHERE a.name = '支付宝账户余额'`).Scan(&ledgerCount); err != nil || ledgerCount != 1 {
		t.Fatalf("pending asset ledger count = %d, want 1 (initial only), err=%v", ledgerCount, err)
	}
	var kind, category, channel, note, date, txTime string
	var amount float64
	if err := svc.DB.QueryRow(`SELECT kind, category, channel, amount, note, date, time FROM transactions WHERE external_order_no = 'A2'`).
		Scan(&kind, &category, &channel, &amount, &note, &date, &txTime); err != nil {
		t.Fatalf("query imported tx: %v", err)
	}
	if kind != "expense" || category != "日用百货" || channel != "支付宝小荷包(?攒亿点钱)" || round2(amount) != 10 || note != "超市 购物" || date != "2026-01-02" || txTime != "09:00:00" {
		t.Fatalf("unexpected tx: kind=%q category=%q channel=%q amount=%.2f note=%q date=%q time=%q", kind, category, channel, amount, note, date, txTime)
	}
	var pendingSync int
	if err := svc.DB.QueryRow(`SELECT COUNT(*) FROM sync_records WHERE pending = 1`).Scan(&pendingSync); err != nil || pendingSync != 8 {
		t.Fatalf("pending sync records = %d, want 8, err=%v", pendingSync, err)
	}

	// 重复导入：交易订单号唯一，全部跳过且不重复创建账户。
	again, err := svc.ImportAlipayBillFile(path)
	if err != nil {
		t.Fatalf("second import: %v", err)
	}
	if again.Imported != 0 || again.DuplicateCount != 5 || again.InternalCount != 1 || len(again.CreatedAccounts) != 0 {
		t.Fatalf("unexpected repeat import result: %+v", again)
	}

	// 用户填写当前余额：倒推期初余额并生成完整资产流水。
	var assetID int64
	if err := svc.DB.QueryRow(`SELECT id FROM assets WHERE name = '支付宝账户余额'`).Scan(&assetID); err != nil {
		t.Fatal(err)
	}
	out, err := svc.UpdateAsset(assetID, models.AssetIn{Name: "支付宝账户余额", Kind: "电子钱包", Balance: 1000, Note: "支付宝账单导入自动创建"})
	if err != nil {
		t.Fatalf("UpdateAsset: %v", err)
	}
	if out.BalancePending || round2(out.Balance) != 1000 {
		t.Fatalf("unexpected updated asset: %+v", out)
	}
	assertLedgerChain(t, svc, "支付宝账户余额", 1000, []ledgerExpect{
		{change: 1025, before: 0, after: 1025, refType: "asset"},
		{change: -25.5, before: 1025, after: 999.5, refType: "transaction"},
		{change: 0.5, before: 999.5, after: 1000, refType: "transaction"},
	})
	var pendingFlag int
	var opening, manual float64
	if err := svc.DB.QueryRow(`SELECT balance_pending, sync_opening_balance, sync_manual_delta FROM assets WHERE id = ?`, assetID).Scan(&pendingFlag, &opening, &manual); err != nil {
		t.Fatal(err)
	}
	if pendingFlag != 0 || round2(opening) != 1025 || round2(manual) != 0 {
		t.Fatalf("asset pending=%d opening=%.2f manual=%.2f", pendingFlag, opening, manual)
	}
}

func TestImportAlipayTemplateIntoService(t *testing.T) {
	path := filepath.Join("..", "..", "..", "assets", "支付宝交易明细(20251231-20261230).csv")
	if _, err := os.Stat(path); err != nil {
		t.Skipf("模板账单不存在，跳过：%v", err)
	}
	svc := newLicenseTestService(t)
	res, err := svc.ImportAlipayBillFile(path)
	if err != nil {
		t.Fatalf("ImportAlipayBillFile: %v", err)
	}
	if res.Total != 592 || res.InvalidCount != 0 || res.DuplicateCount != 0 || res.InternalCount != 3 {
		t.Fatalf("unexpected template result: %+v", res)
	}
	if res.Imported != res.ExpenseCount+res.IncomeCount || res.Imported != 589 {
		t.Fatalf("unexpected imported counts: %+v", res)
	}
	if len(res.CreatedAccounts) == 0 {
		t.Fatalf("expected auto-created accounts: %+v", res)
	}
}

func TestImportAlipayBillIntoExistingAccount(t *testing.T) {
	svc := newLicenseTestService(t)
	if _, err := svc.CreateAsset(models.AssetIn{Name: "支付宝账户余额", Kind: "电子钱包", Balance: 500}); err != nil {
		t.Fatalf("CreateAsset: %v", err)
	}
	path := writeAlipayTestCSV(t, []string{
		alipayTestHeader,
		"2026-02-01 10:00:00,收入,付款人,/,收钱码收款,收入,100.00,账户余额,交易成功,B1,M1,,",
		"2026-02-02 11:00:00,餐饮美食,餐厅,/,午饭,支出,20.00,余额宝&红包,交易成功,B2,M2,,",
	})
	res, err := svc.ImportAlipayBillFile(path)
	if err != nil {
		t.Fatalf("ImportAlipayBillFile: %v", err)
	}
	if res.Imported != 2 || len(res.CreatedAccounts) != 0 || len(res.ExistingAccounts) != 1 || res.ExistingAccounts[0] != "支付宝账户余额" {
		t.Fatalf("unexpected result: %+v", res)
	}
	assertLedgerChain(t, svc, "支付宝账户余额", 580, []ledgerExpect{
		{change: 500, before: 0, after: 500, refType: "asset"},
		{change: 100, before: 500, after: 600, refType: "transaction"},
		{change: -20, before: 600, after: 580, refType: "transaction"},
	})
}
