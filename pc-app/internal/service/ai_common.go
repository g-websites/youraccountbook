package service

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

var (
	errStrictFloat = errors.New("invalid float")

	reDSMLTag    = regexp.MustCompile(`</?\s*\|\s*DSML\s*\|[^>]*>`)
	reXMLToolTag = regexp.MustCompile(`</?\s*(?:tool_call|tool_calls|calls|invoke|parameter|function)[^>]*>`)
	reParamLine  = regexp.MustCompile(`(?m)^\s*(?:kind|amount|category|channel|date|note|source_asset|target_asset|fee|fee_category)\s*=\s*"[^"]*"\s*$`)
	reBlankLines = regexp.MustCompile(`\n{3,}`)
	reDSMLOpen   = regexp.MustCompile(`<\s*\|?\s*DSML\s*\|?\s*`)
	reDSMLClose  = regexp.MustCompile(`</\s*\|?\s*DSML\s*\|?\s*`)
	reInvoke     = regexp.MustCompile(`(?s)<(invoke|function)\b[^>]*\bname\s*=\s*([^ >]+)[^>]*>(.*?)` + "<" + `/(invoke|function)>`)
	reParameter  = regexp.MustCompile(`(?s)<parameter\b[^>]*\bname\s*=\s*([^ >]+)[^>]*>(.*?)` + "<" + `/parameter>`)
	reNegInt     = regexp.MustCompile(`^-\d+$`)
	reNegFloat   = regexp.MustCompile(`^-\d+\.\d+$`)
)

// strictFloat 对齐 Python float(x)：缺失/None/非数字字符串报错。
func strictFloat(v any) (float64, error) {
	switch x := v.(type) {
	case float64:
		return x, nil
	case float32:
		return float64(x), nil
	case int:
		return float64(x), nil
	case int64:
		return float64(x), nil
	case json.Number:
		return x.Float64()
	case string:
		s := strings.TrimSpace(x)
		if s == "" {
			return 0, errStrictFloat
		}
		f, err := strconv.ParseFloat(s, 64)
		if err != nil {
			return 0, errStrictFloat
		}
		return f, nil
	case bool:
		if x {
			return 1, nil
		}
		return 0, nil
	}
	return 0, errStrictFloat
}

// intFromAny 对齐 Python int(x)：支持整数、浮点截断、数字字符串。
func intFromAny(v any) (int, error) {
	switch x := v.(type) {
	case float64:
		return int(x), nil
	case int:
		return x, nil
	case int64:
		return int(x), nil
	case json.Number:
		if i, err := x.Int64(); err == nil {
			return int(i), nil
		}
		f, err := x.Float64()
		return int(f), err
	case string:
		s := strings.TrimSpace(x)
		if s == "" {
			return 0, errStrictFloat
		}
		if i, err := strconv.Atoi(s); err == nil {
			return i, nil
		}
		if f, err := strconv.ParseFloat(s, 64); err == nil {
			return int(f), nil
		}
		return 0, errStrictFloat
	case bool:
		if x {
			return 1, nil
		}
		return 0, nil
	}
	return 0, errStrictFloat
}

// llmPayload 对应 OpenAI 兼容 /chat/completions 调用。
type llmPayload struct {
	Model       string  `json:"model"`
	Messages    []any   `json:"messages"`
	Tools       []any   `json:"tools,omitempty"`
	ToolChoice  string  `json:"tool_choice,omitempty"`
	Temperature float64 `json:"temperature"`
}

// callLLM 发起大模型请求；HTTP 非 2xx 返回对应状态码 + 指定前缀 + 响应体前 500 字；
// 网络错误返回 502。prefix 区分首次/二次调用错误文案。
func (s *Service) callLLM(baseURL, apiKey string, payload llmPayload, timeout time.Duration, errPrefix string) (map[string]any, error) {
	bodyBytes, err := marshalNoEscape(payload)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequest(http.MethodPost, baseURL+"/chat/completions", bytes.NewReader(bodyBytes))
	if err != nil {
		return nil, httpErr(502, "无法连接大模型服务："+err.Error())
	}
	req.Header.Set("Authorization", "Bearer "+apiKey)
	req.Header.Set("Content-Type", "application/json")
	client := &http.Client{Timeout: timeout}
	resp, err := client.Do(req)
	if err != nil {
		return nil, httpErr(502, "无法连接大模型服务："+err.Error())
	}
	defer resp.Body.Close()
	raw, readErr := io.ReadAll(resp.Body)
	if readErr != nil {
		return nil, httpErr(502, "无法连接大模型服务："+readErr.Error())
	}
	if resp.StatusCode >= 400 {
		detail := truncateRunes(string(raw), 500)
		return nil, httpErr(resp.StatusCode, errPrefix+detail)
	}
	var result map[string]any
	if err := json.Unmarshal(raw, &result); err != nil {
		return nil, httpErr(502, "大模型未返回有效结果")
	}
	return result, nil
}

func truncateRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n])
}

// readAIConfig 对应 1.0 _read_ai_config。
func (s *Service) readAIConfig(q querier) (baseURL, apiKey, model string, err error) {
	baseURL, err = s.settingString(q, "ai_base_url")
	if err != nil {
		return
	}
	apiKey, err = s.settingString(q, "ai_api_key")
	if err != nil {
		return
	}
	model, err = s.settingString(q, "ai_model")
	if err != nil {
		return
	}
	baseURL = strings.TrimRight(TrimSpace(baseURL), "/")
	apiKey = TrimSpace(apiKey)
	model = TrimSpace(model)
	if baseURL == "" || apiKey == "" || model == "" {
		err = httpErr(400, "请先在配置模块填写大模型 Base URL、API Key 和模型名称")
	}
	return
}

