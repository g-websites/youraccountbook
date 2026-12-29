package service

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"accountbook/internal/config"
	"accountbook/internal/database"
	"accountbook/internal/models"
)

// ArchiveResult 是 POST /api/archive 的返回结果。
type ArchiveResult struct {
	OK           bool   `json:"ok"`
	File         string `json:"file"`
	Path         string `json:"path"`
	From         string `json:"from"`
	To           string `json:"to"`
	Transactions int    `json:"transactions"`
	Assets       int    `json:"assets"`
	Ledgers      int    `json:"ledgers"`
}

// ArchiveItem 描述一个可查看的归档数据库文件。
type ArchiveItem struct {
	Name    string `json:"name"`
	Path    string `json:"path"`
	Size    int64  `json:"size"`
	ModTime string `json:"mod_time"`
	From    string `json:"from,omitempty"`
	To      string `json:"to,omitempty"`
}

// ArchiveState 是 GET /api/archive/state 的返回结果。
type ArchiveState struct {
	ArchiveMode    bool           `json:"archive_mode"`
	ViewerOnly     bool           `json:"viewer_only"`
	ArchiveFile    string         `json:"archive_file"`
	ArchivePath    string         `json:"archive_path"`
	ArchivesDir    string         `json:"archives_dir"`
	Archives       []ArchiveItem  `json:"archives"`
	PendingArchive *ArchiveResult `json:"pending_archive,omitempty"`
}

const archivePendingKey = "archive_pending"

// PendingArchive 返回已生成归档副本、但尚未初始化当前账本的待确认归档信息。
func (s *Service) PendingArchive() *ArchiveResult {
	var raw string
	if err := s.DB.QueryRow(`SELECT value FROM app_settings WHERE "key" = ?`, archivePendingKey).Scan(&raw); err != nil {
		return nil
	}
	var res ArchiveResult
	if err := json.Unmarshal([]byte(raw), &res); err != nil || strings.TrimSpace(res.Path) == "" {
		return nil
	}
	return &res
}

var archiveNameRe = regexp.MustCompile(`^account-from-(\d{4}-\d{2}-\d{2}-\d{2}-\d{2}-\d{2})-to-(\d{4}-\d{2}-\d{2}-\d{2}-\d{2}-\d{2})\.db$`)

func archiveTimeValue(ts string) string {
	ts = strings.TrimSpace(strings.ReplaceAll(ts, "T", " "))
	if len(ts) >= 19 {
		return ts[:19]
	}
	return ts
}

func archiveFileNamePart(ts string) string {
	ts = archiveTimeValue(ts)
	ts = strings.ReplaceAll(ts, ":", "-")
	ts = strings.ReplaceAll(ts, " ", "-")
	return ts
}

func archiveDisplayFromName(part string) string {
	// 2026-08-01-00-00-00 -> 2026-08-01 00:00:00
	if len(part) == 19 {
		return part[:10] + " " + strings.ReplaceAll(part[11:], "-", ":")
	}
	return part
}

// ListArchives 列出归档目录下的 .db 文件（按修改时间倒序）。
func ListArchives(dir string) []ArchiveItem {
	out := []ArchiveItem{}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return out
	}
	for _, ent := range entries {
		if ent.IsDir() {
			continue
		}
		name := ent.Name()
		lower := strings.ToLower(name)
		if !strings.HasSuffix(lower, ".db") && !strings.HasSuffix(lower, ".sqlite") && !strings.HasSuffix(lower, ".sqlite3") {
			continue
		}
		info, err := ent.Info()
		if err != nil {
			continue
		}
		item := ArchiveItem{
			Name:    name,
			Path:    filepath.Join(dir, name),
			Size:    info.Size(),
			ModTime: info.ModTime().Format("2006-01-02 15:04:05"),
		}
		if m := archiveNameRe.FindStringSubmatch(name); len(m) == 3 {
			item.From = archiveDisplayFromName(m[1])
			item.To = archiveDisplayFromName(m[2])
		}
		out = append(out, item)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].ModTime != out[j].ModTime {
			return out[i].ModTime > out[j].ModTime
		}
		return out[i].Name > out[j].Name
	})
	return out
}

