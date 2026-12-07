package invoices

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"satgate/internal/forms"
	"satgate/internal/lightning"

	"github.com/gin-gonic/gin"
)

func newTestInvoiceHandler(t *testing.T) (*gin.Engine, *Repository) {
	t.Helper()

	return newTestInvoiceHandlerWithCreator(t, &stubInvoiceCreator{
		result: &lightning.InvoiceResult{
			PaymentRequest: "lnbc-handler-test",
			PaymentHash:    "hash-handler-test",
		},
	})
}

func newTestInvoiceHandlerWithCreator(t *testing.T, creator lightning.InvoiceCreator) (*gin.Engine, *Repository) {
	t.Helper()

	gin.SetMode(gin.TestMode)

	_, repository := newTestInvoiceRepository(t)
	service := NewServiceWithDependencies(
		repository,
		&stubFormLookup{
			formsByID: map[string]*forms.Form{
				"form-1": {ID: "form-1", OwnerID: "owner-1", AmountSats: 25},
			},
		},
		creator,
	)
	handler := NewHandler(service)

	router := gin.New()
	router.POST("/invoices", handler.Create)
	router.GET("/invoices/:id", handler.Get)
	router.POST("/invoices/:id/mock-pay", handler.MockPay)

	return router, repository
}

func TestHandlerCreateInvoiceSuccess(t *testing.T) {
	router, _ := newTestInvoiceHandler(t)

	body := `{
		"form_id": "form-1",
		"sender_name": "Alice",
		"sender_email": "alice@example.com",
		"body": "Hello from the test suite!"
	}`
	request := httptest.NewRequest(http.MethodPost, "/invoices", strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()

	router.ServeHTTP(response, request)

	if response.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", response.Code, response.Body.String())
	}

	var res InvoiceResponse
	if err := json.Unmarshal(response.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if res.PaymentRequest != "lnbc-handler-test" {
		t.Fatalf("expected payment_request lnbc-handler-test, got %q", res.PaymentRequest)
	}
	if res.PaymentHash != "hash-handler-test" {
		t.Fatalf("expected payment_hash hash-handler-test, got %q", res.PaymentHash)
	}
	if res.InvoiceID != "hash-handler-test" || res.Status != "pending" || res.AmountSats != 25 {
		t.Fatalf("unexpected response fields: %+v", res)
	}
}

func TestHandlerCreateInvoiceValidationAndErrors(t *testing.T) {
	router, _ := newTestInvoiceHandler(t)

	// Invalid payload -> 400
	reqInvalid := httptest.NewRequest(http.MethodPost, "/invoices", strings.NewReader(`{"form_id":"form-1","sender_name":"","sender_email":"bad","body":"short"}`))
	reqInvalid.Header.Set("Content-Type", "application/json")
	recInvalid := httptest.NewRecorder()
	router.ServeHTTP(recInvalid, reqInvalid)
	if recInvalid.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d: %s", recInvalid.Code, recInvalid.Body.String())
	}

	// Missing form -> 404
	reqMissing := httptest.NewRequest(http.MethodPost, "/invoices", strings.NewReader(`{"form_id":"unknown","sender_name":"Alice","sender_email":"alice@example.com","body":"Valid message body here."}`))
	reqMissing.Header.Set("Content-Type", "application/json")
	recMissing := httptest.NewRecorder()
	router.ServeHTTP(recMissing, reqMissing)
	if recMissing.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d: %s", recMissing.Code, recMissing.Body.String())
	}

	// Upstream Blink failure -> 502
	errRouter, _ := newTestInvoiceHandlerWithCreator(t, &stubInvoiceCreator{err: errors.New("blink timeout")})
	reqErr := httptest.NewRequest(http.MethodPost, "/invoices", strings.NewReader(`{"form_id":"form-1","sender_name":"Alice","sender_email":"alice@example.com","body":"Valid message body here."}`))
	reqErr.Header.Set("Content-Type", "application/json")
	recErr := httptest.NewRecorder()
	errRouter.ServeHTTP(recErr, reqErr)
	if recErr.Code != http.StatusBadGateway {
		t.Fatalf("expected 502, got %d: %s", recErr.Code, recErr.Body.String())
	}
}

func TestHandlerGetInvoice(t *testing.T) {
	router, _ := newTestInvoiceHandler(t)

	request := httptest.NewRequest(http.MethodGet, "/invoices/invoice-1", nil)
	response := httptest.NewRecorder()

	router.ServeHTTP(response, request)

	if response.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", response.Code)
	}
}

func TestHandlerGetMissingInvoice(t *testing.T) {
	router, _ := newTestInvoiceHandler(t)

	request := httptest.NewRequest(http.MethodGet, "/invoices/missing", nil)
	response := httptest.NewRecorder()

	router.ServeHTTP(response, request)

	if response.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d", response.Code)
	}
}

func TestHandlerMockPay(t *testing.T) {
	router, repository := newTestInvoiceHandler(t)

	request := httptest.NewRequest(http.MethodPost, "/invoices/invoice-1/mock-pay", nil)
	response := httptest.NewRecorder()

	router.ServeHTTP(response, request)

	if response.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", response.Code, response.Body.String())
	}

	status, err := repository.GetStatus(request.Context(), "invoice-1")
	if err != nil {
		t.Fatal(err)
	}

	if status.Status != "paid" {
		t.Fatalf("expected paid, got %s", status.Status)
	}
}
