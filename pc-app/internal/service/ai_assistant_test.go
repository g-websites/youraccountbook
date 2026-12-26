package service

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"accountbook/internal/config"
	"accountbook/internal/models"
)

func newServiceForTest(t *testing.T) *Service {
	t.Helper()
	dir := t.TempDir()
	p := config.Paths{
		DataDir:    dir,
		ConfigDir:  filepath.Join(dir, "config"),
		LogsDir:    filepath.Join(dir, "logs"),
		DataSubdir: filepath.Join(dir, "data"),
	}
	p.DBPath = filepath.Join(p.DataSubdir, "account.db")
	p.ConfigPath = filepath.Join(p.ConfigDir, "app_config.json")
	p.LogPath = filepath.Join(p.LogsDir, "app.log")
	svc, err := New(p, config.NewLogger(p.LogPath))
	if err != nil {
		t.Fatalf("service.New: %v", err)
	}
	t.Cleanup(svc.Close)
	return svc
}

func planInput(over map[string]any) models.PlanIn {
	p := map[string]any{
		"title": "季度储蓄目标", "category": "财务", "priority": 2,
		"start_date": "2026-11-01", "due_date": "2026-12-31",
		"actual_start": "", "actual_done": "", "status": "todo", "note": "存够 3 万",
	}
	for k, v := range over {
		p[k] = v
	}
	raw, _ := json.Marshal(p)
	var in models.PlanIn
	_ = json.Unmarshal(raw, &in)
	return in
}

func TestAssistantToolDefinitionsIncludePlans(t *testing.T) {
	names := []string{}
	for _, it := range assistantTools() {
		fn := it.(map[string]any)["function"].(map[string]any)
		names = append(names, fn["name"].(string))
	}
	for _, want := range []string{"list_plans", "add_plan", "update_plan", "get_monthly_summary", "get_asset_balance"} {
		found := false
		for _, n := range names {
			if n == want {
				found = true
			}
		}
		if !found {
			t.Fatalf("tool %q missing in %v", want, names)
		}
	}
}

func TestAssistantListPlansToolExecutes(t *testing.T) {
	s := newServiceForTest(t)
	if _, err := s.CreatePlan(planInput(map[string]any{"title": "AI工具待办", "category": "工作", "note": "工具查询"})); err != nil {
		t.Fatal(err)
	}
	data := s.executeAssistantTool("list_plans", map[string]any{"keyword": "AI工具"})
	plans := data["plans"].([]any)
	if len(plans) != 1 {
		t.Fatalf("want 1 plan, got %v", data)
	}
	if plans[0].(map[string]any)["title"] != "AI工具待办" {
		t.Fatalf("unexpected plan: %v", plans[0])
	}
}

func TestAssistantListPlansKeywordMiss(t *testing.T) {
	s := newServiceForTest(t)
	if _, err := s.CreatePlan(planInput(map[string]any{"title": "不相关事项", "category": "生活"})); err != nil {
		t.Fatal(err)
	}
	data := s.executeAssistantTool("list_plans", map[string]any{"keyword": "不存在的关键词"})
	if plans := data["plans"].([]any); len(plans) != 0 {
		t.Fatalf("want empty plans, got %v", plans)
	}
}

