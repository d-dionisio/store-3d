package payment

import (
	"context"
	"errors"
	"testing"
	"time"

	domain "example.com/loja-3d/backend/internal/domain/payment"
)

type inboxTestAuthenticator struct {
	valid bool
	when  time.Time
}

func (a inboxTestAuthenticator) ValidateWebhook(string, string, string) bool { return a.valid }
func (a inboxTestAuthenticator) WebhookSignatureTimestamp(string) (time.Time, bool) {
	return a.when, !a.when.IsZero()
}

type inboxTestRepository struct {
	delivery domain.WebhookInboxDelivery
	created  bool
	err      error
	calls    int
}

func (r *inboxTestRepository) ReceiveWebhook(_ context.Context, delivery domain.WebhookInboxDelivery) (bool, error) {
	r.calls++
	r.delivery = delivery
	return r.created, r.err
}

func TestWebhookInboxServiceAuthenticatesBeforePersistence(t *testing.T) {
	validPayload := []byte(`{"type":"order"}`)
	tests := []struct {
		name string
		auth inboxTestAuthenticator
		w    domain.Webhook
		want error
	}{
		{name: "invalid HMAC", auth: inboxTestAuthenticator{valid: false, when: time.Now()}, w: domain.Webhook{ExternalPaymentID: "order-1", RequestID: "req-1", Signature: "bad", Payload: validPayload}, want: ErrInvalidWebhook},
		{name: "invalid timestamp", auth: inboxTestAuthenticator{valid: true}, w: domain.Webhook{ExternalPaymentID: "order-1", RequestID: "req-1", Signature: "invalid", Payload: validPayload}, want: ErrInvalidWebhook},
		{name: "missing resource", auth: inboxTestAuthenticator{valid: true, when: time.Now()}, w: domain.Webhook{RequestID: "req-1", Signature: "sig", Payload: validPayload}, want: ErrInvalidWebhook},
		{name: "invalid envelope", auth: inboxTestAuthenticator{valid: true, when: time.Now()}, w: domain.Webhook{ExternalPaymentID: "order-1", RequestID: "req-1", Signature: "sig", Payload: []byte(`[]`)}, want: ErrInvalidWebhook},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			repo := &inboxTestRepository{created: true}
			service := NewWebhookInboxService(test.auth, repo)
			if _, err := service.Receive(context.Background(), test.w); !errors.Is(err, test.want) {
				t.Fatalf("Receive error=%v want=%v", err, test.want)
			}
			if repo.calls != 0 {
				t.Fatal("invalid delivery reached persistence")
			}
		})
	}
}

func TestWebhookInboxServiceCreatesStableAuthenticatedIdentity(t *testing.T) {
	issuedAt := time.UnixMilli(1_800_000_000_000).UTC()
	repo := &inboxTestRepository{created: true}
	service := NewWebhookInboxService(inboxTestAuthenticator{valid: true, when: issuedAt}, repo)
	webhook := domain.Webhook{
		EventID: "untrusted-notification", EventType: "untrusted-type", ExternalPaymentID: "ORDER-1",
		RequestID: "request-1", Signature: "validated-signature", Payload: []byte(`{"data":{"id":"ORDER-1"}}`),
	}
	created, err := service.Receive(context.Background(), webhook)
	if err != nil || !created {
		t.Fatalf("created=%t err=%v", created, err)
	}
	first := repo.delivery
	if first.Provider != "mercado_pago" || first.ExternalResourceID != "ORDER-1" || first.SignatureTimestamp != issuedAt || first.NotificationID != webhook.EventID || first.EventType != webhook.EventType {
		t.Fatal("inbox record omitted authenticated timestamp or envelope metadata")
	}
	webhook.EventID = "different-untrusted-notification"
	webhook.EventType = "different-untrusted-type"
	if _, err = service.Receive(context.Background(), webhook); err != nil {
		t.Fatal(err)
	}
	if first.DeliveryKeyDigest != repo.delivery.DeliveryKeyDigest {
		t.Fatal("untrusted notification metadata changed authenticated delivery identity")
	}
}

func TestWebhookInboxServicePropagatesPersistenceFailureAndDuplicate(t *testing.T) {
	failure := errors.New("storage failure")
	repo := &inboxTestRepository{err: failure}
	service := NewWebhookInboxService(inboxTestAuthenticator{valid: true, when: time.Now()}, repo)
	w := domain.Webhook{ExternalPaymentID: "order-1", RequestID: "req-1", Signature: "sig", Payload: []byte(`{}`)}
	if _, err := service.Receive(context.Background(), w); !errors.Is(err, failure) {
		t.Fatalf("persistence error=%v want=%v", err, failure)
	}
	repo.err = nil
	repo.created = true
	if created, err := service.Receive(context.Background(), w); err != nil || !created {
		t.Fatalf("recovery receive created=%t err=%v", created, err)
	}
	repo.created = false
	if created, err := service.Receive(context.Background(), w); err != nil || created {
		t.Fatalf("duplicate receive created=%t err=%v", created, err)
	}
}

func TestWebhookDeliveryDigestUsesUnambiguousFields(t *testing.T) {
	first := webhookDeliveryDigest("mercado_pago", "ab", "c", 1_800_000_000_000)
	second := webhookDeliveryDigest("mercado_pago", "a", "bc", 1_800_000_000_000)
	if first == second {
		t.Fatal("length-delimited delivery fields produced an ambiguous digest")
	}
}
