package invoices

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"satgate/internal/forms"
	"satgate/internal/lightning"
)

type stubFormLookup struct {
	formsByID map[string]*forms.Form
}

func (s *stubFormLookup) GetPublic(_ context.Context, id string) (*forms.Form, error) {
	form, ok := s.formsByID[id]
	if !ok {
		return nil, forms.ErrNotFound
	}
	return form, nil
}

type stubInvoiceCreator struct {
	result *lightning.InvoiceResult
	err    error
}

func (s *stubInvoiceCreator) CreateInvoice(_ context.Context, _ int64, _ string) (*lightning.InvoiceResult, error) {
	if s.err != nil {
		return nil, s.err
	}
	return s.result, nil
}

func TestServiceCreateWithBlinkMockServer(t *testing.T) {
	db, repository := newTestInvoiceRepository(t)

	blinkServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-API-KEY") != "blink-test-key" {
			t.Errorf("unexpected X-API-KEY: %s", r.Header.Get("X-API-KEY"))
		}

		var body struct {
			Variables struct {
				Input struct {
					WalletID string `json:"walletId"`
					Amount   int64  `json:"amount"`
					Memo     string `json:"memo"`
				} `json:"input"`
			} `json:"variables"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatalf("decode Blink request: %v", err)
		}
		if body.Variables.Input.WalletID != "blink-wallet-1" || body.Variables.Input.Amount != 25 {
			t.Fatalf("unexpected Blink input: %+v", body.Variables.Input)
		}

		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"data": {
				"lnInvoiceCreate": {
					"invoice": {
						"paymentRequest": "lnbc25mockblink",
						"paymentHash": "blink-hash-abc123"
					},
					"errors": []
				}
			}
		}`))
	}))
	defer blinkServer.Close()

	blinkClient := lightning.NewBlinkClient("blink-test-key", "blink-wallet-1", blinkServer.URL)
	blinkClient.HTTPClient = blinkServer.Client()

	service := NewServiceWithDependencies(
		repository,
		&stubFormLookup{
			formsByID: map[string]*forms.Form{
				"form-1": {ID: "form-1", OwnerID: "owner-1", AmountSats: 25},
			},
		},
		blinkClient,
	)

	res, err := service.Create(context.Background(), CreateInvoiceRequest{
		FormID:      "form-1",
		SenderName:  "Alice",
		SenderEmail: "alice@example.com",
		Body:        "Hello, please review this message.",
	})
	if err != nil {
		t.Fatalf("Create failed: %v", err)
	}

	if res.PaymentRequest != "lnbc25mockblink" || res.PaymentHash != "blink-hash-abc123" {
		t.Fatalf("unexpected invoice response: %+v", res)
	}
	if res.InvoiceID != "blink-hash-abc123" || res.AmountSats != 25 || res.Status != "pending" {
		t.Fatalf("unexpected invoice metadata: %+v", res)
	}

	var messageCount, invoiceCount int
	if err := db.QueryRow("SELECT COUNT(*) FROM messages WHERE id = ? AND payment_hash = ?", res.MessageID, res.PaymentHash).Scan(&messageCount); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow("SELECT COUNT(*) FROM invoices WHERE id = ? AND message_id = ?", res.InvoiceID, res.MessageID).Scan(&invoiceCount); err != nil {
		t.Fatal(err)
	}
	if messageCount != 1 || invoiceCount != 1 {
		t.Fatalf("expected 1 message and 1 invoice, got message=%d invoice=%d", messageCount, invoiceCount)
	}
}

func TestServiceCreateValidationAndErrors(t *testing.T) {
	db, repository := newTestInvoiceRepository(t)
	service := NewServiceWithDependencies(
		repository,
		&stubFormLookup{
			formsByID: map[string]*forms.Form{
				"form-1":        {ID: "form-1", OwnerID: "owner-1", AmountSats: 25},
				"form-no-owner": {ID: "form-no-owner", OwnerID: "", AmountSats: 25},
			},
		},
		&stubInvoiceCreator{err: errors.New("blink offline")},
	)

	invalidRequests := []CreateInvoiceRequest{
		{FormID: "", SenderName: "Alice", SenderEmail: "alice@example.com", Body: "Valid length body."},
		{FormID: "form-1", SenderName: "", SenderEmail: "alice@example.com", Body: "Valid length body."},
		{FormID: "form-1", SenderName: "Alice", SenderEmail: "invalid-email", Body: "Valid length body."},
		{FormID: "form-1", SenderName: "Alice", SenderEmail: "alice@example.com", Body: "short"},
	}

	for _, req := range invalidRequests {
		if _, err := service.Create(context.Background(), req); !errors.Is(err, ErrInvalidPayload) {
			t.Fatalf("expected ErrInvalidPayload for %+v, got %v", req, err)
		}
	}

	if _, err := service.Create(context.Background(), CreateInvoiceRequest{
		FormID:      "missing-form",
		SenderName:  "Alice",
		SenderEmail: "alice@example.com",
		Body:        "Valid length body.",
	}); !errors.Is(err, ErrFormNotFound) {
		t.Fatalf("expected ErrFormNotFound, got %v", err)
	}

	if _, err := service.Create(context.Background(), CreateInvoiceRequest{
		FormID:      "form-no-owner",
		SenderName:  "Alice",
		SenderEmail: "alice@example.com",
		Body:        "Valid length body.",
	}); !errors.Is(err, ErrFormOwnerMissing) {
		t.Fatalf("expected ErrFormOwnerMissing, got %v", err)
	}

	if _, err := service.Create(context.Background(), CreateInvoiceRequest{
		FormID:      "form-1",
		SenderName:  "Alice",
		SenderEmail: "alice@example.com",
		Body:        "Valid length body.",
	}); !errors.Is(err, ErrLightningProvider) {
		t.Fatalf("expected ErrLightningProvider, got %v", err)
	}

	var count int
	if err := db.QueryRow("SELECT COUNT(*) FROM messages").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("expected only initial fixture message row on failures, got %d", count)
	}
}

func TestServiceGetStatus(t *testing.T) {
	_, repository := newTestInvoiceRepository(t)
	service := NewService(repository)

	response, err := service.GetStatus(context.Background(), "invoice-1")
	if err != nil {
		t.Fatal(err)
	}

	if response.InvoiceID != "invoice-1" {
		t.Fatalf("expected invoice-1, got %s", response.InvoiceID)
	}
}

func TestServiceMarkPaid(t *testing.T) {
	db, repository := newTestInvoiceRepository(t)
	service := NewService(repository)

	preimage := "service-test-preimage"
	if err := service.MarkPaid(context.Background(), "invoice-1", &preimage); err != nil {
		t.Fatal(err)
	}

	var status string
	if err := db.QueryRow(
		"SELECT status FROM invoices WHERE id = ?",
		"invoice-1",
	).Scan(&status); err != nil {
		t.Fatal(err)
	}

	if status != "paid" {
		t.Fatalf("expected paid, got %s", status)
	}
}
