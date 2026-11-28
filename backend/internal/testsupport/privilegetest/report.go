package privilegetest

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

type ResultStatus string

const (
	StatusPass    ResultStatus = "PASS"
	StatusFail    ResultStatus = "FAIL"
	StatusSkip    ResultStatus = "SKIP"
	StatusBlocked ResultStatus = "BLOCKED"
)

type RequiredScenario struct {
	ID             string   `json:"id"`
	GoTestName     string   `json:"go_test_name"`
	Area           string   `json:"area"`
	Adapter        string   `json:"adapter"`
	Service        string   `json:"service"`
	ProviderMock   string   `json:"provider_mock"`
	Authentication string   `json:"authentication_flow"`
	Bootstrap      string   `json:"bootstrap"`
	Fixtures       string   `json:"fixtures"`
	Identity       string   `json:"identity"`
	Pool           string   `json:"pool"`
	Dependencies   []string `json:"dependencies"`
	Persistence    string   `json:"persistence_check"`
	Concurrency    string   `json:"concurrency_check"`
	Rollback       string   `json:"rollback_check"`
	Acceptance     string   `json:"acceptance_criterion"`
	Readiness      string   `json:"readiness"`
}

// requiredScenarios is the explicit acceptance contract. A test added to the
// repository is not considered homologated until it is listed here and its
// result is observed. Composite PostgreSQL tests may cover several assertions;
// their subtest events are considered when deriving the parent result.
var requiredScenarios = [...]RequiredScenario{
	{ID: "admin_login_mfa", GoTestName: "TestPrivilegeAdminBootstrapHTTPJourneyPostgreSQL", Area: "identity"},
	{ID: "admin_reauthentication", GoTestName: "TestPrivilegeAdminBootstrapHTTPJourneyPostgreSQL", Area: "identity"},
	{ID: "admin_role_and_session_revocation_concurrency", GoTestName: "TestAdminSessionOperationsSerializeWithRoleChangeAndRevocationPostgreSQL", Area: "identity"},
	{ID: "runtime_privilege_matrix", GoTestName: "TestRuntimePrivilegeMatrixPostgreSQL", Area: "security"},
	{ID: "migrator_set_owner_role", GoTestName: "TestMigratorCanSetOwnerRolePostgreSQL", Area: "security"},
	{ID: "protected_row_locks", GoTestName: "TestPaymentAndWebhookRolesCannotLockProtectedRowsPostgreSQL", Area: "security"},
	{ID: "financial_helper_boundaries", GoTestName: "TestRuntimeRolesCannotExecuteFinancialHelpersOutsideTheirBoundaryPostgreSQL", Area: "security"},
	{ID: "webhook_duplicate_concurrency", GoTestName: "TestWebhookIngressConcurrentDuplicateReceiptPostgreSQL", Area: "finance"},
	{ID: "pix_reservation_concurrency", GoTestName: "TestPaymentAPIConcurrentPIXReservationIsIdempotentPostgreSQL", Area: "finance"},
	{ID: "card_reservation_concurrency", GoTestName: "TestPaymentAPIConcurrentCardReservationHasSingleWinnerPostgreSQL", Area: "finance"},
	{ID: "payment_search_path_shadow", GoTestName: "TestPaymentOrderLockHelperIgnoresSearchPathShadowPostgreSQL", Area: "security"},
	{ID: "paid_order_production_gate", GoTestName: "TestProductionJobDefinerRequiresSettlementAndRollsBackPostgreSQL", Area: "production"},
	{ID: "integration_database_boundary", GoTestName: "TestIntegrationRoleCannotConnectToOtherDatabasePostgreSQL", Area: "security"},
	{ID: "api_order_boundary", GoTestName: "TestAPICanCreateOrderButCannotMutatePaymentsPostgreSQL", Area: "api"},
	{ID: "restricted_objects_and_ddl", GoTestName: "TestRuntimeRolesCannotReadRestrictedObjectsOrCreatePublicDDLPostgreSQL", Area: "security"},
	{ID: "worker_reconciliation_refund_atomicity", GoTestName: "TestPaymentWorkerReconciliationAtomicityAndRefundPostgreSQL", Area: "finance"},
	{ID: "inbox_receive_durable", GoTestName: "TestPaymentWebhookInboxReceivePostgreSQL", Area: "finance"},
	{ID: "inbox_worker_leases_and_recovery", GoTestName: "TestPaymentWebhookInboxWorkerPostgreSQL", Area: "finance"},
	{ID: "inbox_reconciliation_ordering", GoTestName: "TestPaymentWebhookInboxReconciliationOrderingAndStatusesPostgreSQL", Area: "finance"},
	{ID: "inbox_atomic_completion_workers", GoTestName: "TestPaymentWebhookInboxAtomicCompletionAndConcurrentWorkersPostgreSQL", Area: "finance"},
	{ID: "inbox_card_approval", GoTestName: "TestPaymentWebhookInboxCardApprovalPostgreSQL", Area: "finance"},
	{ID: "production_lifecycle", GoTestName: "TestProductionLifecycleIntegration", Area: "production"},
	{ID: "production_integrity", GoTestName: "TestProductionIntegrityIntegration", Area: "production"},
	{ID: "production_analytics", GoTestName: "TestProductionAnalyticsPostgreSQL", Area: "production"},
	{ID: "production_cost_profiles", GoTestName: "TestProductionCostsPostgreSQL", Area: "production"},
	{ID: "production_cost_concurrency", GoTestName: "TestProductionCostsConcurrencyPostgreSQL", Area: "production"},
	{ID: "email_outbox_processing", GoTestName: "TestEmailWorkerClaimsAndCompletesOutboxPostgreSQL", Area: "operations"},
}

