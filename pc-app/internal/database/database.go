package database

import (
	"database/sql"
	"fmt"
	"sort"
	"strings"

	_ "modernc.org/sqlite"
)

// ColumnDef 与 SQLAlchemy 模型列定义一一对应（用于旧库增量补列）。
type ColumnDef struct {
	Name string
	Type string
}

// TableDef 描述一张表的建表 SQL、列与索引。
type TableDef struct {
	Name      string
	Columns   []ColumnDef
	CreateSQL string
	Indexes   []string
}

// Tables 按表名字母序排列（与 SQLAlchemy metadata.sorted_tables 在无外键场景一致），
// 供建表、结构对齐与数据恢复导入按统一顺序遍历。
var Tables = []TableDef{
	{
		Name: "account_infos",
		Columns: []ColumnDef{
			{"id", "INTEGER"}, {"platform", "VARCHAR(50)"}, {"url", "VARCHAR(200)"},
			{"account", "VARCHAR(100)"}, {"password", "VARCHAR(200)"}, {"note", "VARCHAR(300)"},
			{"created_at", "DATETIME"}, {"updated_at", "DATETIME"},
		},
		CreateSQL: `CREATE TABLE IF NOT EXISTS account_infos (
	id INTEGER NOT NULL, 
	platform VARCHAR(50) NOT NULL, 
	url VARCHAR(200) NOT NULL, 
	account VARCHAR(100) NOT NULL, 
	password VARCHAR(200) NOT NULL, 
	note VARCHAR(300) NOT NULL, 
	created_at DATETIME, 
	updated_at DATETIME, 
	PRIMARY KEY (id)
)`,
		Indexes: []string{
			`CREATE INDEX IF NOT EXISTS ix_account_infos_id ON account_infos (id)`,
		},
	},
	{
		Name: "ai_chat_messages",
		Columns: []ColumnDef{
			{"id", "INTEGER"}, {"session", "VARCHAR(20)"}, {"role", "VARCHAR(20)"},
			{"content", "TEXT"}, {"meta", "TEXT"}, {"created_at", "DATETIME"},
		},
		CreateSQL: `CREATE TABLE IF NOT EXISTS ai_chat_messages (
	id INTEGER NOT NULL, 
	session VARCHAR(20) NOT NULL, 
	role VARCHAR(20) NOT NULL, 
	content TEXT NOT NULL, 
	meta TEXT, 
	created_at DATETIME, 
	PRIMARY KEY (id)
)`,
		Indexes: []string{
			`CREATE INDEX IF NOT EXISTS ix_ai_chat_messages_id ON ai_chat_messages (id)`,
			`CREATE INDEX IF NOT EXISTS ix_ai_chat_messages_session ON ai_chat_messages (session)`,
		},
	},
	{
		Name: "app_settings",
		Columns: []ColumnDef{
			{"key", "VARCHAR(50)"}, {"value", "VARCHAR(4000)"},
		},
		CreateSQL: `CREATE TABLE IF NOT EXISTS app_settings (
	"key" VARCHAR(50) NOT NULL, 
	value VARCHAR(4000) NOT NULL, 
	PRIMARY KEY ("key")
)`,
		Indexes: nil,
	},
	{
		Name: "asset_ledgers",
		Columns: []ColumnDef{
			{"id", "INTEGER"}, {"asset_id", "INTEGER"}, {"asset_name", "VARCHAR(50)"},
			{"change_amount", "FLOAT"}, {"balance_before", "FLOAT"}, {"balance_after", "FLOAT"},
			{"reason", "VARCHAR(200)"}, {"ref_type", "VARCHAR(30)"}, {"ref_id", "INTEGER"},
			{"created_at", "DATETIME"},
		},
		CreateSQL: `CREATE TABLE IF NOT EXISTS asset_ledgers (
	id INTEGER NOT NULL, 
	asset_id INTEGER NOT NULL, 
	asset_name VARCHAR(50) NOT NULL, 
	change_amount FLOAT NOT NULL, 
	balance_before FLOAT NOT NULL, 
	balance_after FLOAT NOT NULL, 
	reason VARCHAR(200) NOT NULL, 
	ref_type VARCHAR(30) NOT NULL, 
	ref_id INTEGER, 
	created_at DATETIME, 
	PRIMARY KEY (id)
)`,
		Indexes: []string{
			`CREATE INDEX IF NOT EXISTS ix_asset_ledgers_id ON asset_ledgers (id)`,
			`CREATE INDEX IF NOT EXISTS ix_asset_ledgers_asset_id ON asset_ledgers (asset_id)`,
		},
	},
	{
		Name: "assets",
		Columns: []ColumnDef{
			{"id", "INTEGER"}, {"name", "VARCHAR(50)"}, {"kind", "VARCHAR(30)"},
			{"balance", "FLOAT"}, {"note", "VARCHAR(300)"}, {"created_at", "DATETIME"},
			{"sync_uuid", "VARCHAR(36)"},
		},
		CreateSQL: `CREATE TABLE IF NOT EXISTS assets (
	id INTEGER NOT NULL, 
	name VARCHAR(50) NOT NULL, 
	kind VARCHAR(30) NOT NULL, 
	balance FLOAT NOT NULL, 
	note VARCHAR(300), 
	created_at DATETIME, 
	sync_uuid VARCHAR(36), 
	PRIMARY KEY (id)
)`,
		Indexes: []string{
			`CREATE INDEX IF NOT EXISTS ix_assets_id ON assets (id)`,
			`CREATE INDEX IF NOT EXISTS ix_assets_sync_uuid ON assets (sync_uuid)`,
		},
	},
	{
		Name: "plans",
		Columns: []ColumnDef{
			{"id", "INTEGER"}, {"title", "VARCHAR(60)"}, {"category", "VARCHAR(20)"},
			{"priority", "INTEGER"}, {"start_date", "VARCHAR(10)"}, {"due_date", "VARCHAR(10)"},
			{"actual_start", "VARCHAR(10)"}, {"actual_done", "VARCHAR(10)"}, {"status", "VARCHAR(10)"},
			{"note", "VARCHAR(300)"}, {"created_at", "DATETIME"}, {"updated_at", "DATETIME"},
		},
		CreateSQL: `CREATE TABLE IF NOT EXISTS plans (
	id INTEGER NOT NULL, 
	title VARCHAR(60) NOT NULL, 
	category VARCHAR(20) NOT NULL, 
	priority INTEGER NOT NULL, 
	start_date VARCHAR(10) NOT NULL, 
	due_date VARCHAR(10) NOT NULL, 
	actual_start VARCHAR(10) NOT NULL, 
	actual_done VARCHAR(10) NOT NULL, 
	status VARCHAR(10) NOT NULL, 
	note VARCHAR(300) NOT NULL, 
	created_at DATETIME, 
	updated_at DATETIME, 
	PRIMARY KEY (id)
)`,
		Indexes: []string{
			`CREATE INDEX IF NOT EXISTS ix_plans_id ON plans (id)`,
		},
	},
	{
		Name: "sync_devices",
		Columns: []ColumnDef{
			{"id", "INTEGER"}, {"device_id", "VARCHAR(64)"}, {"name", "VARCHAR(60)"},
			{"token", "VARCHAR(64)"}, {"paired_at", "DATETIME"}, {"last_seen", "DATETIME"},
			{"expires_at", "DATETIME"}, {"revoked", "INTEGER"},
		},
		CreateSQL: `CREATE TABLE IF NOT EXISTS sync_devices (
	id INTEGER NOT NULL, 
	device_id VARCHAR(64) NOT NULL, 
	name VARCHAR(60) NOT NULL, 
	token VARCHAR(64) NOT NULL, 
	paired_at DATETIME, 
	last_seen DATETIME, 
	expires_at DATETIME, 
	revoked INTEGER NOT NULL, 
	PRIMARY KEY (id), 
	UNIQUE (device_id), 
	UNIQUE (token)
)`,
		Indexes: []string{
			`CREATE INDEX IF NOT EXISTS ix_sync_devices_id ON sync_devices (id)`,
		},
	},
	{
		Name: "sync_log",
		Columns: []ColumnDef{
			{"id", "INTEGER"}, {"event_uuid", "VARCHAR(36)"}, {"event_type", "VARCHAR(40)"},
			{"device_id", "VARCHAR(64)"}, {"processed_at", "DATETIME"}, {"result", "VARCHAR(20)"},
			{"note", "VARCHAR(300)"},
		},
		CreateSQL: `CREATE TABLE IF NOT EXISTS sync_log (
	id INTEGER NOT NULL, 
	event_uuid VARCHAR(36) NOT NULL, 
	event_type VARCHAR(40) NOT NULL, 
	device_id VARCHAR(64) NOT NULL, 
	processed_at DATETIME, 
	result VARCHAR(20) NOT NULL, 
	note VARCHAR(300), 
	PRIMARY KEY (id)
)`,
		Indexes: []string{
			`CREATE INDEX IF NOT EXISTS ix_sync_log_id ON sync_log (id)`,
			`CREATE INDEX IF NOT EXISTS ix_sync_log_event_uuid ON sync_log (event_uuid)`,
		},
	},
	{
		Name: "sync_connection_logs",
		Columns: []ColumnDef{
			{"id", "INTEGER"}, {"device_id", "VARCHAR(64)"}, {"name", "VARCHAR(60)"},
			{"connected_at", "DATETIME"},
		},
		CreateSQL: `CREATE TABLE IF NOT EXISTS sync_connection_logs (
	id INTEGER NOT NULL, 
	device_id VARCHAR(64) NOT NULL, 
	name VARCHAR(60) NOT NULL, 
	connected_at DATETIME NOT NULL, 
	PRIMARY KEY (id)
)`,
		Indexes: []string{
			`CREATE INDEX IF NOT EXISTS ix_sync_connection_logs_id ON sync_connection_logs (id)`,
			`CREATE INDEX IF NOT EXISTS ix_sync_connection_logs_device_id ON sync_connection_logs (device_id)`,
		},
	},
	{
		Name: "sync_presence",
		Columns: []ColumnDef{
			{"device_id", "VARCHAR(64)"}, {"online", "INTEGER"}, {"updated_at", "DATETIME"},
		},
		CreateSQL: `CREATE TABLE IF NOT EXISTS sync_presence (
	device_id VARCHAR(64) NOT NULL, 
	online INTEGER NOT NULL DEFAULT 1, 
	updated_at DATETIME NOT NULL, 
	PRIMARY KEY (device_id)
)`,
	},
	{
		Name: "transactions",
		Columns: []ColumnDef{
			{"id", "INTEGER"}, {"kind", "VARCHAR(10)"}, {"category", "VARCHAR(30)"},
			{"channel", "VARCHAR(30)"}, {"amount", "FLOAT"}, {"note", "VARCHAR(300)"},
			{"date", "VARCHAR(10)"}, {"created_at", "DATETIME"}, {"sync_uuid", "VARCHAR(36)"},
		},
		CreateSQL: `CREATE TABLE IF NOT EXISTS transactions (
	id INTEGER NOT NULL, 
	kind VARCHAR(10) NOT NULL, 
	category VARCHAR(30) NOT NULL, 
	channel VARCHAR(30) NOT NULL, 
	amount FLOAT NOT NULL, 
	note VARCHAR(300), 
	date VARCHAR(10) NOT NULL, 
	created_at DATETIME, 
	sync_uuid VARCHAR(36), 
	PRIMARY KEY (id)
)`,
		Indexes: []string{
			`CREATE INDEX IF NOT EXISTS ix_transactions_id ON transactions (id)`,
			`CREATE INDEX IF NOT EXISTS ix_transactions_sync_uuid ON transactions (sync_uuid)`,
		},
	},
}

