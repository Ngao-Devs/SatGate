package forms

import (
	"context"
	"errors"
	"testing"
)

func newFormsTestService(t *testing.T) *Service {
	t.Helper()
	return NewService(newFormsTestRepository(t))
}

func TestServiceCreateTrimsInput(t *testing.T) {
	service := newFormsTestService(t)

	form, err := service.Create(context.Background(), "owner-a", CreateFormRequest{
		Name:       "  Contact form  ",
		Domain:     "  example.com  ",
		AmountSats: 100,
	})
	if err != nil {
		t.Fatal(err)
	}

	if form.Name != "Contact form" {
		t.Errorf("name = %q; want Contact form", form.Name)
	}
	if form.Domain != "example.com" {
		t.Errorf("domain = %q; want example.com", form.Domain)
	}
	if form.ID == "" {
		t.Error("expected generated form ID")
	}
	if form.CreatedAt.IsZero() {
		t.Error("expected creation timestamp")
	}
	if form.MinAmountSats != 5 {
		t.Errorf("minimum amount = %d; want default 5", form.MinAmountSats)
	}
}

func TestServiceCreateRejectsInvalidInput(t *testing.T) {
	tests := []struct {
		name    string
		request CreateFormRequest
		wantErr error
	}{
		{
			name: "missing name",
			request: CreateFormRequest{
				Domain: "example.com", AmountSats: 100,
			},
			wantErr: ErrInvalidName,
		},
		{
			name: "missing domain",
			request: CreateFormRequest{
				Name: "Contact form", AmountSats: 100,
			},
			wantErr: ErrInvalidDomain,
		},
		{
			name: "amount below minimum",
			request: CreateFormRequest{
				Name: "Contact form", Domain: "example.com", AmountSats: 0,
			},
			wantErr: ErrInvalidAmount,
		},
		{
			name: "amount above maximum",
			request: CreateFormRequest{
				Name: "Contact form", Domain: "example.com", AmountSats: 10001,
			},
			wantErr: ErrInvalidAmount,
		},
		{
			name: "minimum amount below allowed range",
			request: CreateFormRequest{
				Name: "Contact form", Domain: "example.com",
				AmountSats: 100, MinAmountSats: int64Ptr(-1),
			},
			wantErr: ErrInvalidMinAmount,
		},
		{
			name: "minimum amount above allowed range",
			request: CreateFormRequest{
				Name: "Contact form", Domain: "example.com",
				AmountSats: 100, MinAmountSats: int64Ptr(10001),
			},
			wantErr: ErrInvalidMinAmount,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			service := newFormsTestService(t)

			_, err := service.Create(context.Background(), "owner-a", tt.request)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("got error %v; want %v", err, tt.wantErr)
			}
		})
	}
}

func TestServiceUpdate(t *testing.T) {
	service := newFormsTestService(t)
	ctx := context.Background()

	created, err := service.Create(ctx, "owner-a", CreateFormRequest{
		Name: "Original", Domain: "example.com", AmountSats: 100,
	})
	if err != nil {
		t.Fatal(err)
	}

	updated, err := service.Update(ctx, "owner-a", created.ID, UpdateFormRequest{
		Name: "  Updated  ", Domain: "  updated.example.com  ",
		AmountSats: 250, MinAmountSats: int64Ptr(25),
	})
	if err != nil {
		t.Fatal(err)
	}

	if updated.Name != "Updated" || updated.Domain != "updated.example.com" || updated.AmountSats != 250 {
		t.Fatalf("unexpected updated form: %+v", updated)
	}
	if updated.MinAmountSats != 25 {
		t.Errorf("minimum amount = %d; want 25", updated.MinAmountSats)
	}
}

func TestServiceUpdateCannotChangeAnotherOwnersForm(t *testing.T) {
	service := newFormsTestService(t)
	ctx := context.Background()

	created, err := service.Create(ctx, "owner-a", CreateFormRequest{
		Name: "Original", Domain: "example.com", AmountSats: 100,
	})
	if err != nil {
		t.Fatal(err)
	}

	_, err = service.Update(ctx, "owner-b", created.ID, UpdateFormRequest{
		Name: "Hijacked", Domain: "attacker.example.com", AmountSats: 200,
	})
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("got error %v; want ErrNotFound", err)
	}
}

func TestServiceDelete(t *testing.T) {
	service := newFormsTestService(t)
	ctx := context.Background()

	created, err := service.Create(ctx, "owner-a", CreateFormRequest{
		Name: "To delete", Domain: "example.com", AmountSats: 100,
	})
	if err != nil {
		t.Fatal(err)
	}

	if err := service.Delete(ctx, "owner-a", created.ID); err != nil {
		t.Fatal(err)
	}

	_, err = service.GetPublic(ctx, created.ID)
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("got error %v; want ErrNotFound", err)
	}
}

func TestServiceCreateBoundaryAmountsAndDefaults(t *testing.T) {
	service := newFormsTestService(t)
	ctx := context.Background()

	minForm, err := service.Create(ctx, "owner-a", CreateFormRequest{
		Name: "Minimum sats", Domain: "example.com", AmountSats: 1,
	})
	if err != nil {
		t.Fatalf("expected amount_sats=1 to succeed: %v", err)
	}
	if minForm.MinAmountSats != 1 {
		t.Errorf("min_amount_sats = %d; want 1", minForm.MinAmountSats)
	}

	maxForm, err := service.Create(ctx, "owner-a", CreateFormRequest{
		Name: "Maximum sats", Domain: "example.com", AmountSats: 10000,
	})
	if err != nil {
		t.Fatalf("expected amount_sats=10000 to succeed: %v", err)
	}
	if maxForm.MinAmountSats != 5 {
		t.Errorf("min_amount_sats = %d; want default 5", maxForm.MinAmountSats)
	}
}

func TestServiceUpdateLowersMinAmountWhenOmitted(t *testing.T) {
	service := newFormsTestService(t)
	ctx := context.Background()

	created, err := service.Create(ctx, "owner-a", CreateFormRequest{
		Name: "Original", Domain: "example.com", AmountSats: 100,
	})
	if err != nil {
		t.Fatal(err)
	}

	updated, err := service.Update(ctx, "owner-a", created.ID, UpdateFormRequest{
		Name: "Lowered", Domain: "example.com", AmountSats: 2,
	})
	if err != nil {
		t.Fatalf("expected lowering amount_sats to 2 without min_amount_sats to succeed: %v", err)
	}
	if updated.MinAmountSats != 2 {
		t.Errorf("min_amount_sats = %d; want 2", updated.MinAmountSats)
	}

	_, err = service.Update(ctx, "owner-a", created.ID, UpdateFormRequest{
		Name: "Invalid min", Domain: "example.com", AmountSats: 2, MinAmountSats: int64Ptr(5),
	})
	if !errors.Is(err, ErrInvalidMinAmount) {
		t.Fatalf("got error %v; want ErrInvalidMinAmount", err)
	}
}

func TestServiceGetIsOwnerScoped(t *testing.T) {
	service := newFormsTestService(t)
	ctx := context.Background()

	created, err := service.Create(ctx, "owner-a", CreateFormRequest{
		Name: "Owned", Domain: "example.com", AmountSats: 50,
	})
	if err != nil {
		t.Fatal(err)
	}

	got, err := service.Get(ctx, "owner-a", created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != created.ID {
		t.Fatalf("got ID %q; want %q", got.ID, created.ID)
	}

	if _, err := service.Get(ctx, "owner-b", created.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("got error %v; want ErrNotFound", err)
	}
}

func int64Ptr(value int64) *int64 {
	return &value
}
