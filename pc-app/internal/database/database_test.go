package database

import (
	"path/filepath"
	"testing"
)

func TestInitSchemaAddsAttachmentSyncUUIDToLegacyTable(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "legacy.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE transaction_attachments (
		id INTEGER NOT NULL,
		transaction_id INTEGER NOT NULL,
		file_name VARCHAR(255) NOT NULL,
		stored_name VARCHAR(120) NOT NULL,
		mime_type VARCHAR(120) NOT NULL,
		size INTEGER NOT NULL DEFAULT 0,
		created_at DATETIME,
		PRIMARY KEY (id)
	)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO transaction_attachments (transaction_id, file_name, stored_name, mime_type, size) VALUES (1, 'old.jpg', 'old.jpg', 'image/jpeg', 3)`); err != nil {
		t.Fatal(err)
	}
	if err := InitSchema(db); err != nil {
		t.Fatalf("InitSchema on legacy db: %v", err)
	}
	cols, err := tableColumns(db, "transaction_attachments")
	if err != nil {
		t.Fatal(err)
	}
	if !cols["sync_uuid"] {
		t.Fatalf("sync_uuid column was not added: %v", cols)
	}
	var count int
	if err := db.QueryRow(`SELECT COUNT(*) FROM transaction_attachments`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("legacy attachment row should be preserved: count=%d err=%v", count, err)
	}
	var idx string
	if err := db.QueryRow(`SELECT name FROM sqlite_master WHERE type='index' AND name='ix_transaction_attachments_sync_uuid'`).Scan(&idx); err != nil {
		t.Fatalf("sync_uuid index should exist: %v", err)
	}
}
