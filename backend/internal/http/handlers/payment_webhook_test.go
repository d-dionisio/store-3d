package handlers

import (
	"context"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	paymentapp "example.com/loja-3d/backend/internal/application/payment"
	domain "example.com/loja-3d/backend/internal/domain/payment"
)

type webhookHandlerAuthenticator struct {
	valid  bool
	issued time.Time
}

func (a webhookHandlerAuthenticator) ValidateWebhook(string, string, string) bool { return a.valid }
func (a webhookHandlerAuthenticator) WebhookSignatureTimestamp(string) (time.Time, bool) {
	return a.issued, !a.issued.IsZero()
}

type webhookHandlerRepository struct {
	created bool
	err     error
	seen    int
	entry   domain.WebhookInboxDelivery
}

func (r *webhookHandlerRepository) ReceiveWebhook(_ context.Context, entry domain.WebhookInboxDelivery) (bool, error) {
	r.seen++
	r.entry = entry
	return r.created, r.err
}

func TestWebhookRequiresSignedQueryDataID(t *testing.T) {
	now := time.Now().UTC()
	repo := &webhookHandlerRepository{created: true}
	inbox := paymentapp.NewWebhookInboxService(webhookHandlerAuthenticator{valid: false, issued: now}, repo)
	handler := NewPaymentHandler(nil, nil, inbox)

	tests := []struct {
		name, target, body string
		wantStatus         int
	}{
		{name: "does not fall back to body data id", target: "/api/v1/webhooks/mercado-pago", body: `{"id":"event-1","type":"order","data":{"id":"ORD01"}}`, wantStatus: 400},
		{name: "does not accept legacy data_id alias", target: "/api/v1/webhooks/mercado-pago?data_id=ORD01", body: `{"data":{"id":"ORD01"}}`, wantStatus: 400},
		{name: "rejects duplicate query ids", target: "/api/v1/webhooks/mercado-pago?data.id=ORD01&data.id=ORD01", body: `{}`, wantStatus: 400},
		{name: "rejects query and body mismatch", target: "/api/v1/webhooks/mercado-pago?data.id=ORD01", body: `{"data":{"id":"ORD02"}}`, wantStatus: 400},
		{name: "rejects present but null body id", target: "/api/v1/webhooks/mercado-pago?data.id=ORD01", body: `{"data":{"id":null}}`, wantStatus: 400},
		{name: "invalid HMAC is rejected before persistence", target: "/api/v1/webhooks/mercado-pago?data.id=ORD01", body: `{"data":{}}`, wantStatus: 401},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			request := httptest.NewRequest("POST", test.target, strings.NewReader(test.body))
			request.Header.Set("X-Request-Id", "request-1")
			request.Header.Set("X-Signature", "signature")
			response := httptest.NewRecorder()
			handler.Webhook(response, request)
			if response.Code != test.wantStatus {
				t.Fatalf("status=%d want=%d", response.Code, test.wantStatus)
			}
			if repo.seen != 0 {
				t.Fatalf("invalid request reached persistence %d times", repo.seen)
			}
		})
	}
}

func TestWebhookAcknowledgesOnlyCommittedInboxReceipts(t *testing.T) {
	repo := &webhookHandlerRepository{created: true}
	inbox := paymentapp.NewWebhookInboxService(webhookHandlerAuthenticator{valid: true, issued: time.Now().UTC()}, repo)
	handler := NewPaymentHandler(nil, nil, inbox)
	request := func(body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "/api/v1/webhooks/mercado-pago?data.id=ORD01", strings.NewReader(body))
		r.Header.Set("X-Request-Id", "request-1")
		r.Header.Set("X-Signature", "signature")
		w := httptest.NewRecorder()
		handler.Webhook(w, r)
		return w
	}
	if response := request(`{"type":"order","data":{}}`); response.Code != 201 {
		t.Fatalf("new durable receipt status=%d want=201", response.Code)
	}
	if repo.seen != 1 || repo.entry.ExternalResourceID != "ORD01" || len(repo.entry.DeliveryKeyDigest) != 32 {
		t.Fatal("valid signed delivery was not mapped to the durable inbox record")
	}
	repo.created = false
	if response := request(`{"type":"order","data":{}}`); response.Code != 200 {
		t.Fatalf("duplicate receipt status=%d want=200", response.Code)
	}
	repo.err = paymentapp.ErrWebhookIdentityConflict
	if response := request(`{"type":"order","data":{}}`); response.Code != 409 {
		t.Fatalf("identity conflict status=%d want=409", response.Code)
	}
	repo.err = errors.New("database unavailable")
	if response := request(`{"type":"order","data":{}}`); response.Code != 503 {
		t.Fatalf("persistence failure status=%d want=503", response.Code)
	}
}

func TestWebhookWithoutInboxConfigurationFailsClosed(t *testing.T) {
	handler := NewPaymentHandler(nil, nil)
	request := httptest.NewRequest("POST", "/?data.id=ORD01", strings.NewReader(`{"data":{}}`))
	request.Header.Set("X-Request-Id", "request-1")
	request.Header.Set("X-Signature", "signature")
	response := httptest.NewRecorder()
	handler.Webhook(response, request)
	if response.Code != 503 {
		t.Fatalf("unconfigured inbox status=%d want=503", response.Code)
	}
}
