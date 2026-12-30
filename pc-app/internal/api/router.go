package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"accountbook/internal/models"
	"accountbook/internal/service"
)

// Server 承载与 1.0 FastAPI 完全一致的 /api/* 路由。
// Wails 绑定通过 Call 在同一进程内调用；HTTP 端（测试/兼容）直接使用 Handler。
type Server struct {
	Svc *service.Service
}

func New(svc *service.Service) *Server {
	return &Server{Svc: svc}
}

// Handler 返回完整路由（Go 1.22+ ServeMux 方法+路径模式）。
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()

	// 交易明细
	mux.HandleFunc("POST /api/transactions", s.createTransaction)
	mux.HandleFunc("GET /api/transactions", s.listTransactions)
	mux.HandleFunc("PUT /api/transactions/{id}", s.updateTransaction)
	mux.HandleFunc("DELETE /api/transactions/{id}", s.deleteTransaction)
	mux.HandleFunc("GET /api/transactions/{id}/attachments", s.listTransactionAttachments)
	mux.HandleFunc("POST /api/transactions/{id}/attachments", s.addTransactionAttachments)
	mux.HandleFunc("DELETE /api/attachments/{id}", s.deleteAttachment)

	// 资产台账与流水
	mux.HandleFunc("GET /api/assets", s.listAssets)
	mux.HandleFunc("GET /api/assets/{id}/ledger", s.assetLedger)
	mux.HandleFunc("POST /api/assets", s.createAsset)
	mux.HandleFunc("PUT /api/assets/{id}", s.updateAsset)
	mux.HandleFunc("DELETE /api/assets/{id}", s.deleteAsset)

	// 账户管理
	mux.HandleFunc("GET /api/accounts", s.listAccounts)
	mux.HandleFunc("POST /api/accounts", s.createAccount)
	mux.HandleFunc("PUT /api/accounts/{id}", s.updateAccount)
	mux.HandleFunc("DELETE /api/accounts/{id}", s.deleteAccount)

	// 计划管理
	mux.HandleFunc("GET /api/plans", s.listPlans)
	mux.HandleFunc("POST /api/plans", s.createPlan)
	mux.HandleFunc("PUT /api/plans/{id}", s.updatePlan)
	mux.HandleFunc("DELETE /api/plans/{id}", s.deletePlan)

	// 业务配置
	mux.HandleFunc("GET /api/config", s.getConfig)
	mux.HandleFunc("PUT /api/config", s.updateConfig)

	// 系统配置与数据维护
	mux.HandleFunc("GET /api/system/config", s.getSystemConfig)
	mux.HandleFunc("PUT /api/system/config", s.putSystemConfig)
	mux.HandleFunc("POST /api/system/quit", s.systemQuit)
	mux.HandleFunc("POST /api/system/restore-db", s.restoreDB)

	// 离线授权
	mux.HandleFunc("GET /api/license", s.getLicense)
	mux.HandleFunc("POST /api/license/verify", s.verifyLicense)

	// AI 记账 / 转账 / 还款
	mux.HandleFunc("POST /api/ai/parse", s.aiParse)
	mux.HandleFunc("POST /api/ai/transfer", s.createTransfer)
	mux.HandleFunc("POST /api/transfer", s.createTransfer)
	mux.HandleFunc("POST /api/ai/repayment", s.createRepayment)

	// AI 聊天记录
	mux.HandleFunc("GET /api/ai/messages", s.listAIMessages)
	mux.HandleFunc("POST /api/ai/messages", s.addAIMessage)
	mux.HandleFunc("DELETE /api/ai/messages", s.clearAIMessages)

	// AI 助手
	mux.HandleFunc("POST /api/ai/assistant-chat", s.assistantChat)

	// 统计与导出
	mux.HandleFunc("GET /api/date-range", s.dateRange)
	mux.HandleFunc("GET /api/stats", s.stats)
	mux.HandleFunc("GET /api/export/ledger", s.exportLedger)

	// 账单导入
	mux.HandleFunc("POST /api/import/alipay", s.importAlipayBill)
	mux.HandleFunc("POST /api/import/wechat", s.importWechatBill)

	// 移动端同步（PC 设置页）
	mux.HandleFunc("GET /api/sync/state", s.syncState)
	mux.HandleFunc("POST /api/sync/toggle", s.syncToggle)
	mux.HandleFunc("PUT /api/sync/default-validity", s.syncDefaultValidity)
	mux.HandleFunc("PUT /api/sync/devices/{id}/validity", s.syncDeviceValidity)
	mux.HandleFunc("POST /api/sync/devices/{id}/init-from-android", s.syncInitFromAndroid)
	mux.HandleFunc("DELETE /api/sync/devices/{id}", s.syncRevokeDevice)
	mux.HandleFunc("GET /api/sync/conflicts", s.syncConflicts)
	mux.HandleFunc("POST /api/sync/conflicts/resolve", s.syncResolveConflict)

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.Svc != nil && s.Svc.ReadOnly && r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodOptions {
			service.WriteError(w, service.Errf(403, "归档账本为只读，不能修改数据"))
			return
		}
		mux.ServeHTTP(w, r)
	})
}

