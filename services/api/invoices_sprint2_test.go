package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"satgate/internal/database"
	"satgate/internal/forms"
	"satgate/internal/invoices"
	"satgate/internal/lightning"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

func newSprint2InvoiceAPI(t *testing.T) (*sql.DB, *gin.Engine) {
	t.Helper()

	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "invoices.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := database.RunMigrations(db); err != nil {
		db.Close()
		t.Fatal(err)
	}
	if _, err := db.Exec(`
		INSERT INTO forms (id, owner_id, name, domain, amount_sats, created_at)
		VALUES (?, ?, ?, ?, ?, ?)
	`, "form-1", "owner-1", "Test Form", "localhost", 5, time.Now().UTC()); err != nil {
		db.Close()
		t.Fatal(err)
	}

	state := &AppState{
		DB:            db,
		Forms:         forms.NewService(forms.NewRepository(db)),
		BlinkApiKey:   "test-key",
		BlinkWalletID: "test-wallet",
	}
	invoiceHandler := invoices.NewHandler(invoices.NewService(invoices.NewRepository(db)))

	router := gin.New()
	router.POST("/api/invoices", state.createInvoice)
	router.GET("/api/invoices/:id", invoiceHandler.Get)

	t.Cleanup(func() { db.Close() })
	return db, router
}

func withSprint2Blink(fn func(context.Context, string, string, int64, string) (*lightning.InvoiceResult, error)) func() {
	previous := createInvoiceWithProvider
	createInvoiceWithProvider = fn
	return func() { createInvoiceWithProvider = previous }
}

func TestCreateInvoiceReturnsPaymentHashAndPersistsAtomically(t *testing.T) {
	db, router := newSprint2InvoiceAPI(t)
	restore := withSprint2Blink(func(_ context.Context, _, _ string, _ int64, _ string) (*lightning.InvoiceResult, error) {
		return &lightning.InvoiceResult{PaymentRequest: "lnbc1invoice", PaymentHash: "hash-1"}, nil
	})
	defer restore()

	body := `{"form_id":"form-1","sender_name":"Alice","sender_email":"alice@example.com","body":"Hello from Alice, this is long enough."}`
	req := httptest.NewRequest(http.MethodPost, "/api/invoices", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	router.ServeHTTP(response, req)

	if response.Code != http.StatusOK {
		t.Fatalf("status %d: %s", response.Code, response.Body.String())
	}

	var invoice invoices.InvoiceResponse
	if err := json.Unmarshal(response.Body.Bytes(), &invoice); err != nil {
		t.Fatal(err)
	}
	if invoice.PaymentHash != "hash-1" || invoice.PaymentRequest != "lnbc1invoice" {
		t.Fatalf("unexpected response: %+v", invoice)
	}

	var messages, invoicesCount int
	db.QueryRow("SELECT COUNT(*) FROM messages").Scan(&messages)
	db.QueryRow("SELECT COUNT(*) FROM invoices").Scan(&invoicesCount)
	if messages != 1 || invoicesCount != 1 {
		t.Fatalf("expected 1 message and 1 invoice, got %d and %d", messages, invoicesCount)
	}
}

func TestInvoiceValidationRunsBeforeProviderCall(t *testing.T) {
	_, router := newSprint2InvoiceAPI(t)

	calls := 0
	restore := withSprint2Blink(func(_ context.Context, _, _ string, _ int64, _ string) (*lightning.InvoiceResult, error) {
		calls++
		return &lightning.InvoiceResult{PaymentRequest: "lnbc1", PaymentHash: "hash"}, nil
	})
	defer restore()

	cases := []string{
		`{"sender_name":"Alice","sender_email":"a@b.com","body":"a long enough body"}`,
		`{"form_id":"form-1","sender_email":"a@b.com","body":"a long enough body"}`,
		`{"form_id":"form-1","sender_name":"Alice","sender_email":"nope","body":"a long enough body"}`,
		`{"form_id":"form-1","sender_name":"Alice","sender_email":"a@b.com","body":"short"}`,
	}
	for _, body := range cases {
		req := httptest.NewRequest(http.MethodPost, "/api/invoices", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		router.ServeHTTP(response, req)
		if response.Code != http.StatusBadRequest {
			t.Fatalf("status %d: %s", response.Code, response.Body.String())
		}
	}
	if calls != 0 {
		t.Fatalf("provider called %d times for invalid payloads", calls)
	}
}

func TestInvoiceStatusEndpoint(t *testing.T) {
	db, router := newSprint2InvoiceAPI(t)

	if _, err := db.Exec(`
		INSERT INTO messages (id, form_id, sender_name, sender_email, body, status, created_at)
		VALUES ('message-1', 'form-1', 'Alice', 'a@b.com', 'a long enough body', 'pending', ?)
	`, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`
		INSERT INTO invoices (
			id, message_id, amount_sats, payment_request, payment_hash, status, created_at, expires_at
		) VALUES ('invoice-1', 'message-1', 5, 'lnbc1', 'hash-1', 'pending', ?, ?)
	`, time.Now().UTC(), time.Now().UTC().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}

	response := httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/invoices/invoice-1", nil))
	if response.Code != http.StatusOK {
		t.Fatalf("status %d: %s", response.Code, response.Body.String())
	}
	var status invoices.InvoiceStatusResponse
	if err := json.Unmarshal(response.Body.Bytes(), &status); err != nil {
		t.Fatal(err)
	}
	if status.Status != "pending" || status.PaidAt != nil {
		t.Fatalf("unexpected pending status: %+v", status)
	}

	if _, err := db.Exec(`UPDATE invoices SET status = 'paid', paid_at = ? WHERE id = 'invoice-1'`, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}

	response = httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/invoices/invoice-1", nil))
	if err := json.Unmarshal(response.Body.Bytes(), &status); err != nil {
		t.Fatal(err)
	}
	if status.Status != "paid" || status.PaidAt == nil {
		t.Fatalf("unexpected paid status: %+v", status)
	}

	response = httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/invoices/missing", nil))
	if response.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for missing invoice, got %d", response.Code)
	}
}
