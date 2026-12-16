package lightning

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCreateInvoiceHandlesTopLevelGraphQLErrors(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"errors":[{"message":"insufficient balance"}]}`))
	}))
	defer server.Close()

	_, err := createInvoice(server.Client(), server.URL, "key", "wallet", 100, "memo")
	if err == nil || !strings.Contains(err.Error(), "insufficient balance") {
		t.Fatalf("expected top-level GraphQL error, got %v", err)
	}
}

func TestCreateInvoiceRejectsEmptyPaymentHash(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"data":{"lnInvoiceCreate":{"invoice":{"paymentRequest":"lnbc1","paymentHash":""}}}}`))
	}))
	defer server.Close()

	_, err := createInvoice(server.Client(), server.URL, "key", "wallet", 100, "memo")
	if err == nil || !strings.Contains(err.Error(), "empty payment hash") {
		t.Fatalf("expected empty payment hash error, got %v", err)
	}
}
