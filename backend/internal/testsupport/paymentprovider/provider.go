// Package paymentprovider contains deterministic, in-process providers for
// application tests. It performs no network calls and is not suitable for
// production or for proving Mercado Pago's wire protocol.
package paymentprovider

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strconv"
	"strings"
	"sync"
	"time"

	domain "example.com/loja-3d/backend/internal/domain/payment"
)

type Outcome string

const (
	Approve              Outcome = "approve"
	Reject               Outcome = "reject"
	Pending              Outcome = "pending"
	Timeout              Outcome = "timeout"
	CommunicationFailure Outcome = "communication_failure"
	Duplicate            Outcome = "duplicate"
)

var ErrSimulatedTimeout = errors.New("simulated payment provider timeout")
var ErrSimulatedCommunication = errors.New("simulated payment provider communication failure")

// Provider is a concurrency-safe paymentapp.Provider test double. A stable
// idempotency key produces a stable provider resource; changing Outcome does
// not rewrite an already-created resource.
type Provider struct {
	mu      sync.Mutex
	outcome Outcome
	secret  []byte
	byKey   map[string]domain.ProviderPayment
	byID    map[string]domain.ProviderPayment
	calls   map[string]int
	now     func() time.Time
}

func New(outcome Outcome, webhookSecret string) (*Provider, error) {
	if !validOutcome(outcome) || len(webhookSecret) < 16 || len(webhookSecret) > 128 {
		return nil, errors.New("invalid simulated payment provider configuration")
	}
	return &Provider{outcome: outcome, secret: []byte(webhookSecret), byKey: map[string]domain.ProviderPayment{}, byID: map[string]domain.ProviderPayment{}, calls: map[string]int{}, now: time.Now}, nil
}

func validOutcome(o Outcome) bool {
	switch o {
	case Approve, Reject, Pending, Timeout, CommunicationFailure, Duplicate:
		return true
	default:
		return false
	}
}

