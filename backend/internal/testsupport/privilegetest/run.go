package privilegetest

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"
)

type FixtureKind string

const (
	FixtureUser                FixtureKind = "users"
	FixtureAddress             FixtureKind = "addresses"
	FixtureOrderItem           FixtureKind = "order_items"
	FixtureOrderEvent          FixtureKind = "order_status_events"
	FixtureOrder               FixtureKind = "orders"
	FixturePayment             FixtureKind = "payments"
	FixtureAttempt             FixtureKind = "payment_attempts"
	FixturePaymentEvent        FixtureKind = "payment_status_events"
	FixturePaymentRefund       FixtureKind = "payment_refunds"
	FixtureInbox               FixtureKind = "payment_webhook_inbox"
	FixturePaymentWebhookEvent FixtureKind = "payment_webhook_events"
	FixtureOutbox              FixtureKind = "email_outbox"
	FixtureEmailDeliveryEvent  FixtureKind = "email_delivery_events"
	FixtureProductionJob       FixtureKind = "production_jobs"
	FixtureProductionRun       FixtureKind = "production_runs"
	FixtureRunMaterial         FixtureKind = "production_run_materials"
	FixtureQualityInspection   FixtureKind = "quality_inspections"
	FixtureSpool               FixtureKind = "material_spools"
	// Production/history fixture kinds are blocked because triggers can create
	// append-only rows implicitly and FK RESTRICT can make parent cleanup unsafe.
	FixtureProductionEvent FixtureKind = "production_events"
	FixtureSpoolAdjustment FixtureKind = "material_spool_adjustments"
	FixtureCostProfile     FixtureKind = "production_cost_profiles"
	FixtureCostSnapshot    FixtureKind = "production_run_cost_snapshots"
	FixtureCategory        FixtureKind = "categories"
	FixtureMaterial        FixtureKind = "materials"
	FixtureColor           FixtureKind = "colors"
	FixtureProduct         FixtureKind = "products"
	FixtureVariant         FixtureKind = "product_variants"
	FixtureQuote           FixtureKind = "quotes"
	FixtureProposal        FixtureKind = "quote_proposals"
	FixtureAdmin           FixtureKind = "admin_users"
	FixtureAdminFactor     FixtureKind = "auth_mfa_factors"
	FixtureAdminChallenge  FixtureKind = "auth_challenges"
	FixtureAdminSession    FixtureKind = "admin_sessions"
	FixtureAdminReauth     FixtureKind = "auth_reauthentication_evidence"
	FixtureAdminRecovery   FixtureKind = "auth_recovery_codes"
	FixturePrinter         FixtureKind = "printers"
)

var validUUID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[1-8][0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)
var cleanupOrder = []FixtureKind{FixtureInbox, FixturePaymentWebhookEvent, FixtureEmailDeliveryEvent, FixtureOutbox, FixtureQualityInspection, FixtureRunMaterial, FixtureProductionRun, FixtureProductionJob, FixturePaymentRefund, FixturePaymentEvent, FixtureAttempt, FixturePayment, FixtureOrderEvent, FixtureOrderItem, FixtureOrder, FixtureAddress, FixtureSpool, FixtureUser}
var cleanupBlocked = map[FixtureKind]bool{
	FixtureProductionJob: true, FixtureProductionRun: true, FixtureProductionEvent: true,
	FixtureRunMaterial: true, FixtureQualityInspection: true, FixtureSpool: true,
	FixtureSpoolAdjustment: true, FixtureCostProfile: true, FixtureCostSnapshot: true,
	FixtureCategory: true, FixtureMaterial: true, FixtureColor: true, FixtureProduct: true,
	FixtureVariant: true, FixtureQuote: true, FixtureProposal: true,
	FixtureAdmin: true, FixtureAdminFactor: true, FixtureAdminChallenge: true,
	FixtureAdminSession: true, FixtureAdminReauth: true, FixtureAdminRecovery: true, FixturePrinter: true,
}

type OwnedFixture struct {
	Kind FixtureKind
	ID   string
}
type FixtureDeleter interface {
	DeleteExact(context.Context, FixtureKind, string) error
}

type Run struct {
	id       string
	mu       sync.Mutex
	fixtures map[FixtureKind]map[string]bool
	cleaned  map[string]bool
}

func NewRun() (*Run, error) {
	id, err := newUUID()
	if err != nil {
		return nil, errors.New("could not create privilege-test run ID")
	}
	return NewRunForExecution(id)
}

// NewRunForExecution binds fixture ownership to the executor's UUID so every
// row emitted by a bootstrap belongs to the same run manifest and report.
func NewRunForExecution(id string) (*Run, error) {
	if !validUUID.MatchString(id) {
		return nil, errors.New("privilege-test run ID is invalid")
	}
	return &Run{id: id, fixtures: map[FixtureKind]map[string]bool{}, cleaned: map[string]bool{}}, nil
}

func (r *Run) ID() string {
	if r == nil {
		return ""
	}
	return r.id
}

// OwnsFixture reports whether the exact fixture identifier was minted and
// registered by this execution. It is intended for adapters before invoking
// application services; it does not authorize database access by itself.
func (r *Run) OwnsFixture(fixture OwnedFixture) bool {
	return r != nil && r.owns(fixture.Kind, fixture.ID)
}

