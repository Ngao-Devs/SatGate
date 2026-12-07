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
	"github.com/golang-jwt/jwt/v5"
	"satgate/internal/forms"
	"satgate/internal/messages"
	"satgate/internal/middleware"
)

func newTestAPI(t *testing.T) (*sql.DB, *gin.Engine) {
	t.Helper()
	return newTestAPIWithAuth(t, "", true)
}

func newTestAPIWithAuth(t *testing.T, jwtSecret string, allowMockTokens bool) (*sql.DB, *gin.Engine) {
	t.Helper()

	gin.SetMode(gin.TestMode)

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

	const webhookSecret = "test-webhook-secret"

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

	router := newRouter(db, state, webhookSecret, jwtSecret, allowMockTokens)

	t.Cleanup(func() {
		db.Close()
	})

	return db, router
}

func signTestJWT(t *testing.T, secret, subject string, expiresAt time.Time) string {
	t.Helper()

	token := jwt.NewWithClaims(jwt.SigningMethodHS256, middleware.Claims{
		RegisteredClaims: jwt.RegisteredClaims{
			Subject:   subject,
			ExpiresAt: jwt.NewNumericDate(expiresAt),
		},
	})

	signed, err := token.SignedString([]byte(secret))
	if err != nil {
		t.Fatalf("sign test JWT: %v", err)
	}

	return signed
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

func TestFormsCRUDAndOwnerScopingWithJWT(t *testing.T) {
	const jwtSecret = "integration-jwt-secret"
	_, router := newTestAPIWithAuth(t, jwtSecret, false)

	ownerAToken := signTestJWT(t, jwtSecret, "owner-a", time.Now().Add(time.Hour))
	ownerBToken := signTestJWT(t, jwtSecret, "owner-b", time.Now().Add(time.Hour))

	// Create (POST /api/forms)
	createResp := performRequest(
		router,
		http.MethodPost,
		"/api/forms",
		`{"name":"JWT Created Form","domain":"jwt.example.com","amount_sats":42}`,
		ownerAToken,
	)
	if createResp.Code != http.StatusOK {
		t.Fatalf("POST /api/forms status = %d; want 200. Body: %s", createResp.Code, createResp.Body.String())
	}

	var created forms.Form
	if err := json.Unmarshal(createResp.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if created.ID == "" || created.Name != "JWT Created Form" || created.AmountSats != 42 {
		t.Fatalf("unexpected created form: %+v", created)
	}

	// Read list (GET /api/forms)
	listResp := performRequest(router, http.MethodGet, "/api/forms", "", ownerAToken)
	if listResp.Code != http.StatusOK {
		t.Fatalf("GET /api/forms status = %d; want 200", listResp.Code)
	}

	var ownerAForms []forms.Form
	if err := json.Unmarshal(listResp.Body.Bytes(), &ownerAForms); err != nil {
		t.Fatal(err)
	}
	foundCreated := false
	for _, f := range ownerAForms {
		if f.ID == "form-owner-b" {
			t.Fatal("owner A list included owner B's form")
		}
		if f.ID == created.ID {
			foundCreated = true
		}
	}
	if !foundCreated {
		t.Fatalf("created form %s missing from owner A list", created.ID)
	}

	// Read single (GET /api/forms/:id) - owner allowed, other owner rejected
	getResp := performRequest(router, http.MethodGet, "/api/forms/"+created.ID, "", ownerAToken)
	if getResp.Code != http.StatusOK {
		t.Fatalf("GET /api/forms/%s status = %d; want 200", created.ID, getResp.Code)
	}

	otherGetResp := performRequest(router, http.MethodGet, "/api/forms/"+created.ID, "", ownerBToken)
	if otherGetResp.Code != http.StatusNotFound {
		t.Fatalf("owner B GET /api/forms/%s status = %d; want 404", created.ID, otherGetResp.Code)
	}

	// Update (PUT /api/forms/:id) - other owner rejected, owner allowed
	otherUpdateResp := performRequest(
		router,
		http.MethodPut,
		"/api/forms/"+created.ID,
		`{"name":"Hijacked","domain":"evil.example.com","amount_sats":50}`,
		ownerBToken,
	)
	if otherUpdateResp.Code != http.StatusNotFound {
		t.Fatalf("owner B PUT /api/forms/%s status = %d; want 404", created.ID, otherUpdateResp.Code)
	}

	updateResp := performRequest(
		router,
		http.MethodPut,
		"/api/forms/"+created.ID,
		`{"name":"JWT Updated Form","domain":"updated.example.com","amount_sats":1}`,
		ownerAToken,
	)
	if updateResp.Code != http.StatusOK {
		t.Fatalf("PUT /api/forms/%s status = %d; want 200. Body: %s", created.ID, updateResp.Code, updateResp.Body.String())
	}

	var updated forms.Form
	if err := json.Unmarshal(updateResp.Body.Bytes(), &updated); err != nil {
		t.Fatal(err)
	}
	if updated.Name != "JWT Updated Form" || updated.AmountSats != 1 {
		t.Fatalf("unexpected updated form: %+v", updated)
	}

	// Delete (DELETE /api/forms/:id) - other owner rejected, owner allowed
	otherDeleteResp := performRequest(router, http.MethodDelete, "/api/forms/"+created.ID, "", ownerBToken)
	if otherDeleteResp.Code != http.StatusNotFound {
		t.Fatalf("owner B DELETE /api/forms/%s status = %d; want 404", created.ID, otherDeleteResp.Code)
	}

	deleteResp := performRequest(router, http.MethodDelete, "/api/forms/"+created.ID, "", ownerAToken)
	if deleteResp.Code != http.StatusNoContent {
		t.Fatalf("DELETE /api/forms/%s status = %d; want 204", created.ID, deleteResp.Code)
	}

	afterDeleteResp := performRequest(router, http.MethodGet, "/api/forms/"+created.ID, "", ownerAToken)
	if afterDeleteResp.Code != http.StatusNotFound {
		t.Fatalf("GET after delete status = %d; want 404", afterDeleteResp.Code)
	}
}

func TestFormsRejectsUnauthenticatedAndInvalidJWT(t *testing.T) {
	const jwtSecret = "integration-jwt-secret"
	_, router := newTestAPIWithAuth(t, jwtSecret, false)

	expiredToken := signTestJWT(t, jwtSecret, "owner-a", time.Now().Add(-time.Hour))
	wrongSecretToken := signTestJWT(t, "wrong-secret", "owner-a", time.Now().Add(time.Hour))

	tokens := []struct {
		name  string
		token string
	}{
		{"missing", ""},
		{"malformed", "not-a-jwt"},
		{"expired", expiredToken},
		{"wrong_secret", wrongSecretToken},
		{"mock_in_production", "mock-owner-owner-a"},
	}

	endpoints := []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodGet, "/api/forms", ""},
		{http.MethodGet, "/api/forms/form-owner-a", ""},
		{http.MethodPost, "/api/forms", `{"name":"Test","domain":"example.com","amount_sats":10}`},
		{http.MethodPut, "/api/forms/form-owner-a", `{"name":"Test","domain":"example.com","amount_sats":10}`},
		{http.MethodDelete, "/api/forms/form-owner-a", ""},
	}

	for _, tok := range tokens {
		for _, ep := range endpoints {
			resp := performRequest(router, ep.method, ep.path, ep.body, tok.token)
			if resp.Code != http.StatusUnauthorized {
				t.Fatalf("%s %s with %s token status = %d; want 401", ep.method, ep.path, tok.name, resp.Code)
			}
		}
	}
}

