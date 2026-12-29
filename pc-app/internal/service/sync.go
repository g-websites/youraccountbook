package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"accountbook/internal/config"
	"accountbook/internal/models"
)

const SyncSchemaVersion = 1

// pairingCodeTTL 配对码有效期；到期后自动轮换（前端不再提供手动刷新）。
const pairingCodeTTL = 5 * time.Minute

// defaultValidityDays 新配对设备的默认连接有效期（天）。
const defaultValidityDays = 7

// syncOnlineWindow 设备最近一次与 PC 通信（同步/心跳）在此时长内视为在线。
// 移动端前台每 30 秒发一次心跳，90 秒阈值可容忍偶发网络抖动。
const syncOnlineWindow = 90 * time.Second

// SyncManager 管理局域网同步服务与配对码（对应 1.0 _sync_runtime）。
type SyncManager struct {
	svc *Service

	mu             sync.Mutex
	server         *http.Server
	listener       net.Listener
	port           int
	pairingCode    string
	pairingExpires time.Time

	cmdMu    sync.Mutex
	commands map[string]pendingSyncCommand // device_id -> 待执行命令
	waiters  map[string]chan error         // request_id -> 等待结果
}

type pendingSyncCommand struct {
	Type      string
	RequestID string
	Expires   time.Time
}

// AndroidSnapshotIn Android 端上传给 PC 的完整账本快照（用于「从Android端初始化」）。
type AndroidSnapshotIn struct {
	RequestID         string                          `json:"request_id"`
	Transactions      []SyncSnapshotTxn               `json:"transactions"`
	Assets            []SyncSnapshotAsset             `json:"assets"`
	AssetLedgers      []SyncSnapshotLedger            `json:"asset_ledgers"`
	ExpenseCategories []string                        `json:"expense_categories"`
	IncomeCategories  []string                        `json:"income_categories"`
	Attachments       []models.SyncSnapshotAttachment `json:"attachments"`
}

type SyncSnapshotTxn struct {
	Kind      string  `json:"kind"`
	Category  string  `json:"category"`
	Channel   string  `json:"channel"`
	Amount    float64 `json:"amount"`
	Note      string  `json:"note"`
	Date      string  `json:"date"`
	Time      string  `json:"time"`
	CreatedAt string  `json:"created_at"`
	SyncUUID  string  `json:"sync_uuid"`
}

type SyncSnapshotAsset struct {
	Name      string  `json:"name"`
	Kind      string  `json:"kind"`
	Balance   float64 `json:"balance"`
	Note      string  `json:"note"`
	CreatedAt string  `json:"created_at"`
	SyncUUID  string  `json:"sync_uuid"`
}

type SyncSnapshotLedger struct {
	AssetID       int64   `json:"asset_id"`
	AssetName     string  `json:"asset_name"`
	ChangeAmount  float64 `json:"change_amount"`
	BalanceBefore float64 `json:"balance_before"`
	BalanceAfter  float64 `json:"balance_after"`
	Reason        string  `json:"reason"`
	RefType       string  `json:"ref_type"`
	RefID         *int64  `json:"ref_id"`
	CreatedAt     string  `json:"created_at"`
}

// SyncInitFromAndroidOut 「从Android端初始化」结果统计。
type SyncInitFromAndroidOut struct {
	OK           bool `json:"ok"`
	Transactions int  `json:"transactions"`
	Assets       int  `json:"assets"`
	Ledgers      int  `json:"ledgers"`
}

func NewSyncManager(s *Service) *SyncManager {
	return &SyncManager{svc: s, commands: map[string]pendingSyncCommand{}, waiters: map[string]chan error{}}
}

func (m *SyncManager) registerWaiter(reqID string) chan error {
	ch := make(chan error, 1)
	m.cmdMu.Lock()
	if m.waiters == nil {
		m.waiters = map[string]chan error{}
	}
	m.waiters[reqID] = ch
	m.cmdMu.Unlock()
	return ch
}

func (m *SyncManager) setCommand(deviceID, typ string, ttl time.Duration) (string, chan error) {
	reqID := randomHex(8)
	ch := make(chan error, 1)
	m.cmdMu.Lock()
	if m.commands == nil {
		m.commands = map[string]pendingSyncCommand{}
	}
	if m.waiters == nil {
		m.waiters = map[string]chan error{}
	}
	m.commands[deviceID] = pendingSyncCommand{Type: typ, RequestID: reqID, Expires: time.Now().Add(ttl)}
	m.waiters[reqID] = ch
	m.cmdMu.Unlock()
	return reqID, ch
}

func (m *SyncManager) getCommand(deviceID string) (string, string) {
	m.cmdMu.Lock()
	defer m.cmdMu.Unlock()
	c, ok := m.commands[deviceID]
	if !ok {
		return "", ""
	}
	if time.Now().After(c.Expires) {
		delete(m.commands, deviceID)
		return "", ""
	}
	return c.Type, c.RequestID
}

func (m *SyncManager) clearCommand(deviceID string) {
	m.cmdMu.Lock()
	delete(m.commands, deviceID)
	m.cmdMu.Unlock()
}

func (m *SyncManager) finishWaiter(reqID string, err error) {
	m.cmdMu.Lock()
	ch := m.waiters[reqID]
	delete(m.waiters, reqID)
	m.cmdMu.Unlock()
	if ch != nil {
		select {
		case ch <- err:
		default:
		}
	}
}

func (m *SyncManager) Enabled() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.server != nil
}

func (m *SyncManager) Port() int {
	m.mu.Lock()
	p := m.port
	m.mu.Unlock()
	if p != 0 {
		return p
	}
	cfgPort := m.svc.Cfg.Get().SyncPort
	if cfgPort == 0 {
		return 8765
	}
	return cfgPort
}

// LanIP 取本机局域网 IP（连一个公网地址拿出口网卡 IP，不真正发包）。
func (m *SyncManager) LanIP() string {
	conn, err := net.DialTimeout("udp", "8.8.8.8:80", time.Second)
	if err != nil {
		return "127.0.0.1"
	}
	defer conn.Close()
	if addr, ok := conn.LocalAddr().(*net.UDPAddr); ok && addr.IP != nil {
		return addr.IP.String()
	}
	return "127.0.0.1"
}

// CurrentPairingCode 返回当前有效配对码；到期后自动生成新码（每 5 分钟自动刷新）。
func (m *SyncManager) CurrentPairingCode() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.pairingCode == "" || m.pairingExpires.IsZero() || !time.Now().Before(m.pairingExpires) {
		m.pairingCode = randomSixDigits()
		m.pairingExpires = time.Now().Add(pairingCodeTTL)
	}
	return m.pairingCode
}

// PairingExpiresAt 返回当前配对码的过期时间（未生成返回零值）。
func (m *SyncManager) PairingExpiresAt() time.Time {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.pairingExpires
}

// EnsurePairingCode 保证存在有效配对码，返回当前码。
func (m *SyncManager) EnsurePairingCode() string {
	return m.CurrentPairingCode()
}

// refreshPairingCode 立即轮换配对码（配对成功后调用）。
func (m *SyncManager) refreshPairingCode() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.pairingCode = randomSixDigits()
	m.pairingExpires = time.Now().Add(pairingCodeTTL)
	return m.pairingCode
}

func (m *SyncManager) clearPairingCode() {
	m.mu.Lock()
	m.pairingCode = ""
	m.pairingExpires = time.Time{}
	m.mu.Unlock()
}

func (m *SyncManager) syncMux() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /sync/handshake", m.handleHandshake)
	mux.HandleFunc("POST /sync/records", m.handleRecordsSync)
	mux.HandleFunc("POST /sync/push", m.handlePush)
	mux.HandleFunc("GET /sync/status", m.handleStatus)
	mux.HandleFunc("POST /sync/status", m.handleStatus)
	mux.HandleFunc("POST /sync/upload-snapshot", m.handleUploadSnapshot)
	mux.HandleFunc("GET /sync/snapshot", m.handleSnapshot)
	mux.HandleFunc("POST /sync/attachments/upload", m.handleUploadAttachment)
	mux.HandleFunc("GET /sync/attachments/download", m.handleDownloadAttachment)
	return mux
}

