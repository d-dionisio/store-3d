package paymentprovider

import (
	"context"
	"testing"
	"time"

	appayment "example.com/loja-3d/backend/internal/application/payment"
	domain "example.com/loja-3d/backend/internal/domain/payment"
)

// This test composes the real application service with the deterministic
// provider. Only the persistence port is local; PostgreSQL composition remains
// an integration-test responsibility.
func TestRealPaymentServiceWithLocalProvider(t *testing.T) {
	provider, err := New(Approve, "privilege-test-webhook-secret")
	if err != nil {
		t.Fatal(err)
	}
	repo := &paymentRepositoryStub{}
	service := appayment.New(repo, provider, 15*time.Minute)

	first, err := service.CreatePIX(context.Background(), "synthetic-customer", "synthetic-order")
	if err != nil {
		t.Fatalf("CreatePIX: %v", err)
	}
	if first.Status != "approved" || repo.completions != 1 || provider.Calls(repo.request.IdempotencyKey) != 1 {
		t.Fatalf("unexpected first result: status=%q completions=%d provider_calls=%d", first.Status, repo.completions, provider.Calls(repo.request.IdempotencyKey))
	}

	second, err := service.CreatePIX(context.Background(), "synthetic-customer", "synthetic-order")
	if err != nil || second.AttemptID != first.AttemptID || provider.Calls(repo.request.IdempotencyKey) != 1 {
		t.Fatalf("idempotent retry changed provider call or attempt: first=%+v second=%+v calls=%d err=%v", first, second, provider.Calls(repo.request.IdempotencyKey), err)
	}
}

type paymentRepositoryStub struct {
	request     domain.CreateRequest
	stored      *domain.PIX
	completions int
}

func (r *paymentRepositoryStub) ReservePIX(_ context.Context, _, _ string, _ time.Time) (domain.CreateRequest, *domain.PIX, error) {
	if r.stored != nil {
		return domain.CreateRequest{}, r.stored, nil
	}
	if r.request.IdempotencyKey == "" {
		r.request = domain.CreateRequest{AttemptID: "synthetic-attempt", IdempotencyKey: "synthetic-idempotency-key-0001", OrderReference: "synthetic-order", AmountCents: 4990}
	}
	return r.request, nil, nil
}

func (r *paymentRepositoryStub) CompletePIX(_ context.Context, request domain.CreateRequest, result domain.ProviderPayment) (domain.PIX, error) {
	r.completions++
	pix := domain.PIX{AttemptID: request.AttemptID, Status: result.Status, AmountCents: result.AmountCents}
	r.stored = &pix
	return pix, nil
}

func (*paymentRepositoryStub) ReserveCard(context.Context, string, string, domain.CardInput) (domain.CreateCardRequest, *domain.Card, error) {
	return domain.CreateCardRequest{}, nil, nil
}

func (*paymentRepositoryStub) CompleteCard(context.Context, domain.CreateCardRequest, domain.ProviderPayment) (domain.Card, error) {
	return domain.Card{}, nil
}

func (*paymentRepositoryStub) FailAttempt(context.Context, string, string) error { return nil }

func (*paymentRepositoryStub) Status(context.Context, string, string) (domain.Status, error) {
	return domain.Status{}, nil
}