// ---------- 进程内桥接（Wails 绑定调用） ----------

type memResponse struct {
	header http.Header
	status int
	buf    bytes.Buffer
}

func (m *memResponse) Header() http.Header {
	if m.header == nil {
		m.header = http.Header{}
	}
	return m.header
}

func (m *memResponse) Write(b []byte) (int, error) {
	if m.status == 0 {
		m.status = 200
	}
	return m.buf.Write(b)
}

func (m *memResponse) WriteHeader(code int) {
	m.status = code
}

// Call 以 (method, path, body) 形式在进程内路由请求，返回状态码与响应体。
func (s *Server) Call(method, rawPath, body string) (int, []byte) {
	if !strings.HasPrefix(rawPath, "/") {
		rawPath = "/" + rawPath
	}
	req, err := http.NewRequest(method, "http://wails.local"+rawPath, strings.NewReader(body))
	if err != nil {
		return 400, []byte(`{"detail":"请求地址不合法"}`)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := &memResponse{}
	s.Handler().ServeHTTP(rec, req)
	status := rec.status
	if status == 0 {
		status = 200
	}
	return status, rec.buf.Bytes()
}

// ---------- 通用辅助 ----------

func decodeBody(r *http.Request, dst any) error {
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(dst); err != nil {
		return service.Errf(422, "请求参数格式错误")
	}
	return nil
}

func pathInt(r *http.Request, name string) (int64, error) {
	raw := r.PathValue(name)
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return 0, service.Errf(422, "路径参数不合法")
	}
	return id, nil
}

func writeErr(w http.ResponseWriter, err error, logf func(string, ...any)) {
	if logf != nil {
		if he, ok := err.(*service.HTTPError); !ok || he.Status >= 500 {
			logf("API 处理失败: %v", err)
		}
	}
	service.WriteError(w, err)
}

func (s *Server) logf(format string, args ...any) {
	if s.Svc.Log != nil {
		s.Svc.Log.Errorf(format, args...)
	}
}

// ---------- 交易明细 ----------

func (s *Server) createTransaction(w http.ResponseWriter, r *http.Request) {
	var in models.TransactionIn
	if err := decodeBody(r, &in); err != nil {
		writeErr(w, err, s.logf)
		return
	}
	out, err := s.Svc.CreateTransaction(in)
	if err != nil {
		writeErr(w, err, s.logf)
		return
	}
	service.WriteJSON(w, 200, out)
}

func (s *Server) listTransactions(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	page, pageSize, paged, err := parsePageQuery(q, service.DefaultPageSize)
	if err != nil {
		writeErr(w, err, s.logf)
		return
	}
	if paged {
		out, err := s.Svc.ListTransactionsPage(filterFromQuery(q), page, pageSize)
		if err != nil {
			writeErr(w, err, s.logf)
			return
		}
		service.WriteJSON(w, 200, out)
		return
	}
	out, err := s.Svc.ListTransactions(filterFromQuery(q))
	if err != nil {
		writeErr(w, err, s.logf)
		return
	}
	service.WriteJSON(w, 200, out)
}