// currentRevision 读取当前 PC 端全量账本数据版本号。
func (m *SyncManager) currentRevision() int64 {
	var v int64
	if err := m.svc.DB.QueryRow(`SELECT CAST(value AS INTEGER) FROM sync_meta WHERE "key" = 'revision'`).Scan(&v); err != nil {
		return 0
	}
	return v
}

// Start 启动局域网同步服务器（绑定 0.0.0.0:port）。
func (m *SyncManager) Start(port int) (bool, string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.server != nil {
		return true, "已在运行"
	}
	ln, err := net.Listen("tcp", fmt.Sprintf("0.0.0.0:%d", port))
	if err != nil {
		return false, fmt.Sprintf("开启失败：%v", err)
	}
	srv := &http.Server{Handler: m.syncMux()}
	m.server = srv
	m.listener = ln
	m.port = port
	go func() {
		_ = srv.Serve(ln)
	}()
	return true, fmt.Sprintf("同步通道已开启：%s:%d", m.LanIP(), port)
}

// Stop 关闭局域网同步服务器。
func (m *SyncManager) Stop() {
	m.mu.Lock()
	srv := m.server
	port := m.port
	m.server = nil
	m.listener = nil
	m.port = 0
	m.mu.Unlock()
	if srv != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
		_ = port
	}
}

// ---------- /sync/* 鉴权与处理 ----------

func (m *SyncManager) authenticate(r *http.Request) (*models.SyncDevice, error) {
	auth := r.Header.Get("Authorization")
	token := ""
	if auth != "" {
		parts := strings.SplitN(auth, " ", 2)
		if len(parts) == 2 && strings.EqualFold(parts[0], "bearer") {
			token = strings.TrimSpace(parts[1])
		} else {
			token = strings.TrimSpace(auth)
		}
	}
	if token == "" {
		return nil, httpErr(401, "缺少授权令牌")
	}
	db := m.svc.DB
	var d models.SyncDevice
	var pairedAt, lastSeen, expiresAt sql.NullString
	err := db.QueryRow(`SELECT id, device_id, name, token, paired_at, last_seen, expires_at, revoked FROM sync_devices WHERE token = ? AND revoked = 0`, token).
		Scan(&d.ID, &d.DeviceID, &d.Name, &d.Token, &pairedAt, &lastSeen, &expiresAt, &d.Revoked)
	if err == sql.ErrNoRows {
		return nil, httpErr(401, "设备未授权或已被吊销")
	}
	if err != nil {
		return nil, err
	}
	d.PairedAt = models.NullStr(pairedAt)
	d.LastSeen = models.NullStr(lastSeen)
	d.ExpiresAt = models.NullStr(expiresAt)
	if d.ExpiresAt != "" {
		if exp, ok := models.ParseDB(d.ExpiresAt); ok && time.Now().After(exp) {
			return nil, httpErr(401, "设备连接已过期，请重新配对")
		}
	}
	if _, err := db.Exec(`UPDATE sync_devices SET last_seen = ? WHERE id = ?`, models.NowDB(), d.ID); err != nil {
		return nil, err
	}
	// 任何已鉴权请求（心跳/同步/上线通知）先标记为在线；主动下线通知会在之后覆盖为离线。
	if err := m.setPresence(d.DeviceID, true); err != nil {
		return nil, err
	}
	return &d, nil
}

// setPresence 记录设备主动上报的在线/离线状态（/sync/status 心跳接口）。
func (m *SyncManager) setPresence(deviceID string, online bool) error {
	v := 1
	if !online {
		v = 0
	}
	_, err := m.svc.DB.Exec(`INSERT OR REPLACE INTO sync_presence (device_id, online, updated_at) VALUES (?, ?, ?)`,
		deviceID, v, models.NowDB())
	return err
}

// presenceOnline 查询设备主动上报的状态：返回 (是否已离线, 是否有记录)。
func (m *SyncManager) presenceOnline(deviceID string) (bool, bool) {
	var v int
	if err := m.svc.DB.QueryRow(`SELECT online FROM sync_presence WHERE device_id = ?`, deviceID).Scan(&v); err != nil {
		return false, false
	}
	return v != 0, true
}

func (m *SyncManager) handleHandshake(w http.ResponseWriter, r *http.Request) {
	var in models.SyncHandshakeIn
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		WriteError(w, httpErr(422, "请求参数格式错误"))
		return
	}
	if err := validateStrLen("device_id", in.DeviceID, 1, 64); err != nil {
		WriteError(w, err)
		return
	}
	if err := validateStrLen("device_name", in.DeviceName, 0, 60); err != nil {
		WriteError(w, err)
		return
	}
	if err := validateStrLen("pairing_code", in.PairingCode, 4, 10); err != nil {
		WriteError(w, err)
		return
	}
	code := m.CurrentPairingCode()
	if code == "" {
		WriteError(w, httpErr(403, "PC 端未开启同步通道或配对码已过期"))
		return
	}
	if TrimSpace(in.PairingCode) != code {
		WriteError(w, httpErr(403, "配对码不正确"))
		return
	}
	db := m.svc.DB
	validityDays := m.svc.Cfg.Get().SyncValidityDays
	if validityDays <= 0 {
		validityDays = defaultValidityDays
	}
	expiresAt := time.Now().Add(time.Duration(validityDays) * 24 * time.Hour).Format("2006-01-02 15:04:05.000000")
	var devID int64
	err := db.QueryRow(`SELECT id FROM sync_devices WHERE device_id = ?`, in.DeviceID).Scan(&devID)
	token := randomHex(16)
	now := models.NowDB()
	if err == sql.ErrNoRows {
		if _, err := db.Exec(`INSERT INTO sync_devices (device_id, name, token, paired_at, last_seen, expires_at, revoked) VALUES (?, ?, ?, ?, ?, ?, 0)`,
			in.DeviceID, in.DeviceName, token, now, now, expiresAt); err != nil {
			WriteError(w, err)
			return
		}
	} else if err != nil {
		WriteError(w, err)
		return
	} else {
		name := in.DeviceName
		if name == "" {
			_ = db.QueryRow(`SELECT name FROM sync_devices WHERE id = ?`, devID).Scan(&name)
		}
		if _, err := db.Exec(`UPDATE sync_devices SET token = ?, name = ?, revoked = 0, paired_at = ?, last_seen = ?, expires_at = ? WHERE id = ?`,
			token, name, now, now, expiresAt, devID); err != nil {
			WriteError(w, err)
			return
		}
	}
	// 后台保留每一次连接记录；前台只展示同一设备最近一次连接记录。
	deviceName := in.DeviceName
	if deviceName == "" {
		deviceName = in.DeviceID
	}
	_, _ = db.Exec(`INSERT INTO sync_connection_logs (device_id, name, connected_at) VALUES (?, ?, ?)`, in.DeviceID, deviceName, now)
	// 有设备配对成功后自动刷新配对码，旧码立即失效。
	m.refreshPairingCode()
	WriteJSON(w, 200, map[string]any{
		"ok":             true,
		"device_token":   token,
		"schema_version": SyncSchemaVersion,
		"server_time":    models.NowISO(),
		"expires_at":     models.DBToISO(expiresAt),
	})
}

func validateSyncEvent(ev models.SyncEventIn) error {
	if err := validateStrLen("uuid", ev.UUID, 1, 36); err != nil {
		return err
	}
	if err := validateStrLen("type", ev.Type, 1, 40); err != nil {
		return err
	}
	return nil
}

