package service

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"accountbook/internal/config"
	"accountbook/internal/database"
	"accountbook/internal/licensing"
)

// HTTPError 对应 FastAPI HTTPException：Status 为 HTTP 状态码，Detail 为错误详情。
type HTTPError struct {
	Status int
	Detail string
}

func (e *HTTPError) Error() string { return e.Detail }

func httpErr(status int, detail string) error {
	return &HTTPError{Status: status, Detail: detail}
}

// querier 由 *sql.DB 与 *sql.Tx 共同实现，供业务函数在事务内外复用。
type querier interface {
	Exec(query string, args ...any) (sql.Result, error)
	Query(query string, args ...any) (*sql.Rows, error)
	QueryRow(query string, args ...any) *sql.Row
}

// DefaultConfig 与 1.0 DEFAULT_CONFIG 完全一致。
var DefaultConfig = map[string]any{
	"expense_categories": []string{"购物", "餐饮", "交通", "居住", "医疗", "教育", "通讯", "娱乐", "其他"},
	"income_categories":  []string{"工资", "兼职", "其他"},
	"plan_categories":    []string{"生活", "工作", "财务", "学习"},
	"ai_base_url":        "https://api.openai.com/v1",
	"ai_api_key":         "",
	"ai_model":           "gpt-4o-mini",
}

var configKeyOrder = []string{
	"expense_categories", "income_categories", "plan_categories",
	"ai_base_url", "ai_api_key", "ai_model",
}

func defaultList(key string) []string {
	v, _ := DefaultConfig[key].([]string)
	out := make([]string, len(v))
	copy(out, v)
	return out
}

type Service struct {
	Paths config.Paths
	DB    *sql.DB
	Cfg   *config.Store
	Log   *config.Logger
	Sync  *SyncManager

	// ReadOnly 为 true 时表示当前 Service 是归档账本的只读查看实例。
	ReadOnly  bool
	archiveMu sync.Mutex

	aiMu       sync.Mutex
	httpClient *http.Client

	// 离线授权：本机硬件序列号只读一次并缓存
	licMu   sync.Mutex
	licDone bool
	licSer  licensing.HardwareSerials
	licErr  error

	// QuitHook 由桌面外壳（Wails App）注入：POST /api/system/quit 时异步触发退出。
	QuitHook func(reason string)
}

// Errf 构造带状态码的业务错误（供 api 层复用）。
func Errf(status int, detail string) error { return httpErr(status, detail) }

// ValidateStrLen 导出校验函数。
func ValidateStrLen(field, value string, minLen, maxLen int) error {
	return validateStrLen(field, value, minLen, maxLen)
}

// ValidateSession 校验 AI 聊天会话名。
func ValidateSession(session string) error {
	return validatePattern("session", session, "^(accounting|assistant)$")
}

