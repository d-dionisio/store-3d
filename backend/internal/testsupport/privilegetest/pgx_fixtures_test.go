package privilegetest

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

const (
	fixtureTestRunID = "f47ac10b-58cc-4372-a567-0e02b2c3d479"
	fixtureTestID    = "f47ac10b-58cc-4372-a567-0e02b2c3d480"
	fixtureTestID2   = "f47ac10b-58cc-4372-a567-0e02b2c3d481"
	fixtureTestID3   = "f47ac10b-58cc-4372-a567-0e02b2c3d482"
	fixtureTestID4   = "f47ac10b-58cc-4372-a567-0e02b2c3d483"
	fixtureTestID5   = "f47ac10b-58cc-4372-a567-0e02b2c3d484"
	fixtureTestID6   = "f47ac10b-58cc-4372-a567-0e02b2c3d485"
	fixtureTestID7   = "f47ac10b-58cc-4372-a567-0e02b2c3d486"
)

type fixtureSQLCall struct {
	query string
	args  []any
}

type fixtureTxSpy struct {
	calls        []fixtureSQLCall
	rowsAffected int64
	execErr      error
	rowValues    []any
	rowIndex     int
}

func (s *fixtureTxSpy) Exec(_ context.Context, query string, args ...any) (pgconn.CommandTag, error) {
	s.calls = append(s.calls, fixtureSQLCall{query: query, args: append([]any(nil), args...)})
	if s.execErr != nil {
		return pgconn.CommandTag{}, s.execErr
	}
	if s.rowsAffected == 0 {
		return pgconn.NewCommandTag("INSERT 0 0"), nil
	}
	return pgconn.NewCommandTag("INSERT 0 1"), nil
}

func (s *fixtureTxSpy) QueryRow(_ context.Context, query string, args ...any) pgx.Row {
	s.calls = append(s.calls, fixtureSQLCall{query: query, args: append([]any(nil), args...)})
	var value any
	if s.rowIndex < len(s.rowValues) {
		value = s.rowValues[s.rowIndex]
	}
	s.rowIndex++
	return fixtureSQLRow{value: value}
}

type fixtureSQLRow struct{ value any }

func (r fixtureSQLRow) Scan(dest ...any) error {
	if len(dest) != 1 {
		return errors.New("unexpected scan shape")
	}
	switch out := dest[0].(type) {
	case *string:
		v, ok := r.value.(string)
		if !ok {
			return errors.New("test row type mismatch")
		}
		*out = v
	case *int:
		v, ok := r.value.(int)
		if !ok {
			return errors.New("test row type mismatch")
		}
		*out = v
	default:
		return errors.New("unexpected scan destination")
	}
	return nil
}

func TestPGXFixtureInserterUsesFixedParameterizedSQLForAllBuilders(t *testing.T) {
	dependencies := map[FixtureKind][]OwnedFixture{
		FixtureProduct:           {{Kind: FixtureCategory, ID: fixtureTestID2}},
		FixtureVariant:           {{Kind: FixtureProduct, ID: fixtureTestID2}, {Kind: FixtureMaterial, ID: fixtureTestID3}, {Kind: FixtureColor, ID: fixtureTestID4}},
		FixtureAddress:           {{Kind: FixtureUser, ID: fixtureTestID2}},
		FixtureQuote:             {{Kind: FixtureUser, ID: fixtureTestID2}},
		FixtureProposal:          {{Kind: FixtureQuote, ID: fixtureTestID2}, {Kind: FixtureAdmin, ID: fixtureTestID3}},
		FixtureOrder:             {{Kind: FixtureUser, ID: fixtureTestID2}},
		FixtureOrderItem:         {{Kind: FixtureOrder, ID: fixtureTestID2}, {Kind: FixtureVariant, ID: fixtureTestID3}},
		FixturePayment:           {{Kind: FixtureOrder, ID: fixtureTestID2}},
		FixtureAttempt:           {{Kind: FixturePayment, ID: fixtureTestID2}},
		FixtureSpool:             {{Kind: FixtureMaterial, ID: fixtureTestID2}, {Kind: FixtureColor, ID: fixtureTestID3}},
		FixtureProductionJob:     {{Kind: FixtureOrderItem, ID: fixtureTestID2}},
		FixtureProductionRun:     {{Kind: FixtureProductionJob, ID: fixtureTestID2}},
		FixtureQualityInspection: {{Kind: FixtureProductionRun, ID: fixtureTestID2}, {Kind: FixtureAdmin, ID: fixtureTestID3}},
	}
	for _, kind := range []FixtureKind{FixtureUser, FixtureCategory, FixtureMaterial, FixtureColor,
		FixtureProduct, FixtureVariant, FixtureAddress, FixtureQuote, FixtureProposal, FixtureOrder, FixtureOrderItem,
		FixturePayment, FixtureAttempt, FixtureSpool, FixturePrinter, FixtureProductionJob, FixtureProductionRun} {
		t.Run(string(kind), func(t *testing.T) {
			spy := &fixtureTxSpy{rowsAffected: 1, rowValues: []any{fixtureTestID3, 1, fixtureTestID4}}
			id, err := insertFixtureSQL(context.Background(), spy, FixtureSpec{RunID: fixtureTestRunID, Kind: kind, ID: fixtureTestID, Dependencies: dependencies[kind]})
			if err != nil {
				t.Fatal(err)
			}
			if !validUUID.MatchString(id) || len(spy.calls) == 0 {
				t.Fatalf("fixture was not inserted or returned an invalid ID: %q", id)
			}
			for _, call := range spy.calls {
				if !strings.Contains(call.query, "public.") {
					t.Fatalf("SQL is not schema-qualified: %s", call.query)
				}
				if strings.Contains(strings.ToUpper(call.query), "TRUNCATE") || strings.Contains(strings.ToUpper(call.query), "DISABLE TRIGGER") {
					t.Fatalf("fixture SQL bypasses isolation/integrity: %s", call.query)
				}
			}
		})
	}
}