// requiredScenarioEvidence records the reviewed execution contract for each
// mandatory test. These are static readiness facts, not evidence that a test
// has run; every row starts BLOCKED until runtime results are collected.
var requiredScenarioEvidence = map[string]RequiredScenario{
	"admin_login_mfa":                               {Bootstrap: "one-shot synthetic first-admin bootstrap under formo3d_privilege_admin, bound to run UUID; actual login and MFA enrollment through NewRootHandler", Identity: "setup only for empty-db bootstrap; formo3d_api for HTTP authentication and session writes; formo3d_integration_test for read-only verification", Pool: "separate setup, API and integration pools", Dependencies: []string{"clean disposable PostgreSQL 17.6 at migration 31", "MFA encryption test key", "loopback NewRootHandler"}, Persistence: "admin, enabled MFA factor, issued-then-revoked session and run-tagged bootstrap audit read back", Concurrency: "advisory transaction lock serializes first-admin bootstrap", Rollback: "bootstrap transaction is atomic; after commit, failed HTTP journey requires discarding the complete disposable database", Readiness: "BLOCKED: until this privilege-test PostgreSQL test passes with real separated identities"},
	"admin_reauthentication":                        {Bootstrap: "same run-owned first administrator and real MFA session as admin_login_mfa", Identity: "formo3d_api for reauthentication issuance and consumption; formo3d_integration_test for readback", Pool: "separate API and integration pools", Dependencies: []string{"real MFA enrollment", "recovery-code reauthentication", "reauthenticated protected mutation"}, Persistence: "consumed reauthentication evidence and revoked session read back", Concurrency: "single-use reauthentication evidence", Rollback: "after bootstrap commit, any failure requires discarding the complete disposable database", Readiness: "BLOCKED: requires real PostgreSQL privilege-test execution"},
	"admin_role_and_session_revocation_concurrency": {Bootstrap: "test-owned admins and sessions", Identity: "formo3d_integration_test", Pool: "independent TestSupport pools", Dependencies: []string{"official migrations", "MFA/session fixtures"}, Persistence: "post-race session and role state", Concurrency: "independent connections", Rollback: "drop test-owned schema", Readiness: "BLOCKED: TEST_DATABASE_URL contract is incompatible with privilege-test DSN"},
	"runtime_privilege_matrix":                      {Bootstrap: "disposable database provisioned with roles and migrations", Identity: "all five runtime roles", Pool: "one explicit pool per runtime role", Dependencies: []string{"migration 000030", "migration 000031", "runtime grants"}, Persistence: "positive and denied statements", Concurrency: "not applicable", Rollback: "discard disposable database", Readiness: "BLOCKED: runtime bootstrap is not currently connected to phase driver"},
	"migrator_set_owner_role":                       {Bootstrap: "disposable database with migrator membership", Identity: "formo3d_migrator", Pool: "migrator pool", Dependencies: []string{"owner role", "SET ROLE membership"}, Persistence: "DDL ownership assertions", Concurrency: "not applicable", Rollback: "discard disposable database", Readiness: "BLOCKED: requires real disposable DB run"},
	"protected_row_locks":                           {Bootstrap: "run-owned paid/order fixture", Identity: "payment_api and webhook_ingress", Pool: "separate role pools", Dependencies: []string{"payment row-lock helper"}, Persistence: "protected-row lock attempts denied", Concurrency: "database lock boundary", Rollback: "transaction rollback", Readiness: "BLOCKED: paid fixture bootstrap absent"},
	"financial_helper_boundaries":                   {Bootstrap: "run-owned order fixture", Identity: "api, payment_api, webhook_ingress, email_worker", Pool: "separate role pools", Dependencies: []string{"migrations 000030-000031"}, Persistence: "EXECUTE allow/deny results", Concurrency: "not applicable", Rollback: "transaction rollback", Readiness: "BLOCKED: suite fixture bootstrap absent"},
	"webhook_duplicate_concurrency":                 {Bootstrap: "authenticated synthetic webhook with run-owned delivery identity", Identity: "webhook_ingress", Pool: "two ingress pools", Dependencies: []string{"Inbox schema", "local HMAC fixture"}, Persistence: "single durable inbox/replay record", Concurrency: "two independent sessions", Rollback: "atomic receive transaction", Readiness: "BLOCKED: current test uses TestSupport schema/TEST_DATABASE_URL"},
	"pix_reservation_concurrency":                   {Bootstrap: "run-owned unpaid order and customer", Identity: "payment_api", Pool: "two payment API pools", Dependencies: []string{"payment service", "local fake provider"}, Persistence: "one reservation/attempt after race", Concurrency: "two independent sessions", Rollback: "reservation transaction rollback", Readiness: "BLOCKED: service bootstrap not wired into harness"},
	"card_reservation_concurrency":                  {Bootstrap: "run-owned unpaid order and customer", Identity: "payment_api", Pool: "two payment API pools", Dependencies: []string{"payment service", "local fake provider"}, Persistence: "single winning card attempt", Concurrency: "two independent sessions", Rollback: "reservation transaction rollback", Readiness: "BLOCKED: service bootstrap not wired into harness"},
	"payment_search_path_shadow":                    {Bootstrap: "test-created shadow objects", Identity: "payment_api", Pool: "payment API plus isolated shadow schema", Dependencies: []string{"fixed qualified SQL helper"}, Persistence: "protected canonical row unchanged", Concurrency: "not applicable", Rollback: "drop isolated schema", Readiness: "BLOCKED: privilege-test runtime execution required"},
	"paid_order_production_gate":                    {Bootstrap: "paid and unpaid run-owned orders created through approved payment flow", Identity: "api", Pool: "API pool", Dependencies: []string{"financial settlement", "production-job definer"}, Persistence: "job created only for settled order; rollback asserted", Concurrency: "idempotent retry", Rollback: "same transaction rollback", Readiness: "BLOCKED: paid fixture bootstrap absent"},
	"integration_database_boundary":                 {Bootstrap: "disposable database identity configuration", Identity: "formo3d_integration_test", Pool: "integration pool", Dependencies: []string{"database CONNECT ACL"}, Persistence: "allowed target succeeds; other target refused", Concurrency: "not applicable", Rollback: "no business writes", Readiness: "BLOCKED: requires disposable DB run"},
	"api_order_boundary":                            {Bootstrap: "run-owned customer and catalog fixture", Identity: "api", Pool: "API pool", Dependencies: []string{"authorized order creation command"}, Persistence: "order persists; payment mutation is denied", Concurrency: "not applicable", Rollback: "command transaction", Readiness: "BLOCKED: order service fixture adapter absent"},
	"restricted_objects_and_ddl":                    {Bootstrap: "disposable migrated schema", Identity: "all runtime roles", Pool: "separate runtime pools", Dependencies: []string{"least-privilege grants"}, Persistence: "forbidden reads/DDL fail", Concurrency: "not applicable", Rollback: "discard disposable database", Readiness: "BLOCKED: requires real disposable DB run"},
	"worker_reconciliation_refund_atomicity":        {Bootstrap: "run-owned order/payment/attempt via authorized reservation; provider snapshots mocked", Identity: "payment_worker", Pool: "worker pool", Dependencies: []string{"Inbox processor", "reconciliation transaction"}, Persistence: "payment/refund/order/job final state checked", Concurrency: "worker race covered by test", Rollback: "single reconciliation transaction", Readiness: "BLOCKED: financial bootstrap must use app commands"},
	"inbox_receive_durable":                         {Bootstrap: "signed synthetic delivery", Identity: "webhook_ingress", Pool: "ingress pool", Dependencies: []string{"Inbox migration", "local HMAC verifier"}, Persistence: "Inbox and replay key committed atomically", Concurrency: "duplicate replay cases", Rollback: "same transaction", Readiness: "BLOCKED: TestSupport target differs from privilege-test contract"},
	"inbox_worker_leases_and_recovery":              {Bootstrap: "run-owned received event", Identity: "payment_worker", Pool: "worker pool", Dependencies: []string{"Inbox claim/lease repository"}, Persistence: "fencing/retry/dead-letter states", Concurrency: "multiple workers", Rollback: "claim/finalize transaction semantics", Readiness: "BLOCKED: TestSupport target differs from privilege-test contract"},
	"inbox_reconciliation_ordering":                 {Bootstrap: "run-owned payment and provider snapshots", Identity: "payment_worker", Pool: "worker pool", Dependencies: []string{"local provider mock", "reconciler"}, Persistence: "authoritative state ordering checked", Concurrency: "out-of-order snapshots", Rollback: "atomic reconciler transaction", Readiness: "BLOCKED: TestSupport target differs from privilege-test contract"},
	"inbox_atomic_completion_workers":               {Bootstrap: "run-owned received event and payment", Identity: "payment_worker", Pool: "independent worker pools", Dependencies: []string{"lease/fencing", "reconciler"}, Persistence: "no lost event or duplicate financial effect", Concurrency: "two workers", Rollback: "reconcile and inbox completion atomicity", Readiness: "BLOCKED: TestSupport target differs from privilege-test contract"},
	"inbox_card_approval":                           {Bootstrap: "run-owned card reservation and provider snapshot mock", Identity: "payment_worker", Pool: "worker pool", Dependencies: []string{"local provider mock", "reconciler"}, Persistence: "card approval and order/job state", Concurrency: "idempotent reprocessing", Rollback: "reconciliation transaction", Readiness: "BLOCKED: TestSupport target differs from privilege-test contract"},
	"production_lifecycle":                          {Bootstrap: "catalog, order, settlement, printer, spool, run and authenticated manager/operator", Identity: "production API identity is not yet part of current eight-DSN contract", Pool: "production command pool required", Dependencies: []string{"official migrations", "real admin sessions/MFA", "append-only history"}, Persistence: "jobs/runs/material/cost/inspection history", Concurrency: "material and transition races", Rollback: "discard disposable database", Readiness: "BLOCKED: test fabricates admin Session and uses TEST_DATABASE_URL"},
	"production_integrity":                          {Bootstrap: "run-owned production fixtures via domain commands", Identity: "production runtime role", Pool: "production pool", Dependencies: []string{"triggers", "FKs", "append-only history"}, Persistence: "integrity checks and immutable event history", Concurrency: "as defined by test", Rollback: "discard disposable database", Readiness: "BLOCKED: uses TestSupport contract, not current privilege-test DSN"},
	"production_analytics":                          {Bootstrap: "run-owned completed jobs/runs and cost snapshots via commands", Identity: "production runtime role", Pool: "production pool", Dependencies: []string{"production history", "valid material balances"}, Persistence: "aggregate expectations verified", Concurrency: "none", Rollback: "discard disposable database", Readiness: "BLOCKED: uses TestSupport contract, not current privilege-test DSN"},
	"production_cost_profiles":                      {Bootstrap: "run-owned production cost profile and version", Identity: "production runtime role", Pool: "production pool", Dependencies: []string{"cost manager authorization"}, Persistence: "versioned profile readback", Concurrency: "none", Rollback: "discard disposable database", Readiness: "BLOCKED: uses TestSupport contract, not current privilege-test DSN"},
	"production_cost_concurrency":                   {Bootstrap: "run-owned cost profile and concurrent updates", Identity: "production runtime role", Pool: "independent production pools", Dependencies: []string{"versioned cost command"}, Persistence: "single valid version transition", Concurrency: "independent sessions", Rollback: "discard disposable database", Readiness: "BLOCKED: uses TestSupport contract, not current privilege-test DSN"},
	"email_outbox_processing":                       {Bootstrap: "enqueue via run-owned Outbox adapter; explicit IDs only", Identity: "email_worker", Pool: "identity-validated Email Worker pool", Dependencies: []string{"Outbox cipher", "delivery state machine", "local sender mock", "run UUID namespace"}, Persistence: "claim/sent/failure/event/suppression readback", Concurrency: "independent email worker pools and SKIP LOCKED", Rollback: "claim/complete transaction behavior; disposable database for history", Readiness: "BLOCKED: adapter is not yet exercised against the disposable PostgreSQL runtime"},
}

