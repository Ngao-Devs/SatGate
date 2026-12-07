package lightning

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
)

const (
	// DefaultBlinkEndpoint is Blink's production GraphQL endpoint.
	DefaultBlinkEndpoint = "https://api.blink.sv/graphql"
	defaultHTTPTimeout   = 10 * time.Second
)

// InvoiceResult contains the BOLT11 payment request and payment hash returned by a Lightning provider.
type InvoiceResult struct {
	PaymentRequest string
	PaymentHash    string
}

// InvoiceCreator abstracts Lightning invoice creation across providers and mocks.
type InvoiceCreator interface {
	CreateInvoice(ctx context.Context, amountSats int64, memo string) (*InvoiceResult, error)
}

// BlinkClient creates Lightning invoices via the Blink GraphQL API.
type BlinkClient struct {
	Endpoint   string
	APIKey     string
	WalletID   string
	HTTPClient *http.Client
}

// NewBlinkClient constructs a BlinkClient with sensible defaults for endpoint and HTTP timeout.
func NewBlinkClient(apiKey, walletID, endpoint string) *BlinkClient {
	trimmedEndpoint := strings.TrimSpace(endpoint)
	if trimmedEndpoint == "" {
		trimmedEndpoint = DefaultBlinkEndpoint
	}

	return &BlinkClient{
		Endpoint:   trimmedEndpoint,
		APIKey:     strings.TrimSpace(apiKey),
		WalletID:   strings.TrimSpace(walletID),
		HTTPClient: &http.Client{Timeout: defaultHTTPTimeout},
	}
}

// CreateInvoice requests a new BOLT11 Lightning invoice from Blink.
func (c *BlinkClient) CreateInvoice(ctx context.Context, amountSats int64, memo string) (*InvoiceResult, error) {
	if strings.TrimSpace(c.APIKey) == "" {
		return nil, errors.New("blink api key is not configured")
	}
	if strings.TrimSpace(c.WalletID) == "" {
		return nil, errors.New("blink wallet id is not configured")
	}
	if amountSats <= 0 {
		return nil, errors.New("invoice amount must be positive")
	}

	endpoint := strings.TrimSpace(c.Endpoint)
	if endpoint == "" {
		endpoint = DefaultBlinkEndpoint
	}

	httpClient := c.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{Timeout: defaultHTTPTimeout}
	}

	return createInvoice(ctx, httpClient, endpoint, c.APIKey, c.WalletID, amountSats, memo)
}

// MockClient generates deterministic-format mock Lightning invoices for development and testing.
type MockClient struct{}

// CreateInvoice generates a mock BOLT11-like invoice and 32-byte hex payment hash.
func (c *MockClient) CreateInvoice(_ context.Context, amountSats int64, _ string) (*InvoiceResult, error) {
	if amountSats <= 0 {
		return nil, errors.New("invoice amount must be positive")
	}

	sum := sha256.Sum256([]byte(uuid.NewString()))
	paymentHash := hex.EncodeToString(sum[:])

	return &InvoiceResult{
		PaymentRequest: fmt.Sprintf("lnbc%d1satgatemock%s", amountSats, paymentHash[:16]),
		PaymentHash:    paymentHash,
	}, nil
}

// CreateInvoice creates a Blink invoice using the default endpoint and background context.
func CreateInvoice(
	apiKey string,
	walletID string,
	amountSats int64,
	memo string,
) (*InvoiceResult, error) {
	return NewBlinkClient(apiKey, walletID, DefaultBlinkEndpoint).
		CreateInvoice(context.Background(), amountSats, memo)
}

func createInvoice(
	ctx context.Context,
	client *http.Client,
	endpoint string,
	apiKey string,
	walletID string,
	amountSats int64,
	memo string,
) (*InvoiceResult, error) {
	payload := map[string]any{
		"query": `
            mutation LnInvoiceCreate($input: LnInvoiceCreateInput!) {
                lnInvoiceCreate(input: $input) {
                    invoice {
                        paymentRequest
                        paymentHash
                    }
                    errors {
                        message
                    }
                }
            }
        `,
		"variables": map[string]any{
			"input": map[string]any{
				"walletId": walletID,
				"amount":   amountSats,
				"memo":     memo,
			},
		},
	}

	body, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}

	req, err := http.NewRequestWithContext(
		ctx,
		http.MethodPost,
		endpoint,
		bytes.NewReader(body),
	)
	if err != nil {
		return nil, err
	}

	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-API-KEY", apiKey)

	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("blink returned HTTP %s", resp.Status)
	}

	var result struct {
		Errors []struct {
			Message string `json:"message"`
		} `json:"errors"`
		Data struct {
			LnInvoiceCreate struct {
				Invoice struct {
					PaymentRequest string `json:"paymentRequest"`
					PaymentHash    string `json:"paymentHash"`
				} `json:"invoice"`
				Errors []struct {
					Message string `json:"message"`
				} `json:"errors"`
			} `json:"lnInvoiceCreate"`
		} `json:"data"`
	}

	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil, err
	}

	if len(result.Errors) > 0 {
		return nil, fmt.Errorf("blink graphql error: %s", result.Errors[0].Message)
	}

	if len(result.Data.LnInvoiceCreate.Errors) > 0 {
		return nil, fmt.Errorf(
			"blink error: %s",
			result.Data.LnInvoiceCreate.Errors[0].Message,
		)
	}

	invoice := result.Data.LnInvoiceCreate.Invoice
	if strings.TrimSpace(invoice.PaymentRequest) == "" {
		return nil, errors.New("blink returned empty invoice")
	}
	if strings.TrimSpace(invoice.PaymentHash) == "" {
		return nil, errors.New("blink returned empty payment hash")
	}

	return &InvoiceResult{
		PaymentRequest: invoice.PaymentRequest,
		PaymentHash:    invoice.PaymentHash,
	}, nil
}
