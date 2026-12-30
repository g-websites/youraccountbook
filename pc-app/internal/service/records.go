package service

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"accountbook/internal/models"
)

// ---------- 双端同步记录表（PC 端） ----------

type SyncRecordDTO struct {
	EntityType string          `json:"entity_type"`
	EntityUUID string          `json:"entity_uuid"`
	Action     string          `json:"action"`
	OpUUID     string          `json:"op_uuid"`
	Payload    json.RawMessage `json:"payload,omitempty"`
	Pending    bool            `json:"pending"`
	UpdatedAt  string          `json:"updated_at,omitempty"`
}

// SyncRecordOut 是 PC 下发给 Android 的记录（携带强制覆盖标记）。
type SyncRecordOut struct {
	EntityType string          `json:"entity_type"`
	EntityUUID string          `json:"entity_uuid"`
	Action     string          `json:"action"`
	OpUUID     string          `json:"op_uuid"`
	Payload    json.RawMessage `json:"payload"`
	Force      bool            `json:"force,omitempty"`
	Resolution string          `json:"resolution,omitempty"`
}

type SyncConflictOut struct {
	EntityType     string          `json:"entity_type"`
	EntityUUID     string          `json:"entity_uuid"`
	PCAction       string          `json:"pc_action"`
	PCOpUUID       string          `json:"pc_op_uuid"`
	PCPayload      json.RawMessage `json:"pc_payload"`
	AndroidAction  string          `json:"android_action"`
	AndroidOpUUID  string          `json:"android_op_uuid"`
	AndroidPayload json.RawMessage `json:"android_payload"`
	PCSummary      string          `json:"pc_summary"`
	AndroidSummary string          `json:"android_summary"`
	Resolution     string          `json:"resolution"`
	DetectedAt     string          `json:"detected_at"`
}

type SyncAttachmentMeta struct {
	AttachmentUUID  string `json:"attachment_uuid"`
	TransactionUUID string `json:"transaction_uuid,omitempty"`
	FileName        string `json:"file_name"`
	MimeType        string `json:"mime_type"`
	Size            int64  `json:"size"`
	CreatedAt       string `json:"created_at"`
}

type SyncTransactionPayload struct {
	SyncUUID        string               `json:"sync_uuid"`
	Kind            string               `json:"kind"`
	Category        string               `json:"category"`
	Channel         string               `json:"channel"`
	Amount          float64              `json:"amount"`
	Note            string               `json:"note"`
	Date            string               `json:"date"`
	Time            string               `json:"time"`
	CreatedAt       string               `json:"created_at"`
	ExternalOrderNo string               `json:"external_order_no,omitempty"`
	Attachments     []SyncAttachmentMeta `json:"attachments"`
}

type SyncAssetPayload struct {
	SyncUUID       string   `json:"sync_uuid"`
	Name           string   `json:"name"`
	Kind           string   `json:"kind"`
	Balance        float64  `json:"balance"`
	OpeningBalance *float64 `json:"opening_balance,omitempty"`
	ManualDelta    float64  `json:"manual_delta"`
	BalancePending bool     `json:"balance_pending"`
	BalanceSetAt   string   `json:"balance_set_at,omitempty"`
	Note           string   `json:"note"`
	CreatedAt      string   `json:"created_at"`
}

type SyncTransferPayload struct {
	SyncUUID    string  `json:"sync_uuid"`
	Kind        string  `json:"kind"` // transfer / repayment
	SourceAsset string  `json:"source_asset"`
	TargetAsset string  `json:"target_asset"`
	Amount      float64 `json:"amount"`
	Fee         float64 `json:"fee"`
	FeeCategory string  `json:"fee_category"`
	Note        string  `json:"note"`
	Date        string  `json:"date"`
	CreatedAt   string  `json:"created_at"`
	FeeTxUUID   string  `json:"fee_tx_uuid,omitempty"`
	FeeRecorded bool    `json:"fee_recorded"`
}

// SyncRecordsIn Android -> PC 同步请求体：携带本机全部同步记录与手工冲突选择。
type SyncRecordsIn struct {
	DeviceID    string               `json:"device_id"`
	Records     []SyncRecordDTO      `json:"records"`
	Resolutions []SyncResolutionItem `json:"resolutions,omitempty"`
}

type SyncResolutionItem struct {
	EntityType string `json:"entity_type"`
	EntityUUID string `json:"entity_uuid"`
	Choice     string `json:"choice"` // pc / android
}

type SyncAckItem struct {
	EntityType string `json:"entity_type"`
	EntityUUID string `json:"entity_uuid"`
	OpUUID     string `json:"op_uuid"`
}

type SyncRecordsOut struct {
	OK                bool                 `json:"ok"`
	ToAndroid         []SyncRecordOut      `json:"to_android"`
	AckAndroid        []SyncAckItem        `json:"ack_android"`
	Conflicts         []SyncConflictOut    `json:"conflicts"`
	UploadAttachments []SyncAttachmentMeta `json:"upload_attachments"`
	Attachments       []SyncAttachmentMeta `json:"attachments"`
	Authoritative     map[string]any       `json:"authoritative"`
	RecordsRevision   int64                `json:"records_revision"`
	Changed           bool                 `json:"changed"`
}

type syncRecordRow struct {
	EntityType string
	EntityUUID string
	Action     string
	OpUUID     string
	Payload    string
	Pending    bool
	UpdatedAt  string
}

type syncConflictRow struct {
	EntityType     string
	EntityUUID     string
	PCAction       string
	PCOpUUID       string
	PCPayload      string
	AndroidAction  string
	AndroidOpUUID  string
	AndroidPayload string
	Resolution     string
	DetectedAt     string
}

func syncRecordKey(t, u string) string { return t + "\x00" + u }

func (r syncRecordRow) dto() SyncRecordDTO {
	return SyncRecordDTO{
		EntityType: r.EntityType, EntityUUID: r.EntityUUID, Action: r.Action,
		OpUUID: r.OpUUID, Payload: json.RawMessage(r.Payload), Pending: r.Pending, UpdatedAt: r.UpdatedAt,
	}
}

func (r syncRecordRow) out(force bool, resolution string) SyncRecordOut {
	return SyncRecordOut{
		EntityType: r.EntityType, EntityUUID: r.EntityUUID, Action: r.Action,
		OpUUID: r.OpUUID, Payload: json.RawMessage(r.Payload), Force: force, Resolution: resolution,
	}
}

func bumpRecordsRevision(q querier) {
	if q == nil {
		return
	}
	_, _ = q.Exec(`INSERT OR IGNORE INTO sync_meta ("key", value) VALUES ('records_revision', '0')`)
	_, _ = q.Exec(`UPDATE sync_meta SET value = CAST(CAST(value AS INTEGER) + 1 AS TEXT) WHERE "key" = 'records_revision'`)
}

func currentRecordsRevision(q querier) int64 {
	var v int64
	if err := q.QueryRow(`SELECT CAST(COALESCE((SELECT value FROM sync_meta WHERE "key" = 'records_revision'), '0') AS INTEGER)`).Scan(&v); err != nil {
		return 0
	}
	return v
}