func TestParseDSMLTextToolCalls(t *testing.T) {
	sample := "< | DSML | calls>\n" +
		`< | DSML | invoke name="add_plan">` + "\n" +
		`< | DSML | parameter name="title" string="true">看完一本书</ | DSML | parameter>` + "\n" +
		`< | DSML | parameter name="category" string="true">学习</ | DSML | parameter>` + "\n" +
		`< | DSML | parameter name="start_date" string="true">2026-11-15</ | DSML | parameter>` + "\n" +
		`< | DSML | parameter name="due_date" string="true">2026-11-21</ | DSML | parameter>` + "\n" +
		`< | DSML | parameter name="description" string="true">本周六前看完</ | DSML | parameter>` + "\n" +
		"</ | DSML | invoke>\n" +
		"</ | DSML | calls>"
	calls := parseTextToolCalls(sample)
	if len(calls) != 1 {
		t.Fatalf("want 1 call, got %d: %v", len(calls), calls)
	}
	fn := calls[0].(map[string]any)["function"].(map[string]any)
	if fn["name"] != "add_plan" {
		t.Fatalf("unexpected name: %v", fn["name"])
	}
	args := map[string]any{}
	if err := json.Unmarshal([]byte(fn["arguments"].(string)), &args); err != nil {
		t.Fatal(err)
	}
	if args["title"] != "看完一本书" || args["category"] != "学习" || args["due_date"] != "2026-11-21" || args["description"] != "本周六前看完" {
		t.Fatalf("unexpected args: %v", args)
	}
}

func TestParseDSMLNoSpacePrefix(t *testing.T) {
	sample := "<|DSML|calls>\n" +
		`<|DSML|invoke name="add_plan">` + "\n" +
		`<|DSML|parameter name="title" string="true">看完一本书</|DSML|parameter>` + "\n" +
		`<|DSML|parameter name="notes" string="true">备注别名</|DSML|parameter>` + "\n" +
		"</|DSML|invoke>\n" +
		"</|DSML|calls>"
	calls := parseTextToolCalls(sample)
	if len(calls) != 1 {
		t.Fatalf("want 1 call, got %d", len(calls))
	}
	fn := calls[0].(map[string]any)["function"].(map[string]any)
	args := map[string]any{}
	if err := json.Unmarshal([]byte(fn["arguments"].(string)), &args); err != nil {
		t.Fatal(err)
	}
	if args["title"] != "看完一本书" || args["notes"] != "备注别名" {
		t.Fatalf("unexpected args: %v", args)
	}
}

func TestParseTextToolCallsEmpty(t *testing.T) {
	if calls := parseTextToolCalls("普通文本，没有工具调用"); len(calls) != 0 {
		t.Fatalf("want none, got %v", calls)
	}
}

func TestParseDSMLUpdatePlanWithIDAlias(t *testing.T) {
	sample := "< | DSML | calls>\n" +
		`< | DSML | invoke name="update_plan">` + "\n" +
		`< | DSML | parameter name="id" string="true">1</ | DSML | parameter>` + "\n" +
		`< | DSML | parameter name="status" string="true">doing</ | DSML | parameter>` + "\n" +
		`< | DSML | parameter name="actual_start" string="true">2026-11-15</ | DSML | parameter>` + "\n" +
		"</ | DSML | invoke>\n" +
		"</ | DSML | calls>"
	calls := parseTextToolCalls(sample)
	if len(calls) != 1 {
		t.Fatalf("want 1 call, got %d", len(calls))
	}
	fn := calls[0].(map[string]any)["function"].(map[string]any)
	if fn["name"] != "update_plan" {
		t.Fatalf("unexpected name: %v", fn["name"])
	}
	args := map[string]any{}
	if err := json.Unmarshal([]byte(fn["arguments"].(string)), &args); err != nil {
		t.Fatal(err)
	}
	// 解析器只把负数转数值，正整数 "1" 保持字符串；intFromAny 会兼容两种形式
	if got, err := intFromAny(args["id"]); err != nil || got != 1 {
		t.Fatalf("id alias should resolve to 1: %v (%v)", args["id"], err)
	}
	if args["status"] != "doing" {
		t.Fatalf("unexpected status: %v", args["status"])
	}
}

