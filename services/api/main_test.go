package main

import (
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"satgate/internal/database"
	"strings"
	"testing"
	"time"

	"satgate/internal/invoices"
	"satgate/internal/lightning"
	"satgate/internal/webhooks"

	"github.com/gin-gonic/gin"
	"satgate/internal/forms"
	"satgate/internal/messages"
	"satgate/internal/middleware"
)

func newTestAPI(t *testing.T) (*sql.DB, *gin.Engine) {
	t.Helper()

	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}

	if err := database.RunMigrations(db); err != nil {
		db.Close()
		t.Fatal(err)
	}

	now := time.Now().UTC()

	formFixtures := []struct {
		id      string
		ownerID string
		name    string
	}{
		{"form-owner-a", "owner-a", "Owner A Form"},
		{"form-owner-b", "owner-b", "Owner B Form"},
	}

	for _, form := range formFixtures {
		_, err := db.Exec(`
			INSERT INTO forms (id, owner_id, name, domain, amount_sats, created_at)
			VALUES (?, ?, ?, ?, ?, ?)
		`, form.id, form.ownerID, form.name, "localhost", 5, now)

		if err != nil {
			db.Close()
			t.Fatal(err)
		}
	}

	for _, formID := range []string{"form-owner-a", "form-owner-b"} {
		_, err := db.Exec(`
			INSERT INTO messages (
				id, owner_id, form_id, sender_name, sender_email,
				body, status, created_at, paid_at
			)
			VALUES (?, ?, ?, ?, ?, ?, 'paid', ?, ?)
		`,
			"message-"+formID,
			strings.TrimPrefix(formID, "form-"),
			formID,
			"Test Sender",
			"sender@example.com",
			"Test message",
			now,
			now,
		)

		if err != nil {
			db.Close()
			t.Fatal(err)
		}
	}

	formRepository := forms.NewRepository(db)
	formService := forms.NewService(formRepository)
	formHandler := forms.NewHandler(formService)

	messageRepository := messages.NewRepository(db)
	messageService := messages.NewService(messageRepository)
	messageHandler := messages.NewHandler(messageService)

	invoiceRepository := invoices.NewRepository(db)
	invoiceService := invoices.NewService(invoiceRepository)
	invoiceHandler := invoices.NewHandler(invoiceService)

	const webhookSecret = "test-webhook-secret"

	webhookRepository := webhooks.NewRepository(db)
	webhookService := webhooks.NewService(
		webhookRepository,
		invoiceService,
		webhookSecret,
	)
	webhookHandler := webhooks.NewHandler(webhookService)

	state := &AppState{
		DB:    db,
		Forms: formService,
		CreateLightningInvoice: func(
			apiKey string,
			walletID string,
			amountSats int64,
			memo string,
		) (*lightning.InvoiceResult, error) {
			return &lightning.InvoiceResult{
				PaymentRequest: "lnbc-test-payment-request",
				PaymentHash:    "test-payment-hash",
			}, nil
		},
	}

	router := gin.New()
	protected := router.Group("/api")
	protected.Use(middleware.Auth("", true))

	protected.GET("/forms", formHandler.List)
	protected.GET("/forms/:id", formHandler.Get)
	protected.PUT("/forms/:id", formHandler.Update)
	protected.DELETE("/forms/:id", formHandler.Delete)
	protected.GET("/messages", messageHandler.List)

	router.POST("/api/invoices", state.createInvoice)
	router.POST("/api/webhooks/lightning", webhookHandler.Handle)

	router.GET("/api/invoices/:id", invoiceHandler.Get)

	t.Cleanup(func() {
		db.Close()
	})

	return db, router
}

func performRequest(
	router *gin.Engine,
	method string,
	path string,
	body string,
	token string,
) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")

	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}

	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, req)

	return recorder
}

func TestOwnerCannotAccessAnotherOwnersForm(t *testing.T) {
	db, router := newTestAPI(t)

	// Owner A must not see Owner B's form.
	response := performRequest(
		router, http.MethodGet, "/api/forms", "", "mock-owner-owner-a",
	)

	if response.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", response.Code)
	}

	var formList []forms.Form
	if err := json.Unmarshal(response.Body.Bytes(), &formList); err != nil {
		t.Fatal(err)
	}

	if len(formList) != 1 || formList[0].ID != "form-owner-a" {
		t.Fatalf("owner A received unexpected forms: %+v", formList)
	}

	// Owner A must not update Owner B's form.
	response = performRequest(
		router,
		http.MethodPut,
		"/api/forms/form-owner-b",
		`{"name":"Hijacked","domain":"localhost","amount_sats":10}`,
		"mock-owner-owner-a",
	)

	if response.Code != http.StatusNotFound {
		t.Fatalf("expected 404 updating another owner's form, got %d", response.Code)
	}

	// Owner A must not delete Owner B's form.
	response = performRequest(
		router,
		http.MethodDelete,
		"/api/forms/form-owner-b",
		"",
		"mock-owner-owner-a",
	)

	if response.Code != http.StatusNotFound {
		t.Fatalf("expected 404 deleting another owner's form, got %d", response.Code)
	}

	// Confirm Owner B's form still exists and was not modified.
	var name string
	err := db.QueryRow(
		"SELECT name FROM forms WHERE id = ?",
		"form-owner-b",
	).Scan(&name)

	if err != nil {
		t.Fatalf("owner B's form should still exist: %v", err)
	}

	if name != "Owner B Form" {
		t.Fatalf("owner B's form was modified: %s", name)
	}
}