// RequiredScenarios returns a copy so consumers cannot weaken the gate by
// mutating its mandatory scenario registry.
func RequiredScenarios() []RequiredScenario {
	result := append([]RequiredScenario(nil), requiredScenarios[:]...)
	for i := range result {
		switch result[i].Area {
		case "identity":
			result[i].Service = "identity/admin application services"
		case "finance":
			result[i].Service = "payment, webhook inbox and reconciliation application services"
		case "production":
			result[i].Service = "production application services"
		case "api":
			result[i].Service = "API application command and runtime authorization"
		case "operations":
			result[i].Service = "Email Outbox and delivery webhook"
		case "security":
			result[i].Service = "PostgreSQL runtime privilege boundary"
		}
		if result[i].Area == "finance" || result[i].ID == "paid_order_production_gate" {
			result[i].ProviderMock = "deterministic local payment-provider double; no external HTTP"
		} else {
			result[i].ProviderMock = "not applicable"
		}
		if strings.HasPrefix(result[i].ID, "admin_") || result[i].ID == "production_lifecycle" || result[i].ID == "production_integrity" {
			result[i].Authentication = "real admin login/MFA required; constructed Session is not evidence"
		} else {
			result[i].Authentication = "not applicable to this scenario"
		}
		if details, ok := requiredScenarioEvidence[result[i].ID]; ok {
			result[i].Bootstrap = details.Bootstrap
			result[i].Fixtures = details.Bootstrap
			result[i].Identity = details.Identity
			result[i].Pool = details.Pool
			result[i].Dependencies = append([]string(nil), details.Dependencies...)
			result[i].Persistence = details.Persistence
			result[i].Concurrency = details.Concurrency
			result[i].Rollback = details.Rollback
			result[i].Acceptance = "Go test assertions plus explicit database read-back; not executed in this preparation"
			result[i].Readiness = details.Readiness
		}
		result[i].Adapter = requiredScenarioAdapter(result[i].ID)
	}
	return result
}

