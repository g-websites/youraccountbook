package service

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"accountbook/internal/models"
)

func strField(m map[string]any, key string) string {
	v, ok := m[key]
	if !ok || v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	return toStr(v)
}

// ParseAITransaction 对应 POST /api/ai/parse：自然语言 -> 待确认的记账/转账/还款动作。
func (s *Service) ParseAITransaction(message string) (result map[string]any, err error) {
	defer func() {
		if r := recover(); r != nil {
			if s.Log != nil {
				s.Log.Errorf("AI 记账解析失败: %v", r)
			}
			result, err = nil, httpErr(500, "AI 记账处理失败，请查看日志或稍后重试")
		}
	}()
	var he *HTTPError
	fail := func(e error) (map[string]any, error) {
		if errors.As(e, &he) {
			return nil, he
		}
		if s.Log != nil {
			s.Log.Errorf("AI 记账解析失败: %v", e)
		}
		return nil, httpErr(500, "AI 记账处理失败，请查看日志或稍后重试")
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
	channels, e := s.AssetNames(s.DB)
	if e != nil {
		return fail(e)
	}
	if len(channels) == 0 {
		return nil, httpErr(400, "请先在资产台账登记至少一个收支账户")
	}
	currentDate := todayISO()
	expenseJSON, _ := marshalNoEscape(expenseCats)
	incomeJSON, _ := marshalNoEscape(incomeCats)
	channelsJSON, _ := marshalNoEscape(channels)
	systemPrompt := "你是记账助手。根据用户自然语言判断普通收支、资产转账或信用卡/花呗等负债还款。" +
		"今天日期是" + currentDate + "。" +
		"只允许使用以下支出分类：" + string(expenseJSON) +
		"；收入分类：" + string(incomeJSON) +
		"；资产账户：" + string(channelsJSON) +
		"。资产之间转账调用 add_transfer，不登记明细账本；资产为信用卡/花呗/借呗还款调用 add_repayment，同样不登记还款本金，只增加目标负债账户余额并减少来源资产余额。" +
		"只有明确产生的转账或还款手续费才填写 fee，并用支出分类登记手续费明细；无手续费时 fee 必须为 0。" +
		"普通收入支出调用 add_transaction。普通问题只返回文本。所有日期格式必须为YYYY-MM-DD。"

	payload := llmPayload{
		Model: model,
		Messages: []any{
			map[string]any{"role": "system", "content": systemPrompt},
			map[string]any{"role": "user", "content": message},
		},
		Tools:       legacyTools(),
		ToolChoice:  "auto",
		Temperature: 0.2,
	}
	llmResult, e := s.callLLM(baseURL, apiKey, payload, 60*time.Second, "大模型调用失败：")
	if e != nil {
		return fail(e)
	}
	choices, _ := llmResult["choices"].([]any)
	if len(choices) == 0 {
		return nil, httpErr(502, "大模型未返回有效结果")
	}
	msg := map[string]any{}
	if choice, ok := choices[0].(map[string]any); ok {
		if m, ok := choice["message"].(map[string]any); ok {
			msg = m
		}
	}
	toolCalls := toolCallsFromMessage(msg)
	if len(toolCalls) > 0 {
		for _, tc := range toolCalls {
			fname, arguments := toolCallFunction(tc)
			if fname == "add_transfer" || fname == "add_repayment" {
				var data map[string]any
				if err := json.Unmarshal([]byte(arguments), &data); err != nil || data == nil {
					return nil, httpErr(502, "大模型返回的资产操作参数无法解析")
				}
				amountVal, hasAmount := data["amount"]
				if !hasAmount {
					return nil, httpErr(502, "大模型返回了无效的金额或日期")
				}
				amount, e := strictFloat(amountVal)
				if e != nil {
					return nil, httpErr(502, "大模型返回了无效的金额或日期")
				}
				fee := 0.0
				if feeRaw, ok := data["fee"]; ok && pyTruthy(feeRaw) {
					fee, e = strictFloat(feeRaw)
					if e != nil {
						return nil, httpErr(502, "大模型返回了无效的金额或日期")
					}
				}
				dateVal, hasDate := data["date"]
				dateStr, dateIsStr := dateVal.(string)
				if !hasDate || !dateIsStr || !parseDateStrict(dateStr) {
					return nil, httpErr(502, "大模型返回了无效的金额或日期")
				}
				data["amount"] = amount
				data["fee"] = fee
				if amount <= 0 || fee < 0 {
					return nil, httpErr(502, "大模型返回了无效的转账金额或手续费")
				}
				src, srcOK := data["source_asset"].(string)
				tgt, tgtOK := data["target_asset"].(string)
				if !srcOK || !tgtOK || !containsStr(channels, src) || !containsStr(channels, tgt) {
					return nil, httpErr(502, "大模型返回了无效的资产账户")
				}
				if src == tgt {
					return nil, httpErr(502, "操作来源资产和目标资产不能相同")
				}
				feeCat, feeCatOK := data["fee_category"].(string)
				if !feeCatOK || !containsStr(expenseCats, feeCat) {
					if len(expenseCats) > 0 {
						data["fee_category"] = expenseCats[0]
					} else {
						data["fee_category"] = "其他"
					}
				}
				data["note"] = TrimSpace(strField(data, "note"))
				action := "confirm_transfer"
				label := "资产转账"
				if fname == "add_repayment" {
					action = "confirm_repayment"
					label = "资产还款"
				}
				reply := messageContent(msg)
				if reply == "" {
					reply = fmt.Sprintf("识别到一笔%s请求，请确认后保存。", label)
				}
				return map[string]any{"action": action, "transaction": data, "reply": reply}, nil
			}
			if fname == "add_transaction" {
				var data map[string]any
				if err := json.Unmarshal([]byte(arguments), &data); err != nil || data == nil {
					return nil, httpErr(502, "大模型返回的记账参数无法解析")
				}
				kind, kindOK := data["kind"].(string)
				if !kindOK || (kind != "income" && kind != "expense") {
					return nil, httpErr(502, "大模型返回了无效的收支类型")
				}
				options := expenseCats
				if kind == "income" {
					options = incomeCats
				}
				cat, catOK := data["category"].(string)
				if !catOK || !containsStr(options, cat) {
					if len(options) > 0 {
						data["category"] = options[0]
					} else {
						data["category"] = ""
					}
				}
				ch, chOK := data["channel"].(string)
				if !chOK || !containsStr(channels, ch) {
					data["channel"] = channels[0]
				}
				amountVal, hasAmount := data["amount"]
				if !hasAmount {
					return nil, httpErr(502, "大模型返回了无效的金额或日期")
				}
				amount, e := strictFloat(amountVal)
				if e != nil {
					return nil, httpErr(502, "大模型返回了无效的金额或日期")
				}
				dateVal, hasDate := data["date"]
				dateStr, dateIsStr := dateVal.(string)
				if !hasDate || !dateIsStr || !parseDateStrict(dateStr) {
					return nil, httpErr(502, "大模型返回了无效的金额或日期")
				}
				data["amount"] = amount
				if amount <= 0 {
					return nil, httpErr(502, "大模型返回了无效的金额")
				}
				data["note"] = TrimSpace(strField(data, "note"))
				reply := messageContent(msg)
				if reply == "" {
					reply = "识别到一笔记账请求，请确认登记。"
				}
				return map[string]any{"action": "confirm_transaction", "transaction": data, "reply": reply}, nil
			}
		}
	}
	reply := messageContent(msg)
	if reply == "" {
		reply = "我没有识别到记账请求。"
	}
	return map[string]any{"action": "reply", "reply": reply}, nil
}

// ---------- AI 聊天记录持久化 ----------

// ListAIMessages 对应 GET /api/ai/messages。
func (s *Service) ListAIMessages(session string) ([]models.AIChatMessageOut, error) {
	rows, err := s.DB.Query(`SELECT id, role, content, COALESCE(meta, ''), COALESCE(created_at, '')
		FROM ai_chat_messages WHERE session = ? ORDER BY id LIMIT 500`, session)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []models.AIChatMessageOut{}
	for rows.Next() {
		var m models.AIChatMessageOut
		var metaRaw, createdAt string
		if err := rows.Scan(&m.ID, &m.Role, &m.Content, &metaRaw, &createdAt); err != nil {
			return nil, err
		}
		if metaRaw != "" {
			var v any
			if err := json.Unmarshal([]byte(metaRaw), &v); err == nil {
				m.Meta = v
			}
		}
		m.CreatedAt = models.DBToMsgTime(createdAt)
		out = append(out, m)
	}
	return out, rows.Err()
}

// AddAIMessage 对应 POST /api/ai/messages。
func (s *Service) AddAIMessage(in models.AIChatMessageIn) (int64, error) {
	if err := validatePattern("session", in.Session, "^(accounting|assistant)$"); err != nil {
		return 0, err
	}
	if err := validatePattern("role", in.Role, "^(user|assistant)$"); err != nil {
		return 0, err
	}
	if err := validateStrLen("content", in.Content, 1, 8000); err != nil {
		return 0, err
	}
	var metaVal any
	if in.Meta != nil {
		metaVal = *in.Meta
	}
	res, err := s.DB.Exec(`INSERT INTO ai_chat_messages (session, role, content, meta, created_at) VALUES (?, ?, ?, ?, ?)`,
		in.Session, in.Role, in.Content, metaVal, models.NowDB())
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// ClearAIMessages 对应 DELETE /api/ai/messages。
func (s *Service) ClearAIMessages(session string) error {
	_, err := s.DB.Exec(`DELETE FROM ai_chat_messages WHERE session = ?`, session)
	return err
}

var _ = strings.TrimSpace
