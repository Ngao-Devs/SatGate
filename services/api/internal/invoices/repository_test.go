package invoices

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	_ "github.com/mattn/go-sqlite3"
)

func newTestInvoiceRepository(t *testing.T) (*sql.DB, *Repository) {
	t.Helper()

	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "invoices.db"))
	if err != nil {
		t.Fatal(err)
	}

	_, err = db.Exec(`
		CREATE TABLE forms (
			id TEXT PRIMARY KEY,
			owner_id TEXT,
			sat_balance INTEGER NOT NULL DEFAULT 0
		);

		CREATE TABLE messages (
			id TEXT PRIMARY KEY,
			form_id TEXT NOT NULL,
			owner_id TEXT,
			sender_name TEXT NOT NULL DEFAULT '',
			sender_email TEXT NOT NULL DEFAULT '',
			body TEXT NOT NULL DEFAULT '',
			status TEXT NOT NULL,
			payment_hash TEXT,
			created_at DATETIME,
			paid_at DATETIME
		);

		CREATE TABLE invoices (
			id TEXT PRIMARY KEY,
			message_id TEXT NOT NULL,
			amount_sats INTEGER NOT NULL,
			payment_request TEXT NOT NULL DEFAULT '',
			payment_hash TEXT,
			status TEXT NOT NULL,
			preimage TEXT,
			created_at DATETIME,
			paid_at DATETIME,
			expires_at DATETIME
		);

		INSERT INTO forms (id, owner_id, sat_balance) VALUES ('form-1', 'owner-1', 0);
		INSERT INTO messages (id, form_id, owner_id, sender_name, sender_email, body, status, created_at)
		VALUES ('message-1', 'form-1', 'owner-1', 'Alice', 'alice@example.com', 'Hello world message', 'pending', CURRENT_TIMESTAMP);
		INSERT INTO invoices (id, message_id, amount_sats, payment_request, payment_hash, status, created_at, expires_at)
		VALUES ('invoice-1', 'message-1', 25, 'lnbc25test', 'hash-existing', 'pending', CURRENT_TIMESTAMP, CURRENT_TIMESTAMP);
	`)
	if err != nil {
		db.Close()
		t.Fatal(err)
	}

	t.Cleanup(func() {
		db.Close()
	})

	return db, NewRepository(db)
}

func TestCreateWithMessagePersistsAtomically(t *testing.T) {
	db, repository := newTestInvoiceRepository(t)
	ctx := context.Background()
	now := time.Now().UTC()
	expiresAt := now.Add(24 * time.Hour)

	err := repository.CreateWithMessage(
		ctx,
		PendingMessageRecord{
			ID:          "msg-tx-1",
			OwnerID:     "owner-1",
			FormID:      "form-1",
			SenderName:  "Bob",
			SenderEmail: "bob@example.com",
			Body:        "Transactional persistence test body.",
			PaymentHash: "hash-tx-1",
			CreatedAt:   now,
		},
		InvoiceRecord{
			ID:             "hash-tx-1",
			MessageID:      "msg-tx-1",
			AmountSats:     100,
			PaymentRequest: "lnbc100test",
			PaymentHash:    "hash-tx-1",
			CreatedAt:      now,
			ExpiresAt:      expiresAt,
		},
	)
	if err != nil {
		t.Fatalf("CreateWithMessage failed: %v", err)
	}

	var msgOwner, msgStatus, msgHash string
	if err := db.QueryRow(
		"SELECT owner_id, status, payment_hash FROM messages WHERE id = ?",
		"msg-tx-1",
	).Scan(&msgOwner, &msgStatus, &msgHash); err != nil {
		t.Fatalf("query persisted message: %v", err)
	}
	if msgOwner != "owner-1" || msgStatus != "pending" || msgHash != "hash-tx-1" {
		t.Fatalf("unexpected message row: owner=%s status=%s hash=%s", msgOwner, msgStatus, msgHash)
	}

	var invMessageID, invRequest, invHash, invStatus string
	var invAmount int64
	if err := db.QueryRow(
		"SELECT message_id, amount_sats, payment_request, payment_hash, status FROM invoices WHERE id = ?",
		"hash-tx-1",
	).Scan(&invMessageID, &invAmount, &invRequest, &invHash, &invStatus); err != nil {
		t.Fatalf("query persisted invoice: %v", err)
	}
	if invMessageID != "msg-tx-1" || invAmount != 100 || invRequest != "lnbc100test" || invHash != "hash-tx-1" || invStatus != "pending" {
		t.Fatalf("unexpected invoice row: msg=%s amount=%d req=%s hash=%s status=%s",
			invMessageID, invAmount, invRequest, invHash, invStatus)
	}
}