// Open 打开 SQLite 数据库。使用纯 Go 驱动（免 CGO），单连接串行化写入，
// 与 1.0 单进程 + SQLite 的使用模型一致。
func Open(dbPath string) (*sql.DB, error) {
	dsn := "file:" + strings.ReplaceAll(dbPath, "\\", "/") + "?_pragma=busy_timeout(5000)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	if err := db.Ping(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return db, nil
}

// EnsureSchema 建表建索引（对应 Base.metadata.create_all）。
func EnsureSchema(db *sql.DB) error {
	for _, t := range Tables {
		if _, err := db.Exec(t.CreateSQL); err != nil {
			return fmt.Errorf("create table %s: %w", t.Name, err)
		}
		for _, idx := range t.Indexes {
			if _, err := db.Exec(idx); err != nil {
				return fmt.Errorf("create index on %s: %w", t.Name, err)
			}
		}
	}
	return nil
}

// AlignSchema 轻量结构对齐：以当前模型为准，补建缺失表、为已存在的表补齐模型新增列；
// 只做增量补充，不删除任何现有表、列或数据（对应 1.0 _align_schema）。
func AlignSchema(db *sql.DB) error {
	if err := EnsureSchema(db); err != nil {
		return err
	}
	for _, t := range Tables {
		existing, err := tableColumns(db, t.Name)
		if err != nil {
			return err
		}
		if len(existing) == 0 {
			continue
		}
		for _, col := range t.Columns {
			if existing[col.Name] {
				continue
			}
			stmt := fmt.Sprintf(`ALTER TABLE "%s" ADD COLUMN "%s" %s`, t.Name, col.Name, col.Type)
			if _, err := db.Exec(stmt); err != nil {
				return fmt.Errorf("align %s.%s: %w", t.Name, col.Name, err)
			}
		}
	}
	return nil
}