func parsePageQuery(q url.Values, defaultSize int) (int, int, bool, error) {
	pageRaw, sizeRaw := strings.TrimSpace(q.Get("page")), strings.TrimSpace(q.Get("page_size"))
	if pageRaw == "" && sizeRaw == "" {
		return 1, defaultSize, false, nil
	}
	page, pageSize := 1, defaultSize
	if pageRaw != "" {
		n, err := strconv.Atoi(pageRaw)
		if err != nil || n < 1 {
			return 0, 0, false, service.Errf(422, "页码参数不合法")
		}
		page = n
	}
	if sizeRaw != "" {
		n, err := strconv.Atoi(sizeRaw)
		if err != nil || n < 1 {
			return 0, 0, false, service.Errf(422, "每页数量参数不合法")
		}
		pageSize = n
	}
	return page, pageSize, true, nil
}

func filterFromQuery(q url.Values) service.TransactionFilter {
	return service.TransactionFilter{
		Kind: q.Get("kind"), Category: q.Get("category"), Channel: q.Get("channel"),
		Start: q.Get("start"), End: q.Get("end"), Keyword: q.Get("keyword"),
		Period: q.Get("period"), DateKey: q.Get("date_key"),
	}
}

func (s *Server) updateTransaction(w http.ResponseWriter, r *http.Request) {
	id, err := pathInt(r, "id")
	if err != nil {
		writeErr(w, err, s.logf)
		return
	}
	var in models.TransactionIn
	if err := decodeBody(r, &in); err != nil {
		writeErr(w, err, s.logf)
		return
	}
	out, err := s.Svc.UpdateTransaction(id, in)
	if err != nil {
		writeErr(w, err, s.logf)
		return
	}
	service.WriteJSON(w, 200, out)
}

func (s *Server) deleteTransaction(w http.ResponseWriter, r *http.Request) {
	id, err := pathInt(r, "id")
	if err != nil {
		writeErr(w, err, s.logf)
		return
	}
	if err := s.Svc.DeleteTransaction(id); err != nil {
		writeErr(w, err, s.logf)
		return
	}
	service.WriteJSON(w, 200, map[string]any{"ok": true})
}

// ---------- 资产台账 ----------

func (s *Server) listAssets(w http.ResponseWriter, r *http.Request) {
	out, err := s.Svc.ListAssets()
	if err != nil {
		writeErr(w, err, s.logf)
		return
	}
	service.WriteJSON(w, 200, out)
}

func (s *Server) assetLedger(w http.ResponseWriter, r *http.Request) {
	id, err := pathInt(r, "id")
	if err != nil {
		writeErr(w, err, s.logf)
		return
	}
	q := r.URL.Query()
	page, pageSize, paged, err := parsePageQuery(q, service.DefaultPageSize)
	if err != nil {
		writeErr(w, err, s.logf)
		return
	}
	if paged {
		out, err := s.Svc.GetAssetLedgerPage(id, q.Get("start"), q.Get("end"), page, pageSize)
		if err != nil {
			writeErr(w, err, s.logf)
			return
		}
		service.WriteJSON(w, 200, out)
		return
	}
	out, err := s.Svc.GetAssetLedger(id, q.Get("start"), q.Get("end"))
	if err != nil {
		writeErr(w, err, s.logf)
		return
	}
	service.WriteJSON(w, 200, out)
}

func (s *Server) createAsset(w http.ResponseWriter, r *http.Request) {
	var in models.AssetIn
	if err := decodeBody(r, &in); err != nil {
		writeErr(w, err, s.logf)
		return
	}
	out, err := s.Svc.CreateAsset(in)
	if err != nil {
		writeErr(w, err, s.logf)
		return
	}
	service.WriteJSON(w, 200, out)
}

