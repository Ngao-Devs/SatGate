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

	"satgate/internal/forms"
	"satgate/internal/invoices"
	"satgate/internal/lightning"
	"satgate/internal/messages"
	"satgate/internal/webhooks"

	"github.com/gin-gonic/gin"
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

	blinkServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-API-KEY") != "test-blink-api-key" {
			t.Fatalf("unexpected Blink X-API-KEY: %s", r.Header.Get("X-API-KEY"))
		}

		var payload struct {
			Variables struct {
				Input struct {
					WalletID string `json:"walletId"`
					Amount   int64  `json:"amount"`
					Memo     string `json:"memo"`
				} `json:"input"`
			} `json:"variables"`
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Fatalf("decode Blink payload: %v", err)
		}
		if payload.Variables.Input.WalletID != "test-blink-wallet-id" {
			t.Fatalf("unexpected walletId: %s", payload.Variables.Input.WalletID)
		}
		if payload.Variables.Input.Amount != 5 {
			t.Fatalf("unexpected Blink amount: %d", payload.Variables.Input.Amount)
		}

		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"data": {
				"lnInvoiceCreate": {
					"invoice": {
						"paymentRequest": "lnbc-test-payment-request",
						"paymentHash": "test-payment-hash"
					},
					"errors": []
				}
			}
		}`))
	}))

	blinkClient := lightning.NewBlinkClient(
		"test-blink-api-key",
		"test-blink-wallet-id",
		blinkServer.URL,
	)
	blinkClient.HTTPClient = blinkServer.Client()

	const webhookSecret = "test-webhook-secret"

	router := gin.New()
	registerRoutes(router, db, blinkClient, webhookSecret, "", true)

	t.Cleanup(func() {
		blinkServer.Close()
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
	if created.PaymentRequest != "lnbc-test-payment-request" {
		t.Fatalf("unexpected payment_request: %s", created.PaymentRequest)
	}
	if created.PaymentHash != "test-payment-hash" {
		t.Fatalf("unexpected payment_hash: %s", created.PaymentHash)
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