func TestCreateWithMessageRollsBackOnInvoiceFailure(t *testing.T) {
	db, repository := newTestInvoiceRepository(t)
	ctx := context.Background()
	now := time.Now().UTC()

	// Reuse existing invoice ID 'invoice-1' so the second INSERT fails its PRIMARY KEY constraint.
	err := repository.CreateWithMessage(
		ctx,
		PendingMessageRecord{
			ID:          "msg-rollback-1",
			OwnerID:     "owner-1",
			FormID:      "form-1",
			SenderName:  "Bob",
			SenderEmail: "bob@example.com",
			Body:        "This message must be rolled back.",
			PaymentHash: "invoice-1",
			CreatedAt:   now,
		},
		InvoiceRecord{
			ID:             "invoice-1",
			MessageID:      "msg-rollback-1",
			AmountSats:     100,
			PaymentRequest: "lnbc100dup",
			PaymentHash:    "invoice-1",
			CreatedAt:      now,
			ExpiresAt:      now.Add(24 * time.Hour),
		},
	)
	if err == nil {
		t.Fatal("expected CreateWithMessage to fail on duplicate invoice ID")
	}

	var count int
	if err := db.QueryRow(
		"SELECT COUNT(*) FROM messages WHERE id = ?",
		"msg-rollback-1",
	).Scan(&count); err != nil {
		t.Fatalf("query rolled-back message: %v", err)
	}
	if count != 0 {
		t.Fatalf("expected message insert to be rolled back, found %d row(s)", count)
	}
}

func TestGetStatus(t *testing.T) {
	_, repository := newTestInvoiceRepository(t)

	response, err := repository.GetStatus(context.Background(), "invoice-1")
	if err != nil {
		t.Fatal(err)
	}

	if response.InvoiceID != "invoice-1" {
		t.Fatalf("expected invoice-1, got %s", response.InvoiceID)
	}

	if response.MessageID != "message-1" {
		t.Fatalf("expected message-1, got %s", response.MessageID)
	}

	if response.Status != "pending" {
		t.Fatalf("expected pending, got %s", response.Status)
	}
}

func TestGetStatusMissingInvoice(t *testing.T) {
	_, repository := newTestInvoiceRepository(t)

	_, err := repository.GetStatus(context.Background(), "missing")
	if err == nil {
		t.Fatal("expected error for missing invoice")
	}
}

func TestMarkPaidUpdatesInvoiceAndMessage(t *testing.T) {
	db, repository := newTestInvoiceRepository(t)

	preimage := "test-preimage"
	if err := repository.MarkPaid(context.Background(), "invoice-1", &preimage); err != nil {
		t.Fatal(err)
	}

	var invoiceStatus, storedPreimage, messageStatus string
	var invoicePaidAt, messagePaidAt time.Time

	err := db.QueryRow(`
		SELECT i.status, i.preimage, i.paid_at, m.status, m.paid_at
		FROM invoices i
		JOIN messages m ON m.id = i.message_id
		WHERE i.id = 'invoice-1'
	`).Scan(
		&invoiceStatus,
		&storedPreimage,
		&invoicePaidAt,
		&messageStatus,
		&messagePaidAt,
	)
	if err != nil {
		t.Fatal(err)
	}

	if invoiceStatus != "paid" || messageStatus != "paid" {
		t.Fatalf("expected both records paid, got invoice=%s message=%s", invoiceStatus, messageStatus)
	}

	if storedPreimage != preimage {
		t.Fatalf("expected preimage %s, got %s", preimage, storedPreimage)
	}

	if invoicePaidAt.IsZero() || messagePaidAt.IsZero() {
		t.Fatal("expected paid timestamps to be set")
	}
}

func TestMarkPaidMissingInvoice(t *testing.T) {
	_, repository := newTestInvoiceRepository(t)

	if err := repository.MarkPaid(context.Background(), "missing", nil); err == nil {
		t.Fatal("expected error for missing invoice")
	}
}

func TestMarkPaidCreditsBalanceOnlyOnce(t *testing.T) {
	db, repository := newTestInvoiceRepository(t)
	ctx := context.Background()

	if err := repository.MarkPaid(ctx, "invoice-1", nil); err != nil {
		t.Fatal(err)
	}
	if err := repository.MarkPaid(ctx, "invoice-1", nil); err != nil {
		t.Fatal(err)
	}

	var balance int64
	if err := db.QueryRow(
		"SELECT sat_balance FROM forms WHERE id = 'form-1'",
	).Scan(&balance); err != nil {
		t.Fatal(err)
	}

	if balance != 25 {
		t.Fatalf("expected balance 25 after duplicate payment notification, got %d", balance)
	}
}