func (s *Server) updateAsset(w http.ResponseWriter, r *http.Request) {
	id, err := pathInt(r, "id")
	if err != nil {
		writeErr(w, err, s.logf)
		return
	}
	var in models.AssetIn
	if err := decodeBody(r, &in); err != nil {
		writeErr(w, err, s.logf)
		return
	}
	out, err := s.Svc.UpdateAsset(id, in)
	if err != nil {
		writeErr(w, err, s.logf)
		return
	}
	service.WriteJSON(w, 200, out)
}

func (s *Server) deleteAsset(w http.ResponseWriter, r *http.Request) {
	id, err := pathInt(r, "id")
	if err != nil {
		writeErr(w, err, s.logf)
		return
	}
	if err := s.Svc.DeleteAsset(id); err != nil {
		writeErr(w, err, s.logf)
		return
	}
	service.WriteJSON(w, 200, map[string]any{"ok": true})
}

// ---------- 账户管理 ----------

func (s *Server) listAccounts(w http.ResponseWriter, r *http.Request) {
	out, err := s.Svc.ListAccounts()
	if err != nil {
		writeErr(w, err, s.logf)
		return
	}
	service.WriteJSON(w, 200, out)
}

func (s *Server) createAccount(w http.ResponseWriter, r *http.Request) {
	var in models.AccountInfoIn
	if err := decodeBody(r, &in); err != nil {
		writeErr(w, err, s.logf)
		return
	}
	out, err := s.Svc.CreateAccount(in)
	if err != nil {
		writeErr(w, err, s.logf)
		return
	}
	service.WriteJSON(w, 200, out)
}

func (s *Server) updateAccount(w http.ResponseWriter, r *http.Request) {
	id, err := pathInt(r, "id")
	if err != nil {
		writeErr(w, err, s.logf)
		return
	}
	var in models.AccountInfoIn
	if err := decodeBody(r, &in); err != nil {
		writeErr(w, err, s.logf)
		return
	}
	out, err := s.Svc.UpdateAccount(id, in)
	if err != nil {
		writeErr(w, err, s.logf)
		return
	}
	service.WriteJSON(w, 200, out)
}

func (s *Server) deleteAccount(w http.ResponseWriter, r *http.Request) {
	id, err := pathInt(r, "id")
	if err != nil {
		writeErr(w, err, s.logf)
		return
	}
	if err := s.Svc.DeleteAccount(id); err != nil {
		writeErr(w, err, s.logf)
		return
	}
	service.WriteJSON(w, 200, map[string]any{"ok": true})
}

// ---------- 计划管理 ----------

func (s *Server) listPlans(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	out, err := s.Svc.ListPlans(q.Get("category"), q.Get("priority"), q.Get("keyword"))
	if err != nil {
		writeErr(w, err, s.logf)
		return
	}
	service.WriteJSON(w, 200, out)
}

func (s *Server) createPlan(w http.ResponseWriter, r *http.Request) {
	var in models.PlanIn
	if err := decodeBody(r, &in); err != nil {
		writeErr(w, err, s.logf)
		return
	}
	out, err := s.Svc.CreatePlan(in)
	if err != nil {
		writeErr(w, err, s.logf)
		return
	}
	service.WriteJSON(w, 200, out)
}

func (s *Server) updatePlan(w http.ResponseWriter, r *http.Request) {
	id, err := pathInt(r, "id")
	if err != nil {
		writeErr(w, err, s.logf)
		return
	}
	var in models.PlanIn
	if err := decodeBody(r, &in); err != nil {
		writeErr(w, err, s.logf)
		return
	}
	out, err := s.Svc.UpdatePlan(id, in)
	if err != nil {
		writeErr(w, err, s.logf)
		return
	}
	service.WriteJSON(w, 200, out)
}

