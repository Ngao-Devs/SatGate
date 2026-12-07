package invoices

import (
	"context"
	"errors"
	"fmt"
	"net/mail"
	"strings"
	"time"

	"satgate/internal/forms"
	"satgate/internal/lightning"

	"github.com/google/uuid"
)

const defaultInvoiceTTL = 24 * time.Hour

var (
	ErrInvalidPayload    = errors.New("invalid invoice payload")
	ErrFormNotFound      = errors.New("form not found")
	ErrFormOwnerMissing  = errors.New("form owner is missing")
	ErrLightningProvider = errors.New("lightning invoice creation failed")
)

// FormLookup loads a form configuration for public invoice creation.
type FormLookup interface {
	GetPublic(ctx context.Context, id string) (*forms.Form, error)
}

type Service struct {
	repository *Repository
	forms      FormLookup
	creator    lightning.InvoiceCreator
}

func NewService(repository *Repository) *Service {
	return &Service{repository: repository}
}

// NewServiceWithDependencies constructs an invoice Service with form lookup and Lightning provider dependencies.
func NewServiceWithDependencies(
	repository *Repository,
	forms FormLookup,
	creator lightning.InvoiceCreator,
) *Service {
	return &Service{
		repository: repository,
		forms:      forms,
		creator:    creator,
	}
}

// Create validates a visitor message, creates a Blink Lightning invoice, and persists both atomically.
func (s *Service) Create(ctx context.Context, req CreateInvoiceRequest) (*InvoiceResponse, error) {
	if err := validateCreateRequest(req); err != nil {
		return nil, fmt.Errorf("%w: %s", ErrInvalidPayload, err.Error())
	}

	if s.forms == nil || s.creator == nil {
		return nil, errors.New("invoice creation dependencies are not configured")
	}

	formID := strings.TrimSpace(req.FormID)
	senderName := strings.TrimSpace(req.SenderName)
	senderEmail := strings.TrimSpace(req.SenderEmail)
	body := strings.TrimSpace(req.Body)

	form, err := s.forms.GetPublic(ctx, formID)
	if err != nil {
		if errors.Is(err, forms.ErrNotFound) {
			return nil, ErrFormNotFound
		}
		return nil, fmt.Errorf("lookup form: %w", err)
	}

	if strings.TrimSpace(form.OwnerID) == "" {
		return nil, ErrFormOwnerMissing
	}
	if form.AmountSats <= 0 {
		return nil, fmt.Errorf("%w: form amount_sats must be positive", ErrInvalidPayload)
	}

	memo := fmt.Sprintf("SatGate message from %s", senderName)

	lnInvoice, err := s.creator.CreateInvoice(ctx, form.AmountSats, memo)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrLightningProvider, err)
	}

	messageID := uuid.NewString()
	now := time.Now().UTC()
	expiresAt := now.Add(defaultInvoiceTTL)
	invoiceID := lnInvoice.PaymentHash

	err = s.repository.CreateWithMessage(
		ctx,
		PendingMessageRecord{
			ID:          messageID,
			OwnerID:     form.OwnerID,
			FormID:      formID,
			SenderName:  senderName,
			SenderEmail: senderEmail,
			Body:        body,
			PaymentHash: lnInvoice.PaymentHash,
			CreatedAt:   now,
		},
		InvoiceRecord{
			ID:             invoiceID,
			MessageID:      messageID,
			AmountSats:     form.AmountSats,
			PaymentRequest: lnInvoice.PaymentRequest,
			PaymentHash:    lnInvoice.PaymentHash,
			CreatedAt:      now,
			ExpiresAt:      expiresAt,
		},
	)
	if err != nil {
		return nil, err
	}

	return &InvoiceResponse{
		InvoiceID:      invoiceID,
		MessageID:      messageID,
		PaymentRequest: lnInvoice.PaymentRequest,
		PaymentHash:    lnInvoice.PaymentHash,
		AmountSats:     form.AmountSats,
		Status:         "pending",
		ExpiresAt:      expiresAt,
	}, nil
}

func (s *Service) GetStatus(ctx context.Context, invoiceID string) (*InvoiceStatusResponse, error) {
	return s.repository.GetStatus(ctx, invoiceID)
}

func (s *Service) MarkPaid(ctx context.Context, invoiceID string, preimage *string) error {
	return s.repository.MarkPaid(ctx, invoiceID, preimage)
}

func validateCreateRequest(req CreateInvoiceRequest) error {
	if strings.TrimSpace(req.FormID) == "" {
		return errors.New("form_id is required")
	}
	if strings.TrimSpace(req.SenderName) == "" {
		return errors.New("sender_name is required")
	}

	email := strings.TrimSpace(req.SenderEmail)
	if email == "" {
		return errors.New("a valid sender_email is required")
	}
	addr, err := mail.ParseAddress(email)
	if err != nil || addr.Address != email || !strings.Contains(email, "@") {
		return errors.New("a valid sender_email is required")
	}

	if len(strings.TrimSpace(req.Body)) < 10 {
		return errors.New("message body must be at least 10 characters")
	}

	return nil
}