// OrderNumber derives the synthetic order reference used by PGXFixtureInserter
// after verifying ownership, so callers cannot pass an arbitrary reference.
func (r *Run) OrderNumber(fixture OwnedFixture) (string, error) {
	if !r.OwnsFixture(fixture) || fixture.Kind != FixtureOrder {
		return "", errors.New("order fixture is not owned by this run")
	}
	return "O-" + strings.ToUpper(strings.ReplaceAll(fixture.ID, "-", "")), nil
}

func (r *Run) NewFixtureID(kind FixtureKind) (string, error) {
	if r == nil || !knownFixture(kind) {
		return "", errors.New("fixture kind is not allowed")
	}
	id, err := newUUID()
	if err != nil {
		return "", errors.New("could not create fixture ID")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.fixtures[kind] == nil {
		r.fixtures[kind] = map[string]bool{}
	}
	r.fixtures[kind][id] = true
	return id, nil
}

// RegisterExisting accepts only IDs minted by this run. It is useful when a
// domain constructor inserts a row and returns its identifier.
func (r *Run) RegisterExisting(kind FixtureKind, id string) error {
	if r == nil || !knownFixture(kind) || !validUUID.MatchString(id) {
		return errors.New("fixture ownership could not be verified")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	owned := false
	for existingKind, ids := range r.fixtures {
		if ids[id] {
			if existingKind != kind {
				return errors.New("fixture ID is already registered for another kind")
			}
			owned = true
		}
	}
	if !owned {
		return errors.New("fixture ID was not generated by this run")
	}
	return nil
}

func (r *Run) Cleanup(ctx context.Context, deleter FixtureDeleter) error {
	if r == nil || deleter == nil {
		return errors.New("fixture cleanup is unavailable")
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	r.mu.Lock()
	for kind, ids := range r.fixtures {
		if cleanupBlocked[kind] && len(ids) > 0 {
			r.mu.Unlock()
			return fmt.Errorf("cleanup refused: append-only fixture %s requires disposable database reset", kind)
		}
	}
	plan := make([]OwnedFixture, 0)
	for _, kind := range cleanupOrder {
		for id := range r.fixtures[kind] {
			if !r.cleaned[id] {
				plan = append(plan, OwnedFixture{Kind: kind, ID: id})
			}
		}
	}
	r.mu.Unlock()
	for _, item := range plan {
		if err := deleter.DeleteExact(ctx, item.Kind, item.ID); err != nil {
			return fmt.Errorf("cleanup failed for owned fixture kind %s", item.Kind)
		}
		r.mu.Lock()
		r.cleaned[item.ID] = true
		r.mu.Unlock()
	}
	return nil
}

func (r *Run) CleanupPlan() ([]OwnedFixture, error) {
	if r == nil {
		return nil, errors.New("fixture run is unavailable")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for kind, ids := range r.fixtures {
		if cleanupBlocked[kind] && len(ids) > 0 {
			return nil, fmt.Errorf("cleanup refused: append-only fixture %s requires disposable database reset", kind)
		}
	}
	var plan []OwnedFixture
	for _, kind := range cleanupOrder {
		for id := range r.fixtures[kind] {
			if !r.cleaned[id] {
				plan = append(plan, OwnedFixture{Kind: kind, ID: id})
			}
		}
	}
	return plan, nil
}

func knownFixture(k FixtureKind) bool {
	switch k {
	case FixtureUser, FixtureAddress, FixtureOrderItem, FixtureOrderEvent, FixtureOrder, FixturePayment, FixtureAttempt, FixturePaymentEvent, FixturePaymentRefund, FixtureInbox, FixturePaymentWebhookEvent, FixtureOutbox, FixtureEmailDeliveryEvent, FixtureProductionJob, FixtureProductionRun, FixtureRunMaterial, FixtureQualityInspection, FixtureSpool, FixtureProductionEvent, FixtureSpoolAdjustment, FixtureCostProfile, FixtureCostSnapshot, FixtureCategory, FixtureMaterial, FixtureColor, FixtureProduct, FixtureVariant, FixtureQuote, FixtureProposal, FixtureAdmin, FixtureAdminFactor, FixtureAdminChallenge, FixtureAdminSession, FixtureAdminReauth, FixtureAdminRecovery, FixturePrinter:
		return true
	}
	return false
}

func newUUID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	s := hex.EncodeToString(b[:])
	return s[:8] + "-" + s[8:12] + "-" + s[12:16] + "-" + s[16:20] + "-" + s[20:], nil
}

var suiteLock = func() chan struct{} { c := make(chan struct{}, 1); c <- struct{}{}; return c }()

// Serialized holds the suite-wide in-process lock. Invoke Go test suites with
// -p 1 as documented to serialize separate package test binaries as well.
func Serialized(ctx context.Context, fn func(context.Context) error) error {
	if fn == nil {
		return errors.New("test suite callback is required")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-suiteLock:
	}
	defer func() { suiteLock <- struct{}{} }()
	return fn(ctx)
}