func writeLocalSyncRecord(q querier, entityType, entityUUID, action string, payload any) error {
	if entityUUID == "" {
		return fmt.Errorf("缺少同步实体标识")
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	_, err = q.Exec(`INSERT OR REPLACE INTO sync_records (entity_type, entity_uuid, action, op_uuid, payload_json, pending, updated_at)
		VALUES (?, ?, ?, ?, ?, 1, ?)`, entityType, entityUUID, action, newUUID(), string(raw), models.NowDB())
	if err == nil {
		bumpRecordsRevision(q)
	}
	return err
}

func saveSyncRecord(q querier, entityType, entityUUID, action, opUUID, payload string, pending bool) error {
	p := 0
	if pending {
		p = 1
	}
	_, err := q.Exec(`INSERT OR REPLACE INTO sync_records (entity_type, entity_uuid, action, op_uuid, payload_json, pending, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)`, entityType, entityUUID, action, opUUID, payload, p, models.NowDB())
	if err == nil {
		bumpRecordsRevision(q)
	}
	return err
}

func nullIfEmpty(s string) any {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	return s
}

func normalizeSyncTime(v string) string {
	v = strings.TrimSpace(v)
	if v == "" {
		return models.NowDB()
	}
	v = strings.ReplaceAll(v, "T", " ")
	if len(v) >= 19 {
		return v[:19]
	}
	return v
}

func buildTransactionPayload(q querier, txUUID string) (*SyncTransactionPayload, error) {
	var p SyncTransactionPayload
	var note sql.NullString
	err := q.QueryRow(`SELECT kind, category, channel, amount, COALESCE(note, ''), date, COALESCE(time, ''), COALESCE(created_at, ''), sync_uuid, COALESCE(external_order_no, '')
		FROM transactions WHERE sync_uuid = ?`, txUUID).Scan(&p.Kind, &p.Category, &p.Channel, &p.Amount, &note, &p.Date, &p.Time, &p.CreatedAt, &p.SyncUUID, &p.ExternalOrderNo)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	p.Note = models.NullStr(note)
	p.Amount = round2(p.Amount)
	p.CreatedAt = normalizeSyncTime(p.CreatedAt)
	if strings.TrimSpace(p.Time) == "" {
		p.Time = models.TimePartDB(p.CreatedAt)
	} else if t, ok := models.NormalizeTimeOfDay(p.Time); ok {
		p.Time = t
	}
	p.Attachments = []SyncAttachmentMeta{}
	rows, err := q.Query(`SELECT COALESCE(sync_uuid, ''), file_name, COALESCE(mime_type, ''), COALESCE(size, 0), COALESCE(created_at, '')
		FROM transaction_attachments WHERE transaction_id = (SELECT id FROM transactions WHERE sync_uuid = ?) ORDER BY id`, txUUID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var a SyncAttachmentMeta
		if err := rows.Scan(&a.AttachmentUUID, &a.FileName, &a.MimeType, &a.Size, &a.CreatedAt); err != nil {
			return nil, err
		}
		if strings.TrimSpace(a.AttachmentUUID) == "" {
			continue
		}
		a.CreatedAt = normalizeSyncTime(a.CreatedAt)
		p.Attachments = append(p.Attachments, a)
	}
	return &p, rows.Err()
}

func buildAssetPayload(q querier, assetUUID string) (*SyncAssetPayload, error) {
	var p SyncAssetPayload
	var opening sql.NullFloat64
	var manual sql.NullFloat64
	var pending int
	var setAt sql.NullString
	err := q.QueryRow(`SELECT name, kind, balance, COALESCE(note, ''), COALESCE(created_at, ''), sync_uuid,
		sync_opening_balance, sync_manual_delta, COALESCE(balance_pending, 0), balance_set_at FROM assets WHERE sync_uuid = ?`, assetUUID).
		Scan(&p.Name, &p.Kind, &p.Balance, &p.Note, &p.CreatedAt, &p.SyncUUID, &opening, &manual, &pending, &setAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	p.Balance = round2(p.Balance)
	openingVal := round2(p.Balance)
	if opening.Valid {
		openingVal = round2(opening.Float64)
	}
	if manual.Valid {
		openingVal = round2(openingVal + round2(manual.Float64))
	}
	v := round2(openingVal)
	p.OpeningBalance = &v
	p.ManualDelta = 0
	p.BalancePending = pending != 0
	if setAt.Valid {
		p.BalanceSetAt = normalizeBalanceAnchor(setAt.String)
	}
	p.CreatedAt = normalizeSyncTime(p.CreatedAt)
	return &p, nil
}

func recordTransactionLocal(q querier, txUUID, action string) error {
	txUUID = strings.TrimSpace(txUUID)
	if txUUID == "" {
		return nil
	}
	if action == "delete" {
		return writeLocalSyncRecord(q, "transaction", txUUID, "delete", map[string]any{"sync_uuid": txUUID})
	}
	p, err := buildTransactionPayload(q, txUUID)
	if err != nil || p == nil {
		return err
	}
	return writeLocalSyncRecord(q, "transaction", txUUID, "upsert", p)
}

func recordAssetLocal(q querier, assetUUID string) error {
	p, err := buildAssetPayload(q, assetUUID)
	if err != nil || p == nil {
		return err
	}
	return writeLocalSyncRecord(q, "asset", assetUUID, "upsert", p)
}

func recordAssetDeleted(q querier, assetUUID string) error {
	assetUUID = strings.TrimSpace(assetUUID)
	if assetUUID == "" {
		return nil
	}
	return writeLocalSyncRecord(q, "asset", assetUUID, "delete", map[string]any{"sync_uuid": assetUUID})
}

func recordTransferLocal(q querier, transferUUID, kind string, in models.TransferIn, feeRecorded bool, feeTxUUID string) error {
	payload := SyncTransferPayload{
		SyncUUID: transferUUID, Kind: kind, SourceAsset: in.SourceAsset, TargetAsset: in.TargetAsset,
		Amount: round2(in.Amount), Fee: round2(in.Fee), FeeCategory: in.FeeCategory, Note: in.Note,
		Date: in.Date, CreatedAt: models.NowDB(), FeeTxUUID: feeTxUUID, FeeRecorded: feeRecorded,
	}
	return writeLocalSyncRecord(q, "asset_transfer", transferUUID, "upsert", payload)
}

// renameTransactionPayloadChannels 资产改名级联：同步记录里的明细渠道名跟着改，不产生新操作。
func renameTransactionPayloadChannels(q querier, oldName, newName string) error {
	if oldName == "" || newName == "" || oldName == newName {
		return nil
	}
	rows, err := q.Query(`SELECT entity_uuid, payload_json FROM sync_records WHERE entity_type = 'transaction' AND action = 'upsert'`)
	if err != nil {
		return err
	}
	type item struct{ uuid, payload string }
	items := []item{}
	for rows.Next() {
		var it item
		if err := rows.Scan(&it.uuid, &it.payload); err != nil {
			rows.Close()
			return err
		}
		items = append(items, it)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, it := range items {
		var p map[string]any
		if err := json.Unmarshal([]byte(it.payload), &p); err != nil {
			continue
		}
		if ch, _ := p["channel"].(string); ch != oldName {
			continue
		}
		p["channel"] = newName
		raw, _ := json.Marshal(p)
		if _, err := q.Exec(`UPDATE sync_records SET payload_json = ? WHERE entity_type = 'transaction' AND entity_uuid = ?`, string(raw), it.uuid); err != nil {
			return err
		}
	}
	return nil
}

// seedSyncBaseline 初始化/升级时把既有数据种子化为双方可对齐的基线记录。
func (s *Service) seedSyncBaseline() {
	tx, err := s.DB.Begin()
	if err != nil {
		return
	}
	defer tx.Rollback()
	changed := false
	// 1) 老旧资产建立余额锚点：当前余额视为此刻快照，过去明细不再改变余额。
	rows, err := tx.Query(`SELECT id, COALESCE(balance, 0), COALESCE(balance_pending, 0), balance_set_at FROM assets ORDER BY id`)
	if err == nil {
		type ar struct {
			id      int64
			balance float64
			pending int
			setAt   sql.NullString
		}
		list := []ar{}
		for rows.Next() {
			var a ar
			if rows.Scan(&a.id, &a.balance, &a.pending, &a.setAt) == nil {
				list = append(list, a)
			}
		}
		rows.Close()
		nowAnchor := normalizeBalanceAnchor(models.NowDB())
		for _, a := range list {
			if a.pending != 0 || normalizeBalanceAnchor(a.setAt.String) != "" {
				continue
			}
			_, _ = tx.Exec(`UPDATE assets SET sync_opening_balance = ?, sync_manual_delta = 0, balance_set_at = ? WHERE id = ?`,
				round2(a.balance), nowAnchor, a.id)
			changed = true
		}
	}
	// 2) 资产基线记录
	arows, err := tx.Query(`SELECT sync_uuid FROM assets WHERE sync_uuid IS NOT NULL AND TRIM(sync_uuid) != ''`)
	if err == nil {
		uuids := []string{}
		for arows.Next() {
			var u string
			if arows.Scan(&u) == nil {
				uuids = append(uuids, u)
			}
		}
		arows.Close()
		for _, u := range uuids {
			var n int
			_ = tx.QueryRow(`SELECT COUNT(1) FROM sync_records WHERE entity_type = 'asset' AND entity_uuid = ?`, u).Scan(&n)
			if n > 0 {
				continue
			}
			p, perr := buildAssetPayload(tx, u)
			if perr != nil || p == nil {
				continue
			}
			raw, _ := json.Marshal(p)
			if _, err := tx.Exec(`INSERT OR REPLACE INTO sync_records (entity_type, entity_uuid, action, op_uuid, payload_json, pending, updated_at)
				VALUES ('asset', ?, 'upsert', ?, ?, 0, ?)`, u, "base:asset:"+u, string(raw), models.NowDB()); err == nil {
				changed = true
			}
		}
	}
	// 3) 明细基线记录（跳过转账手续费派生明细）
	trows, err := tx.Query(`SELECT sync_uuid FROM transactions WHERE sync_uuid IS NOT NULL AND TRIM(sync_uuid) != '' AND COALESCE(sync_derived, 0) = 0`)
	if err == nil {
		uuids := []string{}
		for trows.Next() {
			var u string
			if trows.Scan(&u) == nil {
				uuids = append(uuids, u)
			}
		}
		trows.Close()
		for _, u := range uuids {
			var n int
			_ = tx.QueryRow(`SELECT COUNT(1) FROM sync_records WHERE entity_type = 'transaction' AND entity_uuid = ?`, u).Scan(&n)
			if n > 0 {
				continue
			}
			p, perr := buildTransactionPayload(tx, u)
			if perr != nil || p == nil {
				continue
			}
			raw, _ := json.Marshal(p)
			if _, err := tx.Exec(`INSERT OR REPLACE INTO sync_records (entity_type, entity_uuid, action, op_uuid, payload_json, pending, updated_at)
				VALUES ('transaction', ?, 'upsert', ?, ?, 0, ?)`, u, "base:transaction:"+u, string(raw), models.NowDB()); err == nil {
				changed = true
			}
		}
	}
	if changed {
		bumpRecordsRevision(tx)
	}
	if tx.Commit() != nil {
		return
	}
}

// ---------- PC 端本地变更后应用远端记录 ----------

func deleteAttachmentRowsForTx(q querier, txID int64) ([]string, error) {
	rows, err := q.Query(`SELECT stored_name FROM transaction_attachments WHERE transaction_id = ?`, txID)
	if err != nil {
		return nil, err
	}
	stored := []string{}
	for rows.Next() {
		var s string
		if rows.Scan(&s) == nil && s != "" {
			stored = append(stored, s)
		}
	}
	rows.Close()
	if _, err := q.Exec(`DELETE FROM transaction_attachments WHERE transaction_id = ?`, txID); err != nil {
		return nil, err
	}
	return stored, nil
}

func reconcileTransactionAttachmentsPC(q querier, txID int64, metas []SyncAttachmentMeta) ([]string, error) {
	type existingRow struct {
		id         int64
		storedName string
	}
	existing := map[string]existingRow{}
	rows, err := q.Query(`SELECT id, COALESCE(sync_uuid, ''), COALESCE(stored_name, '') FROM transaction_attachments WHERE transaction_id = ?`, txID)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id int64
		var su, sn string
		if rows.Scan(&id, &su, &sn) == nil && strings.TrimSpace(su) != "" {
			existing[su] = existingRow{id: id, storedName: sn}
		}
	}
	rows.Close()
	desired := map[string]bool{}
	removed := []string{}
	for _, m := range metas {
		u := strings.TrimSpace(m.AttachmentUUID)
		if u == "" {
			continue
		}
		desired[u] = true
		created := normalizeSyncTime(m.CreatedAt)
		if ex, ok := existing[u]; ok {
			_, _ = q.Exec(`UPDATE transaction_attachments SET file_name = ?, mime_type = ?, size = ?, created_at = ? WHERE id = ?`,
				m.FileName, m.MimeType, m.Size, created, ex.id)
			continue
		}
		_, err := q.Exec(`INSERT INTO transaction_attachments (transaction_id, file_name, stored_name, mime_type, size, created_at, sync_uuid)
			VALUES (?, ?, ?, ?, ?, ?, ?)`, txID, m.FileName, "pending_"+u, m.MimeType, m.Size, created, u)
		if err != nil {
			return removed, err
		}
	}
	for u, ex := range existing {
		if desired[u] {
			continue
		}
		if _, err := q.Exec(`DELETE FROM transaction_attachments WHERE id = ?`, ex.id); err != nil {
			return removed, err
		}
		if ex.storedName != "" && !strings.HasPrefix(ex.storedName, "pending_") {
			removed = append(removed, ex.storedName)
		}
	}
	return removed, nil
}

func applyRemoteTransactionPC(q querier, rec syncRecordRow) ([]string, error) {
	if rec.Action == "delete" {
		var id int64
		err := q.QueryRow(`SELECT id FROM transactions WHERE sync_uuid = ?`, rec.EntityUUID).Scan(&id)
		if err == sql.ErrNoRows {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		stored, err := deleteAttachmentRowsForTx(q, id)
		if err != nil {
			return nil, err
		}
		if _, err := q.Exec(`DELETE FROM transactions WHERE id = ?`, id); err != nil {
			return nil, err
		}
		return stored, nil
	}
	var p SyncTransactionPayload
	if err := json.Unmarshal([]byte(rec.Payload), &p); err != nil {
		return nil, fmt.Errorf("明细载荷解析失败：%w", err)
	}
	if p.SyncUUID == "" {
		p.SyncUUID = rec.EntityUUID
	}
	if (p.Kind != "income" && p.Kind != "expense") || strings.TrimSpace(p.Channel) == "" || p.Amount <= 0 {
		return nil, fmt.Errorf("明细记录内容不完整")
	}
	p.CreatedAt = normalizeSyncTime(p.CreatedAt)
	txTime := resolveTransactionTime(p.Time, p.Date, "", "", p.CreatedAt)
	amount := round2(p.Amount)
	var existingID int64
	err := q.QueryRow(`SELECT id FROM transactions WHERE sync_uuid = ?`, rec.EntityUUID).Scan(&existingID)
	if err == sql.ErrNoRows {
		if err := requireAssetChannel(q, p.Channel); err != nil {
			return nil, err
		}
		if p.ExternalOrderNo != "" {
			var dup int64
			if derr := q.QueryRow(`SELECT id FROM transactions WHERE external_order_no = ? LIMIT 1`, p.ExternalOrderNo).Scan(&dup); derr == nil {
				return nil, fmt.Errorf("交易订单号已存在：%s", p.ExternalOrderNo)
			}
		}
		res, err := q.Exec(`INSERT INTO transactions (kind, category, channel, amount, note, date, time, created_at, sync_uuid, sync_derived, external_order_no)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 0, ?)`, p.Kind, p.Category, p.Channel, amount, p.Note, p.Date, txTime, p.CreatedAt, rec.EntityUUID, nullIfEmpty(p.ExternalOrderNo))
		if err != nil {
			return nil, err
		}
		id, _ := res.LastInsertId()
		return reconcileTransactionAttachmentsPC(q, id, p.Attachments)
	}
	if err != nil {
		return nil, err
	}
	if err := requireAssetChannel(q, p.Channel); err != nil {
		return nil, err
	}
	if p.ExternalOrderNo != "" {
		var dup int64
		if derr := q.QueryRow(`SELECT id FROM transactions WHERE external_order_no = ? AND id != ? LIMIT 1`, p.ExternalOrderNo, existingID).Scan(&dup); derr == nil {
			return nil, fmt.Errorf("交易订单号已存在：%s", p.ExternalOrderNo)
		}
	}
	if _, err := q.Exec(`UPDATE transactions SET kind = ?, category = ?, channel = ?, amount = ?, note = ?, date = ?, time = ?, external_order_no = COALESCE(NULLIF(?, ''), external_order_no) WHERE id = ?`,
		p.Kind, p.Category, p.Channel, amount, p.Note, p.Date, txTime, p.ExternalOrderNo, existingID); err != nil {
		return nil, err
	}
	return reconcileTransactionAttachmentsPC(q, existingID, p.Attachments)
}

// 远端资产载荷中的 opening_balance 与 manual_delta 统一折为期初基准，不再生成初始余额/手动调整余额流水。
func applyRemoteAssetPC(q querier, rec syncRecordRow) ([]string, error) {
	if rec.Action == "delete" {
		var id int64
		var name string
		err := q.QueryRow(`SELECT id, name FROM assets WHERE sync_uuid = ?`, rec.EntityUUID).Scan(&id, &name)
		if err == sql.ErrNoRows {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		var used int64
		if err := q.QueryRow(`SELECT COUNT(1) FROM transactions WHERE channel = ?`, name).Scan(&used); err == nil && used > 0 {
			// 与 PC 删除规则保持一致：有明细引用时保留资产，不破坏余额一致性。
			return nil, nil
		}
		if _, err := q.Exec(`DELETE FROM assets WHERE id = ?`, id); err != nil {
			return nil, err
		}
		return nil, nil
	}
	var p SyncAssetPayload
	if err := json.Unmarshal([]byte(rec.Payload), &p); err != nil {
		return nil, fmt.Errorf("资产载荷解析失败：%w", err)
	}
	name := strings.TrimSpace(p.Name)
	if name == "" {
		return nil, fmt.Errorf("资产名称为空")
	}
	if p.Kind == "" {
		p.Kind = inferAssetKind(name)
	}
	opening := round2(p.Balance)
	if p.OpeningBalance != nil {
		opening = round2(*p.OpeningBalance)
	}
	base := round2(opening + round2(p.ManualDelta))
	anchor := normalizeBalanceAnchor(p.BalanceSetAt)
	if !p.BalancePending && anchor == "" {
		// 旧端未携带锚点：以本次同步时刻作为锚点，余额保持载荷值。
		anchor = normalizeBalanceAnchor(models.NowDB())
	}
	created := normalizeSyncTime(p.CreatedAt)
	var id int64
	var oldName string
	err := q.QueryRow(`SELECT id, name FROM assets WHERE sync_uuid = ?`, rec.EntityUUID).Scan(&id, &oldName)
	if err == sql.ErrNoRows {
		var dup int64
		if derr := q.QueryRow(`SELECT id FROM assets WHERE name = ?`, name).Scan(&dup); derr == nil {
			// 同名不同 uuid：保留本机原资产，由冲突/人工处理。
			return nil, fmt.Errorf("资产账户名称已存在：%s", name)
		}
		pendingInt := 0
		bal := base
		var anchorArg any = anchor
		if p.BalancePending {
			pendingInt = 1
			bal = 0
			base = 0
			anchorArg = nil
		}
		res, err := q.Exec(`INSERT INTO assets (name, kind, balance, note, created_at, sync_uuid, sync_opening_balance, sync_manual_delta, balance_pending, balance_set_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, 0, ?, ?)`, name, p.Kind, bal, p.Note, created, rec.EntityUUID, base, pendingInt, anchorArg)
		if err != nil {
			return nil, err
		}
		if p.BalancePending {
			return nil, nil
		}
		newID, _ := res.LastInsertId()
		if err := rebuildAssetLedger(q, newID); err != nil {
			return nil, err
		}
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if oldName != name {
		var dup int64
		if derr := q.QueryRow(`SELECT id FROM assets WHERE name = ? AND id != ?`, name, id).Scan(&dup); derr == nil {
			return nil, fmt.Errorf("资产账户名称已存在：%s", name)
		}
	}
	pendingInt := 0
	bal := base
	var anchorArg any = anchor
	if p.BalancePending {
		pendingInt = 1
		bal = 0
		base = 0
		anchorArg = nil
	}
	if _, err := q.Exec(`UPDATE assets SET name = ?, kind = ?, balance = ?, note = ?, sync_opening_balance = ?, sync_manual_delta = 0, balance_pending = ?, balance_set_at = ? WHERE id = ?`,
		name, p.Kind, bal, p.Note, base, pendingInt, anchorArg, id); err != nil {
		return nil, err
	}
	if !p.BalancePending {
		if err := rebuildAssetLedger(q, id); err != nil {
			return nil, err
		}
	}
	if oldName != name {
		if _, err := q.Exec(`UPDATE transactions SET channel = ? WHERE channel = ?`, name, oldName); err != nil {
			return nil, err
		}
		_ = renameTransactionPayloadChannels(q, oldName, name)
	}
	return nil, nil
}

func applyRemoteTransferPC(q querier, rec syncRecordRow) error {
	if rec.Action == "delete" {
		return nil
	}
	var p SyncTransferPayload
	if err := json.Unmarshal([]byte(rec.Payload), &p); err != nil {
		return fmt.Errorf("转账载荷解析失败：%w", err)
	}
	kind := p.Kind
	if kind != "repayment" {
		kind = "transfer"
	}
	source, target := strings.TrimSpace(p.SourceAsset), strings.TrimSpace(p.TargetAsset)
	if source == "" || target == "" || source == target || p.Amount <= 0 {
		return fmt.Errorf("转账记录内容不完整")
	}
	amount := round2(p.Amount)
	fee := round2(p.Fee)
	var refType, reasonOut, reasonIn, feeNotePrefix string
	if kind == "transfer" {
		refType = "transfer"
		reasonOut = fmt.Sprintf("资产转账转出：从%s转给%s", source, target)
		reasonIn = fmt.Sprintf("资产转账转入：收到%s转账", source)
		feeNotePrefix = "资产转账手续费"
	} else {
		refType = "repayment"
		reasonOut = fmt.Sprintf("还款支出：用%s为%s还款", source, target)
		reasonIn = fmt.Sprintf("还款到账：%s为%s还款", source, target)
		feeNotePrefix = "还款手续费"
	}
	if fee > 0 && strings.TrimSpace(p.FeeTxUUID) != "" {
		var feeID int64
		err := q.QueryRow(`SELECT id FROM transactions WHERE sync_uuid = ?`, p.FeeTxUUID).Scan(&feeID)
		if err == sql.ErrNoRows {
			category := p.FeeCategory
			if category == "" {
				category = "其他"
			}
			note := feeNotePrefix
			if p.Note != "" {
				note += "；" + p.Note
			}
			date := p.Date
			if date == "" {
				date = todayISO()
			}
			created := normalizeSyncTime(p.CreatedAt)
			feeTime := resolveTransactionTime("", date, "", "", created)
			if _, err := q.Exec(`INSERT INTO transactions (kind, category, channel, amount, note, date, time, created_at, sync_uuid, sync_derived)
				VALUES ('expense', ?, ?, ?, ?, ?, ?, ?, ?, 1)`, category, source, fee, note, date, feeTime, created, p.FeeTxUUID); err != nil {
				return err
			}
		} else if err != nil {
			return err
		}
	}
	if err := adjustAssetAmount(q, source, -amount, reasonOut, refType); err != nil {
		return err
	}
	return adjustAssetAmount(q, target, amount, reasonIn, refType)
}

func applyRemoteRecordPC(q querier, rec syncRecordRow) ([]string, error) {
	switch rec.EntityType {
	case "transaction":
		return applyRemoteTransactionPC(q, rec)
	case "asset":
		return applyRemoteAssetPC(q, rec)
	case "asset_transfer":
		return nil, applyRemoteTransferPC(q, rec)
	default:
		return nil, fmt.Errorf("未知同步实体类型：%s", rec.EntityType)
	}
}

func syncRecordPriority(r syncRecordRow) int {
	switch r.EntityType {
	case "asset":
		if r.Action == "delete" {
			return 5
		}
		return 1
	case "asset_transfer":
		return 2
	case "transaction":
		if r.Action == "delete" {
			return 4
		}
		return 3
	default:
		return 6
	}
}

func summarizeSyncRecord(entityType, action, payload string) string {
	if action == "delete" {
		return "删除记录"
	}
	switch entityType {
	case "asset":
		var p SyncAssetPayload
		if json.Unmarshal([]byte(payload), &p) == nil {
			return fmt.Sprintf("资产「%s」 余额 ¥%.2f（累计手动调整 %+.2f）", p.Name, p.Balance, p.ManualDelta)
		}
	case "transaction":
		var p SyncTransactionPayload
		if json.Unmarshal([]byte(payload), &p) == nil {
			kind := "支出"
			if p.Kind == "income" {
				kind = "收入"
			}
			return fmt.Sprintf("%s · %s · %s ¥%.2f · %s %s · %s", kind, p.Category, p.Channel, p.Amount, p.Date, p.Time, p.Note)
		}
	case "asset_transfer":
		var p SyncTransferPayload
		if json.Unmarshal([]byte(payload), &p) == nil {
			label := "转账"
			if p.Kind == "repayment" {
				label = "还款"
			}
			return fmt.Sprintf("%s · %s → %s ¥%.2f · %s", label, p.SourceAsset, p.TargetAsset, p.Amount, p.Date)
		}
	}
	return payload
}

func upsertConflict(q querier, pcRec, andRec syncRecordRow, forcedResolution string) error {
	var existingResolution string
	_ = q.QueryRow(`SELECT resolution FROM sync_conflicts WHERE entity_type = ? AND entity_uuid = ?`, pcRec.EntityType, pcRec.EntityUUID).Scan(&existingResolution)
	res := forcedResolution
	if res == "" && (existingResolution == "pc" || existingResolution == "android") {
		res = existingResolution
	}
	_, err := q.Exec(`INSERT OR REPLACE INTO sync_conflicts
		(entity_type, entity_uuid, pc_action, pc_op_uuid, pc_payload, android_action, android_op_uuid, android_payload, resolution, detected_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		pcRec.EntityType, pcRec.EntityUUID, pcRec.Action, pcRec.OpUUID, pcRec.Payload,
		andRec.Action, andRec.OpUUID, andRec.Payload, res, models.NowDB())
	return err
}

func loadSyncRecords(q querier) (map[string]syncRecordRow, error) {
	rows, err := q.Query(`SELECT entity_type, entity_uuid, action, op_uuid, payload_json, pending, COALESCE(updated_at, '') FROM sync_records`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]syncRecordRow{}
	for rows.Next() {
		var r syncRecordRow
		var pending int
		if err := rows.Scan(&r.EntityType, &r.EntityUUID, &r.Action, &r.OpUUID, &r.Payload, &pending, &r.UpdatedAt); err != nil {
			return nil, err
		}
		r.Pending = pending != 0
		out[syncRecordKey(r.EntityType, r.EntityUUID)] = r
	}
	return out, rows.Err()
}

func loadConflictsMap(q querier) (map[string]syncConflictRow, error) {
	rows, err := q.Query(`SELECT entity_type, entity_uuid, pc_action, pc_op_uuid, pc_payload, android_action, android_op_uuid, android_payload, resolution, COALESCE(detected_at, '') FROM sync_conflicts`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]syncConflictRow{}
	for rows.Next() {
		var c syncConflictRow
		if err := rows.Scan(&c.EntityType, &c.EntityUUID, &c.PCAction, &c.PCOpUUID, &c.PCPayload,
			&c.AndroidAction, &c.AndroidOpUUID, &c.AndroidPayload, &c.Resolution, &c.DetectedAt); err != nil {
			return nil, err
		}
		out[syncRecordKey(c.EntityType, c.EntityUUID)] = c
	}
	return out, rows.Err()
}

func conflictOut(c syncConflictRow) SyncConflictOut {
	return SyncConflictOut{
		EntityType: c.EntityType, EntityUUID: c.EntityUUID,
		PCAction: c.PCAction, PCOpUUID: c.PCOpUUID, PCPayload: json.RawMessage(c.PCPayload),
		AndroidAction: c.AndroidAction, AndroidOpUUID: c.AndroidOpUUID, AndroidPayload: json.RawMessage(c.AndroidPayload),
		PCSummary:      summarizeSyncRecord(c.EntityType, c.PCAction, c.PCPayload),
		AndroidSummary: summarizeSyncRecord(c.EntityType, c.AndroidAction, c.AndroidPayload),
		Resolution:     c.Resolution, DetectedAt: c.DetectedAt,
	}
}

func conflictList(q querier) ([]SyncConflictOut, error) {
	cm, err := loadConflictsMap(q)
	if err != nil {
		return nil, err
	}
	list := make([]SyncConflictOut, 0, len(cm))
	for _, c := range cm {
		list = append(list, conflictOut(c))
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].DetectedAt != list[j].DetectedAt {
			return list[i].DetectedAt < list[j].DetectedAt
		}
		return syncRecordKey(list[i].EntityType, list[i].EntityUUID) < syncRecordKey(list[j].EntityType, list[j].EntityUUID)
	})
	return list, nil
}

func sameSyncContent(a, b syncRecordRow) bool {
	if a.Action != b.Action {
		return false
	}
	var x, y any
	if json.Unmarshal([]byte(a.Payload), &x) != nil || json.Unmarshal([]byte(b.Payload), &y) != nil {
		return strings.TrimSpace(a.Payload) == strings.TrimSpace(b.Payload)
	}
	ax, _ := json.Marshal(x)
	by, _ := json.Marshal(y)
	return string(ax) == string(by)
}

// handleRecordsSync 双端同步记录表比对：无冲突自动双向合并，同一记录两端同时修改则挂起为冲突。
func (m *SyncManager) handleRecordsSync(w http.ResponseWriter, r *http.Request) {
	dev, err := m.authenticate(r)
	if err != nil {
		WriteError(w, err)
		return
	}
	var in SyncRecordsIn
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		WriteError(w, httpErr(422, "请求参数格式错误"))
		return
	}
	if in.DeviceID == "" {
		in.DeviceID = dev.DeviceID
	}
	tx, err := m.svc.DB.Begin()
	if err != nil {
		WriteError(w, err)
		return
	}
	defer tx.Rollback()

	cleanupStored := []string{}
	changed := false
	ackAndroid := []SyncAckItem{}
	toAndroid := []SyncRecordOut{}

	pcMap, err := loadSyncRecords(tx)
	if err != nil {
		WriteError(w, err)
		return
	}
	andMap := map[string]syncRecordRow{}
	for _, rec := range in.Records {
		if strings.TrimSpace(rec.EntityType) == "" || strings.TrimSpace(rec.EntityUUID) == "" || strings.TrimSpace(rec.OpUUID) == "" {
			continue
		}
		action := rec.Action
		if action != "delete" {
			action = "upsert"
		}
		raw := "{}"
		if len(rec.Payload) > 0 {
			raw = string(rec.Payload)
		}
		andMap[syncRecordKey(rec.EntityType, rec.EntityUUID)] = syncRecordRow{
			EntityType: rec.EntityType, EntityUUID: rec.EntityUUID, Action: action,
			OpUUID: rec.OpUUID, Payload: raw, Pending: rec.Pending,
		}
	}
	// Android 手工选择的冲突处理先落地：选 Android 版则 PC 立即应用；选 PC 版则记录强制覆盖。
	for _, res := range in.Resolutions {
		key := syncRecordKey(res.EntityType, res.EntityUUID)
		pcRec, hasPC := pcMap[key]
		andRec, hasAnd := andMap[key]
		if res.Choice == "android" && hasAnd {
			if hasPC {
				cleaned, aerr := applyRemoteRecordPC(tx, andRec)
				if aerr != nil {
					WriteError(w, httpErr(422, aerr.Error()))
					return
				}
				cleanupStored = append(cleanupStored, cleaned...)
			}
			_ = saveSyncRecord(tx, andRec.EntityType, andRec.EntityUUID, andRec.Action, andRec.OpUUID, andRec.Payload, false)
			txRec := andRec
			txRec.Pending = false
			pcMap[key] = txRec
			if _, cerr := tx.Exec(`DELETE FROM sync_conflicts WHERE entity_type = ? AND entity_uuid = ?`, res.EntityType, res.EntityUUID); cerr != nil {
				WriteError(w, cerr)
				return
			}
			ackAndroid = append(ackAndroid, SyncAckItem{EntityType: andRec.EntityType, EntityUUID: andRec.EntityUUID, OpUUID: andRec.OpUUID})
			changed = true
			bumpRecordsRevision(tx)
		} else if res.Choice == "pc" && hasPC && hasAnd {
			_ = upsertConflict(tx, pcRec, andRec, "pc")
			_, _ = tx.Exec(`UPDATE sync_records SET pending = 1 WHERE entity_type = ? AND entity_uuid = ?`, pcRec.EntityType, pcRec.EntityUUID)
			pcRec.Pending = true
			pcMap[key] = pcRec
			changed = true
			bumpRecordsRevision(tx)
		}
	}

	// 提取需要下发给 Android 的 PC 记录；冲突未解决时不能发送。
	unsentConflicts := map[string]bool{}
	pcKeys := make([]string, 0)
	seen := map[string]bool{}
	for k := range pcMap {
		seen[k] = true
		pcKeys = append(pcKeys, k)
	}
	for k := range andMap {
		if !seen[k] {
			pcKeys = append(pcKeys, k)
		}
	}
	sort.Slice(pcKeys, func(i, j int) bool {
		a := pcMap[pcKeys[i]]
		b := pcMap[pcKeys[j]]
		if strings.TrimSpace(a.EntityType) == "" {
			a = andMap[pcKeys[i]]
		}
		if strings.TrimSpace(b.EntityType) == "" {
			b = andMap[pcKeys[j]]
		}
		pa, pb := syncRecordPriority(a), syncRecordPriority(b)
		if pa != pb {
			return pa < pb
		}
		return pcKeys[i] < pcKeys[j]
	})
	// 先处理 Android 独有/Android 更新需要 PC 应用的数据，再决定 PC 下发，避免同批次资产顺序问题。
	// 将 Android map 的顺序按同样优先级排序。
	andKeys := make([]string, 0, len(andMap))
	for k := range andMap {
		andKeys = append(andKeys, k)
	}
	sort.Slice(andKeys, func(i, j int) bool {
		pa, pb := syncRecordPriority(andMap[andKeys[i]]), syncRecordPriority(andMap[andKeys[j]])
		if pa != pb {
			return pa < pb
		}
		return andKeys[i] < andKeys[j]
	})
	toAndroid = toAndroid[:0]
	// 按 key 处理 Android 侧记录（排序保证资产先于明细）。
	processed := map[string]bool{}
	for _, key := range andKeys {
		andRec := andMap[key]
		pcRec, hasPC := pcMap[key]
		processed[key] = true
		if !hasPC {
			cleaned, aerr := applyRemoteRecordPC(tx, andRec)
			if aerr != nil {
				// 应用失败：保留 Android 端待同步状态，下次重试。
				continue
			}
			cleanupStored = append(cleanupStored, cleaned...)
			if err := saveSyncRecord(tx, andRec.EntityType, andRec.EntityUUID, andRec.Action, andRec.OpUUID, andRec.Payload, false); err != nil {
				WriteError(w, err)
				return
			}
			ackAndroid = append(ackAndroid, SyncAckItem{EntityType: andRec.EntityType, EntityUUID: andRec.EntityUUID, OpUUID: andRec.OpUUID})
			changed = true
			continue
		}
		if pcRec.OpUUID == andRec.OpUUID {
			if hasPC && pcRec.Pending && !andRec.Pending {
				_, _ = tx.Exec(`UPDATE sync_records SET pending = 0 WHERE entity_type = ? AND entity_uuid = ?`, pcRec.EntityType, pcRec.EntityUUID)
				pcRec.Pending = false
				pcMap[key] = pcRec
				changed = true
				bumpRecordsRevision(tx)
			} else if andRec.Pending && !pcRec.Pending {
				ackAndroid = append(ackAndroid, SyncAckItem{EntityType: andRec.EntityType, EntityUUID: andRec.EntityUUID, OpUUID: andRec.OpUUID})
			} else if andRec.Pending && pcRec.Pending {
				_, _ = tx.Exec(`UPDATE sync_records SET pending = 0 WHERE entity_type = ? AND entity_uuid = ?`, pcRec.EntityType, pcRec.EntityUUID)
				pcRec.Pending = false
				pcMap[key] = pcRec
				ackAndroid = append(ackAndroid, SyncAckItem{EntityType: andRec.EntityType, EntityUUID: andRec.EntityUUID, OpUUID: andRec.OpUUID})
				changed = true
				bumpRecordsRevision(tx)
			}
			// 同一操作号：如存在已解决冲突，说明两端已一致，清理冲突记录。
			if _, has := loadConflictExists(tx, pcRec.EntityType, pcRec.EntityUUID); has {
				_, _ = tx.Exec(`DELETE FROM sync_conflicts WHERE entity_type = ? AND entity_uuid = ?`, pcRec.EntityType, pcRec.EntityUUID)
				bumpRecordsRevision(tx)
			}
			continue
		}
		// op 不同：先看是否存在已处理/未处理冲突。
		if c, has := loadConflictRow(tx, pcRec.EntityType, pcRec.EntityUUID); has {
			if c.Resolution == "pc" {
				toAndroid = append(toAndroid, pcRec.out(true, "pc"))
				continue
			}
			if c.Resolution == "android" {
				cleaned, aerr := applyRemoteRecordPC(tx, andRec)
				if aerr != nil {
					continue
				}
				cleanupStored = append(cleanupStored, cleaned...)
				_ = saveSyncRecord(tx, andRec.EntityType, andRec.EntityUUID, andRec.Action, andRec.OpUUID, andRec.Payload, false)
				txRec := andRec
				txRec.Pending = false
				pcMap[key] = txRec
				_, _ = tx.Exec(`DELETE FROM sync_conflicts WHERE entity_type = ? AND entity_uuid = ?`, pcRec.EntityType, pcRec.EntityUUID)
				ackAndroid = append(ackAndroid, SyncAckItem{EntityType: andRec.EntityType, EntityUUID: andRec.EntityUUID, OpUUID: andRec.OpUUID})
				changed = true
				bumpRecordsRevision(tx)
				continue
			}
			// 两端都已非待同步：属于历史基线/派生字段分叉而非并发编辑，不再挂冲突；内容相同直接对齐操作号，内容不同以 PC 为准下发覆盖。
			if !pcRec.Pending && !andRec.Pending {
				_, _ = tx.Exec(`DELETE FROM sync_conflicts WHERE entity_type = ? AND entity_uuid = ?`, pcRec.EntityType, pcRec.EntityUUID)
				if sameSyncContent(pcRec, andRec) {
					if pcRec.OpUUID != andRec.OpUUID {
						_, _ = tx.Exec(`UPDATE sync_records SET op_uuid = ? WHERE entity_type = ? AND entity_uuid = ?`, andRec.OpUUID, pcRec.EntityType, pcRec.EntityUUID)
						pcRec.OpUUID = andRec.OpUUID
						pcMap[key] = pcRec
					}
				} else {
					toAndroid = append(toAndroid, pcRec.out(true, "pc"))
				}
				changed = true
				bumpRecordsRevision(tx)
				continue
			}
			// 未解决冲突：刷新双方版本摘要后挂起。
			_ = upsertConflict(tx, pcRec, andRec, "")
			unsentConflicts[key] = true
			continue
		}
		if pcRec.Pending && andRec.Pending {
			_ = upsertConflict(tx, pcRec, andRec, "")
			unsentConflicts[key] = true
			changed = true
			bumpRecordsRevision(tx)
			continue
		}
		if !pcRec.Pending && andRec.Pending {
			cleaned, aerr := applyRemoteRecordPC(tx, andRec)
			if aerr != nil {
				continue
			}
			cleanupStored = append(cleanupStored, cleaned...)
			if err := saveSyncRecord(tx, andRec.EntityType, andRec.EntityUUID, andRec.Action, andRec.OpUUID, andRec.Payload, false); err != nil {
				WriteError(w, err)
				return
			}
			ackAndroid = append(ackAndroid, SyncAckItem{EntityType: andRec.EntityType, EntityUUID: andRec.EntityUUID, OpUUID: andRec.OpUUID})
			txRec := andRec
			txRec.Pending = false
			pcMap[key] = txRec
			changed = true
			continue
		}
		if pcRec.Pending && !andRec.Pending {
			toAndroid = append(toAndroid, pcRec.out(false, ""))
			continue
		}
		// 两端都非 pending 但内容不同：不是并发修改，视为基线漂移，以 PC 端为准下发对齐。
		if !sameSyncContent(pcRec, andRec) {
			toAndroid = append(toAndroid, pcRec.out(true, "pc"))
			changed = true
			bumpRecordsRevision(tx)
		} else {
			// 内容一致仅操作号不同：统一到 Android 的操作号，避免无意义冲突。
			_, _ = tx.Exec(`UPDATE sync_records SET op_uuid = ? WHERE entity_type = ? AND entity_uuid = ?`, andRec.OpUUID, pcRec.EntityType, pcRec.EntityUUID)
			pcRec.OpUUID = andRec.OpUUID
			pcMap[key] = pcRec
			changed = true
			bumpRecordsRevision(tx)
		}
	}
	// 处理 PC 独有或仅 PC 端存在的记录。
	for _, key := range pcKeys {
		if processed[key] {
			continue
		}
		pcRec := pcMap[key]
		if strings.TrimSpace(pcRec.EntityType) == "" {
			continue
		}
		if _, hasAnd := andMap[key]; hasAnd {
			continue
		}
		// Android 没有该实体的任何记录：需要下发（包括 PC 基线记录与删除墓碑，支持新设备/空账本）。
		if unsentConflicts[key] {
			continue
		}
		force, res := false, ""
		if c, has := loadConflictRow(tx, pcRec.EntityType, pcRec.EntityUUID); has && c.Resolution == "pc" {
			force, res = true, "pc"
		}
		toAndroid = append(toAndroid, pcRec.out(force, res))
	}
	// 防御：Android 记录未出现在 andKeys 的罕见情况无需处理。

	// 计算需要 Android 上传文件的附件（PC 端只有元数据/尚未落盘），以及 PC 全量附件清单供 Android 回拉。
	uploadAttachments := []SyncAttachmentMeta{}
	allAttachments := []SyncAttachmentMeta{}
	aarows, aerr := tx.Query(`SELECT COALESCE(a.sync_uuid, ''), COALESCE(t.sync_uuid, ''), a.file_name, COALESCE(a.mime_type, ''), COALESCE(a.size, 0), COALESCE(a.created_at, ''), a.stored_name
		FROM transaction_attachments a JOIN transactions t ON t.id = a.transaction_id ORDER BY a.id`)
	if aerr == nil {
		for aarows.Next() {
			var meta SyncAttachmentMeta
			var txUUID, storedName string
			if aarows.Scan(&meta.AttachmentUUID, &txUUID, &meta.FileName, &meta.MimeType, &meta.Size, &meta.CreatedAt, &storedName) == nil {
				if meta.AttachmentUUID == "" || txUUID == "" {
					continue
				}
				meta.TransactionUUID = txUUID
				allAttachments = append(allAttachments, meta)
				path := filepathJoinAttachments(m.svc.Paths.AttachmentsDir(), storedName)
				if strings.HasPrefix(storedName, "pending_") || !fileExists(path) {
					uploadAttachments = append(uploadAttachments, meta)
				}
			}
		}
		aarows.Close()
	}

	// 明细变动落地后统一按记账时间重建各资产流水与余额，补记/改时间会重算后续流水。
	if err := rebuildAssetLedgers(tx); err != nil {
		WriteError(w, err)
		return
	}
	auth, aerr := authoritativeSnapshot(tx)
	if aerr != nil {
		WriteError(w, aerr)
		return
	}
	conflicts, cerr := conflictList(tx)
	if cerr != nil {
		WriteError(w, cerr)
		return
	}
	if err := tx.Commit(); err != nil {
		WriteError(w, err)
		return
	}
	if len(cleanupStored) > 0 {
		m.svc.removeAttachmentFiles(cleanupStored)
	}
	m.svc.CleanupPendingPlaceholderAttachments()
	// 提交后重新读取版本号（事务内 bump 已提交）。
	out := SyncRecordsOut{
		OK: true, ToAndroid: toAndroid, AckAndroid: ackAndroid, Conflicts: conflicts,
		UploadAttachments: uploadAttachments, Attachments: allAttachments, Authoritative: auth,
		RecordsRevision: currentRecordsRevision(m.svc.DB), Changed: changed || len(toAndroid) > 0,
	}
	WriteJSON(w, 200, out)
}

func loadConflictExists(q querier, entityType, entityUUID string) (*syncConflictRow, bool) {
	c, ok := loadConflictRow(q, entityType, entityUUID)
	if !ok {
		return nil, false
	}
	return &c, true
}

func loadConflictRow(q querier, entityType, entityUUID string) (syncConflictRow, bool) {
	var c syncConflictRow
	err := q.QueryRow(`SELECT entity_type, entity_uuid, pc_action, pc_op_uuid, pc_payload, android_action, android_op_uuid, android_payload, resolution, COALESCE(detected_at, '')
		FROM sync_conflicts WHERE entity_type = ? AND entity_uuid = ?`, entityType, entityUUID).
		Scan(&c.EntityType, &c.EntityUUID, &c.PCAction, &c.PCOpUUID, &c.PCPayload,
			&c.AndroidAction, &c.AndroidOpUUID, &c.AndroidPayload, &c.Resolution, &c.DetectedAt)
	if err != nil {
		return c, false
	}
	return c, true
}

func authoritativeSnapshot(q querier) (map[string]any, error) {
	assets := []map[string]any{}
	rows, err := q.Query(`SELECT sync_uuid, name, kind, balance, COALESCE(note, ''), COALESCE(created_at, ''), COALESCE(sync_opening_balance, balance), COALESCE(sync_manual_delta, 0), COALESCE(balance_pending, 0), balance_set_at FROM assets ORDER BY id`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var uuid, name, kind, note, created string
		var balance, opening, manual float64
		var pending int
		var setAt sql.NullString
		if err := rows.Scan(&uuid, &name, &kind, &balance, &note, &created, &opening, &manual, &pending, &setAt); err != nil {
			rows.Close()
			return nil, err
		}
		assets = append(assets, map[string]any{
			"sync_uuid": uuid, "name": name, "kind": kind, "balance": balance, "note": note,
			"created_at": models.DBToSpace(created), "opening_balance": round2(opening + manual), "manual_delta": 0.0,
			"balance_pending": pending != 0, "balance_set_at": normalizeBalanceAnchor(setAt.String),
		})
	}
	rows.Close()
	expense := []string{}
	income := []string{}
	if raw, ok, _ := getSettingRawForSnapshot(q, "expense_categories"); ok {
		if list, ok2 := decodeStringSlice(raw); ok2 {
			expense = list
		}
	}
	if raw, ok, _ := getSettingRawForSnapshot(q, "income_categories"); ok {
		if list, ok2 := decodeStringSlice(raw); ok2 {
			income = list
		}
	}
	if expense == nil {
		expense = defaultList("expense_categories")
	}
	if income == nil {
		income = defaultList("income_categories")
	}
	return map[string]any{
		"assets":             assets,
		"expense_categories": expense, "income_categories": income,
	}, nil
}

func getSettingRawForSnapshot(q querier, key string) (string, bool, error) {
	var raw string
	err := q.QueryRow(`SELECT value FROM app_settings WHERE "key" = ?`, key).Scan(&raw)
	if err == sql.ErrNoRows {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return raw, true, nil
}

// ---------- PC 设置页：冲突查询与手工处理 ----------

func (s *Service) PCSyncConflicts() ([]SyncConflictOut, error) {
	return conflictList(s.DB)
}

func (s *Service) ResolveSyncConflict(entityType, entityUUID, choice string) ([]SyncConflictOut, error) {
	entityType = strings.TrimSpace(entityType)
	entityUUID = strings.TrimSpace(entityUUID)
	if entityType == "" || entityUUID == "" {
		return nil, httpErr(422, "缺少冲突记录标识")
	}
	if choice != "pc" && choice != "android" {
		return nil, httpErr(422, "choice 必须为 pc 或 android")
	}
	tx, err := s.DB.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	pcRec, hasPC := loadSyncRecordByKey(tx, entityType, entityUUID)
	andRec, hasAnd, err := loadAndroidRecordFromConflict(tx, entityType, entityUUID)
	if err != nil {
		return nil, err
	}
	if !hasPC || !hasAnd {
		return nil, httpErr(404, "冲突记录不存在")
	}
	cleanup := []string{}
	if choice == "pc" {
		if err := upsertConflict(tx, pcRec, andRec, "pc"); err != nil {
			return nil, err
		}
		if _, err := tx.Exec(`UPDATE sync_records SET pending = 1 WHERE entity_type = ? AND entity_uuid = ?`, entityType, entityUUID); err != nil {
			return nil, err
		}
	} else {
		cleaned, aerr := applyRemoteRecordPC(tx, andRec)
		if aerr != nil {
			return nil, httpErr(422, aerr.Error())
		}
		cleanup = append(cleanup, cleaned...)
		if err := saveSyncRecord(tx, andRec.EntityType, andRec.EntityUUID, andRec.Action, andRec.OpUUID, andRec.Payload, false); err != nil {
			return nil, err
		}
		if _, err := tx.Exec(`DELETE FROM sync_conflicts WHERE entity_type = ? AND entity_uuid = ?`, entityType, entityUUID); err != nil {
			return nil, err
		}
		bumpRecordsRevision(tx)
	}
	if err := rebuildAssetLedgers(tx); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	if len(cleanup) > 0 {
		s.removeAttachmentFiles(cleanup)
	}
	s.CleanupPendingPlaceholderAttachments()
	return conflictList(s.DB)
}

func loadSyncRecordByKey(q querier, entityType, entityUUID string) (syncRecordRow, bool) {
	var r syncRecordRow
	var pending int
	err := q.QueryRow(`SELECT entity_type, entity_uuid, action, op_uuid, payload_json, pending, COALESCE(updated_at, '') FROM sync_records WHERE entity_type = ? AND entity_uuid = ?`,
		entityType, entityUUID).Scan(&r.EntityType, &r.EntityUUID, &r.Action, &r.OpUUID, &r.Payload, &pending, &r.UpdatedAt)
	if err != nil {
		return r, false
	}
	r.Pending = pending != 0
	return r, true
}

func loadAndroidRecordFromConflict(q querier, entityType, entityUUID string) (syncRecordRow, bool, error) {
	var c syncConflictRow
	err := q.QueryRow(`SELECT entity_type, entity_uuid, android_action, android_op_uuid, android_payload FROM sync_conflicts WHERE entity_type = ? AND entity_uuid = ?`,
		entityType, entityUUID).Scan(&c.EntityType, &c.EntityUUID, &c.AndroidAction, &c.AndroidOpUUID, &c.AndroidPayload)
	if err == sql.ErrNoRows {
		return syncRecordRow{}, false, nil
	}
	if err != nil {
		return syncRecordRow{}, false, err
	}
	r := syncRecordRow{EntityType: c.EntityType, EntityUUID: c.EntityUUID, Action: c.AndroidAction, OpUUID: c.AndroidOpUUID, Payload: c.AndroidPayload, Pending: true}
	return r, true, nil
}

// CleanupPendingPlaceholderAttachments 清理没有落盘文件的占位附件盘路径（不删除有文件的记录）。
func (s *Service) CleanupPendingPlaceholderAttachments() {
	_, _ = s.DB.Exec(`DELETE FROM transaction_attachments WHERE stored_name LIKE 'pending_%' AND sync_uuid NOT IN (
		SELECT COALESCE(sync_uuid, '') FROM transaction_attachments WHERE stored_name NOT LIKE 'pending_%'
	) AND transaction_id NOT IN (SELECT id FROM transactions)`)
}

var _ = time.Now

func filepathJoinAttachments(dir, name string) string {
	if name == "" {
		return ""
	}
	return filepath.Join(dir, filepath.Base(name))
}

func fileExists(path string) bool {
	if path == "" {
		return false
	}
	st, err := os.Stat(path)
	return err == nil && !st.IsDir()
}
