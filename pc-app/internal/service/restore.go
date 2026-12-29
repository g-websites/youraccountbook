package service

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"accountbook/internal/database"
)

// ValidateSQLite 校验文件是否为完整有效的 SQLite 数据库。
func ValidateSQLite(path string) error {
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return fmt.Errorf("invalid file")
	}
	dsn := "file:" + strings.ReplaceAll(path, "\\", "/") + "?mode=ro&_pragma=busy_timeout(2000)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return err
	}
	defer db.Close()
	var result string
	if err := db.QueryRow(`PRAGMA integrity_check`).Scan(&result); err != nil {
		return err
	}
	if !strings.EqualFold(strings.TrimSpace(result), "ok") {
		return fmt.Errorf("integrity check: %s", result)
	}
	return nil
}

func copyFile(dst, src string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

func quoteIdent(name string) string {
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}

// RestoreFromFile 对应 1.0 POST /api/system/restore-db：
// 校验 SQLite -> 备份当前库 -> 对齐结构 -> 用备份库逐表覆盖当前库。
func (s *Service) RestoreFromFile(srcPath string) (*modelsRestoreResult, error) {
	if err := ValidateSQLite(srcPath); err != nil {
		return nil, httpErr(400, "上传文件不是有效的 SQLite 数据库")
	}
	backupName := ""
	if _, err := os.Stat(s.Paths.DBPath); err == nil {
		backupName = "account.db.bak." + time.Now().Format("20060102150405")
		backupPath := filepath.Join(s.Paths.DataSubdir, backupName)
		if err := copyFile(backupPath, s.Paths.DBPath); err != nil {
			return nil, httpErr(500, fmt.Sprintf("备份当前数据库失败：%v", err))
		}
	}
	if err := database.AlignSchema(s.DB); err != nil {
		return nil, httpErr(500, fmt.Sprintf("恢复失败：%v", err))
	}
	ctx := context.Background()
	conn, err := s.DB.Conn(ctx)
	if err != nil {
		return nil, httpErr(500, fmt.Sprintf("恢复失败：%v", err))
	}
	defer conn.Close()

	escapedSrc := strings.ReplaceAll(srcPath, "'", "''")
	if _, err := conn.ExecContext(ctx, fmt.Sprintf(`ATTACH DATABASE '%s' AS src`, escapedSrc)); err != nil {
		return nil, httpErr(400, "上传文件不是有效的 SQLite 数据库")
	}
	defer conn.ExecContext(ctx, `DETACH DATABASE src`)

	for _, t := range database.Tables {
		var cnt int
		if err := conn.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM src.sqlite_master WHERE type='table' AND name = ?`, t.Name).Scan(&cnt); err != nil {
			return nil, httpErr(400, "上传文件不是有效的 SQLite 数据库")
		}
		if cnt == 0 {
			// 旧备份不含附件表：清空当前库附件元数据，避免恢复后的明细误挂旧附件
			if t.Name == "transaction_attachments" {
				if _, err := conn.ExecContext(ctx, `DELETE FROM transaction_attachments`); err != nil {
					return nil, httpErr(500, fmt.Sprintf("恢复失败：%v", err))
				}
			}
			continue
		}
		rows, err := conn.QueryContext(ctx, fmt.Sprintf(`PRAGMA src.table_info(%s)`, quoteIdent(t.Name)))
		if err != nil {
			return nil, httpErr(500, fmt.Sprintf("恢复失败：%v", err))
		}
		srcCols := map[string]bool{}
		for rows.Next() {
			var cid int
			var name, ctype string
			var notnull, pk int
			var dflt sql.NullString
			if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
				rows.Close()
				return nil, httpErr(500, fmt.Sprintf("恢复失败：%v", err))
			}
			srcCols[name] = true
		}
		rows.Close()
		common := []string{}
		for _, col := range t.Columns {
			if srcCols[col.Name] {
				common = append(common, col.Name)
			}
		}
		if len(common) == 0 {
			continue
		}
		cols := []string{}
		for _, c := range common {
			cols = append(cols, quoteIdent(c))
		}
		colList := strings.Join(cols, ", ")
		if _, err := conn.ExecContext(ctx, fmt.Sprintf(`DELETE FROM %s`, quoteIdent(t.Name))); err != nil {
			return nil, httpErr(500, fmt.Sprintf("恢复失败：%v", err))
		}
		if _, err := conn.ExecContext(ctx,
			fmt.Sprintf(`INSERT INTO %s (%s) SELECT %s FROM src.%s`,
				quoteIdent(t.Name), colList, colList, quoteIdent(t.Name))); err != nil {
			return nil, httpErr(500, fmt.Sprintf("恢复失败：%v", err))
		}
	}
	// 清理未在附件表中引用的磁盘文件（如恢复旧备份或换库后遗留的附件）
	keepFiles := map[string]bool{}
	attRows, err := conn.QueryContext(ctx, `SELECT stored_name FROM transaction_attachments`)
	if err != nil {
		return nil, httpErr(500, fmt.Sprintf("恢复失败：%v", err))
	}
	for attRows.Next() {
		var name string
		if err := attRows.Scan(&name); err != nil {
			attRows.Close()
			return nil, httpErr(500, fmt.Sprintf("恢复失败：%v", err))
		}
		keepFiles[filepath.Base(name)] = true
	}
	if err := attRows.Err(); err != nil {
		attRows.Close()
		return nil, httpErr(500, fmt.Sprintf("恢复失败：%v", err))
	}
	attRows.Close()
	if entries, err := os.ReadDir(s.Paths.AttachmentsDir()); err == nil {
		for _, entry := range entries {
			if entry.IsDir() || keepFiles[entry.Name()] {
				continue
			}
			_ = os.Remove(filepath.Join(s.Paths.AttachmentsDir(), entry.Name()))
		}
	}
	return &modelsRestoreResult{OK: true, Backup: backupName}, nil
}

// modelsRestoreResult 局部别名，避免与 models 包字段重复包裹。
type modelsRestoreResult struct {
	OK     bool   `json:"ok"`
	Backup string `json:"backup"`
}