func requiredScenarioAdapter(id string) string {
	switch id {
	case "admin_login_mfa", "admin_reauthentication":
		return "TestPrivilegeAdminBootstrapHTTPJourneyPostgreSQL: setup-only one-shot bootstrap plus real NewRootHandler login/MFA/RBAC/reauth/revocation"
	case "pix_reservation_concurrency", "card_reservation_concurrency", "webhook_duplicate_concurrency", "paid_order_production_gate", "worker_reconciliation_refund_atomicity", "inbox_receive_durable", "inbox_worker_leases_and_recovery", "inbox_reconciliation_ordering", "inbox_atomic_completion_workers", "inbox_card_approval":
		return "FinancialJourney real service/repository composition; run-owned scenario bootstrap pending"
	case "email_outbox_processing":
		return "RunOwnedOutboxJourney bound to identity-validated Email Worker pool; PostgreSQL run pending"
	default:
		return "No concrete privilege-test journey adapter; BLOCKED"
	}
}

type ScenarioResult struct {
	ID       string        `json:"id"`
	Area     string        `json:"area"`
	Status   ResultStatus  `json:"status"`
	Duration time.Duration `json:"duration_ns"`
}

// PhaseResult is sanitized operational evidence for one executor phase. Evidence
// is a closed vocabulary, never command output, SQL text, a DSN, or a secret.
type PhaseResult struct {
	ID       string        `json:"id"`
	Status   ResultStatus  `json:"status"`
	Duration time.Duration `json:"duration_ns"`
	Evidence string        `json:"evidence"`
}

