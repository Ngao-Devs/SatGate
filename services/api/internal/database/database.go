package database

import (
	"database/sql"
	"time"
)

func RunMigrations(db *sql.DB) error {
	return runVersionedMigrations(db)
}

func SeedDefaultForm(db *sql.DB) error {
	var count int
	db.QueryRow("SELECT COUNT(*) FROM forms").Scan(&count)
	if count > 0 {
		return nil
	}

	_, err := db.Exec(
		`INSERT INTO forms (
			id, owner_id, name, domain, amount_sats, created_at
		) VALUES (?, ?, ?, ?, ?, ?)`,
		"demo-form", "demo-user", "Sarah's Portfolio", "localhost", 5, time.Now().UTC(),
	)
	return err
}
