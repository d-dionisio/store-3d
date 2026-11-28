package privilegetest

import (
	"context"
	"encoding/base64"
	"net/http"
	"strings"
	"testing"
	"time"

	"example.com/loja-3d/backend/internal/infrastructure/mail"
)

const outboxRunID = "f47ac10b-58cc-4372-a567-0e02b2c3d479"
const outboxMessageID = "f47ac10b-58cc-4372-a567-0e02b2c3d480"

type outboxJourneyFake struct {
	item         mail.Item
	state        mail.RunOwnedState
	claimed      []string
	sent, failed int
}

func (f *outboxJourneyFake) EnqueueRunOwned(_ context.Context, _, _, kind string, _ mail.TemplateData) (string, error) {
	f.item.ID = outboxMessageID
	f.item.Kind = kind
	f.item.Idempotency = "privilege-test/" + outboxRunID + "/k"
	return f.item.ID, nil
}
func (f *outboxJourneyFake) ClaimRunOwned(_ context.Context, run string, ids []string) ([]mail.Item, error) {
	f.claimed = append([]string(nil), ids...)
	if run != outboxRunID || len(ids) != 1 || ids[0] != f.item.ID {
		return nil, nil
	}
	f.item.Attempts = 1
	f.state = mail.RunOwnedState{Status: "processing", Attempts: 1}
	return []mail.Item{f.item}, nil
}
func (f *outboxJourneyFake) Sent(_ context.Context, id, providerID string) error {
	f.sent++
	f.state.Status = "sent"
	f.state.ProviderMessageID = providerID
	return nil
}
func (f *outboxJourneyFake) Failed(_ context.Context, item mail.Item, code string, permanent bool) error {
	f.failed++
	f.state.LastErrorCode = code
	if permanent {
		f.state.Status = "failed"
	} else {
		f.state.Status = "retry"
	}
	return nil
}
func (f *outboxJourneyFake) RunOwnedMessageState(_ context.Context, _, _ string) (mail.RunOwnedState, error) {
	return f.state, nil
}
func (f *outboxJourneyFake) RunOwnedProviderMessageExists(_ context.Context, run, provider string) (bool, error) {
	return run == outboxRunID && provider == f.state.ProviderMessageID, nil
}

func TestRunOwnedOutboxJourneyUsesExactMessageAndVerifiesTransitions(t *testing.T) {
	fake := &outboxJourneyFake{}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/api/v1/webhooks/resend" {
			t.Errorf("unexpected local webhook route %s %s", r.Method, r.URL.Path)
		}
		if strings.Contains(r.URL.RawQuery, "secret") {
			t.Error("unexpected query")
		}
		fake.state.Status = "delivered"
		w.WriteHeader(http.StatusOK)
	})
	journey, err := NewRunOwnedOutboxJourney(outboxRunID, fake, handler)
	if err != nil {
		t.Fatal(err)
	}
	message, err := journey.Enqueue(context.Background(), "fixture@example.invalid", "order_confirmed", mail.TemplateData{Reference: "run-owned"})
	if err != nil {
		t.Fatal(err)
	}
	claim, err := journey.Claim(context.Background(), message)
	if err != nil || claim.ID != message.ID || len(fake.claimed) != 1 || fake.claimed[0] != message.ID {
		t.Fatalf("claim=%+v err=%v", claim, err)
	}
	if err = journey.MarkSent(context.Background(), claim, "provider_synthetic_1"); err != nil || fake.sent != 1 {
		t.Fatalf("sent err=%v calls=%d", err, fake.sent)
	}
	if err = journey.RecordProviderEvent(context.Background(), "event_synthetic_1", "provider_synthetic_1", "email.delivered"); err != nil {
		t.Fatal(err)
	}
}

func TestRunOwnedOutboxJourneyRefusesForeignClaimAndUnsafeFailure(t *testing.T) {
	fake := &outboxJourneyFake{item: mail.Item{ID: outboxMessageID, Idempotency: "other-run/key"}}
	journey, _ := NewRunOwnedOutboxJourney(outboxRunID, fake, http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	if _, err := journey.Claim(context.Background(), RunOwnedMail{ID: outboxMessageID}); err == nil {
		t.Fatal("foreign namespace accepted")
	}
	item := mail.Item{ID: outboxMessageID, Idempotency: "other-run/key", Attempts: 1}
	if err := journey.MarkFailed(context.Background(), item, "invalid code", true); err == nil || fake.failed != 0 {
		t.Fatal("unsafe or foreign failure transition reached outbox")
	}
}

func TestRunOwnedOutboxJourneyRejectsInvalidProviderEvent(t *testing.T) {
	journey, _ := NewRunOwnedOutboxJourney(outboxRunID, &outboxJourneyFake{}, http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("invalid event reached handler") }))
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := journey.RecordProviderEvent(ctx, "event-1", "provider-1", "unknown.event"); err == nil {
		t.Fatal("unknown provider event accepted")
	}
}

func TestOpenIndependentEmailOutboxRequiresItsOwnExplicitDSN(t *testing.T) {
	cipher, err := mail.NewOutboxCipher(base64.StdEncoding.EncodeToString(make([]byte, 32)), 1)
	if err != nil {
		t.Fatal("create test-only cipher")
	}
	lookup := func(string) (string, bool) { return "", false }
	if outbox, pool, err := OpenIndependentEmailOutbox(context.Background(), lookup, cipher); err == nil || outbox != nil || pool != nil {
		t.Fatal("independent worker opened without its dedicated DSN")
	}
}
