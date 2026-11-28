package privilegetest

import (
	"context"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5"
)

// FixtureSpec is metadata for a synthetic row only. Values such as customer
// names, emails, payloads, prices and credentials are supplied by test-local
// SQL adapters and are never retained by this package or included in reports.
type FixtureSpec struct {
	RunID        string
	Kind         FixtureKind
	ID           string
	Dependencies []OwnedFixture
}

// FixtureInserter must execute fixed, reviewed INSERT statements through the
// supplied transaction. Implementations must not disable triggers/constraints,
// interpolate identifiers, or use external/shared fixture IDs.
type FixtureInserter interface {
	InsertSyntheticFixture(context.Context, pgx.Tx, FixtureSpec) (string, error)
}

type BusinessFixtureBuilder struct {
	Run      *Run
	Setup    *SetupManager
	Inserter FixtureInserter
}

func (b BusinessFixtureBuilder) Build(ctx context.Context, kind FixtureKind, dependencies ...OwnedFixture) (OwnedFixture, error) {
	if b.Run == nil || b.Setup == nil || b.Inserter == nil || !knownFixture(kind) {
		return OwnedFixture{}, errors.New("synthetic fixture builder is not configured")
	}
	if kind == FixtureAdmin || kind == FixtureAdminFactor || kind == FixtureAdminChallenge || kind == FixtureAdminSession || kind == FixtureAdminReauth || kind == FixtureAdminRecovery {
		return OwnedFixture{}, errors.New("admin identity fixtures require the guarded one-shot HTTP MFA bootstrap")
	}
	for _, dep := range dependencies {
		if !b.Run.owns(dep.Kind, dep.ID) {
			return OwnedFixture{}, errors.New("fixture dependency is not owned by this run")
		}
	}
	id, err := b.Run.NewFixtureID(kind)
	if err != nil {
		return OwnedFixture{}, err
	}
	spec := FixtureSpec{RunID: b.Run.ID(), Kind: kind, ID: id, Dependencies: append([]OwnedFixture(nil), dependencies...)}
	insertedID := id
	err = b.Setup.WithTx(ctx, func(tx pgx.Tx) error {
		var insertErr error
		insertedID, insertErr = b.Inserter.InsertSyntheticFixture(ctx, tx, spec)
		return insertErr
	})
	if err != nil {
		b.Run.unown(kind, id)
		return OwnedFixture{}, err
	}
	if !validUUID.MatchString(insertedID) {
		b.Run.unown(kind, id)
		return OwnedFixture{}, errors.New("fixture adapter returned an invalid owned identifier")
	}
	if insertedID != id {
		b.Run.unown(kind, id)
		if err := b.Run.registerInserted(kind, insertedID); err != nil {
			return OwnedFixture{}, err
		}
	}
	return OwnedFixture{Kind: kind, ID: insertedID}, nil
}

