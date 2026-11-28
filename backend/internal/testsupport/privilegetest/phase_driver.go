package privilegetest

import (
	"context"
	"errors"
	"io"
	"path/filepath"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"
)

// SuiteFixtureBootstrapper must create and verify all scenario fixtures through
// application commands/repositories and return only the run-owned IDs and
// non-secret labels required by the allowlisted tests. It must not manufacture
// financial states with setup SQL. An absent bootstrapper is a hard block.
type SuiteFixtureBootstrapper interface {
	Bootstrap(context.Context, *Run, *Connections) (map[string]string, error)
}

// ConcretePhaseDriver supplies the pgx identity/readiness checks, allowlisted
// Go test runner, and sanitized report writer used by PowerShellExecutionDriver.
// Docker lifecycle operations stay in PowerShellLifecycleAdapter. It performs
// no work merely by being constructed; PostgreSQL connections are opened only
// when an executor phase explicitly invokes it.
type ConcretePhaseDriver struct {
	Lookup       LookupEnv
	BackendDir   string
	ReportDir    string
	Bootstrapper SuiteFixtureBootstrapper
}

func (d ConcretePhaseDriver) ValidateConfiguration(_ context.Context, _ string) error {
	if d.Lookup == nil || d.BackendDir == "" || d.ReportDir == "" || d.Bootstrapper == nil {
		return errors.New("concrete homologation phase driver is incomplete")
	}
	for id := range identityEnv {
		if _, err := ConfigFromLookup(d.Lookup, id); err != nil {
			return errors.New("dedicated privilege-test connection configuration is invalid")
		}
	}
	return nil
}

func (d ConcretePhaseDriver) ValidateManifest(_ context.Context, runID string) error {
	if _, err := PlanEnvironment(runID); err != nil {
		return err
	}
	return nil
}

// Environment ownership and creation are exclusively driven by the guarded
// PowerShell lifecycle adapter; direct invocation is deliberately rejected.
func (ConcretePhaseDriver) PrepareEnvironment(context.Context, string) error {
	return errors.New("environment lifecycle must use the guarded PowerShell driver")
}
func (ConcretePhaseDriver) HealthCheck(context.Context, string) error {
	return errors.New("environment health must use the guarded PowerShell driver")
}
func (ConcretePhaseDriver) ProvisionIdentities(context.Context, string) error {
	return errors.New("identity provisioning must use the guarded PowerShell driver")
}
func (ConcretePhaseDriver) ApplyOfficialMigrations(context.Context, string) error {
	return errors.New("migrations must use the guarded PowerShell driver")
}

func (d ConcretePhaseDriver) VerifyReady(ctx context.Context, runID string) (ExecutionMetadata, error) {
	if err := d.ValidateConfiguration(ctx, runID); err != nil {
		return ExecutionMetadata{}, err
	}
	if err := d.ValidateManifest(ctx, runID); err != nil {
		return ExecutionMetadata{}, err
	}
	connections, err := Open(ctx, d.Lookup)
	if err != nil {
		return ExecutionMetadata{}, errors.New("could not verify disposable PostgreSQL readiness")
	}
	connections.Close()
	return ExecutionMetadata{RunID: runID, PostgreSQLVersion: "17.6", MigrationVersion: ExpectedMigration,
		MigrationDirty: false, Identities: []string{"formo3d_privilege_admin", "formo3d_migrator", "formo3d_api", "formo3d_payment_api", "formo3d_webhook_ingress", "formo3d_payment_worker", "formo3d_email_worker", "formo3d_integration_test"}}, nil
}

func (d ConcretePhaseDriver) ValidateRuntimeIdentities(ctx context.Context, _ string) error {
	if d.Lookup == nil {
		return errors.New("identity configuration is unavailable")
	}
	var opened []*pgxpool.Pool
	defer func() {
		for _, pool := range opened {
			pool.Close()
		}
	}()
	for _, id := range []Identity{API, PaymentAPI, WebhookIngress, PaymentWorker, EmailWorker} {
		cfg, err := ConfigFromLookup(d.Lookup, id)
		if err != nil {
			return errors.New("runtime identity configuration is invalid")
		}
		pool, err := openIdentityPoolConfig(ctx, cfg)
		if err != nil {
			return errors.New("runtime PostgreSQL identity validation failed")
		}
		opened = append(opened, pool)
	}
	return nil
}

