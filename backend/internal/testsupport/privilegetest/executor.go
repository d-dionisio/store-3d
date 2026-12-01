package privilegetest

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"
)

type ExecutionMetadata struct {
	RunID               string
	PostgreSQLVersion   string
	MigrationVersion    int64
	MigrationDirty      bool
	IdentitiesValidated bool
	Identities          []string
}

// ExecutionDriver is the boundary to Docker, migration, role, and test-runner
// adapters. The package itself has no Docker/PostgreSQL side effects; callers
// must provide explicit adapters. Each phase is invoked in the order below.
type ExecutionDriver interface {
	ValidateConfiguration(context.Context, string) error
	ValidateManifest(context.Context, string) error
	PrepareEnvironment(context.Context, string) error
	HealthCheck(context.Context, string) error
	ProvisionIdentities(context.Context, string) error
	ApplyOfficialMigrations(context.Context, string) error
	VerifyReady(context.Context, string) (ExecutionMetadata, error)
	ValidateRuntimeIdentities(context.Context, string) error
	RunRequiredSuite(context.Context, string) (io.Reader, error)
	WriteReport(context.Context, RunReport) error
	DestroyOwnedEnvironment(context.Context, string) error
}

type Executor struct {
	Driver            ExecutionDriver
	LockPath          string
	DiscardAuthorized bool
	Now               func() time.Time
}

// Execute is a fail-closed coordinator. It never infers cleanup permission
// from a successful/failed test result; destructive disposal requires both an
// explicit authorization flag and confirmation that this run created the env.
func (e Executor) Execute(ctx context.Context, runID string) (RunReport, error) {
	if e.Driver == nil || !validUUID.MatchString(runID) || e.LockPath == "" {
		return RunReport{}, errors.New("homologation executor is not configured")
	}
	lock, err := AcquireExecutionLock(e.LockPath, runID)
	if err != nil {
		return RunReport{}, err
	}
	defer lock.Release()
	now := e.Now
	if now == nil {
		now = time.Now
	}
	started := now().UTC()
	preparedByThisExecution := false
	phases := make([]PhaseResult, 0, len(requiredExecutionPhases))
	phase := func(id, evidence string, fn func() error) error {
		phaseStarted := now()
		if err := ctx.Err(); err != nil {
			phases = append(phases, PhaseResult{ID: id, Status: StatusBlocked, Duration: now().Sub(phaseStarted), Evidence: "cancelled"})
			return fmt.Errorf("homologation cancelled before %s", id)
		}
		if err := fn(); err != nil {
			phases = append(phases, PhaseResult{ID: id, Status: StatusFail, Duration: now().Sub(phaseStarted), Evidence: "phase_failed"})
			return fmt.Errorf("homologation blocked during %s", id)
		}
		phases = append(phases, PhaseResult{ID: id, Status: StatusPass, Duration: now().Sub(phaseStarted), Evidence: evidence})
		return nil
	}
	steps := []struct {
		id       string
		evidence string
		fn       func() error
	}{
		{"configuration", "target_configuration_validated", func() error { return e.Driver.ValidateConfiguration(ctx, runID) }},
		{"manifest", "run_manifest_validated", func() error { return e.Driver.ValidateManifest(ctx, runID) }},
		{"environment", "owned_environment_prepared_and_postchecked", func() error {
			if err := e.Driver.PrepareEnvironment(ctx, runID); err != nil {
				return err
			}
			preparedByThisExecution = true
			return nil
		}},
		{"health", "postgres_health_and_target_verified", func() error { return e.Driver.HealthCheck(ctx, runID) }},
		{"identities_provisioned", "runtime_identity_postconditions_verified", func() error { return e.Driver.ProvisionIdentities(ctx, runID) }},
		{"migrations", "official_migration_postcondition_verified", func() error { return e.Driver.ApplyOfficialMigrations(ctx, runID) }},
	}
	var executionErr error
	for _, step := range steps {
		if executionErr = phase(step.id, step.evidence, step.fn); executionErr != nil {
			break
		}
	}
	meta := ExecutionMetadata{RunID: runID}
	if executionErr == nil {
		phaseStarted := now()
		meta, executionErr = e.Driver.VerifyReady(ctx, runID)
		if executionErr == nil && (meta.RunID != runID || meta.MigrationVersion != ExpectedMigration || meta.MigrationDirty || meta.PostgreSQLVersion != "17.6") {
			executionErr = errors.New("homologation readiness metadata is not approved")
		}
		phaseResult := PhaseResult{ID: "readiness", Duration: now().Sub(phaseStarted), Evidence: "postgres_version_migration_and_run_verified", Status: StatusPass}
		if executionErr != nil {
			phaseResult.Status, phaseResult.Evidence = StatusFail, "readiness_failed"
		}
		phases = append(phases, phaseResult)
	}
	if executionErr == nil {
		executionErr = phase("runtime_identities", "all_required_runtime_identities_verified", func() error { return e.Driver.ValidateRuntimeIdentities(ctx, runID) })
	}
	if executionErr == nil {
		meta.IdentitiesValidated = true
	}
	var report RunReport
	var testOutput io.Reader
	if executionErr == nil {
		phaseStarted := now()
		testOutput, executionErr = e.Driver.RunRequiredSuite(ctx, runID)
		if executionErr == nil && testOutput == nil {
			executionErr = errors.New("required suite produced no event stream")
		}
		phaseResult := PhaseResult{ID: "required_suite", Duration: now().Sub(phaseStarted), Evidence: "go_test_json_event_stream_collected", Status: StatusPass}
		if executionErr != nil {
			phaseResult.Status, phaseResult.Evidence = StatusFail, "suite_execution_failed"
		}
		phases = append(phases, phaseResult)
	}
	finished := now().UTC()
	if testOutput != nil {
		report, err = BuildRunReport(runID, started, finished, testOutput, executionErr, meta.PostgreSQLVersion, meta.MigrationVersion, meta.MigrationDirty, meta.IdentitiesValidated, meta.Identities)
		if err != nil {
			for index := range phases {
				if phases[index].ID == "required_suite" {
					phases[index].Status, phases[index].Evidence = StatusFail, "suite_execution_failed"
				}
			}
			if executionErr == nil {
				executionErr = errors.New("required test result stream could not be validated")
			}
			report = blockedReport(runID, started, finished, meta)
		}
	} else {
		report = blockedReport(runID, started, finished, meta)
	}
	for len(phases) < len(requiredExecutionPhases) {
		id := requiredExecutionPhases[len(phases)]
		phases = append(phases, PhaseResult{ID: id, Status: StatusBlocked, Evidence: "not_reached"})
	}
	if e.DiscardAuthorized && preparedByThisExecution {
		if destroyErr := e.Driver.DestroyOwnedEnvironment(context.Background(), runID); destroyErr != nil {
			if executionErr == nil {
				executionErr = errors.New("owned disposable environment cleanup failed")
			}
			report.Result = "NO-GO"
			report.EnvironmentDisposition = "cleanup_failed"
		} else {
			report.EnvironmentDisposition = "discarded"
		}
	} else if !preparedByThisExecution {
		report.EnvironmentDisposition = "not_prepared"
	}
	report.Phases = phases
	if report.Result == "GO" {
		for _, p := range phases {
			if p.Status != StatusPass {
				report.Result = "NO-GO"
				break
			}
		}
	}
	if reportErr := e.Driver.WriteReport(context.Background(), report); reportErr != nil {
		if executionErr == nil {
			executionErr = errors.New("homologation report could not be recorded")
			report.Result = "NO-GO"
		}
	}
	if executionErr != nil {
		return report, executionErr
	}
	if report.Result != "GO" {
		return report, errors.New("mandatory PostgreSQL homologation gate did not reach GO")
	}
	return report, nil
}

