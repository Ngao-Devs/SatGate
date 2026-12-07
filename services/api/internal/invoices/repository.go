package invoices

import (
	"context"
	"database/sql"
	"fmt"
	"time"
)

type Repository struct {
	db *sql.DB
}

func NewRepository(db *sql.DB) *Repository {
	return &Repository{db: db}
}

// CreateWithMessage persists a pending message and its corresponding invoice atomically.
func (r *Repository) CreateWithMessage(
	ctx context.Context,
	msg PendingMessageRecord,
	inv InvoiceRecord,
) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin invoice transaction: %w", err)
	}
	defer tx.Rollback()

	_, err = tx.ExecContext(ctx, `
		INSERT INTO messages (
			id,
			owner_id,
			form_id,
			sender_name,
			sender_email,
			body,
			status,
			payment_hash,
			created_at,
			paid_at
		)
		VALUES (?, ?, ?, ?, ?, ?, 'pending', ?, ?, NULL)
	`,
		msg.ID,
		msg.OwnerID,
		msg.FormID,
		msg.SenderName,
		msg.SenderEmail,
		msg.Body,
		msg.PaymentHash,
		msg.CreatedAt,
	)
	if err != nil {
		return fmt.Errorf("insert pending message: %w", err)
	}

	_, err = tx.ExecContext(ctx, `
		INSERT INTO invoices (
			id,
			message_id,
			amount_sats,
			payment_request,
			payment_hash,
			status,
			preimage,
			created_at,
			paid_at,
			expires_at
		)
		VALUES (?, ?, ?, ?, ?, 'pending', NULL, ?, NULL, ?)
	`,
		inv.ID,
		inv.MessageID,
		inv.AmountSats,
		inv.PaymentRequest,
		inv.PaymentHash,
		inv.CreatedAt,
		inv.ExpiresAt,
	)
	if err != nil {
		return fmt.Errorf("insert invoice: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit invoice transaction: %w", err)
	}

	return nil
}

func (r *Repository) GetStatus(ctx context.Context, id string) (*InvoiceStatusResponse, error) {
	var response InvoiceStatusResponse

	err := r.db.QueryRowContext(
		ctx,
		"SELECT id, message_id, status, paid_at FROM invoices WHERE id = ?",
		id,
	).Scan(
		&response.InvoiceID,
		&response.MessageID,
		&response.Status,
		&response.PaidAt,
	)
	if err != nil {
		return nil, err
	}

	return &response, nil
}

func (r *Repository) MarkPaid(ctx context.Context, invoiceID string, preimage *string) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	paidAt := time.Now().UTC()

	result, err := tx.ExecContext(ctx, `
		UPDATE invoices
		SET status = 'paid', paid_at = ?, preimage = COALESCE(?, preimage)
		WHERE id = ? AND status != 'paid'
	`, paidAt, preimage, invoiceID)
	if err != nil {
		return err
	}

	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}

	if affected == 0 {
		var exists int
		err = tx.QueryRowContext(
			ctx,
			"SELECT 1 FROM invoices WHERE id = ?",
			invoiceID,
		).Scan(&exists)
		if err != nil {
			return fmt.Errorf("invoice not found: %w", err)
		}
		return tx.Commit()
	}

	var amountSats int64
	var messageID, formID string

	err = tx.QueryRowContext(ctx, `
		SELECT i.amount_sats, m.id, m.form_id
		FROM invoices i
		JOIN messages m ON m.id = i.message_id
		WHERE i.id = ?
	`, invoiceID).Scan(&amountSats, &messageID, &formID)
	if err != nil {
		return fmt.Errorf("invoice or message not found: %w", err)
	}

	_, err = tx.ExecContext(ctx,
		"UPDATE messages SET status = 'paid', paid_at = ? WHERE id = ?",
		paidAt,
		messageID,
	)
	if err != nil {
		return err
	}

	result, err = tx.ExecContext(ctx,
		"UPDATE forms SET sat_balance = sat_balance + ? WHERE id = ?",
		amountSats,
		formID,
	)
	if err != nil {
		return err
	}

	affected, err = result.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return fmt.Errorf("form not found while crediting balance: %s", formID)
	}

	return tx.Commit()
}
