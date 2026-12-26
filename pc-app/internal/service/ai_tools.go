package service

import "encoding/json"

func mustJSON(raw string) any {
	var v any
	if err := json.Unmarshal([]byte(raw), &v); err != nil {
		panic(err)
	}
	return v
}

// legacyTools 对应 1.0 /api/ai/parse 的三个记账工具定义。
func legacyTools() []any {
	return []any{
		mustJSON(`{"type":"function","function":{"name":"add_transaction","description":"登记一笔收入或支出到账本","parameters":{"type":"object","properties":{"kind":{"type":"string","enum":["income","expense"]},"amount":{"type":"number","exclusiveMinimum":0},"category":{"type":"string"},"channel":{"type":"string"},"date":{"type":"string","pattern":"\\d{4}-\\d{2}-\\d{2}"},"note":{"type":"string"}},"required":["kind","amount","category","channel","date","note"]}}}`),
		mustJSON(`{"type":"function","function":{"name":"add_transfer","description":"资产到账户之间转账，只更新两个资产流水，不登记明细本金；手续费可选","parameters":{"type":"object","properties":{"source_asset":{"type":"string"},"target_asset":{"type":"string"},"amount":{"type":"number","exclusiveMinimum":0},"fee":{"type":"number","minimum":0,"default":0},"fee_category":{"type":"string"},"date":{"type":"string","pattern":"\\d{4}-\\d{2}-\\d{2}"},"note":{"type":"string"}},"required":["source_asset","target_asset","amount","fee","date","note"]}}}`),
		mustJSON(`{"type":"function","function":{"name":"add_repayment","description":"用资产还信用卡、花呗、借呗等负债，只更新资产和负债余额，不登记还款本金；手续费可选","parameters":{"type":"object","properties":{"source_asset":{"type":"string"},"target_asset":{"type":"string"},"amount":{"type":"number","exclusiveMinimum":0},"fee":{"type":"number","minimum":0,"default":0},"fee_category":{"type":"string"},"date":{"type":"string","pattern":"\\d{4}-\\d{2}-\\d{2}"},"note":{"type":"string"}},"required":["source_asset","target_asset","amount","fee","date","note"]}}}`),
	}
}

// assistantTools 对应 1.0 _assistant_tools()：查询类 + 计划类工具。
func assistantTools() []any {
	return []any{
		mustJSON(`{"type":"function","function":{"name":"get_monthly_summary","description":"查询指定月份的收入、支出、结余、笔数","parameters":{"type":"object","properties":{"month":{"type":"string","description":"月份，格式 YYYY-MM，如 2026-10"}},"required":["month"]}}}`),
		mustJSON(`{"type":"function","function":{"name":"get_category_breakdown","description":"查询指定月份某类（支出/收入）下各分类的金额明细","parameters":{"type":"object","properties":{"month":{"type":"string","description":"YYYY-MM"},"kind":{"type":"string","enum":["expense","income"]}},"required":["month","kind"]}}}`),
		mustJSON(`{"type":"function","function":{"name":"get_recent_transactions","description":"查询最近 N 笔明细，默认 10 笔","parameters":{"type":"object","properties":{"limit":{"type":"integer","minimum":1,"maximum":50,"default":10}},"required":[]}}}`),
		mustJSON(`{"type":"function","function":{"name":"get_asset_balance","description":"查询所有资产账户当前余额","parameters":{"type":"object","properties":{}}}}`),
		mustJSON(`{"type":"function","function":{"name":"get_top_expenses","description":"查询指定月份支出金额最大的 N 笔明细","parameters":{"type":"object","properties":{"month":{"type":"string"},"limit":{"type":"integer","minimum":1,"maximum":20,"default":5}},"required":["month"]}}}`),
		mustJSON(`{"type":"function","function":{"name":"get_monthly_trend","description":"查询最近 N 个月（含当月）每月的收入和支出趋势","parameters":{"type":"object","properties":{"months":{"type":"integer","minimum":2,"maximum":24,"default":6}},"required":[]}}}`),
		mustJSON(`{"type":"function","function":{"name":"get_current_time","description":"获取当前日期和时间，用于知道'今天'是哪天，记账时确认日期","parameters":{"type":"object","properties":{}}}}`),
		mustJSON(`{"type":"function","function":{"name":"list_plans","description":"查询现有计划列表，可按关键词匹配标题或备注；修改计划前先调用它定位目标计划","parameters":{"type":"object","properties":{"keyword":{"type":"string","description":"标题或备注关键词，可留空返回全部计划"}},"required":[]}}}`),
		mustJSON(`{"type":"function","function":{"name":"add_plan","description":"新增一条计划（待办/进行中/已完成），需要标题、分类、优先级、开始日期和截止日期","parameters":{"type":"object","properties":{"title":{"type":"string","description":"计划标题"},"category":{"type":"string","description":"计划分类，须使用给定的计划分类列表"},"priority":{"type":"integer","minimum":1,"maximum":6,"description":"优先级 1 级最高，6 级最低，默认 3"},"start_date":{"type":"string","description":"计划开始日期 YYYY-MM-DD"},"due_date":{"type":"string","description":"计划截止日期 YYYY-MM-DD，不能早于开始日期"},"status":{"type":"string","enum":["todo","doing","done"],"description":"状态，默认 todo"},"note":{"type":"string","description":"备注，可选"}},"required":["title","category","priority","start_date","due_date","status","note"]}}}`),
		mustJSON(`{"type":"function","function":{"name":"update_plan","description":"修改已有计划：更新标题、分类、优先级、状态或备注；计划开始/截止日期保存后不可修改，不要传日期。定位目标优先用 plan_id；若不知道 ID，可在 title 或 keyword 里给出原计划标题关键词，由后端匹配","parameters":{"type":"object","properties":{"plan_id":{"type":"integer","description":"目标计划 ID，来自 list_plans 返回结果；也可使用 id 作为参数名"},"keyword":{"type":"string","description":"目标计划标题或备注关键词，plan_id 缺失时用于匹配计划，可选"},"title":{"type":"string","description":"新标题，可选；若未给 plan_id，也可填原计划标题用于匹配"},"category":{"type":"string","description":"新分类，可选"},"priority":{"type":"integer","minimum":1,"maximum":6,"description":"新优先级，可选"},"status":{"type":"string","enum":["todo","doing","done"],"description":"新状态，可选"},"note":{"type":"string","description":"新备注，可选"}},"required":[]}}}`),
	}
}