type RunReport struct {
	RunID                  string           `json:"run_id"`
	StartedAt              time.Time        `json:"started_at"`
	FinishedAt             time.Time        `json:"finished_at"`
	PostgreSQLVersion      string           `json:"postgresql_version,omitempty"`
	MigrationVersion       int64            `json:"migration_version,omitempty"`
	MigrationDirty         bool             `json:"migration_dirty"`
	IdentitiesValidated    bool             `json:"identities_validated"`
	Identities             []string         `json:"identities"`
	Required               int              `json:"required_scenarios"`
	Pass                   int              `json:"pass"`
	Fail                   int              `json:"fail"`
	Skip                   int              `json:"skip"`
	Blocked                int              `json:"blocked"`
	Result                 string           `json:"result"`
	EnvironmentDisposition string           `json:"environment_disposition"`
	Scenarios              []ScenarioResult `json:"scenarios"`
	Phases                 []PhaseResult    `json:"phases,omitempty"`
}

var requiredExecutionPhases = []string{
	"configuration", "manifest", "environment", "health", "identities_provisioned",
	"migrations", "readiness", "runtime_identities", "required_suite",
}

var allowedPhaseEvidence = map[string]bool{
	"target_configuration_validated": true, "run_manifest_validated": true,
	"owned_environment_prepared_and_postchecked": true, "postgres_health_and_target_verified": true,
	"runtime_identity_postconditions_verified": true, "official_migration_postcondition_verified": true,
	"postgres_version_migration_and_run_verified": true, "all_required_runtime_identities_verified": true,
	"go_test_json_event_stream_collected": true, "cancelled": true, "phase_failed": true,
	"readiness_failed": true, "suite_execution_failed": true, "not_reached": true,
}