func blockedReport(runID string, started, finished time.Time, meta ExecutionMetadata) RunReport {
	required := RequiredScenarios()
	ids, _ := sanitizeIdentityNames(meta.Identities)
	version := ""
	if meta.PostgreSQLVersion == "17.6" {
		version = meta.PostgreSQLVersion
	}
	migration := int64(0)
	if meta.MigrationVersion == ExpectedMigration {
		migration = meta.MigrationVersion
	}
	report := RunReport{RunID: runID, StartedAt: started.UTC(), FinishedAt: finished.UTC(), PostgreSQLVersion: version, MigrationVersion: migration, MigrationDirty: meta.MigrationDirty, IdentitiesValidated: meta.IdentitiesValidated, Identities: ids, Required: len(required), Blocked: len(required), Result: "NO-GO", EnvironmentDisposition: "not_prepared"}
	for _, s := range required {
		report.Scenarios = append(report.Scenarios, ScenarioResult{ID: s.ID, Area: s.Area, Status: StatusBlocked})
	}
	return report
}

type ExecutionLock struct {
	path, owner string
	mu          sync.Mutex
	released    bool
}

// AcquireExecutionLock uses exclusive file creation, so concurrent processes
// cannot both claim fixed host port 5435. A stale lock is intentionally not
// stolen: an operator must inspect the manifest/resources and recover it.
func AcquireExecutionLock(path, runID string) (*ExecutionLock, error) {
	if path == "" || !validUUID.MatchString(runID) {
		return nil, errors.New("execution lock path or run UUID is invalid")
	}
	clean := filepath.Clean(path)
	if err := os.MkdirAll(filepath.Dir(clean), 0700); err != nil {
		return nil, errors.New("could not prepare execution lock directory")
	}
	f, err := os.OpenFile(clean, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return nil, errors.New("another homologation execution owns the lock or a stale lock requires operator review")
	}
	owner := runID + "\n"
	if _, err := io.WriteString(f, owner); err != nil {
		_ = f.Close()
		_ = os.Remove(clean)
		return nil, errors.New("could not write execution lock")
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(clean)
		return nil, errors.New("could not close execution lock")
	}
	return &ExecutionLock{path: clean, owner: owner}, nil
}

func (l *ExecutionLock) Release() error {
	if l == nil {
		return errors.New("execution lock is unavailable")
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.released {
		return nil
	}
	contents, err := os.ReadFile(l.path)
	if err != nil || string(contents) != l.owner {
		return errors.New("execution lock ownership changed; refusing removal")
	}
	if err := os.Remove(l.path); err != nil {
		return errors.New("could not release execution lock")
	}
	l.released = true
	return nil
}