// New 打开数据库、完成结构初始化并构造业务服务。
func New(paths config.Paths, logger *config.Logger) (*Service, error) {
	if err := paths.EnsureDirs(); err != nil {
		return nil, err
	}
	db, err := database.Open(paths.DBPath)
	if err != nil {
		return nil, err
	}
	if err := database.InitSchema(db); err != nil {
		_ = db.Close()
		return nil, err
	}
	s := &Service{
		Paths:      paths,
		DB:         db,
		Cfg:        config.NewStore(paths.ConfigPath),
		Log:        logger,
		httpClient: &http.Client{Timeout: 60 * time.Second},
	}
	s.Sync = NewSyncManager(s)
	if err := s.migrateTransactionTimeLedger(); err != nil {
		_ = db.Close()
		return nil, err
	}
	s.seedSyncBaseline()
	if err := s.migrateAssetLedgerBaseV1(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := s.migrateBalanceAnchorV1(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if s.Cfg.Get().SyncEnabled {
		port := s.Cfg.Get().SyncPort
		if port == 0 {
			port = 8765
		}
		if ok, msg := s.Sync.Start(port); ok {
			s.Sync.EnsurePairingCode()
			if logger != nil {
				logger.Infof("[sync] auto-started on %s:%d", s.Sync.LanIP(), port)
			}
		} else if logger != nil {
			logger.Warnf("[sync] auto-start failed: %s", msg)
		}
	}
	return s, nil
}

// Close 停止后台服务并关闭数据库。
func (s *Service) Close() {
	if s.Sync != nil {
		s.Sync.Stop()
	}
	if s.DB != nil {
		_ = s.DB.Close()
	}
	if s.Log != nil {
		s.Log.Close()
	}
}

// round2 对齐 Python round(x, 2)（银行家舍入，按最短十进制表示）。
func round2(x float64) float64 {
	if math.IsNaN(x) || math.IsInf(x, 0) {
		return x
	}
	r := math.RoundToEven(x*100) / 100
	if r == 0 {
		return 0
	}
	return r
}

func runeLen(s string) int { return utf8.RuneCountInString(s) }

// validateStrLen 模拟 Pydantic Field(min_length, max_length) 校验，失败返回 422。
func validateStrLen(field, value string, minLen, maxLen int) error {
	n := runeLen(value)
	if n < minLen {
		return httpErr(422, fmt.Sprintf("%s: 长度不能少于 %d 个字符", field, minLen))
	}
	if maxLen > 0 && n > maxLen {
		return httpErr(422, fmt.Sprintf("%s: 长度不能超过 %d 个字符", field, maxLen))
	}
	return nil
}

func validatePattern(field, value, pattern string) error {
	ok := false
	switch pattern {
	case "^(income|expense)$":
		ok = value == "income" || value == "expense"
	case "^(todo|doing|done)$":
		ok = value == "todo" || value == "doing" || value == "done"
	case "^(accounting|assistant)$":
		ok = value == "accounting" || value == "assistant"
	case "^(user|assistant)$":
		ok = value == "user" || value == "assistant"
	case "^(day|month|year)$":
		ok = value == "day" || value == "month" || value == "year"
	}
	if !ok {
		return httpErr(422, fmt.Sprintf("%s: 取值不合法", field))
	}
	return nil
}

// ---------- app_settings 读取 ----------

func (s *Service) getSettingRaw(q querier, key string) (string, bool, error) {
	var value string
	err := q.QueryRow(`SELECT value FROM app_settings WHERE "key" = ?`, key).Scan(&value)
	if err == sql.ErrNoRows {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return value, true, nil
}

// settingValue 返回配置值：列表键解析为 []string，其它为 string；缺失时回退默认值。
func (s *Service) settingValue(q querier, key string) (any, error) {
	raw, ok, err := s.getSettingRaw(q, key)
	if err != nil {
		return nil, err
	}
	if !ok {
		if list, isList := DefaultConfig[key].([]string); isList {
			out := make([]string, len(list))
			copy(out, list)
			return out, nil
		}
		return DefaultConfig[key], nil
	}
	if _, isList := DefaultConfig[key].([]string); isList {
		list, ok := parseJSONStringList(raw)
		if !ok {
			return defaultList(key), nil
		}
		return list, nil
	}
	return raw, nil
}

func (s *Service) settingString(q querier, key string) (string, error) {
	v, err := s.settingValue(q, key)
	if err != nil {
		return "", err
	}
	if str, ok := v.(string); ok {
		return str, nil
	}
	return "", nil
}

func (s *Service) settingList(q querier, key string) ([]string, error) {
	v, err := s.settingValue(q, key)
	if err != nil {
		return nil, err
	}
	if list, ok := v.([]string); ok {
		return list, nil
	}
	return defaultList(key), nil
}

func parseJSONStringList(raw string) ([]string, bool) {
	list, ok := decodeStringSlice(raw)
	if !ok {
		return nil, false
	}
	if list == nil {
		return []string{}, true
	}
	return list, true
}

// ---------- 随机工具 ----------

func randomHex(nBytes int) string {
	buf := make([]byte, nBytes)
	if _, err := rand.Read(buf); err != nil {
		// 极端情况回退时间戳
		return hex.EncodeToString([]byte(time.Now().Format("20060102150405.000000")))
	}
	return hex.EncodeToString(buf)
}

// newUUID 生成标准 36 位 UUID 字符串（用于本机新建数据的 sync_uuid）。
func newUUID() string {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x",
			time.Now().UnixNano()&0xffffffff, time.Now().Unix()&0xffff, len(buf), 0, time.Now().UnixMicro()&0xffffffffffff)
	}
	buf[6] = (buf[6] & 0x0f) | 0x40
	buf[8] = (buf[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", buf[0:4], buf[4:6], buf[6:8], buf[8:10], buf[10:16])
}

func randomSixDigits() string {
	buf := make([]byte, 4)
	_, _ = rand.Read(buf)
	n := (int(buf[0])<<24 | int(buf[1])<<16 | int(buf[2])<<8 | int(buf[3])) % 1000000
	if n < 0 {
		n = -n
	}
	return fmt.Sprintf("%06d", n)
}

// TrimSpace 对应 Python str.strip()。
func TrimSpace(s string) string { return strings.TrimSpace(s) }

var errNotFound = errors.New("not found")