func validatePhaseResults(phases []PhaseResult) error {
	if len(phases) == 0 { // Reports built directly from a go-test stream remain useful in unit tests.
		return nil
	}
	if len(phases) != len(requiredExecutionPhases) {
		return errors.New("homologation phase evidence is incomplete")
	}
	for i, phase := range phases {
		if phase.ID != requiredExecutionPhases[i] || phase.Duration < 0 || !allowedPhaseEvidence[phase.Evidence] {
			return errors.New("homologation phase evidence is invalid")
		}
		if phase.Status != StatusPass && phase.Status != StatusFail && phase.Status != StatusBlocked {
			return errors.New("homologation phase status is invalid")
		}
		if phase.Status == StatusPass && phase.Evidence == "not_verified" {
			return errors.New("unverified phase cannot pass")
		}
	}
	return nil
}

type goTestEvent struct {
	Time    time.Time `json:"Time"`
	Action  string    `json:"Action"`
	Package string    `json:"Package"`
	Test    string    `json:"Test"`
	Elapsed float64   `json:"Elapsed"`
	Output  string    `json:"Output"`
}

type observedTest struct {
	started time.Time
	passed  bool
	failed  bool
	skipped bool
	elapsed time.Duration
}

// BuildRunReport consumes `go test -json` output. It deliberately ignores
// arbitrary Output text, so error messages, DSNs, and credentials are never
// copied into the evidence report.
func BuildRunReport(runID string, started, finished time.Time, output io.Reader, exitErr error, postgresVersion string, migration int64, migrationDirty, identitiesValidated bool, identities []string) (RunReport, error) {
	if !validUUID.MatchString(runID) || output == nil || finished.Before(started) || validateScenarioRegistry() != nil {
		return RunReport{}, errors.New("homologation report input is invalid")
	}
	observed, err := parseGoTestEvents(output)
	if err != nil {
		return RunReport{}, err
	}
	cleanIdentities, identitiesErr := sanitizeIdentityNames(identities)
	if identitiesErr != nil {
		return RunReport{}, identitiesErr
	}
	if postgresVersion != "17.6" {
		postgresVersion = ""
	}
	report := RunReport{RunID: runID, StartedAt: started.UTC(), FinishedAt: finished.UTC(), PostgreSQLVersion: postgresVersion, MigrationVersion: migration, MigrationDirty: migrationDirty, IdentitiesValidated: identitiesValidated, Identities: cleanIdentities, Required: len(requiredScenarios), Result: "NO-GO", EnvironmentDisposition: "retained"}
	for _, required := range requiredScenarios {
		status := StatusBlocked
		duration := time.Duration(0)
		if got, ok := observed[required.GoTestName]; ok {
			duration = got.elapsed
			switch {
			case got.failed:
				status = StatusFail
			case got.skipped:
				status = StatusSkip
			case got.passed && exitErr == nil:
				status = StatusPass
			case got.passed:
				status = StatusFail
			}
		}
		report.Scenarios = append(report.Scenarios, ScenarioResult{ID: required.ID, Area: required.Area, Status: status, Duration: duration})
		switch status {
		case StatusPass:
			report.Pass++
		case StatusFail:
			report.Fail++
		case StatusSkip:
			report.Skip++
		case StatusBlocked:
			report.Blocked++
		}
	}
	if report.Required > 0 && report.Pass == report.Required && report.Fail == 0 && report.Skip == 0 && report.Blocked == 0 && exitErr == nil && report.PostgreSQLVersion == "17.6" && report.MigrationVersion == ExpectedMigration && !report.MigrationDirty && identitiesValidated && hasRequiredIdentities(cleanIdentities) {
		report.Result = "GO"
	}
	return report, nil
}

