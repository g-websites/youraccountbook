package service

import (
	"database/sql"
	"encoding/json"
	"strings"

	"accountbook/internal/models"
)

const transactionTimeMigrationKey = "transaction_time_ledger_v1"

// migrateTransactionTimeLedger 为旧账本一次性补齐记账时间、按记账时间重建资产流水，
// 并给历史同步记录/冲突载荷补上 time 字段，避免升级后双端基线误判冲突。
func (s *Service) migrateTransactionTimeLedger() error {
	tx, err := s.DB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var flag string
	err = tx.QueryRow(`SELECT value FROM app_settings WHERE "key" = ?`, transactionTimeMigrationKey).Scan(&flag)
	if err == nil && strings.TrimSpace(flag) == "1" {
		return tx.Commit()
	}
	if err != nil && err != sql.ErrNoRows {
		return err
	}

	if _, err := tx.Exec(`UPDATE transactions SET time = COALESCE(NULLIF(substr(replace(COALESCE(created_at,''),'T',' '),12,8),''),'00:00:00')
		WHERE time IS NULL OR TRIM(time) = ''`); err != nil {
		return err
	}
	if err := rebuildAllAssetLedgers(tx); err != nil {
		return err
	}
	if err := patchSyncRecordsTime(tx); err != nil {
		return err
	}
	if err := patchSyncConflictsTime(tx); err != nil {
		return err
	}
	if err := upsertSetting(tx, transactionTimeMigrationKey, "1"); err != nil {
		return err
	}
	return tx.Commit()
}

type payloadPatchRow struct {
	key       string
	uuid      string
	payload   string
	second    string
	hasSecond bool
}

func patchPayloadTimeMap(m map[string]any, uuid string, q querier, txTime, createdAt string) bool {
	changed := false
	if _, ok := m["time"]; ok {
		raw := strings.TrimSpace(toStr(m["time"]))
		if raw != "" {
			if norm, ok2 := models.NormalizeTimeOfDay(raw); ok2 && norm != raw {
				m["time"] = norm
				changed = true
			}
			return changed
		}
	}
	t := ""
	if strings.TrimSpace(txTime) != "" {
		if norm, ok := models.NormalizeTimeOfDay(txTime); ok {
			t = norm
		}
	}
	if t == "" && strings.TrimSpace(createdAt) != "" {
		t = models.TimePartDB(createdAt)
	}
	if t == "" {
		t = models.TimePartDB(toStr(m["created_at"]))
	}
	if t == "" {
		t = "00:00:00"
	}
	m["time"] = t
	return true
}

func lookupTransactionTime(q querier, uuid string) (string, string) {
	if strings.TrimSpace(uuid) == "" {
		return "", ""
	}
	var t, created string
	err := q.QueryRow(`SELECT COALESCE(time, ''), COALESCE(created_at, '') FROM transactions WHERE sync_uuid = ?`, uuid).Scan(&t, &created)
	if err != nil {
		return "", ""
	}
	return t, created
}

func patchSyncRecordsTime(tx *sql.Tx) error {
	rows, err := tx.Query(`SELECT entity_uuid, payload_json FROM sync_records WHERE entity_type = 'transaction' AND action != 'delete'`)
	if err != nil {
		return err
	}
	items := []payloadPatchRow{}
	for rows.Next() {
		var r payloadPatchRow
		if err := rows.Scan(&r.uuid, &r.payload); err != nil {
			rows.Close()
			return err
		}
		items = append(items, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, r := range items {
		var m map[string]any
		if err := json.Unmarshal([]byte(r.payload), &m); err != nil || m == nil {
			continue
		}
		ut, created := lookupTransactionTime(tx, r.uuid)
		if !patchPayloadTimeMap(m, r.uuid, tx, ut, created) {
			continue
		}
		buf, err := json.Marshal(m)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE sync_records SET payload_json = ? WHERE entity_type = 'transaction' AND entity_uuid = ?`, string(buf), r.uuid); err != nil {
			return err
		}
	}
	return nil
}

func patchSyncConflictsTime(tx *sql.Tx) error {
	rows, err := tx.Query(`SELECT entity_uuid, pc_payload, android_payload, COALESCE(pc_action, ''), COALESCE(android_action, '')
		FROM sync_conflicts WHERE entity_type = 'transaction'`)
	if err != nil {
		return err
	}
	items := []struct {
		uuid       string
		pcPayload  string
		andPayload string
		pcAction   string
		andAction  string
	}{}
	for rows.Next() {
		var it struct {
			uuid       string
			pcPayload  string
			andPayload string
			pcAction   string
			andAction  string
		}
		if err := rows.Scan(&it.uuid, &it.pcPayload, &it.andPayload, &it.pcAction, &it.andAction); err != nil {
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
		ut, created := lookupTransactionTime(tx, it.uuid)
		changed := false
		pcNew, andNew := it.pcPayload, it.andPayload
		var m map[string]any
		if it.pcAction != "delete" {
			if err := json.Unmarshal([]byte(it.pcPayload), &m); err == nil && m != nil {
				if patchPayloadTimeMap(m, it.uuid, tx, ut, created) {
					if buf, e := json.Marshal(m); e == nil {
						pcNew = string(buf)
						changed = true
					}
				}
			}
		}
		m = nil
		if it.andAction != "delete" {
			if err := json.Unmarshal([]byte(it.andPayload), &m); err == nil && m != nil {
				if patchPayloadTimeMap(m, it.uuid, tx, "", "") {
					if buf, e := json.Marshal(m); e == nil {
						andNew = string(buf)
						changed = true
					}
				}
			}
		}
		if !changed {
			continue
		}
		if _, err := tx.Exec(`UPDATE sync_conflicts SET pc_payload = ?, android_payload = ? WHERE entity_type = 'transaction' AND entity_uuid = ?`,
			pcNew, andNew, it.uuid); err != nil {
			return err
		}
	}
	return nil
}
