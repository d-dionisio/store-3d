package paymentprovider

import (
	"context"
	"errors"
	"testing"
	"time"

	domain "example.com/loja-3d/backend/internal/domain/payment"
)

func TestProviderOutcomesAndIdempotentResource(t *testing.T) {
	for _, tc := range []struct {
		outcome Outcome
		want    string
		wantErr error
	}{
		{Approve, "approved", nil}, {Reject, "rejected", nil}, {Pending, "pending", nil},
		{Duplicate, "approved", nil}, {Timeout, "", ErrSimulatedTimeout}, {CommunicationFailure, "", ErrSimulatedCommunication},
	} {
		t.Run(string(tc.outcome), func(t *testing.T) {
			p, err := New(tc.outcome, "local-test-webhook-key-only")
			if err != nil {
				t.Fatal(err)
			}
			request := domain.CreateRequest{IdempotencyKey: "key-unique", OrderReference: "order-1", AmountCents: 1299}
			first, firstErr := p.CreatePIX(context.Background(), request)
			if tc.wantErr != nil {
				if !errors.Is(firstErr, tc.wantErr) {
					t.Fatalf("error=%v, want %v", firstErr, tc.wantErr)
				}
				if p.SnapshotCount() != 0 {
					t.Fatal("failed provider call persisted a snapshot")
				}
				return
			}
			if firstErr != nil || first.Status != tc.want {
				t.Fatalf("snapshot=%+v error=%v", first, firstErr)
			}
			second, err := p.CreatePIX(context.Background(), request)
			if err != nil || second.ID != first.ID || p.Calls(request.IdempotencyKey) != 2 {
				t.Fatalf("duplicate response=%+v err=%v calls=%d", second, err, p.Calls(request.IdempotencyKey))
			}
		})
	}
}

func TestProviderCardRefundSnapshotAndWebhookSignature(t *testing.T) {
	p, err := New(Approve, "local-test-webhook-key-only")
	if err != nil {
		t.Fatal(err)
	}
	card, err := p.CreateCard(context.Background(), domain.CreateCardRequest{IdempotencyKey: "card-key", OrderReference: "order-card", AmountCents: 2000})
	if err != nil || card.Status != "approved" {
		t.Fatalf("card=%+v err=%v", card, err)
	}
	if err = p.SetRefund(card.ID, 700); err != nil {
		t.Fatal(err)
	}
	snapshot, err := p.GetPayment(context.Background(), card.ID)
	if err != nil || snapshot.RefundedCents != 700 || snapshot.UpdatedAt == nil {
		t.Fatalf("refund snapshot=%+v err=%v", snapshot, err)
	}
	if err = p.SetRefund(card.ID, 2001); err == nil {
		t.Fatal("refund larger than payment accepted")
	}

	stamp := time.UnixMilli(1790000000123)
	sig := p.SignWebhook(card.ID, "request-local", stamp)
	if !p.ValidateWebhook(sig, "request-local", card.ID) {
		t.Fatal("valid local webhook signature rejected")
	}
	if p.ValidateWebhook(sig, "other-request", card.ID) || p.ValidateWebhook(sig, "request-local", "other-resource") {
		t.Fatal("signature was not bound to both request and resource identity")
	}
	parsed, ok := p.WebhookSignatureTimestamp(sig)
	if !ok || !parsed.Equal(stamp.UTC()) {
		t.Fatalf("timestamp=%v ok=%v", parsed, ok)
	}
}

func TestProviderRejectsInvalidConfigAndHonorsContext(t *testing.T) {
	if _, err := New(Outcome("unknown"), "local-test-webhook-key-only"); err == nil {
		t.Fatal("unknown outcome accepted")
	}
	p, err := New(Pending, "local-test-webhook-key-only")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err = p.CreatePIX(ctx, domain.CreateRequest{IdempotencyKey: "key", OrderReference: "order", AmountCents: 1}); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled context error=%v", err)
	}
}
