package service

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"accountbook/internal/models"
)

// AssistantSystemPrompt 对应 1.0 ASSISTANT_SYSTEM_PROMPT。
const AssistantSystemPrompt = "你是记账助手。根据用户自然语言，既可以登记收支/资产转账/还款，也可以查询账本数据，还可以新增或修改计划。" +
	"今天日期是{today}。" +
	"支出分类：{expense_cats}；收入分类：{income_cats}；资产账户：{channels}；计划分类：{plan_cats}。" +
	"用户问查询问题时调用 get_* / list_plans 函数；用户要记账时调用 add_transaction / add_transfer / add_repayment；" +
	"用户要新增计划时调用 add_plan，要修改计划时必须先调用 list_plans 查到目标计划，再用返回的 id 作为 plan_id 调用 update_plan；" +
	"若确实无法确定 ID，可在 keyword 或 title 里给出原计划标题关键词由后端匹配；update_plan 只传要修改的字段，不要传开始/截止日期和实际起止日期。" +
	"资产之间转账调用 add_transfer，不登记明细账本；信用卡/花呗等负债还款调用 add_repayment，同样不登记还款本金。" +
	"普通收入支出调用 add_transaction。所有日期格式必须为 YYYY-MM-DD。" +
	"回复简洁，关键数字用人民币元格式，必要时用简短列表。"

// planByID 查询单条计划，不存在返回 nil。
func (s *Service) planByID(id int64) (*models.Plan, error) {
	p, err := scanPlan(s.DB.QueryRow(`SELECT `+planCols+` FROM plans WHERE id = ?`, id))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return p, err
}

// resolvePlanTarget 定位待更新计划：优先 plan_id/id/planId；否则按标题/备注关键词模糊匹配，唯一命中才返回。
func (s *Service) resolvePlanTarget(fargs map[string]any) (*models.Plan, *int64) {
	var target *models.Plan
	var planID *int64
	var rawID any
	for _, key := range []string{"plan_id", "id", "planId"} {
		if v, ok := fargs[key]; ok && pyTruthy(v) {
			rawID = v
			break
		}
	}
	if rawID != nil {
		if id, err := intFromAny(rawID); err == nil {
			id64 := int64(id)
			planID = &id64
			if p, err := s.planByID(id64); err == nil {
				target = p
			}
		}
	}
	if target == nil {
		var kwVal any
		for _, key := range []string{"title", "keyword", "notes", "description"} {
			if v, ok := fargs[key]; ok && pyTruthy(v) {
				kwVal = v
				break
			}
		}
		keyword := ""
		if kwVal != nil {
			keyword = TrimSpace(toStr(kwVal))
		}
		if keyword != "" {
			like := "%" + keyword + "%"
			rows, err := s.DB.Query(`SELECT `+planCols+` FROM plans WHERE title LIKE ? OR note LIKE ? ORDER BY id DESC`, like, like)
			if err == nil {
				candidates := []models.Plan{}
				for rows.Next() {
					p, err := scanPlan(rows)
					if err != nil {
						break
					}
					candidates = append(candidates, *p)
				}
				rows.Close()
				if len(candidates) == 1 {
					target = &candidates[0]
					pid := target.ID
					planID = &pid
				}
			}
		}
	}
	return target, planID
}

