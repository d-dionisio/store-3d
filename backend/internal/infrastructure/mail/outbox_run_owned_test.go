package mail

import (
	"context"
	"strings"
	"testing"
)

func TestRunOwnedOutboxNamespaceIsRunAndContentBound(t *testing.T) {
	data := TemplateData{Reference: "synthetic-order"}
	a := runOwnedIdempotencyKey("f47ac10b-58cc-4372-a567-0e02b2c3d479", "fixture-a@example.invalid", "order_confirmed", data)
	if a != runOwnedIdempotencyKey("f47ac10b-58cc-4372-a567-0e02b2c3d479", "fixture-a@example.invalid", "order_confirmed", data) {
		t.Fatal("same run fixture key was not idempotent")
	}
	if a == runOwnedIdempotencyKey("f47ac10b-58cc-4372-a567-0e02b2c3d480", "fixture-a@example.invalid", "order_confirmed", data) {
		t.Fatal("different runs shared an ownership namespace")
	}
	if a == runOwnedIdempotencyKey("f47ac10b-58cc-4372-a567-0e02b2c3d479", "fixture-b@example.invalid", "order_confirmed", data) {
		t.Fatal("different recipients shared an idempotency key")
	}
}

func TestRunOwnedOutboxClaimValidatesScopeBeforeDatabaseUse(t *testing.T) {
	o := NewOutbox(nil, nil)
	run := "f47ac10b-58cc-4372-a567-0e02b2c3d479"
	validID := "f47ac10b-58cc-4372-a567-0e02b2c3d480"
	for _, tc := range []struct {
		name, run string
		ids       []string
	}{
		{"missing run", "", []string{validID}},
		{"missing IDs", run, nil},
		{"invalid ID", run, []string{"not-uuid"}},
		{"duplicate ID", run, []string{validID, validID}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := o.ClaimRunOwned(context.Background(), tc.run, tc.ids); err == nil {
				t.Fatal("invalid scope reached database")
			}
		})
	}
}

func TestRunOwnedClaimSQLIsExplicitAndPreservesWorkerGuards(t *testing.T) {
	for _, fragment := range []string{"e.id=ANY($1::uuid[])", "e.idempotency_key LIKE $2 || '%'", "FOR UPDATE OF e SKIP LOCKED", "email_suppressions", "e.attempts<8", "e.expires_at>now()"} {
		if !strings.Contains(runOwnedClaimQuery, fragment) {
			t.Errorf("run-owned claim lost required scope/eligibility fragment %q", fragment)
		}
	}
	if strings.Contains(strings.ToUpper(runOwnedClaimQuery), "TRUNCATE") || strings.Contains(strings.ToUpper(runOwnedClaimQuery), "DELETE FROM") {
		t.Fatal("claim query includes cleanup")
	}
}
