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

func TestInitSchemaAlignsBillImportColumns(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "legacy-bill.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE assets (
		id INTEGER NOT NULL,
		name VARCHAR(50) NOT NULL,
		kind VARCHAR(30) NOT NULL,
		balance FLOAT NOT NULL,
		note VARCHAR(300),
		created_at DATETIME,
		sync_uuid VARCHAR(36),
		sync_opening_balance FLOAT,
		sync_manual_delta FLOAT NOT NULL DEFAULT 0,
		PRIMARY KEY (id)
	)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE transactions (
		id INTEGER NOT NULL,
		kind VARCHAR(10) NOT NULL,
		category VARCHAR(30) NOT NULL,
		channel VARCHAR(30) NOT NULL,
		amount FLOAT NOT NULL,
		note VARCHAR(300),
		date VARCHAR(10) NOT NULL,
		time VARCHAR(8),
		created_at DATETIME,
		sync_uuid VARCHAR(36),
		sync_derived INTEGER NOT NULL DEFAULT 0,
		PRIMARY KEY (id)
	)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO assets (name, kind, balance, note) VALUES ('现金', '现金', 100, '')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO transactions (kind, category, channel, amount, date, time) VALUES ('expense', '餐饮', '现金', 10, '2026-01-01', '12:00:00')`); err != nil {
		t.Fatal(err)
	}
	if err := InitSchema(db); err != nil {
		t.Fatalf("InitSchema on legacy db: %v", err)
	}
	assetCols, err := tableColumns(db, "assets")
	if err != nil {
		t.Fatal(err)
	}
	if !assetCols["balance_pending"] {
		t.Fatalf("assets.balance_pending was not added: %v", assetCols)
	}
	txCols, err := tableColumns(db, "transactions")
	if err != nil {
		t.Fatal(err)
	}
	if !txCols["external_order_no"] {
		t.Fatalf("transactions.external_order_no was not added: %v", txCols)
	}
	var pending int
	if err := db.QueryRow(`SELECT balance_pending FROM assets WHERE name = '现金'`).Scan(&pending); err != nil || pending != 0 {
		t.Fatalf("legacy asset balance_pending = %d, err=%v", pending, err)
	}
	var idx string
	if err := db.QueryRow(`SELECT name FROM sqlite_master WHERE type='index' AND name='ux_transactions_external_order_no'`).Scan(&idx); err != nil {
		t.Fatalf("external_order_no unique index should exist: %v", err)
	}
}