func TestFormsAmountSatsValidation(t *testing.T) {
	const jwtSecret = "integration-jwt-secret"
	_, router := newTestAPIWithAuth(t, jwtSecret, false)
	token := signTestJWT(t, jwtSecret, "owner-a", time.Now().Add(time.Hour))

	for _, amount := range []string{"0", "-1", "10001"} {
		body := `{"name":"Invalid","domain":"example.com","amount_sats":` + amount + `}`

		postResp := performRequest(router, http.MethodPost, "/api/forms", body, token)
		if postResp.Code != http.StatusBadRequest {
			t.Fatalf("POST amount=%s status = %d; want 400. Body: %s", amount, postResp.Code, postResp.Body.String())
		}

		putResp := performRequest(router, http.MethodPut, "/api/forms/form-owner-a", body, token)
		if putResp.Code != http.StatusBadRequest {
			t.Fatalf("PUT amount=%s status = %d; want 400. Body: %s", amount, putResp.Code, putResp.Body.String())
		}
	}

	for _, amount := range []string{"1", "10000"} {
		body := `{"name":"Valid","domain":"example.com","amount_sats":` + amount + `}`

		postResp := performRequest(router, http.MethodPost, "/api/forms", body, token)
		if postResp.Code != http.StatusOK {
			t.Fatalf("POST amount=%s status = %d; want 200. Body: %s", amount, postResp.Code, postResp.Body.String())
		}

		putResp := performRequest(router, http.MethodPut, "/api/forms/form-owner-a", body, token)
		if putResp.Code != http.StatusOK {
			t.Fatalf("PUT amount=%s status = %d; want 200. Body: %s", amount, putResp.Code, putResp.Body.String())
		}
	}
}