func TestUpdatePlanIDAliasLocatesPlan(t *testing.T) {
	s := newServiceForTest(t)
	plan, err := s.CreatePlan(planInput(map[string]any{"title": "看完《红楼梦》", "category": "学习", "status": "todo"}))
	if err != nil {
		t.Fatal(err)
	}
	target, resolved := s.resolvePlanTarget(map[string]any{"id": float64(plan.ID), "status": "doing"})
	if target == nil || resolved == nil || *resolved != plan.ID {
		t.Fatalf("plan not resolved: %v %v", target, resolved)
	}
	pr := target.Priority
	in := models.PlanIn{
		Title: target.Title, Category: target.Category, Priority: &pr,
		StartDate: target.StartDate, DueDate: target.DueDate,
		ActualStart: "", ActualDone: "", Status: "doing", Note: target.Note,
	}
	updated, err := s.UpdatePlan(plan.ID, in)
	if err != nil {
		t.Fatalf("update: %v", err)
	}
	if updated.Status != "doing" || updated.ActualStart == "" {
		t.Fatalf("status/actual_start not updated: %+v", updated)
	}
}

func TestResolvePlanFallbackByKeyword(t *testing.T) {
	s := newServiceForTest(t)
	plan, err := s.CreatePlan(planInput(map[string]any{"title": "看完《红楼梦》", "category": "学习", "status": "todo"}))
	if err != nil {
		t.Fatal(err)
	}
	target, pid := s.resolvePlanTarget(map[string]any{"plan_id": float64(999), "keyword": "红楼梦"})
	if target == nil || pid == nil || *pid != target.ID {
		t.Fatalf("fallback by keyword failed: %v %v", target, pid)
	}
	if !strings.Contains(target.Title, "红楼梦") {
		t.Fatalf("unexpected title: %s", target.Title)
	}
	target2, pid2 := s.resolvePlanTarget(map[string]any{"title": "红楼梦", "status": "doing"})
	if target2 == nil || pid2 == nil || *pid2 != plan.ID {
		t.Fatalf("fallback by title failed: %v %v", target2, pid2)
	}
}

func TestResolvePlanKeywordMultipleMatchesRejected(t *testing.T) {
	s := newServiceForTest(t)
	if _, err := s.CreatePlan(planInput(map[string]any{"title": "跑步计划一", "category": "生活"})); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreatePlan(planInput(map[string]any{"title": "跑步计划二", "category": "生活"})); err != nil {
		t.Fatal(err)
	}
	target, pid := s.resolvePlanTarget(map[string]any{"keyword": "跑步"})
	if target != nil || pid != nil {
		t.Fatalf("multiple matches must not resolve: %v %v", target, pid)
	}
}

