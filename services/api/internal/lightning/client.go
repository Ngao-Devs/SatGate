package lightning

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"time"
)

const blinkGraphQLEndpoint = "https://api.blink.sv/graphql"

type InvoiceResult struct {
	PaymentRequest string
	PaymentHash    string
}

func CreateInvoice(
	apiKey string,
	walletID string,
	amountSats int64,
	memo string,
) (*InvoiceResult, error) {
	return CreateInvoiceWithContext(context.Background(), apiKey, walletID, amountSats, memo)
}

// CreateInvoiceWithContext uses BLINK_API_URL when configured and a bounded
// HTTP client so provider calls cannot hang a request indefinitely.
func CreateInvoiceWithContext(
	ctx context.Context,
	apiKey string,
	walletID string,
	amountSats int64,
	memo string,
) (*InvoiceResult, error) {
	if apiKey == "" {
		return nil, fmt.Errorf("BLINK_API_KEY is not configured")
	}
	if walletID == "" {
		return nil, fmt.Errorf("BLINK_WALLET_ID is not configured")
	}
	if amountSats <= 0 {
		return nil, fmt.Errorf("amount must be positive")
	}

	endpoint := os.Getenv("BLINK_API_URL")
	if endpoint == "" {
		endpoint = blinkGraphQLEndpoint
	}

	return createInvoiceWithContext(
		ctx,
		&http.Client{Timeout: 10 * time.Second},
		endpoint,
		apiKey,
		walletID,
		amountSats,
		memo,
	)
}

func createInvoice(
	client *http.Client,
	endpoint string,
	apiKey string,
	walletID string,
	amountSats int64,
	memo string,
) (*InvoiceResult, error) {
	return createInvoiceWithContext(
		context.Background(),
		client,
		endpoint,
		apiKey,
		walletID,
		amountSats,
		memo,
	)
}

func createInvoiceWithContext(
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
		return nil, fmt.Errorf("blink error: %s", result.Errors[0].Message)
	}

	invoice := result.Data.LnInvoiceCreate.Invoice

	if len(result.Data.LnInvoiceCreate.Errors) > 0 {
		return nil, fmt.Errorf(
			"blink error: %s",
			result.Data.LnInvoiceCreate.Errors[0].Message,
		)
	}

	if invoice.PaymentRequest == "" {
		return nil, fmt.Errorf("blink returned empty invoice")
	}
	if invoice.PaymentHash == "" {
		return nil, fmt.Errorf("blink returned empty payment hash")
	}

	return &InvoiceResult{
		PaymentRequest: invoice.PaymentRequest,
		PaymentHash:    invoice.PaymentHash,
	}, nil
}