func (p *Provider) SetOutcome(outcome Outcome) error {
	if p == nil || !validOutcome(outcome) {
		return errors.New("invalid simulated payment outcome")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.outcome = outcome
	return nil
}

func (p *Provider) CreatePIX(ctx context.Context, req domain.CreateRequest) (domain.ProviderPayment, error) {
	return p.create(ctx, req.IdempotencyKey, req.OrderReference, req.AmountCents, "pix")
}

func (p *Provider) CreateCard(ctx context.Context, req domain.CreateCardRequest) (domain.ProviderPayment, error) {
	return p.create(ctx, req.IdempotencyKey, req.OrderReference, req.AmountCents, "card")
}

func (p *Provider) create(ctx context.Context, key, reference string, amount int64, method string) (domain.ProviderPayment, error) {
	if err := ctx.Err(); err != nil {
		return domain.ProviderPayment{}, err
	}
	if p == nil || key == "" || reference == "" || amount <= 0 {
		return domain.ProviderPayment{}, errors.New("invalid simulated payment request")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls[key]++
	if current, ok := p.byKey[key]; ok {
		return current, nil
	}
	switch p.outcome {
	case Timeout:
		return domain.ProviderPayment{}, ErrSimulatedTimeout
	case CommunicationFailure:
		return domain.ProviderPayment{}, ErrSimulatedCommunication
	}
	sum := sha256.Sum256([]byte(method + ":" + key))
	id := "sim_" + hex.EncodeToString(sum[:16])
	status := "pending"
	if p.outcome == Approve || p.outcome == Duplicate {
		status = "approved"
	}
	if p.outcome == Reject {
		status = "rejected"
	}
	now := p.now().UTC()
	result := domain.ProviderPayment{ID: id, Status: status, StatusDetail: "simulated_" + string(p.outcome), Currency: "BRL", ExternalReference: reference, AmountCents: amount, UpdatedAt: &now}
	if status == "approved" {
		result.ApprovedAt = &now
	}
	p.byKey[key], p.byID[id] = result, result
	return result, nil
}

func (p *Provider) GetPayment(ctx context.Context, id string) (domain.ProviderPayment, error) {
	if err := ctx.Err(); err != nil {
		return domain.ProviderPayment{}, err
	}
	if p == nil {
		return domain.ProviderPayment{}, errors.New("simulated payment provider unavailable")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	result, ok := p.byID[id]
	if !ok {
		return domain.ProviderPayment{}, errors.New("simulated provider resource not found")
	}
	return result, nil
}

// SetRefund creates a newer authoritative provider snapshot for worker tests.
// It does not mutate application/payment rows; those remain the reconciler's job.
func (p *Provider) SetRefund(id string, amountCents int64) error {
	if p == nil || id == "" || amountCents < 0 {
		return errors.New("invalid simulated refund snapshot")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	result, ok := p.byID[id]
	if !ok || amountCents > result.AmountCents {
		return errors.New("simulated refund snapshot is outside payment bounds")
	}
	result.RefundedCents = amountCents
	if amountCents == result.AmountCents {
		result.Status = "refunded"
	} else if amountCents > 0 {
		result.Status = "refunded"
	}
	now := p.now().UTC()
	result.UpdatedAt = &now
	p.byID[id] = result
	for key, value := range p.byKey {
		if value.ID == id {
			p.byKey[key] = result
		}
	}
	return nil
}

func (p *Provider) Calls(idempotencyKey string) int {
	if p == nil {
		return 0
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.calls[idempotencyKey]
}

// SignWebhook/ValidateWebhook implement a deliberately local test format. They
// exist to exercise caller composition; Mercado Pago protocol tests must use
// the official client verifier and its fixtures instead.
func (p *Provider) SignWebhook(resourceID, requestID string, timestamp time.Time) string {
	if p == nil {
		return ""
	}
	ts := strconv.FormatInt(timestamp.UnixMilli(), 10)
	mac := hmac.New(sha256.New, p.secret)
	_, _ = mac.Write([]byte(resourceID + "|" + requestID + "|" + ts))
	return "ts=" + ts + ",v1=" + hex.EncodeToString(mac.Sum(nil))
}

func (p *Provider) ValidateWebhook(signature, requestID, resourceID string) bool {
	if p == nil || requestID == "" || resourceID == "" {
		return false
	}
	parts := map[string]string{}
	for _, part := range strings.Split(signature, ",") {
		k, v, ok := strings.Cut(strings.TrimSpace(part), "=")
		if ok {
			parts[k] = v
		}
	}
	_, err := strconv.ParseInt(parts["ts"], 10, 64)
	got, decodeErr := hex.DecodeString(parts["v1"])
	if err != nil || len(parts["ts"]) != 13 || decodeErr != nil || len(got) != sha256.Size {
		return false
	}
	mac := hmac.New(sha256.New, p.secret)
	_, _ = mac.Write([]byte(resourceID + "|" + requestID + "|" + parts["ts"]))
	return hmac.Equal(got, mac.Sum(nil))
}

func (p *Provider) WebhookSignatureTimestamp(signature string) (time.Time, bool) {
	for _, part := range strings.Split(signature, ",") {
		k, v, ok := strings.Cut(strings.TrimSpace(part), "=")
		if !ok || k != "ts" {
			continue
		}
		if len(v) != 13 {
			return time.Time{}, false
		}
		millis, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			return time.Time{}, false
		}
		return time.UnixMilli(millis).UTC(), true
	}
	return time.Time{}, false
}

func (p *Provider) SnapshotCount() int {
	if p == nil {
		return 0
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.byID)
}

var _ interface {
	CreatePIX(context.Context, domain.CreateRequest) (domain.ProviderPayment, error)
	CreateCard(context.Context, domain.CreateCardRequest) (domain.ProviderPayment, error)
	GetPayment(context.Context, string) (domain.ProviderPayment, error)
	ValidateWebhook(string, string, string) bool
	WebhookSignatureTimestamp(string) (time.Time, bool)
} = (*Provider)(nil)
