package privilegetest

import (
	"context"
	"errors"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
)

var runUUIDV4 = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

// PowerShellInvoker isolates command execution for tests. Implementations must
// suppress stderr and must never include arguments, environment, or output in
// returned errors.
type PowerShellInvoker interface {
	Invoke(context.Context, string, ...string) (string, error)
}

type processPowerShellInvoker struct{}

func (processPowerShellInvoker) Invoke(ctx context.Context, executable string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, executable, args...)
	var stdout strings.Builder
	cmd.Stdout = &stdout
	cmd.Stderr = nil // avoid leaking Docker output, environment values, or secrets
	if err := cmd.Run(); err != nil {
		return "", errors.New("privilege homologation PowerShell command failed")
	}
	return stdout.String(), nil
}

// PowerShellLifecycleAdapter binds the run-scoped Go UUID to the existing
// PowerShell resource manifest. The script remains responsible for Docker
// ownership labels and retains resources after failed preparation; destruction
// requires a separate explicit boolean authorization.
type PowerShellLifecycleAdapter struct {
	Executable string
	ScriptPath string
	Invoker    PowerShellInvoker
}

func (a PowerShellLifecycleAdapter) invoke(ctx context.Context, action, runID string, confirm bool) (string, error) {
	if !runUUIDV4.MatchString(runID) || (action != "Plan" && action != "Validate" && action != "ValidateOwned" && action != "Prepare" && action != "Destroy") {
		return "", errors.New("PowerShell lifecycle request is invalid")
	}
	if a.ScriptPath == "" {
		return "", errors.New("homologation PowerShell script path is required")
	}
	executable := a.Executable
	if executable == "" {
		executable = "pwsh"
	}
	invoker := a.Invoker
	if invoker == nil {
		invoker = processPowerShellInvoker{}
	}
	script, err := filepath.Abs(a.ScriptPath)
	if err != nil {
		return "", errors.New("homologation PowerShell script path is invalid")
	}
	args := []string{"-NoProfile", "-NonInteractive", "-File", script, "-Action", action, "-RunId", runID}
	if confirm {
		args = append(args, "-ConfirmDisposableEnvironment")
	}
	output, err := invoker.Invoke(ctx, executable, args...)
	if err != nil {
		return "", errors.New("homologation PowerShell lifecycle phase failed")
	}
	return output, nil
}

func (a PowerShellLifecycleAdapter) ValidatePlan(ctx context.Context, runID string) error {
	out, err := a.invoke(ctx, "Validate", runID, false)
	if err != nil {
		return err
	}
	if !strings.Contains(out, "validated=planned;run_id="+runID) {
		return errors.New("PowerShell did not validate the run-scoped empty target")
	}
	return nil
}

func (a PowerShellLifecycleAdapter) Prepare(ctx context.Context, runID string, explicitlyAuthorized bool) error {
	if !explicitlyAuthorized {
		return errors.New("disposable environment preparation requires explicit authorization")
	}
	if err := a.ValidatePlan(ctx, runID); err != nil {
		return err
	}
	if _, err := a.invoke(ctx, "Prepare", runID, true); err != nil {
		return err
	}
	return a.ValidatePrepared(ctx, runID)
}

func (a PowerShellLifecycleAdapter) ValidatePrepared(ctx context.Context, runID string) error {
	out, err := a.invoke(ctx, "Validate", runID, false)
	if err != nil {
		return err
	}
	want := "validated=prepared;run_id=" + runID + ";migration=31;dirty=false;postgres=17.6"
	if !strings.Contains(out, want) {
		return errors.New("PowerShell prepared-environment identity or migration gate failed")
	}
	return nil
}

func (a PowerShellLifecycleAdapter) ValidateOwned(ctx context.Context, runID string) error {
	out, err := a.invoke(ctx, "ValidateOwned", runID, false)
	if err != nil {
		return err
	}
	if !strings.Contains(out, "validated=owned;run_id="+runID) {
		return errors.New("PowerShell could not verify run-scoped resource ownership")
	}
	return nil
}

func (a PowerShellLifecycleAdapter) Destroy(ctx context.Context, runID string, explicitlyAuthorized bool) error {
	if !explicitlyAuthorized {
		return errors.New("disposable environment destruction requires separate explicit authorization")
	}
	if err := a.ValidateOwned(ctx, runID); err != nil {
		return err
	}
	if _, err := a.invoke(ctx, "Destroy", runID, true); err != nil {
		return err
	}
	return nil
}
