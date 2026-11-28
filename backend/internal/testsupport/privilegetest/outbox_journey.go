package privilegetest

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/jackc/pgx/v5/pgxpool"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"example.com/loja-3d/backend/internal/infrastructure/mail"
)

const localResendWebhookSecret = "privilege-test-only-resend-secret"

type RunOwnedOutboxPort interface {
	EnqueueRunOwned(context.Context, string, string, string, mail.TemplateData) (string, error)
	ClaimRunOwned(context.Context, string, []string) ([]mail.Item, error)
	Sent(context.Context, string, string) error
	Failed(context.Context, mail.Item, string, bool) error
	RunOwnedMessageState(context.Context, string, string) (mail.RunOwnedState, error)
	RunOwnedProviderMessageExists(context.Context, string, string) (bool, error)
}

type RunOwnedOutboxJourney struct {
	runID   string
	outbox  RunOwnedOutboxPort
	webhook http.Handler
	mu      sync.Mutex
	sent    map[string]string
}

type RunOwnedMail struct{ ID, Kind, Recipient string }
type RunOwnedClaim struct {
	ID, Kind string
	Attempts int
}

func NewRunOwnedOutboxJourney(runID string, outbox RunOwnedOutboxPort, webhook http.Handler) (*RunOwnedOutboxJourney, error) {
	if !validUUID.MatchString(runID) || outbox == nil || webhook == nil {
		return nil, errors.New("run-owned outbox journey is incomplete")
	}
	return &RunOwnedOutboxJourney{runID: runID, outbox: outbox, webhook: webhook, sent: make(map[string]string)}, nil
}

// NewRunOwnedOutboxJourneyForConnections binds the existing Outbox repository
// to the identity-validated Email Worker pool. The caller must provide the
// existing application cipher and the real Resend webhook handler; provider
// delivery remains in-process in this test journey.
func NewRunOwnedOutboxJourneyForConnections(runID string, connections *Connections, cipher *mail.OutboxCipher, webhook http.Handler) (*RunOwnedOutboxJourney, error) {
	if connections == nil || !connections.validated || connections.Runtime.EmailWorker == nil || cipher == nil {
		return nil, errors.New("email journey requires identity-validated Email Worker connection and cipher")
	}
	return NewRunOwnedOutboxJourney(runID, mail.NewOutbox(connections.Runtime.EmailWorker, cipher), webhook)
}

// OpenIndependentEmailOutbox opens a second, identity-validated Email Worker
// pool for claim concurrency tests. The caller owns and must close the pool.
func OpenIndependentEmailOutbox(ctx context.Context, lookup LookupEnv, cipher *mail.OutboxCipher) (*mail.Outbox, *pgxpool.Pool, error) {
	if lookup == nil || cipher == nil {
		return nil, nil, errors.New("independent email worker requires explicit DSN and cipher")
	}
	dsn, ok := lookup(identityEnv[EmailWorker])
	if !ok || dsn == "" {
		return nil, nil, errors.New("dedicated email worker DSN is required")
	}
	pool, err := OpenRuntimePool(ctx, dsn, EmailWorker)
	if err != nil {
		return nil, nil, errors.New("could not open an independent email worker pool")
	}
	return mail.NewOutbox(pool, cipher), pool, nil
}

func (j *RunOwnedOutboxJourney) Enqueue(ctx context.Context, to, kind string, data mail.TemplateData) (RunOwnedMail, error) {
	if j == nil || j.outbox == nil {
		return RunOwnedMail{}, errors.New("run-owned outbox journey is unavailable")
	}
	id, err := j.outbox.EnqueueRunOwned(ctx, j.runID, to, kind, data)
	if err != nil || !validUUID.MatchString(id) {
		return RunOwnedMail{}, errors.New("run-owned outbox enqueue did not return an owned message")
	}
	return RunOwnedMail{ID: id, Kind: kind, Recipient: to}, nil
}

func (j *RunOwnedOutboxJourney) Claim(ctx context.Context, message RunOwnedMail) (RunOwnedClaim, error) {
	if j == nil || j.outbox == nil || !validUUID.MatchString(message.ID) {
		return RunOwnedClaim{}, errors.New("run-owned outbox claim request is invalid")
	}
	items, err := j.outbox.ClaimRunOwned(ctx, j.runID, []string{message.ID})
	if err != nil {
		return RunOwnedClaim{}, errors.New("run-owned outbox claim failed")
	}
	if len(items) != 1 || items[0].ID != message.ID || !strings.HasPrefix(items[0].Idempotency, "privilege-test/"+j.runID+"/") {
		return RunOwnedClaim{}, errors.New("run-owned outbox message was not exclusively claimed")
	}
	state, err := j.outbox.RunOwnedMessageState(ctx, j.runID, message.ID)
	if err != nil || state.Status != "processing" || state.Attempts != items[0].Attempts {
		return RunOwnedClaim{}, errors.New("run-owned outbox claim persistence was not verified")
	}
	return RunOwnedClaim{ID: items[0].ID, Kind: items[0].Kind, Attempts: items[0].Attempts}, nil
}