func (m *SyncManager) handlePush(w http.ResponseWriter, r *http.Request) {
	dev, err := m.authenticate(r)
	if err != nil {
		WriteError(w, err)
		return
	}
	var in models.SyncPushIn
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		WriteError(w, httpErr(422, "请求参数格式错误"))
		return
	}
	if err := validateStrLen("device_id", in.DeviceID, 1, 64); err != nil {
		WriteError(w, err)
		return
	}
	if err := validateStrLen("batch_id", in.BatchID, 0, 36); err != nil {
		WriteError(w, err)
		return
	}
	for _, ev := range in.Events {
		if err := validateSyncEvent(ev); err != nil {
			WriteError(w, err)
			return
		}
	}
	tx, err := m.svc.DB.Begin()
	if err != nil {
		WriteError(w, err)
		return
	}
	defer tx.Rollback()
	results := make([]models.SyncResultOut, 0, len(in.Events))
	for _, ev := range in.Events {
		result, note := applySyncEvent(tx, ev, dev.DeviceID, m.svc.Paths.AttachmentsDir())
		results = append(results, models.SyncResultOut{UUID: ev.UUID, Type: ev.Type, Result: result, Note: note})
		if ev.Type != "asset.balance_fix" && ev.Type != "asset.transfer" && result != "duplicate" {
			if err := syncRecordLog(tx, ev.UUID, ev.Type, dev.DeviceID, result, note); err != nil {
				WriteError(w, err)
				return
			}
		}
	}
	// Android 事件合并完成后，以 PC 端资产余额为准重新校准流水链，确保后续全量快照一致。
	if err := rebuildAssetLedgers(tx); err != nil {
		WriteError(w, err)
		return
	}
	if err := tx.Commit(); err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, 200, map[string]any{"ok": true, "batch_id": in.BatchID, "results": results})
}

// drainRequestBody 在提前返回响应前排空请求体。
// Android 端使用固定长度流式上传附件，如果服务端未读完请求体就返回并关闭连接，
// 客户端仍在写入时会直接抛出 Broken pipe，掩盖真正的错误信息（例如 401/409/duplicate）。
func drainRequestBody(r *http.Request) {
	if r == nil || r.Body == nil {
		return
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(r.Body, MaxAttachmentBytes+1024))
	_ = r.Body.Close()
}

// handleUploadAttachment 接收 Android 端上传的附件二进制文件（原始请求体）。
func (m *SyncManager) handleUploadAttachment(w http.ResponseWriter, r *http.Request) {
	if _, err := m.authenticate(r); err != nil {
		drainRequestBody(r)
		WriteError(w, err)
		return
	}
	attachmentUUID := strings.TrimSpace(r.Header.Get("X-Attachment-UUID"))
	transactionUUID := strings.TrimSpace(r.Header.Get("X-Transaction-UUID"))
	fileName := decodeSyncHeaderValue(r.Header.Get("X-Attachment-Name"))
	mimeType := decodeSyncHeaderValue(r.Header.Get("X-Attachment-Mime"))
	createdAt := strings.TrimSpace(r.Header.Get("X-Attachment-Created-At"))
	if attachmentUUID == "" || transactionUUID == "" {
		drainRequestBody(r)
		WriteError(w, httpErr(422, "缺少附件或明细标识"))
		return
	}
	if r.ContentLength > MaxAttachmentBytes {
		drainRequestBody(r)
		WriteError(w, httpErr(422, fmt.Sprintf("附件超过 %dMB 限制", MaxAttachmentBytes>>20)))
		return
	}
	att, duplicate, err := m.svc.SaveSyncedAttachment(attachmentUUID, transactionUUID, fileName, mimeType, createdAt, r.Body)
	if err != nil {
		drainRequestBody(r)
		WriteError(w, err)
		return
	}
	if duplicate {
		// 幂等分支未读取请求体，同样需要排空后再响应。
		drainRequestBody(r)
	}
	WriteJSON(w, 200, map[string]any{"ok": true, "duplicate": duplicate, "attachment_id": att.ID})
}

// handleDownloadAttachment 返回 PC 端已保存的附件二进制内容，供 Android 端全量同步时回拉。
func (m *SyncManager) handleDownloadAttachment(w http.ResponseWriter, r *http.Request) {
	if _, err := m.authenticate(r); err != nil {
		WriteError(w, err)
		return
	}
	attachmentUUID := strings.TrimSpace(r.URL.Query().Get("uuid"))
	if attachmentUUID == "" {
		WriteError(w, httpErr(422, "缺少附件标识"))
		return
	}
	var storedName, fileName, mimeType string
	err := m.svc.DB.QueryRow(`SELECT stored_name, file_name, COALESCE(mime_type, '') FROM transaction_attachments WHERE sync_uuid = ?`, attachmentUUID).
		Scan(&storedName, &fileName, &mimeType)
	if err == sql.ErrNoRows {
		WriteError(w, httpErr(404, "附件不存在"))
		return
	}
	if err != nil {
		WriteError(w, err)
		return
	}
	filePath := filepath.Join(m.svc.Paths.AttachmentsDir(), filepath.Base(storedName))
	f, err := os.Open(filePath)
	if err != nil {
		WriteError(w, httpErr(404, "附件文件不存在"))
		return
	}
	defer f.Close()
	stat, err := f.Stat()
	if err != nil {
		WriteError(w, err)
		return
	}
	if strings.TrimSpace(mimeType) == "" {
		mimeType = detectAttachmentMime(fileName, filePath)
	}
	w.Header().Set("Content-Type", mimeType)
	w.Header().Set("X-Attachment-Name", url.QueryEscape(fileName))
	http.ServeContent(w, r, fileName, stat.ModTime(), f)
}

func decodeSyncHeaderValue(v string) string {
	v = strings.TrimSpace(v)
	if v == "" {
		return ""
	}
	if decoded, err := url.QueryUnescape(v); err == nil {
		return strings.TrimSpace(decoded)
	}
	return v
}

func (m *SyncManager) handleStatus(w http.ResponseWriter, r *http.Request) {
	dev, err := m.authenticate(r)
	if err != nil {
		WriteError(w, err)
		return
	}
	// 移动端打开时主动上报上线（online=true），退出/切后台时主动上报下线（online=false）。
	// 兼容 JSON 体 {"online":false} / {"status":"offline"} 与查询参数 ?status=offline。
	online := true
	if r.Method == http.MethodPost && r.Body != nil {
		var in struct {
			Online *bool  `json:"online"`
			Status string `json:"status"`
		}
		if derr := json.NewDecoder(r.Body).Decode(&in); derr != nil && !errors.Is(derr, io.EOF) {
			WriteError(w, httpErr(422, "请求参数格式错误"))
			return
		}
		switch strings.ToLower(strings.TrimSpace(in.Status)) {
		case "offline":
			online = false
		case "online":
			online = true
		}
		if in.Online != nil {
			online = *in.Online
		}
	}
	switch strings.ToLower(strings.TrimSpace(r.URL.Query().Get("status"))) {
	case "offline":
		online = false
	case "online":
		online = true
	}
	if !online {
		if err := m.setPresence(dev.DeviceID, false); err != nil {
			WriteError(w, err)
			return
		}
	}
	db := m.svc.DB
	var total, accepted int
	_ = db.QueryRow(`SELECT COUNT(*) FROM sync_log WHERE device_id = ?`, dev.DeviceID).Scan(&total)
	_ = db.QueryRow(`SELECT COUNT(*) FROM sync_log WHERE device_id = ? AND result = 'accepted'`, dev.DeviceID).Scan(&accepted)
	var lastProcessed sql.NullString
	err = db.QueryRow(`SELECT processed_at FROM sync_log WHERE device_id = ? ORDER BY processed_at DESC LIMIT 1`, dev.DeviceID).Scan(&lastProcessed)
	var lastSync any
	if err == nil && lastProcessed.Valid && lastProcessed.String != "" {
		lastSync = models.DBToISO(lastProcessed.String)
	}
	deviceName := dev.Name
	if deviceName == "" {
		deviceName = dev.DeviceID
	}
	var expiresAt any
	if dev.ExpiresAt != "" {
		expiresAt = models.DBToISO(dev.ExpiresAt)
	}
	resp := map[string]any{
		"ok":               true,
		"device":           deviceName,
		"total_events":     total,
		"accepted_events":  accepted,
		"last_sync":        lastSync,
		"expires_at":       expiresAt,
		"online":           online,
		"revision":         m.currentRevision(),
		"records_revision": currentRecordsRevision(db),
	}
	if cmdType, cmdID := m.getCommand(dev.DeviceID); cmdType != "" {
		resp["command"] = cmdType
		resp["command_id"] = cmdID
	}
	WriteJSON(w, 200, resp)
}