// executeAssistantTool 对应 1.0 _execute_assistant_tool：查询类工具直接读库执行。
func (s *Service) executeAssistantTool(name string, args map[string]any) map[string]any {
	switch name {
	case "get_monthly_summary":
		month := strField(args, "month")
		if utf8.RuneCountInString(month) != 7 {
			return map[string]any{"error": "month 格式应为 YYYY-MM"}
		}
		rows, err := s.DB.Query(`SELECT kind, amount FROM transactions WHERE date LIKE ?`, month+"-%")
		if err != nil {
			return map[string]any{"error": err.Error()}
		}
		var income, expense float64
		count := 0
		for rows.Next() {
			var kind string
			var amount float64
			_ = rows.Scan(&kind, &amount)
			count++
			if kind == "income" {
				income += amount
			} else if kind == "expense" {
				expense += amount
			}
		}
		rows.Close()
		return map[string]any{
			"month": month, "income": round2(income), "expense": round2(expense),
			"balance": round2(income - expense), "count": count,
		}

	case "get_category_breakdown":
		month := strField(args, "month")
		kind := "expense"
		if v, ok := args["kind"]; ok {
			kind = toStr(v)
		}
		rows, err := s.DB.Query(`SELECT category, amount FROM transactions WHERE date LIKE ? AND kind = ?`, month+"-%", kind)
		if err != nil {
			return map[string]any{"error": err.Error()}
		}
		bucket := map[string]float64{}
		for rows.Next() {
			var cat string
			var amount float64
			_ = rows.Scan(&cat, &amount)
			bucket[cat] = round2(bucket[cat] + amount)
		}
		rows.Close()
		return map[string]any{"month": month, "kind": kind, "categories": bucket}

	case "get_recent_transactions":
		limit := 10
		if v, ok := args["limit"]; ok && v != nil {
			if n, err := intFromAny(v); err == nil {
				limit = n
			}
		}
		rows, err := s.DB.Query(`SELECT date, kind, category, channel, amount, note FROM transactions ORDER BY date DESC, id DESC LIMIT ?`, limit)
		if err != nil {
			return map[string]any{"error": err.Error()}
		}
		items := []any{}
		for rows.Next() {
			var date, kind, category, channel string
			var amount float64
			var note sql.NullString
			_ = rows.Scan(&date, &kind, &category, &channel, &amount, &note)
			var noteVal any
			if note.Valid {
				noteVal = note.String
			}
			items = append(items, map[string]any{
				"date": date, "kind": kind, "category": category, "channel": channel,
				"amount": amount, "note": noteVal,
			})
		}
		rows.Close()
		return map[string]any{"items": items}

	case "get_asset_balance":
		rows, err := s.DB.Query(`SELECT name, kind, balance FROM assets ORDER BY id`)
		if err != nil {
			return map[string]any{"error": err.Error()}
		}
		assets := []any{}
		for rows.Next() {
			var name, kind string
			var balance float64
			_ = rows.Scan(&name, &kind, &balance)
			assets = append(assets, map[string]any{"name": name, "kind": kind, "balance": round2(balance)})
		}
		rows.Close()
		return map[string]any{"assets": assets}

	case "get_top_expenses":
		month := strField(args, "month")
		limit := 5
		if v, ok := args["limit"]; ok && v != nil {
			if n, err := intFromAny(v); err == nil {
				limit = n
			}
		}
		rows, err := s.DB.Query(`SELECT date, category, channel, amount, note FROM transactions
			WHERE date LIKE ? AND kind = 'expense' ORDER BY amount DESC LIMIT ?`, month+"-%", limit)
		if err != nil {
			return map[string]any{"error": err.Error()}
		}
		items := []any{}
		for rows.Next() {
			var date, category, channel string
			var amount float64
			var note sql.NullString
			_ = rows.Scan(&date, &category, &channel, &amount, &note)
			var noteVal any
			if note.Valid {
				noteVal = note.String
			}
			items = append(items, map[string]any{
				"date": date, "category": category, "channel": channel, "amount": amount, "note": noteVal,
			})
		}
		rows.Close()
		return map[string]any{"month": month, "items": items}

	case "get_monthly_trend":
		n := 6
		if v, ok := args["months"]; ok && v != nil {
			if got, err := intFromAny(v); err == nil {
				n = got
			}
		}
		today := time.Now()
		y, m := today.Year(), int(today.Month())
		months := make([]string, 0, n)
		for i := 0; i < n; i++ {
			months = append(months, fmt.Sprintf("%04d-%02d", y, m))
			m--
			if m == 0 {
				m = 12
				y--
			}
		}
		for i, j := 0, len(months)-1; i < j; i, j = i+1, j-1 {
			months[i], months[j] = months[j], months[i]
		}
		trend := []any{}
		for _, mo := range months {
			rows, err := s.DB.Query(`SELECT kind, amount FROM transactions WHERE date LIKE ?`, mo+"-%")
			if err != nil {
				continue
			}
			var income, expense float64
			for rows.Next() {
				var kind string
				var amount float64
				_ = rows.Scan(&kind, &amount)
				if kind == "income" {
					income += amount
				} else if kind == "expense" {
					expense += amount
				}
			}
			rows.Close()
			trend = append(trend, map[string]any{"month": mo, "income": round2(income), "expense": round2(expense)})
		}
		return map[string]any{"trend": trend}

	case "get_current_time":
		now := time.Now()
		weekdays := []string{"周日", "周一", "周二", "周三", "周四", "周五", "周六"}
		return map[string]any{
			"now":     now.Format("2006-01-02 15:04:05"),
			"date":    now.Format("2006-01-02"),
			"weekday": weekdays[int(now.Weekday())],
		}

	case "list_plans":
		keyword := TrimSpace(strField(args, "keyword"))
		query := `SELECT ` + planCols + ` FROM plans`
		qargs := []any{}
		if keyword != "" {
			like := "%" + keyword + "%"
			query += ` WHERE (title LIKE ? OR note LIKE ?)`
			qargs = append(qargs, like, like)
		}
		query += ` ORDER BY priority, due_date, id DESC`
		rows, err := s.DB.Query(query, qargs...)
		if err != nil {
			return map[string]any{"error": err.Error()}
		}
		plans := []any{}
		for rows.Next() {
			p, err := scanPlan(rows)
			if err != nil {
				continue
			}
			plans = append(plans, map[string]any{
				"id": p.ID, "title": p.Title, "category": p.Category, "priority": p.Priority,
				"start_date": p.StartDate, "due_date": p.DueDate, "actual_start": p.ActualStart,
				"actual_done": p.ActualDone, "status": p.Status, "note": p.Note,
			})
		}
		rows.Close()
		return map[string]any{"plans": plans}
	}
	return map[string]any{"error": "未知函数 " + name}
}

