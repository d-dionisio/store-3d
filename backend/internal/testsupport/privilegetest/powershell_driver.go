package privilegetest

import (
	"context"
	"errors"
	"io"
)

// PowerShellExecutionDriver composes the run-scoped Windows/Docker lifecycle
// script with an independently supplied pgx/test/report driver. The current
// script performs environment creation, role provisioning, and official
// migrations in one Prepare action; the later executor phases revalidate the
// manifest/readiness and do not repeat those writes.
type PowerShellExecutionDriver struct {
	Lifecycle             PowerShellLifecycleAdapter
	Phases                ExecutionDriver
	PreparationAuthorized bool
	DiscardAuthorized     bool
}

func (d PowerShellExecutionDriver) phaseDriver() (ExecutionDriver, error) {
	if d.Phases == nil {
		return nil, errors.New("homologation phase driver is required")
	}
	return d.Phases, nil
}

func (d PowerShellExecutionDriver) ValidateConfiguration(ctx context.Context, runID string) error {
	p, err := d.phaseDriver()
	if err != nil {
		return err
	}
	if err = p.ValidateConfiguration(ctx, runID); err != nil {
		return err
	}
	return nil
}
func (d PowerShellExecutionDriver) ValidateManifest(ctx context.Context, runID string) error {
	p, err := d.phaseDriver()
	if err != nil {
		return err
	}
	if err = p.ValidateManifest(ctx, runID); err != nil {
		return err
	}
	return d.Lifecycle.ValidatePlan(ctx, runID)
}
func (d PowerShellExecutionDriver) PrepareEnvironment(ctx context.Context, runID string) error {
	if !d.PreparationAuthorized {
		return errors.New("disposable environment preparation was not explicitly authorized")
	}
	return d.Lifecycle.Prepare(ctx, runID, true)
}
func (d PowerShellExecutionDriver) HealthCheck(ctx context.Context, runID string) error {
	return d.Lifecycle.ValidatePrepared(ctx, runID)
}
func (d PowerShellExecutionDriver) ProvisionIdentities(ctx context.Context, runID string) error {
	if err := d.Lifecycle.ValidatePrepared(ctx, runID); err != nil {
		return err
	}
	p, err := d.phaseDriver()
	if err != nil {
		return err
	}
	// The PowerShell Prepare action provisions the identities as one atomic
	// lifecycle step. This postcondition opens every dedicated identity and
	// validates current_user/session_user; a zero exit code alone is not proof.
	return p.ValidateRuntimeIdentities(ctx, runID)
}
func (d PowerShellExecutionDriver) ApplyOfficialMigrations(ctx context.Context, runID string) error {
	return d.Lifecycle.ValidatePrepared(ctx, runID)
}
func (d PowerShellExecutionDriver) VerifyReady(ctx context.Context, runID string) (ExecutionMetadata, error) {
	p, err := d.phaseDriver()
	if err != nil {
		return ExecutionMetadata{}, err
	}
	if err = d.Lifecycle.ValidatePrepared(ctx, runID); err != nil {
		return ExecutionMetadata{}, err
	}
	meta, err := p.VerifyReady(ctx, runID)
	if err != nil {
		return ExecutionMetadata{}, err
	}
	if meta.RunID != runID {
		return ExecutionMetadata{}, errors.New("phase driver returned mismatched run metadata")
	}
	return meta, nil
}
func (d PowerShellExecutionDriver) ValidateRuntimeIdentities(ctx context.Context, runID string) error {
	p, err := d.phaseDriver()
	if err != nil {
		return err
	}
	if err = d.Lifecycle.ValidatePrepared(ctx, runID); err != nil {
		return err
	}
	return p.ValidateRuntimeIdentities(ctx, runID)
}
func (d PowerShellExecutionDriver) RunRequiredSuite(ctx context.Context, runID string) (io.Reader, error) {
	p, err := d.phaseDriver()
	if err != nil {
		return nil, err
	}
	if err = d.Lifecycle.ValidatePrepared(ctx, runID); err != nil {
		return nil, err
	}
	return p.RunRequiredSuite(ctx, runID)
}
func (d PowerShellExecutionDriver) WriteReport(ctx context.Context, report RunReport) error {
	p, err := d.phaseDriver()
	if err != nil {
		return err
	}
	return p.WriteReport(ctx, report)
}
func (d PowerShellExecutionDriver) DestroyOwnedEnvironment(ctx context.Context, runID string) error {
	if !d.DiscardAuthorized {
		return errors.New("disposable environment discard was not separately authorized")
	}
	return d.Lifecycle.Destroy(ctx, runID, true)
}