func TestGenericAdminFixtureRequiresGuardedBootstrap(t *testing.T) {
	spy := &fixtureTxSpy{rowsAffected: 1}
	_, err := insertFixtureSQL(context.Background(), spy, FixtureSpec{RunID: fixtureTestRunID, Kind: FixtureAdmin, ID: fixtureTestID})
	if err == nil || !strings.Contains(err.Error(), "one-shot bootstrap") {
		t.Fatalf("generic administrator fixture was not blocked: %v", err)
	}
	if len(spy.calls) != 0 {
		t.Fatal("generic administrator fixture executed SQL")
	}
}

func TestPGXFixtureInserterRejectsInvalidDependenciesAndRequiresOneRow(t *testing.T) {
	spy := &fixtureTxSpy{rowsAffected: 1}
	_, err := insertFixtureSQL(context.Background(), spy, FixtureSpec{RunID: fixtureTestRunID, Kind: FixtureProduct, ID: fixtureTestID, Dependencies: []OwnedFixture{{Kind: FixtureCategory, ID: fixtureTestID2}, {Kind: FixtureUser, ID: fixtureTestID3}}})
	if err == nil {
		t.Fatal("unexpected dependency kind was accepted")
	}
	if len(spy.calls) != 0 {
		t.Fatal("SQL ran before dependency validation")
	}

	spy = &fixtureTxSpy{rowsAffected: 0}
	_, err = insertFixtureSQL(context.Background(), spy, FixtureSpec{RunID: fixtureTestRunID, Kind: FixtureUser, ID: fixtureTestID})
	if err == nil {
		t.Fatal("zero-row fixture insert was accepted")
	}
}

func TestPGXFixtureInserterUsesSettledOrderOperationForProductionJobs(t *testing.T) {
	spy := &fixtureTxSpy{rowsAffected: 1, rowValues: []any{"f47ac10b-58cc-4372-a567-0e02b2c3d499", 1, fixtureTestID3}}
	got, err := insertFixtureSQL(context.Background(), spy, FixtureSpec{RunID: fixtureTestRunID, Kind: FixtureProductionJob, ID: fixtureTestID, Dependencies: []OwnedFixture{{Kind: FixtureOrderItem, ID: fixtureTestID2}}})
	if err != nil {
		t.Fatal(err)
	}
	if got != fixtureTestID3 {
		t.Fatalf("got job ID %q", got)
	}
	if len(spy.calls) != 3 || !strings.Contains(spy.calls[1].query, "create_production_jobs_for_paid_order") {
		t.Fatalf("production job was not created through the official settlement gate: %#v", spy.calls)
	}
}

func TestPGXFixtureInserterRefusesDirectQualityApproval(t *testing.T) {
	spy := &fixtureTxSpy{rowsAffected: 1}
	_, err := insertFixtureSQL(context.Background(), spy, FixtureSpec{RunID: fixtureTestRunID, Kind: FixtureQualityInspection, ID: fixtureTestID, Dependencies: []OwnedFixture{
		{Kind: FixtureProductionRun, ID: fixtureTestID2}, {Kind: FixtureAdmin, ID: fixtureTestID3},
	}})
	if err == nil || !strings.Contains(err.Error(), "authorized production command") {
		t.Fatalf("quality bypass was not blocked: %v", err)
	}
	if len(spy.calls) != 0 {
		t.Fatal("quality approval SQL executed through setup shortcut")
	}
}

func TestPGXFixtureInserterDoesNotExposeDatabaseErrorDetails(t *testing.T) {
	spy := &fixtureTxSpy{execErr: errors.New("sensitive server detail")}
	_, err := insertFixtureSQL(context.Background(), spy, FixtureSpec{RunID: fixtureTestRunID, Kind: FixtureUser, ID: fixtureTestID})
	if err == nil || strings.Contains(err.Error(), "sensitive server detail") {
		t.Fatalf("raw DB error escaped: %v", err)
	}
}

func TestFixtureSQLRequiresSetupOnlyIdentity(t *testing.T) {
	if !ValidateFixtureSetupIdentity("formo3d_privilege_admin", "formo3d_privilege_admin") {
		t.Fatal("dedicated setup identity was rejected")
	}
	for _, pair := range [][2]string{
		{"formo3d_api", "formo3d_api"},
		{"formo3d_privilege_admin", "formo3d_api"},
		{"formo3d_api", "formo3d_privilege_admin"},
	} {
		if ValidateFixtureSetupIdentity(pair[0], pair[1]) {
			t.Fatalf("runtime or assumed identity accepted: %#v", pair)
		}
	}
}
