package database

import "testing"

func TestVersionedMigrationsAreRecordedOnce(t *testing.T) {
	db := openTestDB(t)

	for i := 0; i < 2; i++ {
		if err := RunMigrations(db); err != nil {
			t.Fatalf("run %d: %v", i+1, err)
		}
	}

	var count int
	if err := db.QueryRow("SELECT COUNT(*) FROM schema_migrations").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 2 {
		t.Fatalf("expected 2 recorded migrations, got %d", count)
	}

	var ownerColumn string
	err := db.QueryRow(`
		SELECT name FROM pragma_table_info('forms') WHERE name = 'owner_id'
	`).Scan(&ownerColumn)
	if err != nil {
		t.Fatalf("missing owner_id column: %v", err)
	}
}

func TestVersionedMigrationsBackfillDemoForm(t *testing.T) {
	db := openTestDB(t)

	if _, err := db.Exec(`
		CREATE TABLE forms (
			id TEXT PRIMARY KEY,
			name TEXT NOT NULL,
			domain TEXT NOT NULL,
			amount_sats INTEGER NOT NULL,
			created_at DATETIME NOT NULL
		);
		INSERT INTO forms (id, name, domain, amount_sats, created_at)
		VALUES ('demo-form', 'Legacy', 'localhost', 5, CURRENT_TIMESTAMP);
	`); err != nil {
		t.Fatal(err)
	}

	if err := RunMigrations(db); err != nil {
		t.Fatal(err)
	}

	var ownerID string
	if err := db.QueryRow("SELECT owner_id FROM forms WHERE id = 'demo-form'").Scan(&ownerID); err != nil {
		t.Fatal(err)
	}
	if ownerID != "demo-user" {
		t.Fatalf("expected demo form owner backfill, got %q", ownerID)
	}
}