func isWriteTool(name string) bool {
	switch name {
	case "add_transaction", "add_transfer", "add_repayment", "add_plan", "update_plan":
		return true
	}
	return false
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// AssistantChat 对应 POST /api/ai/assistant-chat。
func (s *Service) AssistantChat(message string) (resultOut map[string]any, err error) {
	var he *HTTPError
	defer func() {
		if r := recover(); r != nil {
			if s.Log != nil {
				s.Log.Errorf("AI 助手处理失败: %v", r)
			}
			resultOut, err = nil, httpErr(500, "AI 助手处理失败，请查看日志或稍后重试")
		}
	}()
	fail := func(e error) (map[string]any, error) {
		if errors.As(e, &he) {
			return nil, he
		}
		if s.Log != nil {
			s.Log.Errorf("AI 助手处理失败: %v", e)
		}
		return nil, httpErr(500, "AI 助手处理失败，请查看日志或稍后重试")
	}

	baseURL, apiKey, model, e := s.readAIConfig(s.DB)
	if e != nil {
		return fail(e)
	}
	expenseCats, e := s.settingList(s.DB, "expense_categories")
	if e != nil {
		return fail(e)
	}
	incomeCats, e := s.settingList(s.DB, "income_categories")
	if e != nil {
		return fail(e)
	}
	planCats, e := s.settingList(s.DB, "plan_categories")
	if e != nil {
		return fail(e)
	}
	channels, e := s.AssetNames(s.DB)
	if e != nil {
		return fail(e)
	}
	mealJSON, _ := marshalNoEscape(expenseCats)
	incJSON, _ := marshalNoEscape(incomeCats)
	chJSON, _ := marshalNoEscape(channels)
	planJSON, _ := marshalNoEscape(planCats)
	systemPrompt := AssistantSystemPrompt
	systemPrompt = strings.ReplaceAll(systemPrompt, "{today}", todayISO())
	systemPrompt = strings.ReplaceAll(systemPrompt, "{expense_cats}", string(mealJSON))
	systemPrompt = strings.ReplaceAll(systemPrompt, "{income_cats}", string(incJSON))
	systemPrompt = strings.ReplaceAll(systemPrompt, "{channels}", string(chJSON))
	systemPrompt = strings.ReplaceAll(systemPrompt, "{plan_cats}", string(planJSON))

	// 历史最近 20 条（按 id 倒序取最近 20 条后再正序）
	hrows, e := s.DB.Query(`SELECT role, content FROM ai_chat_messages WHERE session = 'assistant' ORDER BY id DESC LIMIT 20`)
	if e != nil {
		return fail(e)
	}
	type histItem struct{ role, content string }
	hist := []histItem{}
	for hrows.Next() {
		var h histItem
		if err := hrows.Scan(&h.role, &h.content); err == nil {
			hist = append(hist, h)
		}
	}
	hrows.Close()
	messages := []any{map[string]any{"role": "system", "content": systemPrompt}}
	for i := len(hist) - 1; i >= 0; i-- {
		messages = append(messages, map[string]any{"role": hist[i].role, "content": hist[i].content})
	}
	messages = append(messages, map[string]any{"role": "user", "content": message})

	tools := append(assistantTools(), legacyTools()...)
	payload := llmPayload{
		Model: model, Messages: messages, Tools: tools,
		ToolChoice: "auto", Temperature: 0.2,
	}
	llmResult, e := s.callLLM(baseURL, apiKey, payload, 90*time.Second, "大模型调用失败：")
	if e != nil {
		return fail(e)
	}
	choice := map[string]any{}
	if choices, ok := llmResult["choices"].([]any); ok && len(choices) > 0 {
		if c, ok := choices[0].(map[string]any); ok {
			choice = c
		}
	}
	msg := map[string]any{}
	if m, ok := choice["message"].(map[string]any); ok {
		msg = m
	}
	toolCalls := toolCallsFromMessage(msg)

	reply := cleanAIContent(messageContent(msg))
	action := ""
	var transaction any
	toolTrace := []any{}

	if len(toolCalls) > 0 {
		messages = append(messages, msg)
		pendingQueries := 0
		for _, tc := range toolCalls {
			fname, arguments := toolCallFunction(tc)
			fargs := map[string]any{}
			if err := json.Unmarshal([]byte(arguments), &fargs); err != nil || fargs == nil {
				fargs = map[string]any{}
			}
			if isWriteTool(fname) {
				switch fname {
				case "add_transaction":
					kind, ok := fargs["kind"].(string)
					if !ok || (kind != "income" && kind != "expense") {
						continue
					}
					catOptions := expenseCats
					if kind == "income" {
						catOptions = incomeCats
					}
					cat, catOK := fargs["category"].(string)
					if !catOK || !containsStr(catOptions, cat) {
						if len(catOptions) > 0 {
							fargs["category"] = catOptions[0]
						} else {
							fargs["category"] = "其他"
						}
					}
					fargs["channel"] = fuzzyChannel(fargs["channel"], channels)
					amountVal, hasAmount := fargs["amount"]
					if !hasAmount {
						continue
					}
					amount, err := strictFloat(amountVal)
					if err != nil {
						continue
					}
					fargs["amount"] = amount
					parsedDate := parseAIDate(fargs["date"])
					if parsedDate == "" {
						continue
					}
					fargs["date"] = parsedDate
					if amount <= 0 {
						continue
					}
					fargs["note"] = TrimSpace(strField(fargs, "note"))
					action = "confirm_transaction"
					transaction = fargs
				case "add_transfer", "add_repayment":
					amountVal, hasAmount := fargs["amount"]
					if !hasAmount {
						continue
					}
					amount, err := strictFloat(amountVal)
					if err != nil {
						continue
					}
					fee := 0.0
					if feeRaw, ok := fargs["fee"]; ok && pyTruthy(feeRaw) {
						fee, err = strictFloat(feeRaw)
						if err != nil {
							continue
						}
					}
					fargs["amount"] = amount
					fargs["fee"] = fee
					parsedDate := parseAIDate(fargs["date"])
					if parsedDate == "" {
						continue
					}
					fargs["date"] = parsedDate
					if amount <= 0 || fee < 0 {
						continue
					}
					fargs["source_asset"] = fuzzyChannel(fargs["source_asset"], channels)
					fargs["target_asset"] = fuzzyChannel(fargs["target_asset"], channels)
					src, _ := fargs["source_asset"].(string)
					tgt, _ := fargs["target_asset"].(string)
					if src == "" || tgt == "" {
						continue
					}
					if src == tgt {
						continue
					}
					fargs["note"] = TrimSpace(strField(fargs, "note"))
					if fname == "add_transfer" {
						action = "confirm_transfer"
					} else {
						action = "confirm_repayment"
					}
					transaction = fargs
				case "add_plan":
					title := TrimSpace(strField(fargs, "title"))
					if title == "" {
						continue
					}
					category := TrimSpace(strField(fargs, "category"))
					if !containsStr(planCats, category) {
						if len(planCats) > 0 {
							category = planCats[0]
						} else {
							category = "其他"
						}
					}
					priority := 3
					if v, exists := fargs["priority"]; exists && v != nil {
						if n, err := intFromAny(v); err == nil {
							priority = n
						}
					}
					priority = clampInt(priority, 1, 6)
					status := "todo"
					if sv, ok := fargs["status"].(string); ok && (sv == "todo" || sv == "doing" || sv == "done") {
						status = sv
					}
					startDate := parseAIDate(fargs["start_date"])
					dueDate := parseAIDate(fargs["due_date"])
					if startDate == "" || dueDate == "" {
						continue
					}
					if dueDate < startDate {
						continue
					}
					noteVal := firstTruthyStr(fargs, "note", "notes", "description")
					fargs["title"] = title
					fargs["category"] = category
					fargs["priority"] = priority
					fargs["status"] = status
					fargs["start_date"] = startDate
					fargs["due_date"] = dueDate
					fargs["note"] = TrimSpace(noteVal)
					action = "confirm_plan"
					transaction = fargs
				case "update_plan":
					target, planID := s.resolvePlanTarget(fargs)
					if target == nil {
						continue
					}
					patch := map[string]any{}
					if planID != nil {
						patch["plan_id"] = *planID
					} else {
						patch["plan_id"] = nil
					}
					title := TrimSpace(strField(fargs, "title"))
					if title == "" {
						title = target.Title
					}
					patch["title"] = title
					category := TrimSpace(strField(fargs, "category"))
					if !containsStr(planCats, category) {
						category = target.Category
					}
					patch["category"] = category
					if v, exists := fargs["priority"]; exists && v != nil {
						if n, err := intFromAny(v); err == nil {
							patch["priority"] = clampInt(n, 1, 6)
						} else {
							patch["priority"] = target.Priority
						}
					} else {
						patch["priority"] = target.Priority
					}
					if sv, ok := fargs["status"].(string); ok && (sv == "todo" || sv == "doing" || sv == "done") {
						patch["status"] = sv
					} else {
						patch["status"] = target.Status
					}
					_, hasNote := fargs["note"]
					_, hasNotes := fargs["notes"]
					_, hasDesc := fargs["description"]
					if (hasNote && fargs["note"] != nil) || (hasNotes && fargs["notes"] != nil) || (hasDesc && fargs["description"] != nil) {
						patch["note"] = TrimSpace(firstTruthyStr(fargs, "note", "notes", "description"))
					} else {
						patch["note"] = target.Note
					}
					patch["start_date"] = target.StartDate
					patch["due_date"] = target.DueDate
					patch["actual_start"] = target.ActualStart
					patch["actual_done"] = target.ActualDone
					action = "confirm_plan_update"
					transaction = patch
				}
				cleaned := cleanAIContent(messageContent(msg))
				if cleaned != "" {
					reply = cleaned
				} else {
					reply = "识别到一笔记账请求，请确认后保存。"
				}
				if action != "" {
					toolTrace = append(toolTrace, map[string]any{
						"tool": fname, "arguments": fargs, "action": action, "status": "待确认",
					})
				}
				break
			}
			// 查询类工具：直接执行并把结果回传给大模型
			data := s.executeAssistantTool(fname, fargs)
			dataJSON, _ := marshalNoEscape(data)
			messages = append(messages, map[string]any{
				"role": "tool", "tool_call_id": toolCallID(tc),
				"name": fname, "content": string(dataJSON),
			})
			pendingQueries++
			toolTrace = append(toolTrace, map[string]any{
				"tool": fname, "arguments": fargs, "action": nil, "status": "已执行", "result": data,
			})
		}

		if pendingQueries > 0 && action == "" {
			payload2 := llmPayload{Model: model, Messages: messages, Temperature: 0.2}
			result2, e2 := s.callLLM(baseURL, apiKey, payload2, 90*time.Second, "大模型二次调用失败：")
			if e2 != nil {
				return fail(e2)
			}
			var content2 string
			if choices2, ok := result2["choices"].([]any); ok && len(choices2) > 0 {
				if c2, ok := choices2[0].(map[string]any); ok {
					if m2, ok := c2["message"].(map[string]any); ok {
						content2 = messageContent(m2)
					}
				}
			}
			reply = cleanAIContent(content2)
			if reply == "" {
				reply = "已为你查询完成。"
			}
		} else if reply == "" {
			reply = cleanAIContent(messageContent(msg))
			if reply == "" {
				reply = "（无回复）"
			}
		}
	}

	// 持久化（记账确认请求也存一条 assistant 消息）
	now := models.NowDB()
	if _, err := s.DB.Exec(`INSERT INTO ai_chat_messages (session, role, content, meta, created_at) VALUES (?, ?, ?, ?, ?)`,
		"assistant", "user", message, nil, now); err != nil {
		return fail(err)
	}
	var metaVal any
	if len(toolTrace) > 0 {
		metaJSON, err := marshalNoEscape(map[string]any{"tool_trace": toolTrace})
		if err == nil {
			metaVal = string(metaJSON)
		}
	}
	if reply == "" {
		reply = "（无回复）"
	}
	if _, err := s.DB.Exec(`INSERT INTO ai_chat_messages (session, role, content, meta, created_at) VALUES (?, ?, ?, ?, ?)`,
		"assistant", "assistant", reply, metaVal, models.NowDB()); err != nil {
		return fail(err)
	}

	resultOut = map[string]any{"reply": reply, "tool_trace": toolTrace}
	if action != "" {
		resultOut["action"] = action
		resultOut["transaction"] = transaction
	}
	return resultOut, nil
}

// firstTruthyStr 返回 fargs 中给定键顺序里第一个真值对应的字符串。
func firstTruthyStr(fargs map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := fargs[k]; ok && pyTruthy(v) {
			return toStr(v)
		}
	}
	return ""
}

var _ = strings.TrimSpace