// cleanAIContent 清洗大模型回复里夹带的 DSML/工具调用标记。
func cleanAIContent(text string) string {
	if text == "" {
		return ""
	}
	s := reDSMLTag.ReplaceAllString(text, "")
	s = reXMLToolTag.ReplaceAllString(s, "")
	s = reParamLine.ReplaceAllString(s, "")
	s = reBlankLines.ReplaceAllString(s, "\n\n")
	return TrimSpace(s)
}

// parseTextToolCalls 兜底解析 DSML/XML 文本形式的工具调用。
func parseTextToolCalls(text string) []any {
	if text == "" {
		return nil
	}
	s := reDSMLOpen.ReplaceAllString(text, "<")
	s = reDSMLClose.ReplaceAllString(s, "<"+"/")
	calls := []any{}
	for _, m := range reInvoke.FindAllStringSubmatch(s, -1) {
		fname := strings.Trim(strings.Trim(TrimSpace(m[2]), `"`), `'`)
		body := m[3]
		args := map[string]any{}
		for _, pm := range reParameter.FindAllStringSubmatch(body, -1) {
			pname := strings.Trim(strings.Trim(TrimSpace(pm[1]), `"`), `'`)
			pval := strings.Trim(strings.Trim(TrimSpace(pm[2]), `"`), `'`)
			switch {
			case reNegInt.MatchString(pval):
				if i, err := strconv.Atoi(pval); err == nil {
					args[pname] = i
				} else {
					args[pname] = pval
				}
			case reNegFloat.MatchString(pval):
				if f, err := strconv.ParseFloat(pval, 64); err == nil {
					args[pname] = f
				} else {
					args[pname] = pval
				}
			case strings.EqualFold(pval, "true") || strings.EqualFold(pval, "false"):
				args[pname] = strings.EqualFold(pval, "true")
			default:
				args[pname] = pval
			}
		}
		argBytes, _ := marshalNoEscape(args)
		calls = append(calls, map[string]any{
			"function": map[string]any{"name": fname, "arguments": string(argBytes)},
		})
	}
	return calls
}

// parseAIDate 智能解析 AI 返回的日期，支持 YYYY-MM-DD、YYYY/M/D、今天/昨天/明天。
func parseAIDate(raw any) string {
	if !pyTruthy(raw) {
		return ""
	}
	s := TrimSpace(toStr(raw))
	today := time.Now()
	switch s {
	case "今天", "今日", "today":
		return today.Format("2006-01-02")
	case "昨天", "昨日", "yesterday":
		return today.AddDate(0, 0, -1).Format("2006-01-02")
	case "明天", "明日", "tomorrow":
		return today.AddDate(0, 0, 1).Format("2006-01-02")
	}
	layouts := []string{"2006-1-2", "2006/1/2", "2006.1.2", "2006年1月2日"}
	for _, l := range layouts {
		if t, err := time.ParseInLocation(l, s, time.Local); err == nil {
			return t.Format("2006-01-02")
		}
	}
	return ""
}

// parseDateStrict 模拟 datetime.strptime(s, "%Y-%m-%d") 校验。
func parseDateStrict(s string) bool {
	if _, err := time.ParseInLocation("2006-1-2", s, time.Local); err == nil {
		return true
	}
	_, err := time.ParseInLocation("2006-01-02", s, time.Local)
	return err == nil
}

// fuzzyChannel 模糊匹配资产账户名，包含关键词即可。
func fuzzyChannel(name any, channels []string) string {
	s := toStr(name)
	if !pyTruthy(name) || s == "" {
		if len(channels) > 0 {
			return channels[0]
		}
		return ""
	}
	if containsStr(channels, s) {
		return s
	}
	for _, ch := range channels {
		if strings.Contains(s, ch) || strings.Contains(ch, s) {
			return ch
		}
	}
	if len(channels) > 0 {
		return channels[0]
	}
	return ""
}

func messageContent(msg map[string]any) string {
	v, ok := msg["content"]
	if !ok || v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	return toStr(v)
}

// toolCallsFromMessage 提取标准 tool_calls；没有则兜底解析文本。
func toolCallsFromMessage(msg map[string]any) []any {
	if raw, ok := msg["tool_calls"].([]any); ok && len(raw) > 0 {
		return raw
	}
	return parseTextToolCalls(messageContent(msg))
}

func toolCallFunction(tc any) (name string, arguments string) {
	m, ok := tc.(map[string]any)
	if !ok {
		return "", "{}"
	}
	fn, ok := m["function"].(map[string]any)
	if !ok {
		return "", "{}"
	}
	if n, ok := fn["name"].(string); ok {
		name = n
	}
	switch a := fn["arguments"].(type) {
	case string:
		arguments = a
	case nil:
		arguments = "{}"
	default:
		if b, err := marshalNoEscape(a); err == nil {
			arguments = string(b)
		} else {
			arguments = "{}"
		}
	}
	return name, arguments
}

func toolCallID(tc any) any {
	if m, ok := tc.(map[string]any); ok {
		if id, exists := m["id"]; exists {
			return id
		}
	}
	return nil
}
