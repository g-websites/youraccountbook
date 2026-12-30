package models

// 本包定义数据库行模型与接口请求/响应 DTO，JSON 字段名与 1.0 (FastAPI + Pydantic) 保持一致。

// ---------- 交易明细 ----------

type Transaction struct {
	ID        int64
	Kind      string
	Category  string
	Channel   string
	Amount    float64
	Note      string
	Date      string
	Time      string
	CreatedAt string
	SyncUUID  string
}

type TransactionIn struct {
	Kind     string  `json:"kind"`
	Category string  `json:"category"`
	Channel  string  `json:"channel"`
	Amount   float64 `json:"amount"`
	Note     string  `json:"note"`
	Date     string  `json:"date"`
	Time     string  `json:"time"`
}

type TransactionOut struct {
	Kind        string          `json:"kind"`
	Category    string          `json:"category"`
	Channel     string          `json:"channel"`
	Amount      float64         `json:"amount"`
	Note        string          `json:"note"`
	Date        string          `json:"date"`
	Time        string          `json:"time"`
	ID          int64           `json:"id"`
	CreatedAt   string          `json:"created_at"`
	Attachments []AttachmentOut `json:"attachments"`
}

// TransactionPageOut 是明细账本分页查询结果。
type TransactionPageOut struct {
	Items        []TransactionOut `json:"items"`
	Total        int              `json:"total"`
	Page         int              `json:"page"`
	PageSize     int              `json:"page_size"`
	TotalPages   int              `json:"total_pages"`
	IncomeTotal  float64          `json:"income_total"`
	ExpenseTotal float64          `json:"expense_total"`
}

// AttachmentOut 是明细账本的单条附件元数据（文件本身保存在 data/attachments 目录）。
type AttachmentOut struct {
	ID            int64  `json:"id"`
	TransactionID int64  `json:"transaction_id"`
	FileName      string `json:"file_name"`
	StoredName    string `json:"stored_name"`
	MimeType      string `json:"mime_type"`
	Size          int64  `json:"size"`
	CreatedAt     string `json:"created_at"`
}

// AttachmentIn 用于 HTTP 接口按本地文件路径上传附件（PC 端）。
type AttachmentIn struct {
	Paths      []string `json:"paths"`
	StagingIDs []string `json:"staging_ids"`
}

// SyncSnapshotAttachment 描述同步到 PC 的附件元数据（Android 快照中使用）。
type SyncSnapshotAttachment struct {
	AttachmentUUID      string `json:"attachment_uuid"`
	TransactionSyncUUID string `json:"transaction_sync_uuid"`
	FileName            string `json:"file_name"`
	MimeType            string `json:"mime_type"`
	Size                int64  `json:"size"`
	CreatedAt           string `json:"created_at"`
}

// ---------- 资产账户 ----------

type Asset struct {
	ID             int64
	Name           string
	Kind           string
	Balance        float64
	Note           string
	CreatedAt      string
	SyncUUID       string
	BalancePending bool
	BalanceSetAt   string
}

type AssetIn struct {
	Name           string  `json:"name"`
	Kind           string  `json:"kind"`
	Balance        float64 `json:"balance"`
	Note           string  `json:"note"`
	BalancePending bool    `json:"balance_pending"`
}

type AssetOut struct {
	Name           string  `json:"name"`
	Kind           string  `json:"kind"`
	Balance        float64 `json:"balance"`
	Note           string  `json:"note"`
	ID             int64   `json:"id"`
	CreatedAt      string  `json:"created_at"`
	BalancePending bool    `json:"balance_pending"`
	BalanceSetAt   string  `json:"balance_set_at,omitempty"`
}

type AssetLedger struct {
	ID            int64
	AssetID       int64
	AssetName     string
	ChangeAmount  float64
	BalanceBefore float64
	BalanceAfter  float64
	Reason        string
	RefType       string
	RefID         *int64
	CreatedAt     string
}

