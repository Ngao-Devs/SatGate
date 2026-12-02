package database

import (
	"database/sql"
	"testing"

	_ "github.com/mattn/go-sqlite3"
)

func openTestDB(t *testing.T) *sql.DB {
	t.Helper()

	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatalf("open test database: %v", err)
	}

	db.SetMaxOpenConns(1)

	t.Cleanup(func() {
		db.Close()
	})

	return db
}

func TestRunMigrationsCreatesTables(t *testing.T) {
	db := openTestDB(t)

	if err := RunMigrations(db); err != nil {
		t.Fatalf("RunMigrations returned error: %v", err)
	}

	for _, table := range []string{"forms", "messages", "invoices", "webhook_events"} {
		var name string
		err := db.QueryRow(
			"SELECT name FROM sqlite_master WHERE type = 'table' AND name = ?",
			table,
		).Scan(&name)

		if err != nil {
			t.Errorf("expected table %q to exist: %v", table, err)
		}
	}
}

func TestRunMigrationsUpgradesExistingFormsTable(t *testing.T) {
	db := openTestDB(t)

	_, err := db.Exec(`
		CREATE TABLE forms (
			id TEXT PRIMARY KEY,
			name TEXT NOT NULL,
			domain TEXT NOT NULL,
			amount_sats INTEGER NOT NULL,
			created_at DATETIME NOT NULL
		);

		INSERT INTO forms (id, name, domain, amount_sats, created_at)
		VALUES ('demo-form', 'Demo', 'localhost', 100, CURRENT_TIMESTAMP);

		CREATE TABLE messages (
			id TEXT PRIMARY KEY,
			form_id TEXT NOT NULL,
			sender_name TEXT NOT NULL,
			sender_email TEXT NOT NULL,
			body TEXT NOT NULL,
			status TEXT NOT NULL DEFAULT 'pending',
			payment_hash TEXT,
			created_at DATETIME NOT NULL,
			paid_at DATETIME
		);

		INSERT INTO messages (
			id, form_id, sender_name, sender_email, body, created_at
		) VALUES (
			'legacy-message', 'demo-form', 'Test User',
			'test@example.com', 'Hello', CURRENT_TIMESTAMP
		);
	`)
	if err != nil {
		t.Fatalf("create legacy tables: %v", err)
	}

	if err := RunMigrations(db); err != nil {
		t.Fatalf("RunMigrations returned error: %v", err)
	}

	var ownerID string
	if err := db.QueryRow(
		"SELECT owner_id FROM forms WHERE id = 'demo-form'",
	).Scan(&ownerID); err != nil {
		t.Fatalf("read migrated form owner: %v", err)
	}
	if ownerID != "demo-user" {
		t.Errorf("expected demo-user owner, got %q", ownerID)
	}

	var satBalance, minAmountSats int64
	if err := db.QueryRow(`
		SELECT sat_balance, min_amount_sats
		FROM forms WHERE id = 'demo-form'
	`).Scan(&satBalance, &minAmountSats); err != nil {
		t.Fatalf("read migrated balance defaults: %v", err)
	}
	if satBalance != 0 {
		t.Errorf("expected sat_balance 0, got %d", satBalance)
	}
	if minAmountSats != 5 {
		t.Errorf("expected min_amount_sats 5, got %d", minAmountSats)
	}

	var messageOwnerID string
	if err := db.QueryRow(
		"SELECT owner_id FROM messages WHERE id = 'legacy-message'",
	).Scan(&messageOwnerID); err != nil {
		t.Fatalf("read migrated message owner: %v", err)
	}
	if messageOwnerID != "demo-user" {
		t.Errorf("expected message owner demo-user, got %q", messageOwnerID)
	}

	for _, index := range []string{"idx_forms_owner_id", "idx_messages_owner_id"} {
		var indexName string
		if err := db.QueryRow(
			"SELECT name FROM sqlite_master WHERE type = 'index' AND name = ?",
			index,
		).Scan(&indexName); err != nil {
			t.Errorf("expected index %q to exist: %v", index, err)
		}
	}
}

func TestRunMigrationsPreservesExistingOwner(t *testing.T) {
	db := openTestDB(t)

	if err := RunMigrations(db); err != nil {
		t.Fatalf("initial migration: %v", err)
	}

	_, err := db.Exec(`
		INSERT INTO forms (id, owner_id, name, domain, amount_sats, created_at)
		VALUES ('existing-form', 'existing-user', 'Existing', 'example.com', 10, CURRENT_TIMESTAMP)
	`)
	if err != nil {
		t.Fatalf("insert existing form: %v", err)
	}

	if err := RunMigrations(db); err != nil {
		t.Fatalf("re-run migrations: %v", err)
	}

	var ownerID string
	if err := db.QueryRow(
		"SELECT owner_id FROM forms WHERE id = 'existing-form'",
	).Scan(&ownerID); err != nil {
		t.Fatalf("read owner: %v", err)
	}

	if ownerID != "existing-user" {
		t.Errorf("expected existing-user owner, got %q", ownerID)
	}
}

func TestSeedDefaultForm(t *testing.T) {
	db := openTestDB(t)

	if err := RunMigrations(db); err != nil {
		t.Fatalf("RunMigrations: %v", err)
	}

	if err := SeedDefaultForm(db); err != nil {
		t.Fatalf("SeedDefaultForm returned error: %v", err)
	}

	if err := SeedDefaultForm(db); err != nil {
		t.Fatalf("second SeedDefaultForm returned error: %v", err)
	}

	var count int
	if err := db.QueryRow(
		"SELECT COUNT(*) FROM forms WHERE id = 'demo-form'",
	).Scan(&count); err != nil {
		t.Fatalf("count seeded forms: %v", err)
	}

	if count != 1 {
		t.Errorf("expected one demo form, got %d", count)
	}
}
