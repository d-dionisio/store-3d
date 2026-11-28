package payment

import (
	"context"
	"errors"
	"testing"
	"time"

	domain "example.com/loja-3d/backend/internal/domain/payment"
)

type paymentLookupFake struct {
	payment domain.ProviderPayment
	id      string
	err     error
}

func (f *paymentLookupFake) GetPayment(_ context.Context, id string) (domain.ProviderPayment, error) {
	f.id = id
	return f.payment, f.err
}

type inboxReconcilerFake struct {
	disposition WebhookInboxDisposition
	item        domain.ClaimedWebhook
	payment     domain.ProviderPayment
	err         error
	calls       int
}

func (f *inboxReconcilerFake) ReconcileWebhookInbox(_ context.Context, item domain.ClaimedWebhook, payment domain.ProviderPayment) (WebhookInboxDisposition, error) {
	f.calls++
	f.item, f.payment = item, payment
	return f.disposition, f.err
}

type retryableLookupError struct{}

func (retryableLookupError) Error() string   { return "sanitized" }
func (retryableLookupError) Retryable() bool { return true }

func TestMercadoPagoInboxProcessorUsesAuthenticatedResourceAndAtomicReconciler(t *testing.T) {
	item := domain.ClaimedWebhook{ID: "inbox-id", Provider: "mercado_pago", ExternalResourceID: "ORD123456", LeaseToken: "lease", Payload: []byte(`{"status":"approved"}`)}
	provider := &paymentLookupFake{payment: domain.ProviderPayment{ID: item.ExternalResourceID, Status: "approved", Currency: "BRL", AmountCents: 1000, UpdatedAt: ptrTime(time.Now())}}
	repo := &inboxReconcilerFake{disposition: WebhookInboxProcessed}
	processor := NewMercadoPagoWebhookInboxProcessor(provider, repo)
	result, err := processor.ProcessWebhookInbox(context.Background(), item)
	if err != nil || result.Disposition != WebhookInboxProcessed || !result.CompletionHandled {
		t.Fatalf("result=%+v err=%v", result, err)
	}
	if provider.id != item.ExternalResourceID || repo.calls != 1 || repo.item.LeaseToken != item.LeaseToken || repo.payment.Status != "approved" {
		t.Fatal("processor did not pass authenticated resource and current lease to the atomic reconciler")
	}
}

func TestMercadoPagoInboxProcessorClassifiesProviderAndSnapshotFailures(t *testing.T) {
	baseItem := domain.ClaimedWebhook{ID: "inbox-id", Provider: "mercado_pago", ExternalResourceID: "ORD123456"}
	tests := []struct {
		name       string
		provider   paymentLookupFake
		reconciler inboxReconcilerFake
		want       WebhookInboxDisposition
		code       string
	}{
		{"transient provider", paymentLookupFake{err: retryableLookupError{}}, inboxReconcilerFake{}, WebhookInboxRetryable, "provider_unavailable"},
		{"permanent provider", paymentLookupFake{err: errors.New("not found")}, inboxReconcilerFake{}, WebhookInboxDeadLetter, "provider_lookup_rejected"},
		{"resource mismatch", paymentLookupFake{payment: domain.ProviderPayment{ID: "different"}}, inboxReconcilerFake{}, WebhookInboxDeadLetter, "resource_identity_mismatch"},
		{"amount mismatch", paymentLookupFake{payment: domain.ProviderPayment{ID: baseItem.ExternalResourceID}}, inboxReconcilerFake{err: ErrValueMismatch}, WebhookInboxDeadLetter, "payment_snapshot_mismatch"},
		{"same-time divergence", paymentLookupFake{payment: domain.ProviderPayment{ID: baseItem.ExternalResourceID}}, inboxReconcilerFake{err: ErrProviderSnapshotConflict}, WebhookInboxDeadLetter, "provider_snapshot_conflict"},
		{"missing ordering timestamp", paymentLookupFake{payment: domain.ProviderPayment{ID: baseItem.ExternalResourceID}}, inboxReconcilerFake{err: ErrProviderSnapshotUnordered}, WebhookInboxDeadLetter, "provider_timestamp_missing"},
		{"local payment not ready", paymentLookupFake{payment: domain.ProviderPayment{ID: baseItem.ExternalResourceID}}, inboxReconcilerFake{err: ErrNotFound}, WebhookInboxRetryable, "payment_not_ready"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			processor := NewMercadoPagoWebhookInboxProcessor(&tc.provider, &tc.reconciler)
			result, err := processor.ProcessWebhookInbox(context.Background(), baseItem)
			if err != nil || result.Disposition != tc.want || result.ErrorCode != tc.code || result.CompletionHandled {
				t.Fatalf("result=%+v err=%v", result, err)
			}
		})
	}
}

func ptrTime(value time.Time) *time.Time { return &value }
