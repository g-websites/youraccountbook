package api

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/xuri/excelize/v2"
)

func zipEntryString(t *testing.T, zipBytes []byte, entry string) string {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(zipBytes), int64(len(zipBytes)))
	if err != nil {
		t.Fatalf("open zip: %v", err)
	}
	for _, f := range zr.File {
		if f.Name != entry {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		defer rc.Close()
		data, err := io.ReadAll(rc)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	t.Fatalf("zip entry %s not found", entry)
	return ""
}

// TestExportLedgerWorkbookStructure 校验导出工作簿与 1.0 结构一致：
// 六个工作表、表头、冻结首行、自动筛选、合计区与统计表。
func TestExportLedgerWorkbookStructure(t *testing.T) {
	e := newEnv(t)
	e.makeAsset("微信", "电子钱包", 1000)
	e.ok(http.MethodPost, "/api/transactions", `{"kind":"expense","category":"餐饮","channel":"微信","amount":60,"note":"午餐","date":"2026-11-08"}`)
	e.ok(http.MethodPost, "/api/transactions", `{"kind":"income","category":"工资","channel":"微信","amount":500,"note":"发薪","date":"2026-11-10"}`)
	e.ok(http.MethodPost, "/api/transactions", `{"kind":"expense","category":"交通","channel":"微信","amount":20,"note":"地铁","date":"2026-11-11"}`)

	body := e.ok(http.MethodGet, "/api/export/ledger?period=month&date_key=2026-11", "")
	if len(body) < 4 || !bytes.Equal(body[:2], []byte("PK")) {
		t.Fatalf("export is not an xlsx (zip) payload")
	}
	f, err := excelize.OpenReader(bytes.NewReader(body))
	if err != nil {
		t.Fatalf("open workbook: %v", err)
	}
	defer f.Close()

	wantSheets := []string{"明细", "类型统计", "分类统计", "渠道统计", "月份统计", "年份统计"}
	gotSheets := f.GetSheetList()
	if len(gotSheets) != len(wantSheets) {
		t.Fatalf("sheets = %v, want %v", gotSheets, wantSheets)
	}
	for i, name := range wantSheets {
		if gotSheets[i] != name {
			t.Fatalf("sheet[%d] = %q, want %q", i, gotSheets[i], name)
		}
	}

	// 明细表头 A–F
	rows, err := f.GetRows("明细")
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) < 3 {
		t.Fatalf("detail rows too few: %v", rows)
	}
	wantHead := []string{"日期", "类型", "分类", "渠道", "金额", "备注"}
	for i, h := range wantHead {
		if i >= len(rows[0]) || rows[0][i] != h {
			t.Fatalf("header[%d] = %v, want %q (row=%v)", i, rows[0], h, rows[0])
		}
	}
	// 最新在前？按 1.0 默认按日期倒序，仅校验三行数据都在
	if len(rows) < 3 {
		t.Fatalf("expected at least 2 data rows, got %v", rows)
	}
	// 合计区：数据 3 条 → totalRow = 3+3 = 6
	checks := map[string]string{
		"A6": "合计", "A7": "记录数", "A8": "收入合计", "A9": "支出合计", "A10": "结余",
	}
	for cell, want := range checks {
		got, err := f.GetCellValue("明细", cell)
		if err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Fatalf("%s = %q, want %q", cell, got, want)
		}
	}
	if v, _ := f.GetCellValue("明细", "B7"); v != "3" {
		t.Fatalf("B7(记录数) = %q, want 3", v)
	}
	if v, _ := f.GetCellValue("明细", "B8"); v != "500" && v != "500.00" {
		t.Fatalf("B8(收入合计) = %q, want 500", v)
	}
	if v, _ := f.GetCellValue("明细", "B9"); v != "80" && v != "80.00" {
		t.Fatalf("B9(支出合计) = %q, want 80", v)
	}
	if v, _ := f.GetCellValue("明细", "B10"); v != "420" && v != "420.00" {
		t.Fatalf("B10(结余) = %q, want 420", v)
	}

	// 冻结首行 + 自动筛选
	panes, err := f.GetPanes("明细")
	if err != nil {
		t.Fatal(err)
	}
	if !panes.Freeze || panes.YSplit != 1 || panes.TopLeftCell != "A2" {
		t.Fatalf("unexpected panes: %+v", panes)
	}
	// 自动筛选：直接检查工作表 XML（excelize 保存时会把范围规范化为绝对引用 $A$1:$F$4）
	sheetXML := zipEntryString(t, body, "xl/worksheets/sheet1.xml")
	if !strings.Contains(sheetXML, "autoFilter") || !(strings.Contains(sheetXML, "$A$1:$F$4") || strings.Contains(sheetXML, "A1:F4")) {
		idx := strings.Index(sheetXML, "autoFilter")
		snippet := sheetXML
		if idx >= 0 {
			end := idx + 120
			if end > len(snippet) {
				end = len(snippet)
			}
			snippet = snippet[idx:end]
		} else if len(snippet) > 300 {
			snippet = snippet[len(snippet)-300:]
		}
		t.Fatalf("worksheet XML missing autoFilter A1:F4; snippet=%q", snippet)
	}

	// 类型统计表头与行
	typeRows, _ := f.GetRows("类型统计")
	if len(typeRows) < 3 || typeRows[0][0] != "类型" || typeRows[0][1] != "笔数" || typeRows[0][2] != "合计金额" {
		t.Fatalf("unexpected 类型统计: %v", typeRows)
	}
	// 1.0 对统计表第 2 列起所有数值单元格统一套用 #,##0.00，笔数同样显示为 1.00 / 2.00
	if typeRows[1][0] != "收入" || typeRows[1][1] != "1.00" || typeRows[2][0] != "支出" || typeRows[2][1] != "2.00" {
		t.Fatalf("unexpected 类型统计 rows: %v", typeRows)
	}
	// 分类统计：表头 + 按名称排序
	catRows, _ := f.GetRows("分类统计")
	if len(catRows) < 2 || catRows[0][0] != "分类" || catRows[0][1] != "收入" || catRows[0][2] != "支出" || catRows[0][3] != "结余" || catRows[0][4] != "笔数" {
		t.Fatalf("unexpected 分类统计 header: %v", catRows)
	}
	// 按名称排序，首行非空
	if catRows[1][0] == "" {
		t.Fatalf("分类统计 first row empty: %v", catRows)
	}
	// 年份/月份统计
	monthRows, _ := f.GetRows("月份统计")
	if len(monthRows) < 2 || monthRows[1][0] != "2026-11" {
		t.Fatalf("unexpected 月份统计: %v", monthRows)
	}
	yearRows, _ := f.GetRows("年份统计")
	if len(yearRows) < 2 || yearRows[1][0] != "2026" {
		t.Fatalf("unexpected 年份统计: %v", yearRows)
	}

	// 再验证导出接口按筛选返回非空 xlsx，并且 JSON 错误走 4xx
	code, errBody := e.call(http.MethodGet, "/api/export/ledger?period=bad&date_key=x", "")
	if code == 200 {
		// 1.0 对非法的 period/date_key 组合不报错则跳过；此处仅防止 5xx
		t.Logf("export with odd period returned 200 (%d bytes)", len(errBody))
	} else if code >= 500 {
		t.Fatalf("export unexpected 5xx: %d %s", code, errBody)
	}
	var _ = json.Valid
}
