package service

import (
	"database/sql"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"accountbook/internal/models"
)

const (
	// MaxAttachmentBytes 单个附件体积上限（20MB）。
	MaxAttachmentBytes = 20 << 20
	// MaxAttachmentsPerTransaction 每笔明细最多附件数。
	MaxAttachmentsPerTransaction = 20
)

const attachmentColumns = `id, transaction_id, file_name, stored_name, mime_type, COALESCE(size, 0), COALESCE(created_at, '')`

type attachmentScanner interface {
	Scan(dest ...any) error
}

func scanAttachment(row attachmentScanner) (models.AttachmentOut, error) {
	var out models.AttachmentOut
	var createdAt string
	err := row.Scan(&out.ID, &out.TransactionID, &out.FileName, &out.StoredName, &out.MimeType, &out.Size, &createdAt)
	if err != nil {
		return out, err
	}
	out.CreatedAt = models.DBToISO(createdAt)
	return out, nil
}

func listAttachments(q querier, transactionID int64) ([]models.AttachmentOut, error) {
	rows, err := q.Query(`SELECT `+attachmentColumns+` FROM transaction_attachments WHERE transaction_id = ? ORDER BY id ASC`, transactionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []models.AttachmentOut{}
	for rows.Next() {
		att, err := scanAttachment(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, att)
	}
	return out, rows.Err()
}

func allAttachments(q querier) (map[int64][]models.AttachmentOut, error) {
	rows, err := q.Query(`SELECT ` + attachmentColumns + ` FROM transaction_attachments ORDER BY id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64][]models.AttachmentOut{}
	for rows.Next() {
		att, err := scanAttachment(rows)
		if err != nil {
			return nil, err
		}
		out[att.TransactionID] = append(out[att.TransactionID], att)
	}
	return out, rows.Err()
}

func sanitizeAttachmentName(name string) string {
	name = strings.ReplaceAll(name, "\\", "/")
	name = filepath.Base(name)
	name = strings.Map(func(r rune) rune {
		if r < 32 {
			return -1
		}
		return r
	}, name)
	name = strings.TrimSpace(name)
	if name == "" || name == "." || name == "/" {
		return "附件"
	}
	if utf8.RuneCountInString(name) > 200 {
		runes := []rune(name)
		name = string(runes[:200])
	}
	return name
}

func attachmentExt(name string) string {
	ext := strings.ToLower(filepath.Ext(name))
	if len(ext) < 2 || len(ext) > 12 {
		return ""
	}
	for _, r := range ext[1:] {
		if !((r >= 'a' && r <= 'z') || (r >= '0' && r <= '9')) {
			return ""
		}
	}
	return ext
}

func detectAttachmentMime(name, path string) string {
	if m := mime.TypeByExtension(strings.ToLower(filepath.Ext(name))); m != "" {
		return m
	}
	f, err := os.Open(path)
	if err == nil {
		defer f.Close()
		buf := make([]byte, 512)
		if n, readErr := f.Read(buf); readErr == nil || readErr == io.EOF {
			if n > 0 {
				return http.DetectContentType(buf[:n])
			}
		}
	}
	return "application/octet-stream"
}

// GetTransactionAttachments 返回某笔明细的附件列表。
func (s *Service) GetTransactionAttachments(transactionID int64) ([]models.AttachmentOut, error) {
	item, err := getTransaction(s.DB, transactionID)
	if err != nil {
		return nil, err
	}
	if item == nil {
		return nil, httpErr(404, "记录不存在")
	}
	return listAttachments(s.DB, transactionID)
}

// AddTransactionAttachmentsFromFiles 把本机文件复制到 data/attachments 并挂到指定明细上。
func (s *Service) AddTransactionAttachmentsFromFiles(transactionID int64, paths []string) ([]models.AttachmentOut, error) {
	cleanPaths := make([]string, 0, len(paths))
	for _, p := range paths {
		if strings.TrimSpace(p) != "" {
			cleanPaths = append(cleanPaths, p)
		}
	}
	if len(cleanPaths) == 0 {
		return nil, httpErr(422, "请选择要上传的附件")
	}
	item, err := getTransaction(s.DB, transactionID)
	if err != nil {
		return nil, err
	}
	if item == nil {
		return nil, httpErr(404, "记录不存在")
	}
	var existing int
	if err := s.DB.QueryRow(`SELECT COUNT(1) FROM transaction_attachments WHERE transaction_id = ?`, transactionID).Scan(&existing); err != nil {
		return nil, err
	}
	if existing+len(cleanPaths) > MaxAttachmentsPerTransaction {
		return nil, httpErr(422, fmt.Sprintf("每笔记录最多上传 %d 个附件", MaxAttachmentsPerTransaction))
	}
	dir := s.Paths.AttachmentsDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	type pendingAttachment struct {
		fileName   string
		storedName string
		mimeType   string
		size       int64
		createdAt  string
	}
	pending := make([]pendingAttachment, 0, len(cleanPaths))
	copied := make([]string, 0, len(cleanPaths))
	cleanup := func() {
		for _, stored := range copied {
			_ = os.Remove(filepath.Join(dir, stored))
		}
	}
	for _, srcPath := range cleanPaths {
		fileName := sanitizeAttachmentName(srcPath)
		info, statErr := os.Stat(srcPath)
		if statErr != nil {
			cleanup()
			return nil, httpErr(400, fmt.Sprintf("附件“%s”无法读取", fileName))
		}
		if !info.Mode().IsRegular() {
			cleanup()
			return nil, httpErr(400, fmt.Sprintf("附件“%s”不是有效文件", fileName))
		}
		if info.Size() > MaxAttachmentBytes {
			cleanup()
			return nil, httpErr(422, fmt.Sprintf("附件“%s”超过 %dMB 限制", fileName, MaxAttachmentBytes>>20))
		}
		storedName := randomHex(16) + attachmentExt(fileName)
		dstPath := filepath.Join(dir, storedName)
		src, openErr := os.Open(srcPath)
		if openErr != nil {
			cleanup()
			return nil, httpErr(400, fmt.Sprintf("附件“%s”无法读取", fileName))
		}
		dst, createErr := os.Create(dstPath)
		if createErr != nil {
			_ = src.Close()
			cleanup()
			return nil, createErr
		}
		size, copyErr := io.Copy(dst, io.LimitReader(src, MaxAttachmentBytes+1))
		closeErr := dst.Close()
		_ = src.Close()
		if copyErr != nil || closeErr != nil {
			_ = os.Remove(dstPath)
			cleanup()
			if copyErr != nil {
				return nil, httpErr(400, fmt.Sprintf("附件“%s”读取失败", fileName))
			}
			return nil, closeErr
		}
		if size > MaxAttachmentBytes {
			_ = os.Remove(dstPath)
			cleanup()
			return nil, httpErr(422, fmt.Sprintf("附件“%s”超过 %dMB 限制", fileName, MaxAttachmentBytes>>20))
		}
		copied = append(copied, storedName)
		pending = append(pending, pendingAttachment{
			fileName:   fileName,
			storedName: storedName,
			mimeType:   detectAttachmentMime(fileName, srcPath),
			size:       size,
			createdAt:  models.NowDB(),
		})
	}

	tx, err := s.DB.Begin()
	if err != nil {
		cleanup()
		return nil, err
	}
	defer tx.Rollback()
	for _, p := range pending {
		if _, err := tx.Exec(`INSERT INTO transaction_attachments
			(transaction_id, file_name, stored_name, mime_type, size, created_at, sync_uuid)
			VALUES (?, ?, ?, ?, ?, ?, ?)`,
			transactionID, p.fileName, p.storedName, p.mimeType, p.size, p.createdAt, randomHex(16)); err != nil {
			cleanup()
			return nil, err
		}
	}
	if err := recordTransactionLocal(tx, item.SyncUUID, "upsert"); err != nil {
		cleanup()
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		cleanup()
		return nil, err
	}
	return listAttachments(s.DB, transactionID)
}

// DeleteAttachment 删除一条附件记录及对应磁盘文件。
func (s *Service) DeleteAttachment(id int64) error {
	tx, err := s.DB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var storedName, txUUID string
	err = tx.QueryRow(`SELECT a.stored_name, COALESCE(t.sync_uuid, '') FROM transaction_attachments a JOIN transactions t ON t.id = a.transaction_id WHERE a.id = ?`, id).Scan(&storedName, &txUUID)
	if err == sql.ErrNoRows {
		return httpErr(404, "附件不存在")
	}
	if err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM transaction_attachments WHERE id = ?`, id); err != nil {
		return err
	}
	if err := recordTransactionLocal(tx, txUUID, "upsert"); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if storedName != "" {
		_ = os.Remove(filepath.Join(s.Paths.AttachmentsDir(), filepath.Base(storedName)))
	}
	return nil
}

// AttachmentFile 返回附件元数据与磁盘绝对路径（用于系统默认程序打开）。
func (s *Service) AttachmentFile(id int64) (models.AttachmentOut, string, error) {
	att, err := scanAttachment(s.DB.QueryRow(`SELECT `+attachmentColumns+` FROM transaction_attachments WHERE id = ?`, id))
	if err == sql.ErrNoRows {
		return models.AttachmentOut{}, "", httpErr(404, "附件不存在")
	}
	if err != nil {
		return models.AttachmentOut{}, "", err
	}
	path := filepath.Join(s.Paths.AttachmentsDir(), filepath.Base(att.StoredName))
	if _, err := os.Stat(path); err != nil {
		return models.AttachmentOut{}, "", httpErr(404, "附件文件不存在")
	}
	return att, path, nil
}

// deleteAttachmentsForTransaction 删除某笔明细的附件记录，并返回待清理的落盘文件名。
func deleteAttachmentsForTransaction(q querier, transactionID int64) ([]string, error) {
	rows, err := q.Query(`SELECT stored_name FROM transaction_attachments WHERE transaction_id = ?`, transactionID)
	if err != nil {
		return nil, err
	}
	stored := []string{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			rows.Close()
			return nil, err
		}
		stored = append(stored, name)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	if _, err := q.Exec(`DELETE FROM transaction_attachments WHERE transaction_id = ?`, transactionID); err != nil {
		return nil, err
	}
	return stored, nil
}

func allAttachmentStoredNames(q querier) ([]string, error) {
	rows, err := q.Query(`SELECT stored_name FROM transaction_attachments`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		out = append(out, name)
	}
	return out, rows.Err()
}

func removeStoredAttachmentFiles(dir string, stored []string) {
	if dir == "" {
		return
	}
	for _, name := range stored {
		if name == "" {
			continue
		}
		_ = os.Remove(filepath.Join(dir, filepath.Base(name)))
	}
}

func (s *Service) removeAttachmentFiles(stored []string) {
	removeStoredAttachmentFiles(s.Paths.AttachmentsDir(), stored)
}

// SaveSyncedAttachment 保存 Android 端同步上传的附件：写入 data/attachments 并登记到 transaction_attachments。
// 以 attachmentUUID 幂等：重复上传直接返回已有记录；若 DB 有记录但磁盘文件缺失，则清理旧记录后重新落盘。
func (s *Service) SaveSyncedAttachment(attachmentUUID, transactionUUID, fileName, mimeType, createdAt string, r io.Reader) (models.AttachmentOut, bool, error) {
	attachmentUUID = strings.TrimSpace(attachmentUUID)
	transactionUUID = strings.TrimSpace(transactionUUID)
	if attachmentUUID == "" || len(attachmentUUID) > 64 {
		return models.AttachmentOut{}, false, httpErr(422, "缺少有效的附件标识")
	}
	if transactionUUID == "" || len(transactionUUID) > 64 {
		return models.AttachmentOut{}, false, httpErr(422, "缺少有效的明细标识")
	}
	fileName = sanitizeAttachmentName(fileName)

	var existingID int64
	var existingStored string
	err := s.DB.QueryRow(`SELECT id, stored_name FROM transaction_attachments WHERE sync_uuid = ?`, attachmentUUID).Scan(&existingID, &existingStored)
	if err == nil {
		if existingStored != "" {
			if _, statErr := os.Stat(filepath.Join(s.Paths.AttachmentsDir(), filepath.Base(existingStored))); statErr == nil {
				att, scanErr := scanAttachment(s.DB.QueryRow(`SELECT `+attachmentColumns+` FROM transaction_attachments WHERE id = ?`, existingID))
				return att, true, scanErr
			}
		}
		if _, delErr := s.DB.Exec(`DELETE FROM transaction_attachments WHERE id = ?`, existingID); delErr != nil {
			return models.AttachmentOut{}, false, delErr
		}
	} else if err != sql.ErrNoRows {
		return models.AttachmentOut{}, false, err
	}

	var txID int64
	err = s.DB.QueryRow(`SELECT id FROM transactions WHERE sync_uuid = ?`, transactionUUID).Scan(&txID)
	if err == sql.ErrNoRows {
		return models.AttachmentOut{}, false, httpErr(409, "关联明细不存在或尚未同步")
	}
	if err != nil {
		return models.AttachmentOut{}, false, err
	}
	var existingCount int
	if err := s.DB.QueryRow(`SELECT COUNT(1) FROM transaction_attachments WHERE transaction_id = ?`, txID).Scan(&existingCount); err != nil {
		return models.AttachmentOut{}, false, err
	}
	if existingCount >= MaxAttachmentsPerTransaction {
		return models.AttachmentOut{}, false, httpErr(422, fmt.Sprintf("每笔记录最多上传 %d 个附件", MaxAttachmentsPerTransaction))
	}

	dir := s.Paths.AttachmentsDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return models.AttachmentOut{}, false, err
	}
	storedName := randomHex(16) + attachmentExt(fileName)
	dstPath := filepath.Join(dir, storedName)
	dst, err := os.Create(dstPath)
	if err != nil {
		return models.AttachmentOut{}, false, err
	}
	size, copyErr := io.Copy(dst, io.LimitReader(r, MaxAttachmentBytes+1))
	closeErr := dst.Close()
	if copyErr != nil || closeErr != nil {
		_ = os.Remove(dstPath)
		if copyErr != nil {
			return models.AttachmentOut{}, false, httpErr(400, "附件保存失败")
		}
		return models.AttachmentOut{}, false, closeErr
	}
	if size > MaxAttachmentBytes {
		_ = os.Remove(dstPath)
		return models.AttachmentOut{}, false, httpErr(422, fmt.Sprintf("附件超过 %dMB 限制", MaxAttachmentBytes>>20))
	}
	if size <= 0 {
		_ = os.Remove(dstPath)
		return models.AttachmentOut{}, false, httpErr(422, "附件为空")
	}
	mimeType = strings.TrimSpace(mimeType)
	if mimeType == "" {
		mimeType = detectAttachmentMime(fileName, dstPath)
	}
	createdAt = strings.TrimSpace(createdAt)
	if createdAt == "" {
		createdAt = models.NowDB()
	}
	res, err := s.DB.Exec(`INSERT INTO transaction_attachments
		(transaction_id, file_name, stored_name, mime_type, size, created_at, sync_uuid)
		VALUES (?, ?, ?, ?, ?, ?, ?)`,
		txID, fileName, storedName, mimeType, size, createdAt, attachmentUUID)
	if err != nil {
		_ = os.Remove(dstPath)
		return models.AttachmentOut{}, false, err
	}
	id, _ := res.LastInsertId()
	return models.AttachmentOut{
		ID: id, TransactionID: txID, FileName: fileName, StoredName: storedName,
		MimeType: mimeType, Size: size, CreatedAt: models.DBToISO(createdAt),
	}, false, nil
}

// deleteAttachmentBySyncUUID 按附件同步标识删除记录并返回落盘文件名（由调用方清理磁盘文件）。
func deleteAttachmentBySyncUUID(q querier, attachmentUUID string) (string, error) {
	var storedName string
	err := q.QueryRow(`SELECT stored_name FROM transaction_attachments WHERE sync_uuid = ?`, attachmentUUID).Scan(&storedName)
	if err == sql.ErrNoRows {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if _, err := q.Exec(`DELETE FROM transaction_attachments WHERE sync_uuid = ?`, attachmentUUID); err != nil {
		return "", err
	}
	return storedName, nil
}