type AssetLedgerOut struct {
	ID           int64   `json:"id"`
	AssetID      int64   `json:"asset_id"`
	AssetName    string  `json:"asset_name"`
	ChangeAmount float64 `json:"change_amount"`
	Reason       string  `json:"reason"`
	RefType      string  `json:"ref_type"`
	RefID        *int64  `json:"ref_id"`
	CreatedAt    string  `json:"created_at"`
}

// AssetLedgerPageOut 是资产流水分页查询结果。
type AssetLedgerPageOut struct {
	Items       []AssetLedgerOut `json:"items"`
	Total       int              `json:"total"`
	Page        int              `json:"page"`
	PageSize    int              `json:"page_size"`
	TotalPages  int              `json:"total_pages"`
	ChangeTotal float64          `json:"change_total"`
}

// ---------- 平台账户备忘 ----------

type AccountInfo struct {
	ID        int64
	Platform  string
	URL       string
	Account   string
	Password  string
	Note      string
	CreatedAt string
	UpdatedAt string
}

type AccountInfoIn struct {
	Platform string `json:"platform"`
	URL      string `json:"url"`
	Account  string `json:"account"`
	Password string `json:"password"`
	Note     string `json:"note"`
}

type AccountInfoOut struct {
	Platform  string `json:"platform"`
	URL       string `json:"url"`
	Account   string `json:"account"`
	Password  string `json:"password"`
	Note      string `json:"note"`
	ID        int64  `json:"id"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
}

// ---------- 计划管理 ----------

type Plan struct {
	ID          int64
	Title       string
	Category    string
	Priority    int
	StartDate   string
	DueDate     string
	ActualStart string
	ActualDone  string
	Status      string
	Note        string
	CreatedAt   string
	UpdatedAt   string
}

type PlanIn struct {
	Title       string `json:"title"`
	Category    string `json:"category"`
	Priority    *int   `json:"priority"`
	StartDate   string `json:"start_date"`
	DueDate     string `json:"due_date"`
	ActualStart string `json:"actual_start"`
	ActualDone  string `json:"actual_done"`
	Status      string `json:"status"`
	Note        string `json:"note"`
}

type PlanOut struct {
	Title       string `json:"title"`
	Category    string `json:"category"`
	Priority    int    `json:"priority"`
	StartDate   string `json:"start_date"`
	DueDate     string `json:"due_date"`
	ActualStart string `json:"actual_start"`
	ActualDone  string `json:"actual_done"`
	Status      string `json:"status"`
	Note        string `json:"note"`
	ID          int64  `json:"id"`
	CreatedAt   string `json:"created_at"`
	UpdatedAt   string `json:"updated_at"`
}

// ---------- 业务配置 ----------

type ConfigIn struct {
	ExpenseCategories *[]string `json:"expense_categories"`
	IncomeCategories  *[]string `json:"income_categories"`
	PlanCategories    *[]string `json:"plan_categories"`
	AIBaseURL         string    `json:"ai_base_url"`
	AIAPIKey          string    `json:"ai_api_key"`
	AIModel           string    `json:"ai_model"`
}

type ConfigOut struct {
	ExpenseCategories []string `json:"expense_categories"`
	IncomeCategories  []string `json:"income_categories"`
	PlanCategories    []string `json:"plan_categories"`
	AIBaseURL         string   `json:"ai_base_url"`
	AIAPIKey          string   `json:"ai_api_key"`
	AIModel           string   `json:"ai_model"`
}

// ---------- 系统配置 ----------

type SystemConfigIn struct {
	CloseToTray    bool `json:"close_to_tray"`
	StartMinimized bool `json:"start_minimized"`
	Autostart      bool `json:"autostart"`
}

type SystemConfigOut struct {
	CloseToTray    bool `json:"close_to_tray"`
	StartMinimized bool `json:"start_minimized"`
	Autostart      bool `json:"autostart"`
}

// ---------- 转账 / 还款 ----------

type TransferIn struct {
	SourceAsset string  `json:"source_asset"`
	TargetAsset string  `json:"target_asset"`
	Amount      float64 `json:"amount"`
	Fee         float64 `json:"fee"`
	FeeCategory string  `json:"fee_category"`
	Date        string  `json:"date"`
	Note        string  `json:"note"`
}

// ---------- AI ----------

type AIParseIn struct {
	Message string `json:"message"`
}

type AIChatMessageIn struct {
	Session string  `json:"session"`
	Role    string  `json:"role"`
	Content string  `json:"content"`
	Meta    *string `json:"meta"`
}

type AIChatMessageOut struct {
	ID        int64  `json:"id"`
	Role      string `json:"role"`
	Content   string `json:"content"`
	Meta      any    `json:"meta"`
	CreatedAt string `json:"created_at"`
}

// ---------- 统计 ----------

type StatsOut struct {
	Income           float64            `json:"income"`
	Expense          float64            `json:"expense"`
	Balance          float64            `json:"balance"`
	Count            int                `json:"count"`
	Categories       map[string]float64 `json:"categories"`
	IncomeCategories map[string]float64 `json:"income_categories"`
	Channels         map[string]float64 `json:"channels"`
	IncomeChannels   map[string]float64 `json:"income_channels"`
	ExpenseChannels  map[string]float64 `json:"expense_channels"`
	Start            string             `json:"start"`
	End              string             `json:"end"`
}

type DateRangeOut struct {
	MinMonth *string  `json:"min_month"`
	MaxMonth *string  `json:"max_month"`
	Months   []string `json:"months"`
	Years    []string `json:"years"`
}

// ---------- 同步 ----------

type SyncDevice struct {
	ID        int64
	DeviceID  string
	Name      string
	Token     string
	PairedAt  string
	LastSeen  string
	ExpiresAt string
	Revoked   int
}

type SyncHandshakeIn struct {
	DeviceID    string `json:"device_id"`
	DeviceName  string `json:"device_name"`
	PairingCode string `json:"pairing_code"`
}

type SyncEventIn struct {
	UUID       string         `json:"uuid"`
	Type       string         `json:"type"`
	OccurredAt string         `json:"occurred_at"`
	Payload    map[string]any `json:"payload"`
}

type SyncPushIn struct {
	DeviceID string        `json:"device_id"`
	BatchID  string        `json:"batch_id"`
	Events   []SyncEventIn `json:"events"`
}

type SyncDeviceOut struct {
	ID        int64  `json:"id"`
	DeviceID  string `json:"device_id"`
	Name      string `json:"name"`
	PairedAt  string `json:"paired_at"`
	LastSeen  string `json:"last_seen"`
	ExpiresAt string `json:"expires_at"`
	Expired   bool   `json:"expired"`
	Online    bool   `json:"online"`
}

type SyncStateOut struct {
	Enabled             bool            `json:"enabled"`
	Port                int             `json:"port"`
	LANIP               string          `json:"lan_ip"`
	PairingCode         *string         `json:"pairing_code"`
	PairingExpiresAt    string          `json:"pairing_expires_at"`
	DefaultValidityDays int             `json:"default_validity_days"`
	Devices             []SyncDeviceOut `json:"devices"`
}

type SyncValidityIn struct {
	Days int `json:"days"`
}

type SyncResultOut struct {
	UUID   string `json:"uuid"`
	Type   string `json:"type"`
	Result string `json:"result"`
	Note   string `json:"note"`
}

// ---------- 恢复 ----------

type RestoreResult struct {
	OK     bool   `json:"ok"`
	Backup string `json:"backup"`
}

// ---------- 账单导入 ----------

type BillImportResult struct {
	Provider         string   `json:"provider"`
	FileName         string   `json:"file_name"`
	Total            int      `json:"total"`
	Imported         int      `json:"imported"`
	ExpenseCount     int      `json:"expense_count"`
	IncomeCount      int      `json:"income_count"`
	DuplicateCount   int      `json:"duplicate_count"`
	InternalCount    int      `json:"internal_count"`
	InvalidCount     int      `json:"invalid_count"`
	CreatedAccounts  []string `json:"created_accounts"`
	ExistingAccounts []string `json:"existing_accounts"`
}