func validateScenarioRegistry() error {
	ids := map[string]bool{}
	testScenarios := map[string][]string{}
	for _, s := range requiredScenarios {
		if strings.TrimSpace(s.ID) == "" || strings.TrimSpace(s.GoTestName) == "" || strings.TrimSpace(s.Area) == "" || ids[s.ID] {
			return errors.New("mandatory scenario registry is invalid")
		}
		ids[s.ID] = true
		testScenarios[s.GoTestName] = append(testScenarios[s.GoTestName], s.ID)
	}
	for testName, scenarios := range testScenarios {
		if len(scenarios) == 1 {
			continue
		}
		if testName != "TestPrivilegeAdminBootstrapHTTPJourneyPostgreSQL" || len(scenarios) != 2 {
			return errors.New("mandatory scenarios may share only the reviewed administrator identity journey")
		}
		found := map[string]bool{}
		for _, id := range scenarios {
			found[id] = true
		}
		if !found["admin_login_mfa"] || !found["admin_reauthentication"] {
			return errors.New("administrator journey scenario mapping is invalid")
		}
	}
	if len(requiredScenarios) == 0 {
		return errors.New("mandatory scenario registry is empty")
	}
	return nil
}

func sanitizeIdentityNames(names []string) ([]string, error) {
	allowed := map[string]bool{"formo3d_privilege_admin": true, "formo3d_migrator": true, "formo3d_api": true, "formo3d_payment_api": true, "formo3d_webhook_ingress": true, "formo3d_payment_worker": true, "formo3d_email_worker": true, "formo3d_integration_test": true}
	seen := map[string]bool{}
	for _, name := range names {
		if !allowed[name] {
			return nil, errors.New("report contains an unapproved identity label")
		}
		seen[name] = true
	}
	out := make([]string, 0, len(seen))
	for name := range seen {
		out = append(out, name)
	}
	sort.Strings(out)
	return out, nil
}

func hasRequiredIdentities(names []string) bool {
	set := map[string]bool{}
	for _, name := range names {
		set[name] = true
	}
	for _, name := range []string{"formo3d_migrator", "formo3d_api", "formo3d_payment_api", "formo3d_webhook_ingress", "formo3d_payment_worker", "formo3d_email_worker", "formo3d_integration_test"} {
		if !set[name] {
			return false
		}
	}
	return true
}

func parseGoTestEvents(r io.Reader) (map[string]observedTest, error) {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 4096), 4*1024*1024)
	items := map[string]observedTest{}
	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		var event goTestEvent
		if err := json.Unmarshal(line, &event); err != nil {
			return nil, errors.New("go test JSON event stream is invalid")
		}
		if event.Test == "" {
			continue
		}
		root := strings.Split(event.Test, "/")[0]
		item := items[root]
		switch event.Action {
		case "run":
			if !strings.Contains(event.Test, "/") && !event.Time.IsZero() {
				item.started = event.Time
			}
		case "pass":
			if !strings.Contains(event.Test, "/") {
				item.passed = true
				if event.Elapsed > 0 {
					item.elapsed = time.Duration(event.Elapsed * float64(time.Second))
				}
			}
		case "fail":
			item.failed = true
			if !strings.Contains(event.Test, "/") && event.Elapsed > 0 {
				item.elapsed = time.Duration(event.Elapsed * float64(time.Second))
			}
		case "skip":
			item.skipped = true
		}
		items[root] = item
	}
	if err := scanner.Err(); err != nil {
		return nil, errors.New("could not read go test JSON event stream")
	}
	return items, nil
}