func TestOwnerCanUpdateOwnForm(t *testing.T) {
	_, router := newTestAPI(t)

	response := performRequest(
		router,
		http.MethodPut,
		"/api/forms/form-owner-a",
		`{"name":"Updated Form","domain":"localhost","amount_sats":10}`,
		"mock-owner-owner-a",
	)

	if response.Code != http.StatusOK {
		t.Fatalf("expected 200 updating own form, got %d: %s",
			response.Code, response.Body.String())
	}

	var form forms.Form
	if err := json.Unmarshal(response.Body.Bytes(), &form); err != nil {
		t.Fatal(err)
	}

	if form.Name != "Updated Form" {
		t.Fatalf("expected updated form name, got %q", form.Name)
	}
}

func TestOwnerOnlySeesOwnPaidMessages(t *testing.T) {
	_, router := newTestAPI(t)

	response := performRequest(
		router,
		http.MethodGet,
		"/api/messages",
		"",
		"mock-owner-owner-a",
	)

	if response.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", response.Code)
	}

	var messageList []messages.Message
	if err := json.Unmarshal(response.Body.Bytes(), &messageList); err != nil {
		t.Fatal(err)
	}

	if len(messageList) != 1 {
		t.Fatalf("expected 1 message, got %d", len(messageList))
	}

	if messageList[0].FormID != "form-owner-a" {
		t.Fatalf("owner A received another owner's message: %+v", messageList[0])
	}
}

func TestInvoicePaymentCreditsOwnerBalance(t *testing.T) {
	db, router := newTestAPI(t)

	// 1. Create an invoice through the real API handler.
	invoiceResponse := performRequest(
		router,
		http.MethodPost,
		"/api/invoices",
		`{
            "form_id": "form-owner-a",
            "sender_name": "Test Sender",
            "sender_email": "sender@example.com",
            "body": "This is an end-to-end payment test."
        }`,
		"",
	)

	if invoiceResponse.Code != http.StatusOK {
		t.Fatalf(
			"expected invoice creation to return 200, got %d: %s",
			invoiceResponse.Code,
			invoiceResponse.Body.String(),
		)
	}

	var created invoices.InvoiceResponse
	if err := json.Unmarshal(invoiceResponse.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}

	if created.InvoiceID != "test-payment-hash" {
		t.Fatalf("unexpected invoice ID: %s", created.InvoiceID)
	}

	// 2. Confirm the pending message belongs to the form owner.
	var ownerID string
	var messageStatus string

	err := db.QueryRow(`
        SELECT owner_id, status
        FROM messages
        WHERE id = ?
    `, created.MessageID).Scan(&ownerID, &messageStatus)

	if err != nil {
		t.Fatal(err)
	}

	if ownerID != "owner-a" {
		t.Fatalf("expected message owner owner-a, got %s", ownerID)
	}

	if messageStatus != "pending" {
		t.Fatalf("expected pending message, got %s", messageStatus)
	}

	// 3. Build and sign a real payment webhook payload.
	paymentHash := "test-payment-hash"

	webhookPayload, err := json.Marshal(webhooks.LightningWebhook{
		InvoiceID:   created.InvoiceID,
		PaymentHash: &paymentHash,
		Status:      "paid",
	})
	if err != nil {
		t.Fatal(err)
	}

	mac := hmac.New(sha256.New, []byte("test-webhook-secret"))
	mac.Write(webhookPayload)

	webhookRequest := httptest.NewRequest(
		http.MethodPost,
		"/api/webhooks/lightning",
		strings.NewReader(string(webhookPayload)),
	)
	webhookRequest.Header.Set("Content-Type", "application/json")
	webhookRequest.Header.Set(
		"x-satgate-signature",
		hex.EncodeToString(mac.Sum(nil)),
	)
	webhookRequest.Header.Set("x-satgate-event-id", "e2e-event-1")

	webhookRecorder := httptest.NewRecorder()
	router.ServeHTTP(webhookRecorder, webhookRequest)

	if webhookRecorder.Code != http.StatusOK {
		t.Fatalf(
			"expected webhook to return 200, got %d: %s",
			webhookRecorder.Code,
			webhookRecorder.Body.String(),
		)
	}

	// 4. Confirm the message is now visible to its owner.
	messagesResponse := performRequest(
		router,
		http.MethodGet,
		"/api/messages",
		"",
		"mock-owner-owner-a",
	)

	if messagesResponse.Code != http.StatusOK {
		t.Fatalf(
			"expected messages endpoint to return 200, got %d",
			messagesResponse.Code,
		)
	}

	var messageList []messages.Message
	if err := json.Unmarshal(messagesResponse.Body.Bytes(), &messageList); err != nil {
		t.Fatal(err)
	}

	found := false

	for _, message := range messageList {
		if message.ID == created.MessageID {
			found = true

			if message.Status != "paid" {
				t.Fatalf("expected paid message, got %s", message.Status)
			}
		}
	}

	if !found {
		t.Fatal("newly paid message was not visible to its owner")
	}

	// 5. Confirm the form balance was credited exactly once.
	var balance int64

	if err := db.QueryRow(
		"SELECT sat_balance FROM forms WHERE id = ?",
		"form-owner-a",
	).Scan(&balance); err != nil {
		t.Fatal(err)
	}

	if balance != 5 {
		t.Fatalf("expected balance of 5 sats, got %d", balance)
	}
}
