package database

import (
	"database/sql"
	"embed"
	"fmt"
	"sort"
	"strings"
	"time"
)

//go:embed migrations/*.sql
var migrationFiles embed.FS

const migrationsDir = "migrations"

// runVersionedMigrations applies each embedded migration in filename order and
// records applied versions in schema_migrations so restarts are idempotent.
func runVersionedMigrations(db *sql.DB) error {
	if _, err := db.Exec(`
		CREATE TABLE IF NOT EXISTS schema_migrations (
			version    TEXT PRIMARY KEY,
			applied_at DATETIME NOT NULL
		)
	`); err != nil {
		return err
	}

	if err := ensureLegacyColumns(db); err != nil {
		return err
	}

	entries, err := migrationFiles.ReadDir(migrationsDir)
	if err != nil {
		return err
	}

	var names []string
	for _, entry := range entries {
		if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".sql") {
			names = append(names, entry.Name())
		}
	}
	sort.Strings(names)

	for _, name := range names {
		var applied int
		if err := db.QueryRow(
			"SELECT COUNT(*) FROM schema_migrations WHERE version = ?", name,
		).Scan(&applied); err != nil {
			return err
		}
		if applied > 0 {
			continue
		}

		contents, err := migrationFiles.ReadFile(migrationsDir + "/" + name)
		if err != nil {
			return err
		}

		tx, err := db.Begin()
		if err != nil {
			return err
		}

		if _, err := tx.Exec(string(contents)); err != nil {
			tx.Rollback()
			return fmt.Errorf("migration %s: %w", name, err)
		}

		if _, err := tx.Exec(
			"INSERT INTO schema_migrations (version, applied_at) VALUES (?, ?)",
			name, time.Now().UTC(),
		); err != nil {
			tx.Rollback()
			return fmt.Errorf("record migration %s: %w", name, err)
		}

		if err := tx.Commit(); err != nil {
			return err
		}
	}

	if err := ensureLegacyColumns(db); err != nil {
		return err
	}

	return nil
}

// SQLite cannot ADD COLUMN IF NOT EXISTS, so legacy upgrades stay in Go.
func ensureLegacyColumns(db *sql.DB) error {
	columns := []struct {
		table string
		name  string
		sql   string
	}{
		{"forms", "owner_id", "ALTER TABLE forms ADD COLUMN owner_id TEXT"},
		{"forms", "sat_balance", "ALTER TABLE forms ADD COLUMN sat_balance INTEGER NOT NULL DEFAULT 0"},
		{"forms", "min_amount_sats", "ALTER TABLE forms ADD COLUMN min_amount_sats INTEGER NOT NULL DEFAULT 5"},
		{"messages", "owner_id", "ALTER TABLE messages ADD COLUMN owner_id TEXT"},
	}

	for _, column := range columns {
		if err := ensureColumn(db, column.table, column.name, column.sql); err != nil {
			return err
		}
	}

	if _, err := db.Exec(
		"UPDATE forms SET owner_id = ? WHERE id = ? AND owner_id IS NULL",
		"demo-user", "demo-form",
	); err != nil {
		var tableCount int
		if countErr := db.QueryRow(
			"SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'forms'",
		).Scan(&tableCount); countErr != nil {
			return countErr
		}
		if tableCount == 0 {
			return nil
		}
		return err
	}

	if _, err := db.Exec(`
		UPDATE messages
		SET owner_id = (SELECT owner_id FROM forms WHERE forms.id = messages.form_id)
		WHERE owner_id IS NULL
	`); err != nil {
		var tableCount int
		if countErr := db.QueryRow(
			"SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'messages'",
		).Scan(&tableCount); countErr != nil {
			return countErr
		}
		if tableCount == 0 {
			return nil
		}
		return err
	}

	_, err := db.Exec(`
		CREATE INDEX IF NOT EXISTS idx_forms_owner_id ON forms(owner_id);
		CREATE INDEX IF NOT EXISTS idx_messages_owner_id ON messages(owner_id);
	`)
	return err
}

func ensureColumn(db *sql.DB, table, column, alterSQL string) error {
	var tableCount int
	if err := db.QueryRow(
		"SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = ?", table,
	).Scan(&tableCount); err != nil {
		return err
	}
	if tableCount == 0 {
		return nil
	}

	rows, err := db.Query("PRAGMA table_info(" + table + ")")
	if err != nil {
		return err
	}
	defer rows.Close()

	for rows.Next() {
		var cid, notNull, primaryKey int
		var name, columnType string
		var defaultValue sql.NullString
		if err := rows.Scan(
			&cid, &name, &columnType, &notNull, &defaultValue, &primaryKey,
		); err != nil {
			return err
		}
		if name == column {
			return nil
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}

	_, err = db.Exec(alterSQL)
	return err
}