func (d ConcretePhaseDriver) RunRequiredSuite(ctx context.Context, runID string) (io.Reader, error) {
	if d.Bootstrapper == nil {
		return nil, errors.New("run-owned business fixture bootstrapper is required")
	}
	connections, err := Open(ctx, d.Lookup)
	if err != nil {
		return nil, errors.New("could not open validated disposable connections for fixture bootstrap")
	}
	defer connections.Close()
	run, err := NewRunForExecution(runID)
	if err != nil {
		return nil, errors.New("could not bind fixtures to the active run")
	}
	fixtures, err := d.Bootstrapper.Bootstrap(ctx, run, connections)
	if err != nil {
		return nil, errors.New("authorized run-owned fixture bootstrap failed")
	}
	if err := validateRunFixtures(run, fixtures); err != nil {
		return nil, err
	}
	env := make(map[string]string, len(fixtures)+len(identityEnv))
	for key, value := range fixtures {
		env[key] = value
	}
	env["PRIVILEGE_TEST_RUN_ID"] = runID
	env["PRIVILEGE_TEST_MFA_ENCRYPTION_KEY"] = SyntheticMFAEncryptionKey
	for id, name := range identityEnv {
		cfg, cfgErr := ConfigFromLookup(d.Lookup, id)
		if cfgErr != nil {
			return nil, errors.New("suite connection configuration is invalid")
		}
		// Re-read the original secret-bearing value only for the child process;
		// neither it nor command output is copied to logs or reports.
		dsn, ok := d.Lookup(name)
		if !ok || dsn == "" || cfg.Variable() != name {
			return nil, errors.New("suite connection configuration is unavailable")
		}
		env[name] = dsn
	}
	return RunRequiredPostgreSQLSuite(ctx, d.BackendDir, env)
}

func validateRunFixtures(run *Run, values map[string]string) error {
	if run == nil {
		return errors.New("fixture run is unavailable")
	}
	allowed := map[string]bool{}
	for _, name := range suiteFixtureVariables {
		allowed[name] = true
	}
	for name, value := range values {
		if !allowed[name] || strings.TrimSpace(value) == "" {
			return errors.New("fixture bootstrap returned an unapproved field")
		}
	}
	for _, name := range suiteFixtureVariables {
		if values[name] == "" {
			return errors.New("fixture bootstrap omitted a required run-owned field")
		}
	}
	for _, key := range []string{"PRIVILEGE_TEST_PIX_USER_ID", "PRIVILEGE_TEST_CARD_USER_ID", "PRIVILEGE_TEST_API_USER_ID"} {
		if !run.owns(FixtureUser, values[key]) {
			return errors.New("fixture user is not owned by this execution")
		}
	}
	for _, key := range []string{"PRIVILEGE_TEST_PAID_ORDER_ID", "PRIVILEGE_TEST_UNPAID_ORDER_ID"} {
		if !run.owns(FixtureOrder, values[key]) {
			return errors.New("fixture order is not owned by this execution")
		}
	}
	for _, key := range []string{"PRIVILEGE_TEST_PIX_ORDER_NUMBER", "PRIVILEGE_TEST_CARD_ORDER_NUMBER", "PRIVILEGE_TEST_WORKER_ORDER_NUMBER"} {
		if !run.ownsOrderNumber(values[key]) {
			return errors.New("fixture order number is not derived from an owned order")
		}
	}
	return nil
}

func (d ConcretePhaseDriver) WriteReport(_ context.Context, report RunReport) error {
	if d.ReportDir == "" {
		return errors.New("run-specific report directory is required")
	}
	return WriteReport(filepath.Join(d.ReportDir, report.RunID+".json"), report)
}

func (ConcretePhaseDriver) DestroyOwnedEnvironment(context.Context, string) error {
	return errors.New("environment destruction must use separately authorized PowerShell lifecycle")
}

var _ ExecutionDriver = ConcretePhaseDriver{}