// handleUploadSnapshot 接收 Android 端上传的完整账本快照，重置 PC 端账本数据并完整覆盖。
func (m *SyncManager) handleUploadSnapshot(w http.ResponseWriter, r *http.Request) {
	dev, err := m.authenticate(r)
	if err != nil {
		WriteError(w, err)
		return
	}
	var in AndroidSnapshotIn
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		WriteError(w, httpErr(422, "请求参数格式错误"))
		return
	}
	cmdType, cmdID := m.getCommand(dev.DeviceID)
	if cmdType != "export_snapshot" || in.RequestID == "" || in.RequestID != cmdID {
		WriteError(w, httpErr(409, "没有待处理的初始化请求"))
		return
	}
	// 先清理命令，避免 Android 端重复上传
	m.clearCommand(dev.DeviceID)
	out, err := m.svc.applyAndroidSnapshot(&in)
	if err != nil {
		m.finishWaiter(cmdID, err)
		WriteError(w, err)
		return
	}
	m.finishWaiter(cmdID, nil)
	WriteJSON(w, 200, out)
}

// applyAndroidSnapshot 在单个事务内重置 PC 端账本数据（明细、资产、流水、收支分类），再写入 Android 快照。
func (s *Service) applyAndroidSnapshot(in *AndroidSnapshotIn) (*SyncInitFromAndroidOut, error) {
	tx, err := s.DB.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	storedAtts, err := allAttachmentStoredNames(tx)
	if err != nil {
		return nil, err
	}
	for _, table := range []string{"transaction_attachments", "transactions", "asset_ledgers", "assets", "sync_log", "sync_records", "sync_conflicts"} {
		if _, err := tx.Exec(`DELETE FROM ` + table); err != nil {
			return nil, err
		}
	}
	nameToID := map[string]int64{}
	assetCount := 0
	for _, a := range in.Assets {
		name := TrimSpace(a.Name)
		if name == "" {
			continue
		}
		kind := TrimSpace(a.Kind)
		if kind == "" {
			kind = inferAssetKind(name)
		}
		createdAt := strings.TrimSpace(a.CreatedAt)
		if createdAt == "" {
			createdAt = models.NowDB()
		}
		if strings.TrimSpace(a.SyncUUID) == "" {
			a.SyncUUID = newUUID()
		}
		res, err := tx.Exec(`INSERT INTO assets (name, kind, balance, note, created_at, sync_uuid, sync_opening_balance, sync_manual_delta) VALUES (?, ?, ?, ?, ?, ?, NULL, 0)`,
			name, kind, round2(a.Balance), a.Note, createdAt, a.SyncUUID)
		if err != nil {
			return nil, err
		}
		id, _ := res.LastInsertId()
		nameToID[name] = id
		assetCount++
	}
	ledgerCount := 0
	for _, l := range in.AssetLedgers {
		assetName := TrimSpace(l.AssetName)
		assetID := nameToID[assetName]
		if assetID == 0 {
			// 快照流水找不到对应账户时跳过，避免产生孤立流水
			continue
		}
		refType := l.RefType
		if refType == "" {
			refType = "init"
		}
		createdAt := strings.TrimSpace(l.CreatedAt)
		if createdAt == "" {
			createdAt = models.NowDB()
		}
		var refID any
		if l.RefID != nil {
			refID = *l.RefID
		}
		if _, err := tx.Exec(`INSERT INTO asset_ledgers
			(asset_id, asset_name, change_amount, balance_before, balance_after, reason, ref_type, ref_id, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			assetID, assetName, round2(l.ChangeAmount), round2(l.BalanceBefore), round2(l.BalanceAfter),
			l.Reason, refType, refID, createdAt); err != nil {
			return nil, err
		}
		ledgerCount++
	}
	txnCount := 0
	for _, t := range in.Transactions {
		kind := TrimSpace(t.Kind)
		channel := TrimSpace(t.Channel)
		if (kind != "expense" && kind != "income") || channel == "" || strings.TrimSpace(t.Date) == "" {
			continue
		}
		createdAt := strings.TrimSpace(t.CreatedAt)
		if createdAt == "" {
			createdAt = models.NowDB()
		}
		if strings.TrimSpace(t.SyncUUID) == "" {
			t.SyncUUID = newUUID()
		}
		txTime := resolveTransactionTime(t.Time, TrimSpace(t.Date), "", "", createdAt)
		if _, err := tx.Exec(`INSERT INTO transactions (kind, category, channel, amount, note, date, time, created_at, sync_uuid)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			kind, TrimSpace(t.Category), channel, round2(t.Amount), t.Note, TrimSpace(t.Date), txTime, createdAt, t.SyncUUID); err != nil {
			return nil, err
		}
		txnCount++
	}
	if err := rebuildAllAssetLedgers(tx); err != nil {
		return nil, err
	}
	cleanList := func(items []string) []string {
		out := make([]string, 0, len(items))
		seen := map[string]bool{}
		for _, item := range items {
			v := TrimSpace(item)
			if v == "" || seen[v] {
				continue
			}
			seen[v] = true
			out = append(out, v)
		}
		return out
	}
	if cats := cleanList(in.ExpenseCategories); len(cats) > 0 {
		data, _ := marshalNoEscape(cats)
		if err := upsertSetting(tx, "expense_categories", string(data)); err != nil {
			return nil, err
		}
	}
	if cats := cleanList(in.IncomeCategories); len(cats) > 0 {
		data, _ := marshalNoEscape(cats)
		if err := upsertSetting(tx, "income_categories", string(data)); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	s.removeAttachmentFiles(storedAtts)
	s.seedSyncBaseline()
	return &SyncInitFromAndroidOut{OK: true, Transactions: txnCount, Assets: assetCount, Ledgers: ledgerCount}, nil
}

func (m *SyncManager) settingListForSnapshot(key string) []string {
	raw, ok, err := m.svc.getSettingRaw(m.svc.DB, key)
	if err != nil || !ok {
		return defaultList(key)
	}
	list, ok := decodeStringSlice(raw)
	if !ok || list == nil {
		return defaultList(key)
	}
	return list
}

func (m *SyncManager) handleSnapshot(w http.ResponseWriter, r *http.Request) {
	if _, err := m.authenticate(r); err != nil {
		WriteError(w, err)
		return
	}
	db := m.svc.DB
	txns := []map[string]any{}
	rows, err := db.Query(`SELECT kind, category, channel, amount, COALESCE(note, ''), date, COALESCE(time, ''), COALESCE(created_at, ''), COALESCE(sync_uuid, '') FROM transactions ORDER BY date, COALESCE(time, ''), id`)
	if err != nil {
		WriteError(w, err)
		return
	}
	for rows.Next() {
		var kind, category, channel, note, date, txTime, createdAt, syncUUID string
		var amount float64
		if err := rows.Scan(&kind, &category, &channel, &amount, &note, &date, &txTime, &createdAt, &syncUUID); err != nil {
			rows.Close()
			WriteError(w, err)
			return
		}
		if strings.TrimSpace(txTime) == "" {
			txTime = models.TimePartDB(createdAt)
		}
		txns = append(txns, map[string]any{
			"kind": kind, "category": category, "channel": channel, "amount": amount,
			"note": note, "date": date, "time": txTime,
			"created_at": models.DBToSpace(createdAt),
			"sync_uuid":  syncUUID,
		})
	}
	rows.Close()

	assets := []map[string]any{}
	rows, err = db.Query(`SELECT name, kind, balance, COALESCE(note, ''), COALESCE(created_at, ''), COALESCE(sync_uuid, '') FROM assets ORDER BY id`)
	if err != nil {
		WriteError(w, err)
		return
	}
	for rows.Next() {
		var name, kind, note, createdAt, syncUUID string
		var balance float64
		if err := rows.Scan(&name, &kind, &balance, &note, &createdAt, &syncUUID); err != nil {
			rows.Close()
			WriteError(w, err)
			return
		}
		assets = append(assets, map[string]any{
			"name": name, "kind": kind, "balance": balance, "note": note,
			"created_at": models.DBToSpace(createdAt),
			"sync_uuid":  syncUUID,
		})
	}
	rows.Close()

	ledgers := []map[string]any{}
	rows, err = db.Query(`SELECT id, asset_id, asset_name, change_amount, balance_before, balance_after, reason, ref_type, ref_id, COALESCE(created_at, '') FROM asset_ledgers ORDER BY asset_id, id`)
	if err != nil {
		WriteError(w, err)
		return
	}
	for rows.Next() {
		var id, assetID int64
		var assetName, reason, refType, createdAt string
		var change, before, after float64
		var refID sql.NullInt64
		if err := rows.Scan(&id, &assetID, &assetName, &change, &before, &after, &reason, &refType, &refID, &createdAt); err != nil {
			rows.Close()
			WriteError(w, err)
			return
		}
		var refVal any
		if refID.Valid {
			refVal = refID.Int64
		}
		ledgers = append(ledgers, map[string]any{
			"id": id, "asset_id": assetID, "asset_name": assetName,
			"change_amount": change, "balance_before": before, "balance_after": after,
			"reason": reason, "ref_type": refType, "ref_id": refVal,
			"created_at": models.DBToSpace(createdAt),
		})
	}
	rows.Close()

	attachments := []map[string]any{}
	rows, err = db.Query(`SELECT COALESCE(a.sync_uuid, ''), COALESCE(t.sync_uuid, ''), a.file_name, a.mime_type, a.size, COALESCE(a.created_at, '')
		FROM transaction_attachments a JOIN transactions t ON t.id = a.transaction_id ORDER BY a.id`)
	if err != nil {
		WriteError(w, err)
		return
	}
	for rows.Next() {
		var attachmentUUID, transactionUUID, fileName, mimeType, createdAt string
		var size int64
		if err := rows.Scan(&attachmentUUID, &transactionUUID, &fileName, &mimeType, &size, &createdAt); err != nil {
			rows.Close()
			WriteError(w, err)
			return
		}
		attachments = append(attachments, map[string]any{
			"attachment_uuid":       attachmentUUID,
			"transaction_sync_uuid": transactionUUID,
			"file_name":             fileName,
			"mime_type":             mimeType,
			"size":                  size,
			"created_at":            models.DBToSpace(createdAt),
		})
	}
	rows.Close()

	WriteJSON(w, 200, map[string]any{
		"ok":                 true,
		"schema_version":     SyncSchemaVersion,
		"revision":           m.currentRevision(),
		"records_revision":   currentRecordsRevision(db),
		"synced_at":          models.NowISO(),
		"transactions":       txns,
		"assets":             assets,
		"asset_ledgers":      ledgers,
		"attachments":        attachments,
		"expense_categories": m.settingListForSnapshot("expense_categories"),
		"income_categories":  m.settingListForSnapshot("income_categories"),
	})
}

// rebuildAssetLedgers 按明细记账时间统一重建全部资产的资产流水与余额。
func rebuildAssetLedgers(q querier) error {
	return rebuildAllAssetLedgers(q)
}

// ---------- 事件应用（对应 1.0 _apply_sync_event） ----------

func inferAssetKind(name string) string {
	if strings.Contains(name, "现金") {
		return "现金"
	}
	if strings.Contains(name, "银行") || strings.Contains(name, "卡") {
		return "银行卡"
	}
	return "电子钱包"
}

func syncEnsureAsset(q querier, name string) (*models.Asset, error) {
	name = TrimSpace(name)
	var a models.Asset
	var note, createdAt, syncUUID sql.NullString
	err := q.QueryRow(`SELECT id, name, kind, balance, note, created_at, sync_uuid FROM assets WHERE name = ?`, name).
		Scan(&a.ID, &a.Name, &a.Kind, &a.Balance, &note, &createdAt, &syncUUID)
	if err == nil {
		a.Note = models.NullStr(note)
		a.CreatedAt = models.NullStr(createdAt)
		a.SyncUUID = models.NullStr(syncUUID)
		return &a, nil
	}
	if err != sql.ErrNoRows {
		return nil, err
	}
	now := models.NowDB()
	res, err := q.Exec(`INSERT INTO assets (name, kind, balance, note, created_at, sync_uuid) VALUES (?, ?, ?, ?, ?, ?)`,
		name, inferAssetKind(name), 0.0, "", now, newUUID())
	if err != nil {
		return nil, err
	}
	id, _ := res.LastInsertId()
	if _, err := q.Exec(`INSERT INTO asset_ledgers
		(asset_id, asset_name, change_amount, balance_before, balance_after, reason, ref_type, ref_id, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, name, 0.0, 0.0, 0.0, "移动端同步自动建账户", "sync", id, now); err != nil {
		return nil, err
	}
	return &models.Asset{ID: id, Name: name, Kind: inferAssetKind(name), Balance: 0, Note: "", CreatedAt: now}, nil
}

func syncLogExists(q querier, eventUUID string) bool {
	var one int
	err := q.QueryRow(`SELECT 1 FROM sync_log WHERE event_uuid = ? LIMIT 1`, eventUUID).Scan(&one)
	return err == nil
}

func syncRecordLog(q querier, eventUUID, eventType, deviceID, result, note string) error {
	if runeLen(note) > 300 {
		note = string([]rune(note)[:300])
	}
	_, err := q.Exec(`INSERT INTO sync_log (event_uuid, event_type, device_id, processed_at, result, note) VALUES (?, ?, ?, ?, ?, ?)`,
		eventUUID, eventType, deviceID, models.NowDB(), result, note)
	return err
}

func getTransactionBySyncUUID(q querier, uuid string) (*models.Transaction, error) {
	var t models.Transaction
	var note sql.NullString
	err := q.QueryRow(`SELECT id, kind, category, channel, amount, note, date, COALESCE(time, ''), COALESCE(created_at, ''), COALESCE(sync_uuid, '')
		FROM transactions WHERE sync_uuid = ?`, uuid).
		Scan(&t.ID, &t.Kind, &t.Category, &t.Channel, &t.Amount, &note, &t.Date, &t.Time, &t.CreatedAt, &t.SyncUUID)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	t.Note = models.NullStr(note)
	return &t, nil
}

func applySyncEvent(q querier, ev models.SyncEventIn, deviceID string, attachmentsDir ...string) (result string, note string) {
	uuid := TrimSpace(ev.UUID)
	etype := TrimSpace(ev.Type)
	payload := ev.Payload
	if payload == nil {
		payload = map[string]any{}
	}
	if uuid == "" || etype == "" {
		return "rejected", "缺少 uuid 或 type"
	}
	if etype == "asset.balance_fix" || etype == "asset.transfer" {
		if syncLogExists(q, uuid) {
			return "duplicate", "事件已处理"
		}
	}
	defer func() {
		if r := recover(); r != nil {
			result, note = "rejected", fmt.Sprintf("处理异常：%v", r)
		}
	}()

	switch etype {
	case "transaction.create":
		existing, err := getTransactionBySyncUUID(q, uuid)
		if err != nil {
			return "rejected", fmt.Sprintf("处理异常：%v", err)
		}
		if existing != nil {
			return "duplicate", "明细已存在"
		}
		channel := TrimSpace(toStr(payload["channel"]))
		if channel == "" {
			return "rejected", "缺少渠道/账户"
		}
		if _, err := syncEnsureAsset(q, channel); err != nil {
			return "rejected", fmt.Sprintf("处理异常：%v", err)
		}
		if payload["kind"] == nil {
			return "rejected", "处理异常：NOT NULL constraint failed: transactions.kind"
		}
		kind := toStr(payload["kind"])
		category := toStr(payload["category"])
		amount := toFloat(payload["amount"])
		noteVal := toStr(payload["note"])
		date := toStr(payload["date"])
		now := models.NowDB()
		syncTime := resolveTransactionTime(toStr(payload["time"]), date, "", "", now)
		res, err := q.Exec(`INSERT INTO transactions (kind, category, channel, amount, note, date, time, created_at, sync_uuid)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`, kind, category, channel, amount, noteVal, date, syncTime, now, uuid)
		if err != nil {
			return "rejected", fmt.Sprintf("处理异常：%v", err)
		}
		id, _ := res.LastInsertId()
		if err := adjustAssetBalance(q, channel, kind, amount, false, category, "transaction", &id, noteVal); err != nil {
			return "rejected", errDetail(err)
		}
		return "accepted", ""

	case "transaction.update":
		item, err := getTransactionBySyncUUID(q, uuid)
		if err != nil {
			return "rejected", fmt.Sprintf("处理异常：%v", err)
		}
		newChannel := TrimSpace(toStr(payload["channel"]))
		newKind := toStr(payload["kind"])
		newAmount := round2(toFloat(payload["amount"]))
		if newChannel == "" {
			return "rejected", "缺少渠道/账户"
		}
		noteVal := toStr(payload["note"])
		dateVal := toStr(payload["date"])
		if item == nil {
			if _, err := syncEnsureAsset(q, newChannel); err != nil {
				return "rejected", fmt.Sprintf("处理异常：%v", err)
			}
			category := toStr(payload["category"])
			now := models.NowDB()
			syncTime := resolveTransactionTime(toStr(payload["time"]), dateVal, "", "", now)
			res, err := q.Exec(`INSERT INTO transactions (kind, category, channel, amount, note, date, time, created_at, sync_uuid)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`, newKind, category, newChannel, newAmount, noteVal, dateVal, syncTime, now, uuid)
			if err != nil {
				return "rejected", fmt.Sprintf("处理异常：%v", err)
			}
			id, _ := res.LastInsertId()
			if err := adjustAssetBalance(q, newChannel, newKind, newAmount, false, category, "transaction", &id, noteVal); err != nil {
				return "rejected", errDetail(err)
			}
			return "accepted", "降级为新增"
		}
		moneyChanged := item.Channel != newChannel || item.Kind != newKind || round2(item.Amount) != newAmount
		if moneyChanged {
			if err := adjustAssetBalance(q, item.Channel, item.Kind, item.Amount, true, item.Category, "transaction", &item.ID, item.Note); err != nil {
				return "rejected", errDetail(err)
			}
			if _, err := syncEnsureAsset(q, newChannel); err != nil {
				return "rejected", fmt.Sprintf("处理异常：%v", err)
			}
			newCategory := toStr(payload["category"])
			if newCategory == "" {
				newCategory = item.Category
			}
			if err := adjustAssetBalance(q, newChannel, newKind, newAmount, false, newCategory, "transaction", &item.ID, noteVal); err != nil {
				return "rejected", errDetail(err)
			}
		}
		newCategory := toStr(payload["category"])
		if newCategory == "" {
			newCategory = item.Category
		}
		newDate := dateVal
		if newDate == "" {
			newDate = item.Date
		}
		newTime := resolveTransactionTime(toStr(payload["time"]), newDate, item.Date, item.Time, item.CreatedAt)
		if _, err := q.Exec(`UPDATE transactions SET kind = ?, category = ?, channel = ?, amount = ?, note = ?, date = ?, time = ? WHERE id = ?`,
			newKind, newCategory, newChannel, newAmount, noteVal, newDate, newTime, item.ID); err != nil {
			return "rejected", fmt.Sprintf("处理异常：%v", err)
		}
		return "accepted", ""

	case "transaction.delete":
		item, err := getTransactionBySyncUUID(q, uuid)
		if err != nil {
			return "rejected", fmt.Sprintf("处理异常：%v", err)
		}
		if item == nil {
			return "duplicate", "明细不存在（已删）"
		}
		if err := adjustAssetBalance(q, item.Channel, item.Kind, item.Amount, true, item.Category, "transaction", &item.ID, item.Note); err != nil {
			return "rejected", errDetail(err)
		}
		storedAtts, err := deleteAttachmentsForTransaction(q, item.ID)
		if err != nil {
			return "rejected", fmt.Sprintf("处理异常：%v", err)
		}
		if _, err := q.Exec(`DELETE FROM transactions WHERE id = ?`, item.ID); err != nil {
			return "rejected", fmt.Sprintf("处理异常：%v", err)
		}
		if len(attachmentsDir) > 0 {
			removeStoredAttachmentFiles(attachmentsDir[0], storedAtts)
		}
		return "accepted", ""

	case "attachment.delete":
		attachmentUUID := TrimSpace(toStr(payload["attachment_uuid"]))
		if attachmentUUID == "" {
			return "rejected", "缺少附件标识"
		}
		storedAtt, err := deleteAttachmentBySyncUUID(q, attachmentUUID)
		if err != nil {
			return "rejected", fmt.Sprintf("处理异常：%v", err)
		}
		if storedAtt == "" {
			return "duplicate", "附件不存在（已删）"
		}
		if len(attachmentsDir) > 0 {
			removeStoredAttachmentFiles(attachmentsDir[0], []string{storedAtt})
		}
		return "accepted", ""

	case "asset.create":
		var existing int64
		err := q.QueryRow(`SELECT id FROM assets WHERE sync_uuid = ?`, uuid).Scan(&existing)
		if err == nil {
			return "duplicate", "账户已存在"
		}
		name := TrimSpace(toStr(payload["name"]))
		if name == "" {
			return "rejected", "缺少账户名"
		}
		var sameID int64
		err = q.QueryRow(`SELECT id FROM assets WHERE name = ?`, name).Scan(&sameID)
		if err == nil {
			if _, err := q.Exec(`UPDATE assets SET sync_uuid = ? WHERE id = ?`, uuid, sameID); err != nil {
				return "rejected", fmt.Sprintf("处理异常：%v", err)
			}
			return "accepted", "绑定到已存在账户"
		}
		kind := toStr(payload["kind"])
		if kind == "" {
			kind = inferAssetKind(name)
		}
		balance := round2(toFloat(payload["balance"]))
		noteVal := toStr(payload["note"])
		now := models.NowDB()
		res, err := q.Exec(`INSERT INTO assets (name, kind, balance, note, created_at, sync_uuid) VALUES (?, ?, ?, ?, ?, ?)`,
			name, kind, balance, noteVal, now, uuid)
		if err != nil {
			return "rejected", fmt.Sprintf("处理异常：%v", err)
		}
		id, _ := res.LastInsertId()
		if _, err := q.Exec(`INSERT INTO asset_ledgers
			(asset_id, asset_name, change_amount, balance_before, balance_after, reason, ref_type, ref_id, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			id, name, balance, 0.0, balance, "登记资产初始余额", "sync", id, now); err != nil {
			return "rejected", fmt.Sprintf("处理异常：%v", err)
		}
		return "accepted", ""

	case "asset.balance_fix":
		name := TrimSpace(toStr(payload["name"]))
		if name == "" {
			return "rejected", "缺少账户名"
		}
		asset, err := syncEnsureAsset(q, name)
		if err != nil {
			return "rejected", fmt.Sprintf("处理异常：%v", err)
		}
		oldBalance := round2(asset.Balance)
		newBalance := round2(toFloat(payload["balance"]))
		if oldBalance == newBalance {
			_ = syncRecordLog(q, uuid, etype, deviceID, "accepted", "余额未变")
			return "accepted", "余额未变"
		}
		if _, err := q.Exec(`UPDATE assets SET balance = ? WHERE id = ?`, newBalance, asset.ID); err != nil {
			return "rejected", fmt.Sprintf("处理异常：%v", err)
		}
		if _, err := q.Exec(`INSERT INTO asset_ledgers
			(asset_id, asset_name, change_amount, balance_before, balance_after, reason, ref_type, ref_id, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			asset.ID, name, round2(newBalance-oldBalance), oldBalance, newBalance, "移动端同步调整余额", "sync", asset.ID, models.NowDB()); err != nil {
			return "rejected", fmt.Sprintf("处理异常：%v", err)
		}
		_ = syncRecordLog(q, uuid, etype, deviceID, "accepted", "")
		return "accepted", ""

	case "asset.transfer":
		source := TrimSpace(toStr(payload["source"]))
		target := TrimSpace(toStr(payload["target"]))
		amount := round2(toFloat(payload["amount"]))
		fee := round2(toFloat(payload["fee"]))
		if source == target {
			return "rejected", "转出转入账户不能相同"
		}
		if amount <= 0 {
			return "rejected", "金额必须大于 0"
		}
		if fee < 0 {
			return "rejected", "手续费不能为负数"
		}
		src, err := syncEnsureAsset(q, source)
		if err != nil {
			return "rejected", fmt.Sprintf("处理异常：%v", err)
		}
		tgt, err := syncEnsureAsset(q, target)
		if err != nil {
			return "rejected", fmt.Sprintf("处理异常：%v", err)
		}
		now := models.NowDB()
		srcBefore := round2(src.Balance)
		srcAfter := round2(srcBefore - amount)
		if _, err := q.Exec(`UPDATE assets SET balance = ? WHERE id = ?`, srcAfter, src.ID); err != nil {
			return "rejected", fmt.Sprintf("处理异常：%v", err)
		}
		if _, err := q.Exec(`INSERT INTO asset_ledgers
			(asset_id, asset_name, change_amount, balance_before, balance_after, reason, ref_type, ref_id, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			src.ID, source, -amount, srcBefore, srcAfter, fmt.Sprintf("资产转账转出：从%s转给%s", source, target), "sync", nil, now); err != nil {
			return "rejected", fmt.Sprintf("处理异常：%v", err)
		}
		tgtBefore := round2(tgt.Balance)
		tgtAfter := round2(tgtBefore + amount)
		if _, err := q.Exec(`UPDATE assets SET balance = ? WHERE id = ?`, tgtAfter, tgt.ID); err != nil {
			return "rejected", fmt.Sprintf("处理异常：%v", err)
		}
		if _, err := q.Exec(`INSERT INTO asset_ledgers
			(asset_id, asset_name, change_amount, balance_before, balance_after, reason, ref_type, ref_id, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			tgt.ID, target, amount, tgtBefore, tgtAfter, fmt.Sprintf("资产转账转入：收到%s转账", source), "sync", nil, now); err != nil {
			return "rejected", fmt.Sprintf("处理异常：%v", err)
		}
		if fee > 0 {
			feeCategory := toStr(payload["fee_category"])
			if feeCategory == "" {
				feeCategory = "其他"
			}
			feeNote := "资产转账手续费"
			if pyTruthy(payload["note"]) {
				feeNote += "；" + toStr(payload["note"])
			}
			feeDate := toStr(payload["date"])
			if feeDate == "" {
				feeDate = todayISO()
			}
			feeTime := resolveTransactionTime(toStr(payload["time"]), feeDate, "", "", now)
			res, err := q.Exec(`INSERT INTO transactions (kind, category, channel, amount, note, date, time, created_at, sync_uuid)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				"expense", feeCategory, source, fee, feeNote, feeDate, feeTime, now, uuid+"_fee")
			if err != nil {
				return "rejected", fmt.Sprintf("处理异常：%v", err)
			}
			feeID, _ := res.LastInsertId()
			if err := adjustAssetBalance(q, source, "expense", fee, false,
				fmt.Sprintf("资产转账手续费：从%s转给%s", source, target), "sync_fee", &feeID, ""); err != nil {
				return "rejected", errDetail(err)
			}
		}
		_ = syncRecordLog(q, uuid, etype, deviceID, "accepted", "")
		return "accepted", ""
	}
	return "rejected", fmt.Sprintf("未知事件类型：%s", etype)
}

func errDetail(err error) string {
	if he, ok := err.(*HTTPError); ok {
		return he.Detail
	}
	return fmt.Sprintf("处理异常：%v", err)
}

// ---------- PC 端设置页接口 ----------

// SyncState 对应 GET /api/sync/state。
func (s *Service) SyncState() (*models.SyncStateOut, error) {
	enabled := s.Sync.Enabled()
	cfg := s.Cfg.Get()
	port := cfg.SyncPort
	if port == 0 {
		port = 8765
	}
	validityDays := cfg.SyncValidityDays
	if validityDays <= 0 {
		validityDays = defaultValidityDays
	}
	out := &models.SyncStateOut{
		Enabled:             enabled,
		Port:                port,
		LANIP:               s.Sync.LanIP(),
		DefaultValidityDays: validityDays,
		Devices:             []models.SyncDeviceOut{},
	}
	if enabled {
		code := s.Sync.CurrentPairingCode()
		out.PairingCode = &code
		if exp := s.Sync.PairingExpiresAt(); !exp.IsZero() {
			out.PairingExpiresAt = models.FormatISO(exp)
		}
	}
	now := time.Now()
	presence := map[string]int{}
	if pr, perr := s.DB.Query(`SELECT device_id, online FROM sync_presence`); perr == nil {
		for pr.Next() {
			var devID string
			var v int
			if pr.Scan(&devID, &v) == nil {
				presence[devID] = v
			}
		}
		pr.Close()
	}
	rows, err := s.DB.Query(`SELECT id, device_id, name, COALESCE(paired_at, ''), COALESCE(last_seen, ''), COALESCE(expires_at, '') FROM sync_devices WHERE revoked = 0 ORDER BY COALESCE(last_seen, paired_at) DESC, id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	// 同一设备只展示最近一次连接记录：按设备名称（无名称时按 device_id）归并，保留通信时间最新的一条。
	groupIndex := map[string]int{}
	groupTimes := []time.Time{}
	for rows.Next() {
		var d models.SyncDeviceOut
		var rawPaired, rawLastSeen, rawExpires string
		if err := rows.Scan(&d.ID, &d.DeviceID, &d.Name, &rawPaired, &rawLastSeen, &rawExpires); err != nil {
			return nil, err
		}
		d.PairedAt = models.DBToISO(rawPaired)
		d.LastSeen = models.DBToISO(rawLastSeen)
		connTime := time.Time{}
		if t, ok := models.ParseDB(rawLastSeen); ok {
			connTime = t
		} else if t, ok := models.ParseDB(rawPaired); ok {
			connTime = t
		}
		if rawExpires != "" {
			if exp, ok := models.ParseDB(rawExpires); ok {
				d.Expired = now.After(exp)
			}
			d.ExpiresAt = models.DBToISO(rawExpires)
		}
		d.Online = !d.Expired && !connTime.IsZero() && now.Sub(connTime) <= syncOnlineWindow && now.Sub(connTime) >= -5*time.Minute
		if pv, ok := presence[d.DeviceID]; ok && pv == 0 {
			d.Online = false // 移动端已主动上报下线
		}

		key := strings.ToLower(strings.TrimSpace(d.Name))
		if key == "" {
			key = "id:" + strings.TrimSpace(d.DeviceID)
		}
		if idx, ok := groupIndex[key]; ok {
			if connTime.After(groupTimes[idx]) {
				out.Devices[idx] = d
				groupTimes[idx] = connTime
			}
			continue
		}
		groupIndex[key] = len(out.Devices)
		groupTimes = append(groupTimes, connTime)
		out.Devices = append(out.Devices, d)
	}
	return out, rows.Err()
}

// SyncToggle 对应 POST /api/sync/toggle。
func (s *Service) SyncToggle() (*models.SyncStateOut, error) {
	if s.Sync.Enabled() {
		s.Sync.Stop()
		_ = s.setSyncEnabledFlag(false)
		s.Sync.clearPairingCode()
		cfg := s.Cfg.Get()
		port := cfg.SyncPort
		if port == 0 {
			port = 8765
		}
		days := cfg.SyncValidityDays
		if days <= 0 {
			days = defaultValidityDays
		}
		return &models.SyncStateOut{
			Enabled: false, Port: port, LANIP: s.Sync.LanIP(), DefaultValidityDays: days,
			PairingCode: nil, Devices: []models.SyncDeviceOut{},
		}, nil
	}
	port := s.Cfg.Get().SyncPort
	if port == 0 {
		port = 8765
	}
	ok, msg := s.Sync.Start(port)
	if !ok {
		return nil, httpErr(500, msg)
	}
	_ = s.setSyncEnabledFlag(true)
	s.Sync.EnsurePairingCode()
	return s.SyncState()
}

// SyncSetDefaultValidity 调整新配对设备的默认连接有效期（天），对应 PUT /api/sync/default-validity。
func (s *Service) SyncSetDefaultValidity(days int) (*models.SyncStateOut, error) {
	if days < 1 || days > 3650 {
		return nil, httpErr(400, "有效期天数需在 1 ~ 3650 之间")
	}
	if _, err := s.Cfg.Update(func(c *config.SystemConfig) error {
		c.SyncValidityDays = days
		return nil
	}); err != nil {
		return nil, err
	}
	return s.SyncState()
}

// SyncExtendDeviceValidity 续期：在原有效期基础上追加 days 天（已过期则从当前时间重新起算），
// 同一设备的重复连接记录一并续期。对应 PUT /api/sync/devices/{id}/validity。
func (s *Service) SyncExtendDeviceValidity(id int64, days int) (*models.SyncStateOut, error) {
	if days < 1 || days > 3650 {
		return nil, httpErr(400, "续期天数需在 1 ~ 3650 之间")
	}
	var name, rawExpires string
	err := s.DB.QueryRow(`SELECT name, COALESCE(expires_at, '') FROM sync_devices WHERE id = ? AND revoked = 0`, id).Scan(&name, &rawExpires)
	if err == sql.ErrNoRows {
		return nil, httpErr(404, "设备不存在或已断开连接")
	}
	if err != nil {
		return nil, err
	}
	now := time.Now()
	base := now
	if exp, ok := models.ParseDB(rawExpires); ok && exp.After(now) {
		base = exp // 在原有效期基础上追加
	}
	expiresAt := base.Add(time.Duration(days) * 24 * time.Hour).Format("2006-01-02 15:04:05.000000")
	groupName := strings.ToLower(strings.TrimSpace(name))
	if _, err := s.DB.Exec(`UPDATE sync_devices SET expires_at = ? WHERE revoked = 0 AND (id = ? OR (name <> '' AND lower(trim(name)) = ?))`,
		expiresAt, id, groupName); err != nil {
		return nil, err
	}
	return s.SyncState()
}

// SyncInitFromAndroid 通知在线 Android 设备上传完整账本快照，PC 端重置后用 Android 数据覆盖。
// 对应 POST /api/sync/devices/{id}/init-from-android。
func (s *Service) SyncInitFromAndroid(id int64) (*SyncInitFromAndroidOut, error) {
	var deviceID, rawLastSeen, rawExpires string
	var revoked int
	err := s.DB.QueryRow(`SELECT device_id, COALESCE(last_seen, ''), COALESCE(expires_at, ''), revoked FROM sync_devices WHERE id = ?`, id).
		Scan(&deviceID, &rawLastSeen, &rawExpires, &revoked)
	if err == sql.ErrNoRows || (err == nil && revoked != 0) {
		return nil, httpErr(404, "设备不存在或已断开连接")
	}
	if err != nil {
		return nil, err
	}
	now := time.Now()
	if exp, ok := models.ParseDB(rawExpires); ok && now.After(exp) {
		return nil, httpErr(409, "设备连接已过期，请重新配对")
	}
	online := false
	if t, ok := models.ParseDB(rawLastSeen); ok {
		online = now.Sub(t) <= syncOnlineWindow && now.Sub(t) >= -5*time.Minute
	}
	if pv, ok := s.Sync.presenceOnline(deviceID); ok && !pv {
		online = false
	}
	if !online {
		return nil, httpErr(409, "设备不在线，请先打开 Android APP 后再试")
	}
	reqID, waitCh := s.Sync.setCommand(deviceID, "export_snapshot", 20*time.Second)
	select {
	case err := <-waitCh:
		if err != nil {
			return nil, err
		}
	case <-time.After(15 * time.Second):
		s.Sync.clearCommand(deviceID)
		s.Sync.finishWaiter(reqID, httpErr(504, "Android 端未响应，请确认 Android APP 已打开并连接后重试"))
		return nil, httpErr(504, "Android 端未响应，请确认 Android APP 已打开并连接后重试")
	}
	// 上传处理阶段已把结果统计写入 SyncInitLastOut；这里重新统计当前库中的数量返回
	out := &SyncInitFromAndroidOut{OK: true}
	_ = s.DB.QueryRow(`SELECT COUNT(*) FROM transactions`).Scan(&out.Transactions)
	_ = s.DB.QueryRow(`SELECT COUNT(*) FROM assets`).Scan(&out.Assets)
	_ = s.DB.QueryRow(`SELECT COUNT(*) FROM asset_ledgers`).Scan(&out.Ledgers)
	return out, nil
}

// SyncSetDeviceValidity 保留原方法名，等价于续期（原有效期基础上追加 days 天）。
func (s *Service) SyncSetDeviceValidity(id int64, days int) (*models.SyncStateOut, error) {
	return s.SyncExtendDeviceValidity(id, days)
}

// SyncRevokeDevice 断开指定设备连接（吊销令牌，需要重新配对才能连接），对应 DELETE /api/sync/devices/{id}。
// 只有在线的设备才允许断开连接；同一设备的重复连接记录会被一并吊销。
func (s *Service) SyncRevokeDevice(id int64) error {
	var deviceID, name, rawLastSeen, rawExpires string
	var revoked int
	err := s.DB.QueryRow(`SELECT device_id, name, COALESCE(last_seen, ''), COALESCE(expires_at, ''), revoked FROM sync_devices WHERE id = ?`, id).
		Scan(&deviceID, &name, &rawLastSeen, &rawExpires, &revoked)
	if err == sql.ErrNoRows || (err == nil && revoked != 0) {
		return httpErr(404, "设备不存在或已断开连接")
	}
	if err != nil {
		return err
	}
	now := time.Now()
	expired := false
	if exp, ok := models.ParseDB(rawExpires); ok && now.After(exp) {
		expired = true
	}
	online := false
	if !expired {
		if t, ok := models.ParseDB(rawLastSeen); ok {
			online = now.Sub(t) <= syncOnlineWindow && now.Sub(t) >= -5*time.Minute
		}
		if pv, ok := s.Sync.presenceOnline(deviceID); ok && !pv {
			online = false // 移动端已主动上报离线
		}
	}
	if !online {
		return httpErr(409, "设备不在线，只有在线设备才允许断开连接")
	}
	groupName := strings.ToLower(strings.TrimSpace(name))
	_, err = s.DB.Exec(`UPDATE sync_devices SET revoked = 1 WHERE revoked = 0 AND (id = ? OR (name <> '' AND lower(trim(name)) = ?))`, id, groupName)
	return err
}
