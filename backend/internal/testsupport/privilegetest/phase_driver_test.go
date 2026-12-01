package privilegetest

import (
	"context"
	"strings"
	"testing"
)

func TestConcretePhaseDriverRequiresAllExplicitIdentitiesAndBootstrapper(t *testing.T) {
	lookup := func(name string) (string, bool) {
		id, ok := IdentityForEnvironmentVariable(name)
		if !ok {
			return "", false
		}
		return "postgres://" + identityUser[id] + ":synthetic-secret@127.0.0.1:5435/formo3d_privilege_test?sslmode=disable", true
	}
	driver := ConcretePhaseDriver{Lookup: lookup, BackendDir: "backend", ReportDir: "reports"}
	if err := driver.ValidateConfiguration(context.Background(), reportRunID); err == nil {
		t.Fatal("missing fixture bootstrapper accepted")
	}
	driver.Bootstrapper = fixtureBootstrapFake{}
	if err := driver.ValidateConfiguration(context.Background(), reportRunID); err != nil {
		t.Fatal("complete explicit DSN set rejected")
	}
	driver.Lookup = func(name string) (string, bool) {
		if name == identityEnv[API] {
			return "", false
		}
		return lookup(name)
	}
	if err := driver.ValidateConfiguration(context.Background(), reportRunID); err == nil || strings.Contains(err.Error(), "synthetic-secret") {
		t.Fatal("missing DSN accepted or secret leaked")
	}
}

type fixtureBootstrapFake struct{}

func (fixtureBootstrapFake) Bootstrap(context.Context, *Run, *Connections) (map[string]string, error) {
	return nil, nil
}

func TestPhaseEvidenceRejectsMissingAndSecretBearingPhases(t *testing.T) {
	if err := validatePhaseResults([]PhaseResult{{ID: "configuration", Status: StatusPass, Evidence: "secret=abc"}}); err == nil {
		t.Fatal("incomplete/secret-bearing phase evidence accepted")
	}
	evidence := []string{"target_configuration_validated", "run_manifest_validated", "owned_environment_prepared_and_postchecked", "postgres_health_and_target_verified", "runtime_identity_postconditions_verified", "official_migration_postcondition_verified", "postgres_version_migration_and_run_verified", "all_required_runtime_identities_verified", "go_test_json_event_stream_collected"}
	phases := make([]PhaseResult, 0, len(requiredExecutionPhases))
	for i, id := range requiredExecutionPhases {
		phases = append(phases, PhaseResult{ID: id, Status: StatusPass, Evidence: evidence[i]})
	}
	phases[3].Evidence = "secret=abc"
	if err := validatePhaseResults(phases); err == nil {
		t.Fatal("secret-bearing phase evidence accepted")
	}
}

func TestRunSuiteFixtureValuesMustBelongToExecutionUUID(t *testing.T) {
	run, err := NewRunForExecution(reportRunID)
	if err != nil {
		t.Fatal(err)
	}
	newID := func(kind FixtureKind) string {
		t.Helper()
		id, createErr := run.NewFixtureID(kind)
		if createErr != nil {
			t.Fatal(createErr)
		}
		return id
	}
	pixUser, cardUser, apiUser := newID(FixtureUser), newID(FixtureUser), newID(FixtureUser)
	paidOrder, unpaidOrder, workerOrder := newID(FixtureOrder), newID(FixtureOrder), newID(FixtureOrder)
	orderNumber := func(id string) string { return "O-" + strings.ToUpper(strings.ReplaceAll(id, "-", "")) }
	values := map[string]string{
		"PRIVILEGE_TEST_PIX_USER_ID": pixUser, "PRIVILEGE_TEST_CARD_USER_ID": cardUser,
		"PRIVILEGE_TEST_API_USER_ID": apiUser, "PRIVILEGE_TEST_PAID_ORDER_ID": paidOrder,
		"PRIVILEGE_TEST_UNPAID_ORDER_ID": unpaidOrder, "PRIVILEGE_TEST_PIX_ORDER_NUMBER": orderNumber(paidOrder),
		"PRIVILEGE_TEST_CARD_ORDER_NUMBER": orderNumber(unpaidOrder), "PRIVILEGE_TEST_WORKER_ORDER_NUMBER": orderNumber(workerOrder),
	}
	if err := validateRunFixtures(run, values); err != nil {
		t.Fatalf("owned fixture set rejected: %v", err)
	}
	values["PRIVILEGE_TEST_API_USER_ID"] = "f47ac10b-58cc-4372-a567-0e02b2c3d478"
	if err := validateRunFixtures(run, values); err == nil {
		t.Fatal("fixture from another execution was accepted")
	}
}