func (j *RunOwnedOutboxJourney) MarkSent(ctx context.Context, claim RunOwnedClaim, providerMessageID string) error {
	if j == nil || !validUUID.MatchString(claim.ID) || !safeProviderID.MatchString(providerMessageID) {
		return errors.New("run-owned outbox completion is invalid")
	}
	if err := j.outbox.Sent(ctx, claim.ID, providerMessageID); err != nil {
		return errors.New("run-owned outbox completion failed")
	}
	state, err := j.outbox.RunOwnedMessageState(ctx, j.runID, claim.ID)
	if err != nil || state.Status != "sent" || state.ProviderMessageID != providerMessageID {
		return errors.New("run-owned sent state was not persisted")
	}
	j.mu.Lock()
	j.sent[providerMessageID] = claim.ID
	j.mu.Unlock()
	return nil
}

func (j *RunOwnedOutboxJourney) MarkFailed(ctx context.Context, item mail.Item, code string, permanent bool) error {
	if j == nil || !validUUID.MatchString(item.ID) || !safeErrorCode.MatchString(code) || !strings.HasPrefix(item.Idempotency, "privilege-test/"+j.runID+"/") {
		return errors.New("run-owned outbox failure is invalid")
	}
	if err := j.outbox.Failed(ctx, item, code, permanent); err != nil {
		return errors.New("run-owned outbox failure transition failed")
	}
	state, err := j.outbox.RunOwnedMessageState(ctx, j.runID, item.ID)
	if err != nil || state.LastErrorCode != code || (permanent && state.Status != "failed") {
		return errors.New("run-owned failed state was not persisted")
	}
	return nil
}

// RecordProviderEvent drives the existing signed Resend handler in-process.
// No Resend API, DNS or external service is contacted.
func (j *RunOwnedOutboxJourney) RecordProviderEvent(ctx context.Context, eventID, providerMessageID, eventType string) error {
	if j == nil || j.webhook == nil || !safeProviderID.MatchString(eventID) || !safeProviderID.MatchString(providerMessageID) ||
		(eventType != "email.delivered" && eventType != "email.bounced" && eventType != "email.complained" && eventType != "email.delivery_delayed") {
		return errors.New("synthetic delivery event is invalid")
	}
	j.mu.Lock()
	messageID, known := j.sent[providerMessageID]
	j.mu.Unlock()
	if !known {
		return errors.New("synthetic provider event is not bound to a message sent in this run")
	}
	owned, err := j.outbox.RunOwnedProviderMessageExists(ctx, j.runID, providerMessageID)
	if err != nil || !owned {
		return errors.New("synthetic provider event does not identify a message owned by this run")
	}
	body, err := json.Marshal(map[string]any{"type": eventType, "created_at": time.Now().UTC().Format(time.RFC3339), "data": map[string]string{"id": providerMessageID}})
	if err != nil {
		return errors.New("synthetic delivery event could not be encoded")
	}
	stamp := strconv.FormatInt(time.Now().Unix(), 10)
	mac := hmac.New(sha256.New, []byte(localResendWebhookSecret))
	_, _ = mac.Write([]byte(eventID + "." + stamp + "." + string(body)))
	signature := base64.StdEncoding.EncodeToString(mac.Sum(nil))
	req := httptest.NewRequest(http.MethodPost, "/api/v1/webhooks/resend", strings.NewReader(string(body))).WithContext(ctx)
	req.Header.Set("svix-id", eventID)
	req.Header.Set("svix-timestamp", stamp)
	req.Header.Set("svix-signature", "v1,"+signature)
	response := httptest.NewRecorder()
	j.webhook.ServeHTTP(response, req)
	if response.Code != http.StatusOK {
		return fmt.Errorf("synthetic delivery endpoint returned status %d", response.Code)
	}
	state, err := j.outbox.RunOwnedMessageState(ctx, j.runID, messageID)
	want := map[string]string{"email.delivered": "delivered", "email.bounced": "bounced", "email.complained": "complained", "email.delivery_delayed": "sent"}[eventType]
	if err != nil || state.Status != want {
		return errors.New("synthetic provider event persistence was not verified")
	}
	return nil
}

var safeProviderID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)
var safeErrorCode = regexp.MustCompile(`^[a-z0-9_]{1,64}$`)