// These typed entry points keep fixture intent explicit at call sites while
// leaving schema-specific columns and business invariants to reviewed adapters.
func (b BusinessFixtureBuilder) Customer(ctx context.Context) (OwnedFixture, error) {
	return b.Build(ctx, FixtureUser)
}
func (b BusinessFixtureBuilder) Category(ctx context.Context) (OwnedFixture, error) {
	return b.Build(ctx, FixtureCategory)
}
func (b BusinessFixtureBuilder) Material(ctx context.Context) (OwnedFixture, error) {
	return b.Build(ctx, FixtureMaterial)
}
func (b BusinessFixtureBuilder) Color(ctx context.Context) (OwnedFixture, error) {
	return b.Build(ctx, FixtureColor)
}
func (b BusinessFixtureBuilder) Product(ctx context.Context, category OwnedFixture) (OwnedFixture, error) {
	return b.Build(ctx, FixtureProduct, category)
}
func (b BusinessFixtureBuilder) Variant(ctx context.Context, product, material, color OwnedFixture) (OwnedFixture, error) {
	return b.Build(ctx, FixtureVariant, product, material, color)
}
func (b BusinessFixtureBuilder) Address(ctx context.Context, customer OwnedFixture) (OwnedFixture, error) {
	return b.Build(ctx, FixtureAddress, customer)
}
func (b BusinessFixtureBuilder) Quote(ctx context.Context, customer OwnedFixture) (OwnedFixture, error) {
	return b.Build(ctx, FixtureQuote, customer)
}
func (b BusinessFixtureBuilder) Proposal(ctx context.Context, quote, admin OwnedFixture) (OwnedFixture, error) {
	return b.Build(ctx, FixtureProposal, quote, admin)
}
func (b BusinessFixtureBuilder) Order(ctx context.Context, customer OwnedFixture) (OwnedFixture, error) {
	return b.Build(ctx, FixtureOrder, customer)
}
func (b BusinessFixtureBuilder) Payment(ctx context.Context, order OwnedFixture) (OwnedFixture, error) {
	return b.Build(ctx, FixturePayment, order)
}
func (b BusinessFixtureBuilder) PaymentAttempt(ctx context.Context, payment OwnedFixture) (OwnedFixture, error) {
	return b.Build(ctx, FixtureAttempt, payment)
}
func (b BusinessFixtureBuilder) OrderItem(ctx context.Context, order, variant OwnedFixture) (OwnedFixture, error) {
	return b.Build(ctx, FixtureOrderItem, order, variant)
}
func (b BusinessFixtureBuilder) MaterialStock(ctx context.Context, material, color OwnedFixture) (OwnedFixture, error) {
	return b.Build(ctx, FixtureSpool, material, color)
}
func (b BusinessFixtureBuilder) ProductionJob(ctx context.Context, orderItem OwnedFixture) (OwnedFixture, error) {
	return b.Build(ctx, FixtureProductionJob, orderItem)
}
func (b BusinessFixtureBuilder) ProductionRun(ctx context.Context, job OwnedFixture) (OwnedFixture, error) {
	return b.Build(ctx, FixtureProductionRun, job)
}
func (b BusinessFixtureBuilder) QualityInspection(ctx context.Context, run, admin OwnedFixture) (OwnedFixture, error) {
	return b.Build(ctx, FixtureQualityInspection, run, admin)
}

func (b BusinessFixtureBuilder) Admin(ctx context.Context) (OwnedFixture, error) {
	return OwnedFixture{}, errors.New("admin fixtures require Connections.BootstrapAdminHTTPJourney")
}

func (b BusinessFixtureBuilder) Printer(ctx context.Context) (OwnedFixture, error) {
	return b.Build(ctx, FixturePrinter)
}

func (r *Run) owns(kind FixtureKind, id string) bool {
	if r == nil || !knownFixture(kind) || !validUUID.MatchString(id) {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.fixtures[kind][id]
}

func (r *Run) ownsOrderNumber(number string) bool {
	if r == nil {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for id := range r.fixtures[FixtureOrder] {
		if number == "O-"+strings.ToUpper(strings.ReplaceAll(id, "-", "")) {
			return true
		}
	}
	return false
}

func (r *Run) unown(kind FixtureKind, id string) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.fixtures[kind], id)
}

func (r *Run) registerInserted(kind FixtureKind, id string) error {
	if r == nil || !knownFixture(kind) || !validUUID.MatchString(id) {
		return errors.New("inserted fixture ownership could not be verified")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for existingKind, ids := range r.fixtures {
		if ids[id] {
			if existingKind == kind {
				return nil
			}
			return errors.New("inserted fixture identifier collides with another fixture")
		}
	}
	if r.fixtures[kind] == nil {
		r.fixtures[kind] = map[string]bool{}
	}
	r.fixtures[kind][id] = true
	return nil
}

// registerAdminSubresource records an identifier returned by the real identity
// HTTP flow. It is accepted only when its parent administrator was minted by
// this run. Cleanup is intentionally blocked for these rows; dispose the whole
// isolated database instead of deleting authentication/audit history.
func (r *Run) registerAdminSubresource(kind FixtureKind, id, adminID string) error {
	if kind != FixtureAdminFactor && kind != FixtureAdminChallenge && kind != FixtureAdminSession && kind != FixtureAdminReauth && kind != FixtureAdminRecovery {
		return errors.New("administrator subresource kind is not allowed")
	}
	if !r.owns(FixtureAdmin, adminID) {
		return errors.New("administrator subresource parent is not owned by this run")
	}
	return r.registerInserted(kind, id)
}