// ArchiveLedger 第一阶段：把当前数据库完整备份为归档文件，但暂不清空当前账本。
// 用户需先验证归档版本，再手动调用 InitializeArchivedLedger 初始化当前账本。
//   - 归档文件名严格按首末条明细的记账时间生成；
//   - 归档副本完成后记录待初始化归档，当前明细、资产余额与流水均保持不变。
func (s *Service) ArchiveLedger() (*ArchiveResult, error) {
	if s.ReadOnly {
		return nil, httpErr(403, "归档账本为只读，不能修改数据")
	}
	s.archiveMu.Lock()
	defer s.archiveMu.Unlock()

	var conflicts int
	if err := s.DB.QueryRow(`SELECT COUNT(*) FROM sync_conflicts`).Scan(&conflicts); err != nil {
		return nil, err
	}
	if conflicts > 0 {
		return nil, httpErr(409, "当前存在未处理的同步冲突，请先处理并确认与手机端同步一致后再归档")
	}

	rows, err := s.DB.Query(`SELECT date, COALESCE(time, ''), COALESCE(created_at, '') FROM transactions ORDER BY date, COALESCE(time, ''), id`)
	if err != nil {
		return nil, err
	}
	txCount := 0
	from, to := "", ""
	for rows.Next() {
		var date, txTime, createdAt string
		if err := rows.Scan(&date, &txTime, &createdAt); err != nil {
			rows.Close()
			return nil, err
		}
		occurred := archiveTimeValue(models.TxOccurredAt(date, txTime, createdAt))
		if occurred == "" || strings.TrimSpace(date) == "" {
			continue
		}
		txCount++
		if from == "" || occurred < from {
			from = occurred
		}
		if to == "" || occurred > to {
			to = occurred
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if txCount == 0 || from == "" || to == "" {
		return nil, httpErr(400, "当前账本没有可归档的明细数据")
	}
	from = archiveTimeValue(from)
	to = archiveTimeValue(to)

	archivesDir := s.Paths.ArchivesDir()
	if err := os.MkdirAll(archivesDir, 0o755); err != nil {
		return nil, httpErr(500, fmt.Sprintf("创建归档目录失败：%v", err))
	}
	fileName := fmt.Sprintf("account-from-%s-to-%s.db", archiveFileNamePart(from), archiveFileNamePart(to))
	destPath := filepath.Join(archivesDir, fileName)
	if _, statErr := os.Stat(destPath); statErr == nil {
		return nil, httpErr(409, fmt.Sprintf("归档文件已存在：%s，请先移走原归档文件后再试", fileName))
	} else if !os.IsNotExist(statErr) {
		return nil, statErr
	}

	// 暂停同步接收端，避免归档复制与清空期间被手机端写入打断。
	restartSync := false
	syncPort := 0
	if s.Sync != nil && s.Sync.Enabled() {
		syncPort = s.Sync.Port()
		s.Sync.Stop()
		restartSync = true
	}
	defer func() {
		if restartSync && s.Sync != nil {
			if ok, msg := s.Sync.Start(syncPort); !ok && s.Log != nil {
				s.Log.Warnf("[archive] 恢复同步通道失败: %s", msg)
			}
		}
	}()

	escapedDest := strings.ReplaceAll(destPath, "'", "''")
	if _, err := s.DB.Exec(fmt.Sprintf("VACUUM INTO '%s'", escapedDest)); err != nil {
		return nil, httpErr(500, fmt.Sprintf("归档数据库副本失败：%v", err))
	}
	if err := ValidateSQLite(destPath); err != nil {
		_ = os.Remove(destPath)
		return nil, httpErr(500, "归档数据库校验失败，已取消归档")
	}

	var assetCount int
	if err := s.DB.QueryRow(`SELECT COUNT(*) FROM assets`).Scan(&assetCount); err != nil {
		_ = os.Remove(destPath)
		return nil, err
	}
	pending := &ArchiveResult{
		OK: true, File: fileName, Path: destPath, From: from, To: to,
		Transactions: txCount, Assets: assetCount, Ledgers: assetCount,
	}
	raw, err := json.Marshal(pending)
	if err != nil {
		_ = os.Remove(destPath)
		return nil, err
	}
	if err := upsertSetting(s.DB, archivePendingKey, string(raw)); err != nil {
		_ = os.Remove(destPath)
		return nil, httpErr(500, fmt.Sprintf("保存待初始化归档状态失败：%v", err))
	}
	if s.Log != nil {
		s.Log.Infof("[archive] 已生成归档副本（等待用户确认初始化）%d 条明细，%d 个资产 -> %s", txCount, assetCount, destPath)
	}
	return pending, nil
}

// InitializeArchivedLedger 第二阶段：用户确认归档版本无误后，初始化当前账本。
//   - 清空当前明细、附件关联与资产流水；
//   - 资产台账余额保持不变，为每个资产写入一条「初始余额」流水；
//   - 明细/转账同步记录改为墓碑记录（保留旧 op_uuid），资产同步基线更新为期初余额；
//   - 不主动递增 records_revision，手机端点击「从PC端初始化」后对齐归档后的状态。
func (s *Service) InitializeArchivedLedger() (*ArchiveResult, error) {
	if s.ReadOnly {
		return nil, httpErr(403, "归档账本为只读，不能修改数据")
	}
	s.archiveMu.Lock()
	defer s.archiveMu.Unlock()

	pending := s.PendingArchive()
	if pending == nil {
		return nil, httpErr(400, "没有待初始化的归档版本，请先点击「立即归档」并验证归档版本")
	}
	if _, err := os.Stat(pending.Path); err != nil {
		return nil, httpErr(400, "归档数据库文件不存在，无法初始化当前账本")
	}
	if err := ValidateSQLite(pending.Path); err != nil {
		return nil, httpErr(400, "归档数据库校验失败，无法初始化当前账本")
	}
	var conflicts int
	if err := s.DB.QueryRow(`SELECT COUNT(*) FROM sync_conflicts`).Scan(&conflicts); err != nil {
		return nil, err
	}
	if conflicts > 0 {
		return nil, httpErr(409, "当前存在未处理的同步冲突，请先处理并确认与手机端同步一致后再初始化")
	}

	// 暂停同步接收端，避免初始化清空期间被手机端写入打断。
	restartSync := false
	syncPort := 0
	if s.Sync != nil && s.Sync.Enabled() {
		syncPort = s.Sync.Port()
		s.Sync.Stop()
		restartSync = true
	}
	defer func() {
		if restartSync && s.Sync != nil {
			if ok, msg := s.Sync.Start(syncPort); !ok && s.Log != nil {
				s.Log.Warnf("[archive] 恢复同步通道失败: %s", msg)
			}
		}
	}()

	// 在一个事务内清空当前账本并重建期初流水；失败则回滚，保留待初始化状态，允许重试。
	tx, err := s.DB.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	type assetRow struct {
		id        int64
		name      string
		kind      string
		balance   float64
		note      string
		createdAt string
		syncUUID  string
	}
	assetList := []assetRow{}
	arows, err := tx.Query(`SELECT id, name, kind, balance, COALESCE(note, ''), COALESCE(created_at, ''), COALESCE(sync_uuid, '') FROM assets ORDER BY id`)
	if err != nil {
		return nil, err
	}
	for arows.Next() {
		var a assetRow
		if err := arows.Scan(&a.id, &a.name, &a.kind, &a.balance, &a.note, &a.createdAt, &a.syncUUID); err != nil {
			arows.Close()
			return nil, err
		}
		assetList = append(assetList, a)
	}
	arows.Close()
	if err := arows.Err(); err != nil {
		return nil, err
	}

	for _, table := range []string{"transaction_attachments", "transactions", "asset_ledgers"} {
		if _, err := tx.Exec(`DELETE FROM ` + table); err != nil {
			return nil, err
		}
	}
	archiveNow := models.NowDB()
	ledgerCount := 0
	for _, a := range assetList {
		balance := round2(a.balance)
		if _, err := tx.Exec(`UPDATE assets SET balance = ?, sync_opening_balance = ?, sync_manual_delta = 0 WHERE id = ?`,
			balance, balance, a.id); err != nil {
			return nil, err
		}
		if _, err := tx.Exec(`INSERT INTO asset_ledgers
			(asset_id, asset_name, change_amount, balance_before, balance_after, reason, ref_type, ref_id, created_at)
			VALUES (?, ?, ?, 0, ?, '初始余额', 'asset', ?, ?)`,
			a.id, a.name, balance, balance, a.id, archiveNow); err != nil {
			return nil, err
		}
		ledgerCount++
	}

	// 明细/转账同步记录改为墓碑记录，保留旧 op_uuid，防止旧手机记录回流或冲突。
	type tombstoneRow struct {
		entityType string
		entityUUID string
	}
	tombRows, err := tx.Query(`SELECT entity_type, entity_uuid FROM sync_records
		WHERE entity_type IN ('transaction', 'asset_transfer') AND action != 'delete'`)
	if err != nil {
		return nil, err
	}
	tombstones := []tombstoneRow{}
	for tombRows.Next() {
		var r tombstoneRow
		if err := tombRows.Scan(&r.entityType, &r.entityUUID); err != nil {
			tombRows.Close()
			return nil, err
		}
		tombstones = append(tombstones, r)
	}
	tombRows.Close()
	if err := tombRows.Err(); err != nil {
		return nil, err
	}
	for _, r := range tombstones {
		raw, _ := json.Marshal(map[string]any{"sync_uuid": r.entityUUID})
		if _, err := tx.Exec(`UPDATE sync_records SET action = 'delete', payload_json = ?, pending = 0, updated_at = ?
			WHERE entity_type = ? AND entity_uuid = ?`, string(raw), archiveNow, r.entityType, r.entityUUID); err != nil {
			return nil, err
		}
	}
	if _, err := tx.Exec(`UPDATE sync_records SET pending = 0 WHERE entity_type IN ('transaction', 'asset_transfer') AND action = 'delete'`); err != nil {
		return nil, err
	}

	// 资产同步基线同步更新为归档后的期初余额（保留原 op_uuid，手机初始化后内容一致会自动对齐）。
	for _, a := range assetList {
		balance := round2(a.balance)
		opening := balance
		payload := SyncAssetPayload{
			SyncUUID: a.syncUUID, Name: a.name, Kind: a.kind, Balance: balance,
			OpeningBalance: &opening, ManualDelta: 0, Note: a.note,
			CreatedAt: normalizeSyncTime(a.createdAt),
		}
		raw, _ := json.Marshal(payload)
		if strings.TrimSpace(a.syncUUID) == "" {
			continue
		}
		res, err := tx.Exec(`UPDATE sync_records SET action = 'upsert', payload_json = ?, pending = 0, updated_at = ?
			WHERE entity_type = 'asset' AND entity_uuid = ?`, string(raw), archiveNow, a.syncUUID)
		if err != nil {
			return nil, err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			if _, err := tx.Exec(`INSERT OR REPLACE INTO sync_records (entity_type, entity_uuid, action, op_uuid, payload_json, pending, updated_at)
				VALUES ('asset', ?, 'upsert', ?, ?, 0, ?)`, a.syncUUID, "base:asset:"+a.syncUUID, string(raw), archiveNow); err != nil {
				return nil, err
			}
		}
	}

	// 用统一重建算法校准期初流水（仅剩初始余额流水时会保持余额不变）。
	if err := rebuildAllAssetLedgers(tx); err != nil {
		return nil, err
	}
	// 初始化成功后清除待确认状态，防止重复初始化。
	if _, err := tx.Exec(`DELETE FROM app_settings WHERE "key" = ?`, archivePendingKey); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	if s.Log != nil {
		s.Log.Infof("[archive] 已完成当前账本初始化：%d 个资产，归档版本 %s", len(assetList), pending.Path)
	}
	pending.Ledgers = ledgerCount
	return pending, nil
}

// NewArchiveViewer 以只读方式打开归档数据库，用于查看历史账本（所有写接口都会被拒绝）。
func NewArchiveViewer(archivePath string, basePaths config.Paths, logger *config.Logger) (*Service, error) {
	archivePath = strings.TrimSpace(archivePath)
	if archivePath == "" {
		return nil, httpErr(400, "请选择归档数据库文件")
	}
	info, err := os.Stat(archivePath)
	if err != nil || info.IsDir() {
		return nil, httpErr(400, "归档数据库文件不存在")
	}
	if err := ValidateSQLite(archivePath); err != nil {
		return nil, httpErr(400, "选择的文件不是有效的 SQLite 数据库")
	}
	dsn := "file:" + strings.ReplaceAll(archivePath, "\\", "/") + "?mode=ro&_pragma=busy_timeout(2000)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, httpErr(500, fmt.Sprintf("打开归档数据库失败：%v", err))
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	for _, t := range database.Tables {
		var cnt int
		if err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name = ?`, t.Name).Scan(&cnt); err != nil {
			_ = db.Close()
			return nil, httpErr(400, "归档数据库结构不完整，无法查看")
		}
		if cnt == 0 {
			_ = db.Close()
			return nil, httpErr(400, fmt.Sprintf("归档数据库缺少数据表：%s", t.Name))
		}
	}
	paths := basePaths
	paths.DBPath = archivePath
	svc := &Service{
		Paths:      paths,
		DB:         db,
		Cfg:        config.NewStore(basePaths.ConfigPath),
		Log:        logger,
		ReadOnly:   true,
		httpClient: &http.Client{Timeout: 60 * time.Second},
	}
	// 只读实例不启动同步服务，但保留一个未启动的 SyncManager，避免误调同步状态接口时出现空指针。
	svc.Sync = NewSyncManager(svc)
	return svc, nil
}

// CloseReadOnly 关闭只读归档查看服务的数据库连接（不关闭共享日志）。
func (s *Service) CloseReadOnly() {
	if s != nil && s.DB != nil {
		_ = s.DB.Close()
	}
}