func (s *Server) deletePlan(w http.ResponseWriter, r *http.Request) {
	id, err := pathInt(r, "id")
	if err != nil {
		writeErr(w, err, s.logf)
		return
	}
	if err := s.Svc.DeletePlan(id); err != nil {
		writeErr(w, err, s.logf)
		return
	}
	service.WriteJSON(w, 200, map[string]any{"ok": true})
}

// ---------- 业务配置 ----------

func (s *Server) getConfig(w http.ResponseWriter, r *http.Request) {
	out, err := s.Svc.GetConfig()
	if err != nil {
		writeErr(w, err, s.logf)
		return
	}
	service.WriteJSON(w, 200, out)
}

func (s *Server) updateConfig(w http.ResponseWriter, r *http.Request) {
	var in models.ConfigIn
	if err := decodeBody(r, &in); err != nil {
		writeErr(w, err, s.logf)
		return
	}
	out, err := s.Svc.UpdateConfig(in)
	if err != nil {
		writeErr(w, err, s.logf)
		return
	}
	service.WriteJSON(w, 200, out)
}

// ---------- 系统配置与数据维护 ----------

func (s *Server) getLicense(w http.ResponseWriter, r *http.Request) {
	service.WriteJSON(w, 200, s.Svc.GetLicenseInfo())
}

func (s *Server) verifyLicense(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Code string `json:"code"`
	}
	if err := decodeBody(r, &in); err != nil {
		writeErr(w, err, s.logf)
		return
	}
	service.WriteJSON(w, 200, s.Svc.VerifyLicense(in.Code))
}

func (s *Server) getSystemConfig(w http.ResponseWriter, r *http.Request) {
	service.WriteJSON(w, 200, s.Svc.GetSystemConfig())
}

func (s *Server) putSystemConfig(w http.ResponseWriter, r *http.Request) {
	// 默认值与 1.0 SystemConfigIn 一致：close_to_tray=True
	in := models.SystemConfigIn{CloseToTray: true}
	if err := decodeBody(r, &in); err != nil {
		writeErr(w, err, s.logf)
		return
	}
	out, err := s.Svc.PutSystemConfig(in)
	if err != nil {
		writeErr(w, err, s.logf)
		return
	}
	service.WriteJSON(w, 200, out)
}