// TestParseAITransactionWithMockLLM 用本地 mock 的 OpenAI 兼容接口验证 /api/ai/parse 全链路。
func TestParseAITransactionWithMockLLM(t *testing.T) {
	s := newServiceForTest(t)
	if _, err := s.CreateAsset(models.AssetIn{Name: "微信", Kind: "电子钱包", Balance: 1000}); err != nil {
		t.Fatal(err)
	}
	var calls int32
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		if !strings.HasSuffix(r.URL.Path, "/chat/completions") {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"mock","choices":[{"index":0,"finish_reason":"tool_calls","message":{"role":"assistant","content":"","tool_calls":[{"id":"call_1","type":"function","function":{"name":"add_transaction","arguments":"{\"kind\":\"expense\",\"amount\":20,\"category\":\"餐饮\",\"channel\":\"微信\",\"date\":\"2026-11-08\",\"note\":\" 午餐 \"}"}}]}}]}`))
	}))
	defer mock.Close()
	if _, err := s.UpdateConfig(models.ConfigIn{AIBaseURL: mock.URL, AIAPIKey: "sk-test", AIModel: "mock-model"}); err != nil {
		t.Fatal(err)
	}
	out, err := s.ParseAITransaction("午餐花了20元")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if out["action"] != "confirm_transaction" {
		t.Fatalf("unexpected action: %v", out)
	}
	tx := out["transaction"].(map[string]any)
	if tx["kind"] != "expense" || tx["amount"] != 20.0 || tx["category"] != "餐饮" || tx["channel"] != "微信" || tx["note"] != "午餐" || tx["date"] != "2026-11-08" {
		t.Fatalf("unexpected transaction: %v", tx)
	}
	if out["reply"] != "识别到一笔记账请求，请确认登记。" {
		t.Fatalf("unexpected reply: %v", out["reply"])
	}
	if atomic.LoadInt32(&calls) != 1 {
		t.Fatalf("want 1 LLM call, got %d", calls)
	}
}

// TestParseAITransactionTransferWithMockLLM 验证转账意图识别。
func TestParseAITransactionTransferWithMockLLM(t *testing.T) {
	s := newServiceForTest(t)
	if _, err := s.CreateAsset(models.AssetIn{Name: "微信", Kind: "电子钱包", Balance: 1000}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateAsset(models.AssetIn{Name: "银行卡", Kind: "银行卡", Balance: 0}); err != nil {
		t.Fatal(err)
	}
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"","tool_calls":[{"id":"c1","type":"function","function":{"name":"add_transfer","arguments":"{\"source_asset\":\"微信\",\"target_asset\":\"银行卡\",\"amount\":300,\"fee\":0,\"date\":\"2026-11-16\",\"note\":\"\"}"}}]}}]}`))
	}))
	defer mock.Close()
	if _, err := s.UpdateConfig(models.ConfigIn{AIBaseURL: mock.URL, AIAPIKey: "sk-test", AIModel: "mock-model"}); err != nil {
		t.Fatal(err)
	}
	out, err := s.ParseAITransaction("从微信转300到银行卡")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if out["action"] != "confirm_transfer" {
		t.Fatalf("unexpected action: %v", out)
	}
	tx := out["transaction"].(map[string]any)
	if tx["source_asset"] != "微信" || tx["target_asset"] != "银行卡" || tx["amount"] != 300.0 {
		t.Fatalf("unexpected transfer: %v", tx)
	}
}

// TestAssistantChatQueryToolWithMockLLM 验证助手查询类工具回环与消息持久化。
func TestAssistantChatQueryToolWithMockLLM(t *testing.T) {
	s := newServiceForTest(t)
	if _, err := s.CreatePlan(planInput(map[string]any{"title": "AI助手测试计划", "category": "工作"})); err != nil {
		t.Fatal(err)
	}
	var calls int32
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := atomic.AddInt32(&calls, 1)
		w.Header().Set("Content-Type", "application/json")
		if n == 1 {
			_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"","tool_calls":[{"id":"call_q","type":"function","function":{"name":"list_plans","arguments":"{\"keyword\":\"AI助手\"}"}}]}}]}`))
			return
		}
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"你有 1 个计划：AI助手测试计划。"}}]}`))
	}))
	defer mock.Close()
	if _, err := s.UpdateConfig(models.ConfigIn{AIBaseURL: mock.URL, AIAPIKey: "sk-test", AIModel: "mock-model"}); err != nil {
		t.Fatal(err)
	}
	out, err := s.AssistantChat("我有哪些计划？")
	if err != nil {
		t.Fatalf("assistant: %v", err)
	}
	reply, _ := out["reply"].(string)
	if !strings.Contains(reply, "AI助手测试计划") {
		t.Fatalf("unexpected reply: %v", out)
	}
	trace, _ := out["tool_trace"].([]any)
	if len(trace) == 0 {
		t.Fatalf("tool_trace missing: %v", out)
	}
	first := trace[0].(map[string]any)
	if first["tool"] != "list_plans" {
		t.Fatalf("unexpected tool_trace: %v", first)
	}
	// 持久化：user + assistant 两条，assistant 带 tool_trace meta
	msgs, err := s.ListAIMessages("assistant")
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) < 2 {
		t.Fatalf("want at least 2 messages, got %d", len(msgs))
	}
	last := msgs[len(msgs)-1]
	if last.Role != "assistant" {
		t.Fatalf("last message role = %s", last.Role)
	}
	meta, ok := last.Meta.(map[string]any)
	if !ok || meta["tool_trace"] == nil {
		t.Fatalf("assistant meta should include tool_trace: %#v", last.Meta)
	}
}
