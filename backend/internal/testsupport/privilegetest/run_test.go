package privilegetest

import (
	"context"
	"errors"
	"strings"
	"testing"
)

type deleteRecorder struct {
	calls []OwnedFixture
	fail  bool
}

func (d *deleteRecorder) DeleteExact(_ context.Context, k FixtureKind, id string) error {
	d.calls = append(d.calls, OwnedFixture{k, id})
	if d.fail {
		return errors.New("synthetic failure")
	}
	return nil
}

func TestRunIDsAreUniqueUUIDs(t *testing.T) {
	a, err := NewRun()
	if err != nil {
		t.Fatal(err)
	}
	b, err := NewRun()
	if err != nil {
		t.Fatal(err)
	}
	if !validUUID.MatchString(a.ID()) || !validUUID.MatchString(b.ID()) || a.ID() == b.ID() {
		t.Fatal("run identifiers are invalid or reused")
	}
	first, err := a.NewFixtureID(FixtureOrder)
	if err != nil {
		t.Fatal(err)
	}
	second, err := a.NewFixtureID(FixtureOrder)
	if err != nil {
		t.Fatal(err)
	}
	if first == second || !validUUID.MatchString(first) || !validUUID.MatchString(second) {
		t.Fatal("fixture IDs are invalid or reused")
	}
}

func TestOwnedOrderReferenceIsDerivedOnlyForCurrentRun(t *testing.T) {
	run, err := NewRun()
	if err != nil {
		t.Fatal(err)
	}
	orderID, err := run.NewFixtureID(FixtureOrder)
	if err != nil {
		t.Fatal(err)
	}
	order := OwnedFixture{Kind: FixtureOrder, ID: orderID}
	reference, err := run.OrderNumber(order)
	if err != nil || reference != "O-"+strings.ToUpper(strings.ReplaceAll(orderID, "-", "")) || !run.ownsOrderNumber(reference) {
		t.Fatalf("owned order reference mismatch: reference=%q err=%v", reference, err)
	}
	if _, err := run.OrderNumber(OwnedFixture{Kind: FixtureOrder, ID: "c92e759b-5f0e-4b27-892b-cc73a11a09a2"}); err == nil {
		t.Fatal("foreign order fixture was accepted")
	}
}

func TestBusinessFixtureKindsAreOwnedAndDisposalOnly(t *testing.T) {
	run, err := NewRun()
	if err != nil {
		t.Fatal(err)
	}
	for _, kind := range []FixtureKind{FixtureCategory, FixtureMaterial, FixtureColor, FixtureProduct, FixtureVariant, FixtureQuote, FixtureProposal, FixtureProductionEvent, FixtureSpoolAdjustment, FixtureCostSnapshot} {
		id, err := run.NewFixtureID(kind)
		if err != nil {
			t.Fatalf("fixture kind %s rejected: %v", kind, err)
		}
		if !run.owns(kind, id) {
			t.Fatalf("fixture kind %s not associated with run", kind)
		}
	}
	if _, err := run.CleanupPlan(); err == nil {
		t.Fatal("disposal-only synthetic fixture incorrectly allowed row cleanup")
	}
}

func TestCleanupPlanIsOwnedOrderedAndIdempotent(t *testing.T) {
	run, _ := NewRun()
	orderID, _ := run.NewFixtureID(FixtureOrder)
	paymentID, _ := run.NewFixtureID(FixturePayment)
	userID, _ := run.NewFixtureID(FixtureUser)
	if err := run.RegisterExisting(FixtureOrder, orderID); err != nil {
		t.Fatal(err)
	}
	if err := run.RegisterExisting(FixturePayment, paymentID); err != nil {
		t.Fatal(err)
	}
	if err := run.RegisterExisting(FixtureUser, userID); err != nil {
		t.Fatal(err)
	}
	if err := run.RegisterExisting(FixtureOrder, "00000000-0000-4000-8000-000000000001"); err == nil {
		t.Fatal("external fixture ID was accepted")
	}
	plan, err := run.CleanupPlan()
	if err != nil {
		t.Fatal(err)
	}
	if len(plan) != 3 || plan[0].Kind != FixturePayment || plan[1].Kind != FixtureOrder || plan[2].Kind != FixtureUser {
		t.Fatalf("cleanup order incorrect: %#v", plan)
	}
	d := &deleteRecorder{}
	if err := run.Cleanup(context.Background(), d); err != nil {
		t.Fatal(err)
	}
	if err := run.Cleanup(context.Background(), d); err != nil {
		t.Fatal(err)
	}
	if len(d.calls) != 3 {
		t.Fatalf("cleanup was not idempotent, calls=%d", len(d.calls))
	}
}

func TestCleanupRefusesAppendOnlyRecordsBeforeDeletingAnything(t *testing.T) {
	run, _ := NewRun()
	_, _ = run.NewFixtureID(FixtureOrder)
	_, _ = run.NewFixtureID(FixtureProductionEvent)
	d := &deleteRecorder{}
	if err := run.Cleanup(context.Background(), d); err == nil {
		t.Fatal("append-only cleanup was not refused")
	}
	if len(d.calls) != 0 {
		t.Fatal("cleanup partially deleted fixtures before append-only preflight")
	}
}

func TestCleanupRefusesProductionParentsWithImplicitHistory(t *testing.T) {
	run, _ := NewRun()
	_, _ = run.NewFixtureID(FixtureUser)
	_, _ = run.NewFixtureID(FixtureProductionJob)
	d := &deleteRecorder{}
	if err := run.Cleanup(context.Background(), d); err == nil {
		t.Fatal("production parent cleanup was not refused")
	}
	if len(d.calls) != 0 {
		t.Fatal("cleanup partially deleted fixtures before production preflight")
	}
}

func TestCleanupFailureCanBeRetried(t *testing.T) {
	run, _ := NewRun()
	_, _ = run.NewFixtureID(FixtureUser)
	d := &deleteRecorder{fail: true}
	if err := run.Cleanup(context.Background(), d); err == nil {
		t.Fatal("synthetic cleanup failure was hidden")
	}
	d.fail = false
	if err := run.Cleanup(context.Background(), d); err != nil {
		t.Fatal("failed cleanup was not retryable")
	}
	if len(d.calls) != 2 {
		t.Fatalf("expected exact item retried, got %d calls", len(d.calls))
	}
}

func TestSerializedHonorsCancellationAndRunsCallback(t *testing.T) {
	called := false
	if err := Serialized(context.Background(), func(context.Context) error { called = true; return nil }); err != nil || !called {
		t.Fatal("serialized callback did not execute")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := Serialized(ctx, func(context.Context) error { return nil }); err == nil {
		t.Fatal("cancelled orchestrator entered suite")
	}
}