// WriteReport creates a new report and refuses to overwrite prior evidence.
// Callers must supply a run-specific destination.
func WriteReport(path string, report RunReport) error {
	if path == "" || !validUUID.MatchString(report.RunID) || report.Result != "GO" && report.Result != "NO-GO" {
		return errors.New("homologation report destination or content is invalid")
	}
	if err := validateReport(report); err != nil {
		return err
	}
	clean := filepath.Clean(path)
	if filepath.Base(clean) == "." || filepath.Base(clean) == string(filepath.Separator) {
		return errors.New("homologation report destination is invalid")
	}
	if err := os.MkdirAll(filepath.Dir(clean), 0700); err != nil {
		return errors.New("could not create report directory")
	}
	f, err := os.OpenFile(clean, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return errors.New("report already exists or could not be created")
	}
	encErr := json.NewEncoder(f).Encode(report)
	closeErr := f.Close()
	if encErr != nil || closeErr != nil {
		_ = os.Remove(clean)
		return fmt.Errorf("could not write sanitized homologation report")
	}
	return nil
}

func validateReport(r RunReport) error {
	if r.Required != len(requiredScenarios) || r.PostgreSQLVersion != "" && r.PostgreSQLVersion != "17.6" || r.MigrationVersion != 0 && r.MigrationVersion != ExpectedMigration || (r.EnvironmentDisposition != "retained" && r.EnvironmentDisposition != "discarded" && r.EnvironmentDisposition != "cleanup_failed" && r.EnvironmentDisposition != "not_prepared") {
		return errors.New("homologation report metadata is not sanitized")
	}
	if err := validatePhaseResults(r.Phases); err != nil {
		return err
	}
	if _, err := sanitizeIdentityNames(r.Identities); err != nil {
		return err
	}
	known := map[string]RequiredScenario{}
	for _, s := range requiredScenarios {
		known[s.ID] = s
	}
	seen := map[string]bool{}
	counts := map[ResultStatus]int{}
	for _, result := range r.Scenarios {
		if _, ok := known[result.ID]; !ok || seen[result.ID] || result.Duration < 0 || result.Area != known[result.ID].Area {
			return errors.New("homologation report contains an unknown or duplicate scenario")
		}
		if result.Status != StatusPass && result.Status != StatusFail && result.Status != StatusSkip && result.Status != StatusBlocked {
			return errors.New("homologation report contains an invalid status")
		}
		seen[result.ID] = true
		counts[result.Status]++
	}
	if len(seen) != r.Required || counts[StatusPass] != r.Pass || counts[StatusFail] != r.Fail || counts[StatusSkip] != r.Skip || counts[StatusBlocked] != r.Blocked {
		return errors.New("homologation report totals do not match scenario results")
	}
	expectedResult := "NO-GO"
	phasesPass := len(r.Phases) == 0
	if len(r.Phases) > 0 {
		phasesPass = true
		for _, phase := range r.Phases {
			if phase.Status != StatusPass {
				phasesPass = false
				break
			}
		}
	}
	if r.Pass == r.Required && r.Fail == 0 && r.Skip == 0 && r.Blocked == 0 && r.PostgreSQLVersion == "17.6" && r.MigrationVersion == ExpectedMigration && !r.MigrationDirty && r.IdentitiesValidated && hasRequiredIdentities(r.Identities) && r.EnvironmentDisposition != "cleanup_failed" && r.EnvironmentDisposition != "not_prepared" && phasesPass {
		expectedResult = "GO"
	}
	if r.Result != expectedResult {
		return errors.New("homologation report result violates the mandatory gate")
	}
	return nil
}

// ScenarioStatus validates externally collected status labels. Unknown values
// are rejected instead of being normalized to success.
func ScenarioStatus(value string) (ResultStatus, error) {
	s := ResultStatus(strings.ToUpper(strings.TrimSpace(value)))
	switch s {
	case StatusPass, StatusFail, StatusSkip, StatusBlocked:
		return s, nil
	default:
		return "", errors.New("unknown homologation scenario status")
	}
}