func (s *Server) systemQuit(w http.ResponseWriter, r *http.Request) {
	reason := "user"
	var body struct {
		Reason string `json:"reason"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err == nil && body.Reason != "" {
		reason = body.Reason
	}
	if s.Svc.QuitHook != nil {
		go s.Svc.QuitHook(reason)
	}
	service.WriteJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) restoreDB(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseMultipartForm(128 << 20); err != nil {
		writeErr(w, service.Errf(422, "请上传数据库备份文件"), s.logf)
		return
	}
	file, hdr, err := r.FormFile("file")
	if err != nil {
		writeErr(w, service.Errf(422, "请上传数据库备份文件"), s.logf)
		return
	}
	defer file.Close()
	suffix := filepath.Ext(hdr.Filename)
	if suffix == "" {
		suffix = ".db"
	}
	tmp, err := os.CreateTemp(s.Svc.Paths.DataSubdir, "restore-*"+suffix)
	if err != nil {
		writeErr(w, err, s.logf)
		return
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)
	if _, err := io.Copy(tmp, file); err != nil {
		tmp.Close()
		writeErr(w, service.Errf(500, fmt.Sprintf("恢复失败：%v", err)), s.logf)
		return
	}
	tmp.Close()
	res, err := s.Svc.RestoreFromFile(tmpPath)
	if err != nil {
		writeErr(w, err, s.logf)
		return
	}
	service.WriteJSON(w, 200, res)
}

func (s *Server) importAlipayBill(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Path string `json:"path"`
	}
	if err := decodeBody(r, &in); err != nil {
		writeErr(w, err, s.logf)
		return
	}
	out, err := s.Svc.ImportAlipayBillFile(in.Path)
	if err != nil {
		writeErr(w, err, s.logf)
		return
	}
	service.WriteJSON(w, 200, out)
}

func (s *Server) importWechatBill(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Path string `json:"path"`
	}
	if err := decodeBody(r, &in); err != nil {
		writeErr(w, err, s.logf)
		return
	}
	out, err := s.Svc.ImportWechatBillFile(in.Path)
	if err != nil {
		writeErr(w, err, s.logf)
		return
	}
	service.WriteJSON(w, 200, out)
}

// ---------- AI ----------

func (s *Server) aiParse(w http.ResponseWriter, r *http.Request) {
	var in models.AIParseIn
	if err := decodeBody(r, &in); err != nil {
		writeErr(w, err, s.logf)
		return
	}
	if err := service.ValidateStrLen("message", in.Message, 1, 2000); err != nil {
		writeErr(w, err, s.logf)
		return
	}
	out, err := s.Svc.ParseAITransaction(in.Message)
	if err != nil {
		writeErr(w, err, s.logf)
		return
	}
	service.WriteJSON(w, 200, out)
}

func decodeTransferIn(r *http.Request) (models.TransferIn, error) {
	in := models.TransferIn{FeeCategory: "其他"}
	if err := decodeBody(r, &in); err != nil {
		return in, err
	}
	return in, nil
}

func (s *Server) createTransfer(w http.ResponseWriter, r *http.Request) {
	in, err := decodeTransferIn(r)
	if err != nil {
		writeErr(w, err, s.logf)
		return
	}
	out, err := s.Svc.CreateTransfer(in)
	if err != nil {
		writeErr(w, err, s.logf)
		return
	}
	service.WriteJSON(w, 200, out)
}

func (s *Server) createRepayment(w http.ResponseWriter, r *http.Request) {
	in, err := decodeTransferIn(r)
	if err != nil {
		writeErr(w, err, s.logf)
		return
	}
	out, err := s.Svc.CreateRepayment(in)
	if err != nil {
		writeErr(w, err, s.logf)
		return
	}
	service.WriteJSON(w, 200, out)
}

func (s *Server) listAIMessages(w http.ResponseWriter, r *http.Request) {
	session := r.URL.Query().Get("session")
	if err := service.ValidateSession(session); err != nil {
		writeErr(w, err, s.logf)
		return
	}
	out, err := s.Svc.ListAIMessages(session)
	if err != nil {
		writeErr(w, err, s.logf)
		return
	}
	service.WriteJSON(w, 200, out)
}

func (s *Server) addAIMessage(w http.ResponseWriter, r *http.Request) {
	var in models.AIChatMessageIn
	if err := decodeBody(r, &in); err != nil {
		writeErr(w, err, s.logf)
		return
	}
	id, err := s.Svc.AddAIMessage(in)
	if err != nil {
		writeErr(w, err, s.logf)
		return
	}
	service.WriteJSON(w, 200, map[string]any{"id": id})
}

func (s *Server) clearAIMessages(w http.ResponseWriter, r *http.Request) {
	session := r.URL.Query().Get("session")
	if err := service.ValidateSession(session); err != nil {
		writeErr(w, err, s.logf)
		return
	}
	if err := s.Svc.ClearAIMessages(session); err != nil {
		writeErr(w, err, s.logf)
		return
	}
	service.WriteJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) assistantChat(w http.ResponseWriter, r *http.Request) {
	var in models.AIParseIn
	if err := decodeBody(r, &in); err != nil {
		writeErr(w, err, s.logf)
		return
	}
	if err := service.ValidateStrLen("message", in.Message, 1, 2000); err != nil {
		writeErr(w, err, s.logf)
		return
	}
	out, err := s.Svc.AssistantChat(in.Message)
	if err != nil {
		writeErr(w, err, s.logf)
		return
	}
	service.WriteJSON(w, 200, out)
}

// ---------- 统计与导出 ----------

func (s *Server) dateRange(w http.ResponseWriter, r *http.Request) {
	out, err := s.Svc.DateRange()
	if err != nil {
		writeErr(w, err, s.logf)
		return
	}
	service.WriteJSON(w, 200, out)
}

func (s *Server) stats(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	period := q.Get("period")
	if period == "" {
		period = "month"
	}
	if period != "day" && period != "month" && period != "year" {
		writeErr(w, service.Errf(422, "period: 取值不合法"), s.logf)
		return
	}
	out, err := s.Svc.Stats(period, q.Get("date_key"))
	if err != nil {
		writeErr(w, err, s.logf)
		return
	}
	service.WriteJSON(w, 200, out)
}

func (s *Server) exportLedger(w http.ResponseWriter, r *http.Request) {
	data, filename, err := s.Svc.ExportLedgerWorkbook(filterFromQuery(r.URL.Query()))
	if err != nil {
		writeErr(w, err, s.logf)
		return
	}
	w.Header().Set("Content-Type", "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
	w.WriteHeader(200)
	_, _ = w.Write(data)
}

// ---------- 同步设置 ----------

func (s *Server) syncState(w http.ResponseWriter, r *http.Request) {
	out, err := s.Svc.SyncState()
	if err != nil {
		writeErr(w, err, s.logf)
		return
	}
	service.WriteJSON(w, 200, out)
}

func (s *Server) syncToggle(w http.ResponseWriter, r *http.Request) {
	out, err := s.Svc.SyncToggle()
	if err != nil {
		writeErr(w, err, s.logf)
		return
	}
	service.WriteJSON(w, 200, out)
}

func (s *Server) syncDefaultValidity(w http.ResponseWriter, r *http.Request) {
	var in models.SyncValidityIn
	if err := decodeBody(r, &in); err != nil {
		writeErr(w, err, s.logf)
		return
	}
	out, err := s.Svc.SyncSetDefaultValidity(in.Days)
	if err != nil {
		writeErr(w, err, s.logf)
		return
	}
	service.WriteJSON(w, 200, out)
}

func (s *Server) syncDeviceValidity(w http.ResponseWriter, r *http.Request) {
	id, err := pathInt(r, "id")
	if err != nil {
		writeErr(w, err, s.logf)
		return
	}
	var in models.SyncValidityIn
	if err := decodeBody(r, &in); err != nil {
		writeErr(w, err, s.logf)
		return
	}
	out, err := s.Svc.SyncSetDeviceValidity(id, in.Days)
	if err != nil {
		writeErr(w, err, s.logf)
		return
	}
	service.WriteJSON(w, 200, out)
}

func (s *Server) syncInitFromAndroid(w http.ResponseWriter, r *http.Request) {
	id, err := pathInt(r, "id")
	if err != nil {
		writeErr(w, err, s.logf)
		return
	}
	out, err := s.Svc.SyncInitFromAndroid(id)
	if err != nil {
		writeErr(w, err, s.logf)
		return
	}
	service.WriteJSON(w, 200, out)
}

func (s *Server) syncRevokeDevice(w http.ResponseWriter, r *http.Request) {
	id, err := pathInt(r, "id")
	if err != nil {
		writeErr(w, err, s.logf)
		return
	}
	if err := s.Svc.SyncRevokeDevice(id); err != nil {
		writeErr(w, err, s.logf)
		return
	}
	service.WriteJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) syncConflicts(w http.ResponseWriter, r *http.Request) {
	out, err := s.Svc.PCSyncConflicts()
	if err != nil {
		writeErr(w, err, s.logf)
		return
	}
	service.WriteJSON(w, 200, out)
}

func (s *Server) syncResolveConflict(w http.ResponseWriter, r *http.Request) {
	var in struct {
		EntityType string `json:"entity_type"`
		EntityUUID string `json:"entity_uuid"`
		Choice     string `json:"choice"`
	}
	if err := decodeBody(r, &in); err != nil {
		writeErr(w, err, s.logf)
		return
	}
	out, err := s.Svc.ResolveSyncConflict(in.EntityType, in.EntityUUID, in.Choice)
	if err != nil {
		writeErr(w, err, s.logf)
		return
	}
	service.WriteJSON(w, 200, out)
}