func tableColumns(db *sql.DB, table string) (map[string]bool, error) {
	rows, err := db.Query(fmt.Sprintf(`PRAGMA table_info("%s")`, table))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	cols := map[string]bool{}
	for rows.Next() {
		var cid int
		var name, ctype string
		var notnull, pk int
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
			return nil, err
		}
		cols[name] = true
	}
	return cols, rows.Err()
}

// MigrateSyncLogUnique 迁移旧版 sync_log：旧表 event_uuid 带 UNIQUE 约束会导致
// 同一笔记录的 create/update/delete（复用同一 uuid）第二次写入失败。
// 检测到此约束时重建表（保留全部历史行），新表 event_uuid 仅为普通索引。
func MigrateSyncLogUnique(db *sql.DB) error {
	var createSQL sql.NullString
	err := db.QueryRow(`SELECT sql FROM sqlite_master WHERE type='table' AND name='sync_log'`).Scan(&createSQL)
	if err == sql.ErrNoRows || !createSQL.Valid || createSQL.String == "" {
		return nil
	}
	if err != nil {
		return err
	}
	if !strings.Contains(strings.ToUpper(createSQL.String), "UNIQUE") {
		return nil
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	stmts := []string{
		`ALTER TABLE sync_log RENAME TO sync_log_old`,
		`CREATE TABLE sync_log (
	id INTEGER NOT NULL,
	event_uuid VARCHAR(36) NOT NULL,
	event_type VARCHAR(40) NOT NULL,
	device_id VARCHAR(64) NOT NULL,
	processed_at DATETIME,
	result VARCHAR(20) NOT NULL,
	note VARCHAR(300),
	PRIMARY KEY (id)
)`,
		`INSERT INTO sync_log (id, event_uuid, event_type, device_id, processed_at, result, note)
	 SELECT id, event_uuid, event_type, device_id, processed_at, result, note FROM sync_log_old`,
		`DROP TABLE sync_log_old`,
		`CREATE INDEX IF NOT EXISTS ix_sync_log_event_uuid ON sync_log (event_uuid)`,
		`CREATE INDEX IF NOT EXISTS ix_sync_log_id ON sync_log (id)`,
	}
	for _, s := range stmts {
		if _, err := tx.Exec(s); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// InitSchema 启动时完整初始化：create_all + 结构对齐 + sync_log 迁移。
func InitSchema(db *sql.DB) error {
	if err := AlignSchema(db); err != nil {
		return err
	}
	return MigrateSyncLogUnique(db)
}

// TableNames 返回已知表名（按字母序）。
func TableNames() []string {
	names := make([]string, 0, len(Tables))
	for _, t := range Tables {
		names = append(names, t.Name)
	}
	sort.Strings(names)
	return names
}
