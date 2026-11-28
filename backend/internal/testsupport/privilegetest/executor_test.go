package privilegetest

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestExecutionLockExcludesConcurrentRunsAndRemovesOnlyOwnedLock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "run.lock")
	first, err := AcquireExecutionLock(path, reportRunID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := AcquireExecutionLock(path, "f47ac10b-58cc-4372-a567-0e02b2c3d478"); err == nil {
		t.Fatal("second run acquired fixed-port lock")
	}
	contents := reportRunID + "\n"
	if err := os.WriteFile(path, []byte("another-owner\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := first.Release(); err == nil {
		t.Fatal("lock with changed owner was removed")
	}
	if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
		t.Fatal(err)
	}
	if err := first.Release(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("owned lock remains after release")
	}
}

type fakeDriver struct {
	calls        []string
	failAt       string
	allowDestroy bool
}

func (d *fakeDriver) call(name string) error {
	d.calls = append(d.calls, name)
	if d.failAt == name {
		return errors.New("synthetic")
	}
	return nil
}
func (d *fakeDriver) ValidateConfiguration(context.Context, string) error   { return d.call("config") }
func (d *fakeDriver) ValidateManifest(context.Context, string) error        { return d.call("manifest") }
func (d *fakeDriver) PrepareEnvironment(context.Context, string) error      { return d.call("prepare") }
func (d *fakeDriver) HealthCheck(context.Context, string) error             { return d.call("health") }
func (d *fakeDriver) ProvisionIdentities(context.Context, string) error     { return d.call("provision") }
func (d *fakeDriver) ApplyOfficialMigrations(context.Context, string) error { return d.call("migrate") }
func (d *fakeDriver) VerifyReady(context.Context, string) (ExecutionMetadata, error) {
	if err := d.call("ready"); err != nil {
		return ExecutionMetadata{}, err
	}
	return ExecutionMetadata{RunID: reportRunID, PostgreSQLVersion: "17.6", MigrationVersion: 31, Identities: []string{"formo3d_migrator", "formo3d_api", "formo3d_payment_api", "formo3d_webhook_ingress", "formo3d_payment_worker", "formo3d_email_worker", "formo3d_integration_test"}}, nil
}
func (d *fakeDriver) ValidateRuntimeIdentities(context.Context, string) error {
	return d.call("identities")
}
func (d *fakeDriver) RunRequiredSuite(context.Context, string) (io.Reader, error) {
	if err := d.call("tests"); err != nil {
		return nil, err
	}
	return strings.NewReader(eventsFor("pass")), nil
}
func (d *fakeDriver) WriteReport(_ context.Context, r RunReport) error {
	d.calls = append(d.calls, "report:"+r.Result)
	return nil
}
func (d *fakeDriver) DestroyOwnedEnvironment(context.Context, string) error {
	d.calls = append(d.calls, "destroy")
	return nil
}

func TestExecutorCoordinatesPhasesAndOnlyDestroysWhenExplicitlyAuthorized(t *testing.T) {
	for _, discard := range []bool{false, true} {
		d := &fakeDriver{}
		e := Executor{Driver: d, LockPath: filepath.Join(t.TempDir(), "run.lock"), DiscardAuthorized: discard, Now: func() time.Time { return time.Unix(100, 0) }}
		report, err := e.Execute(context.Background(), reportRunID)
		if err != nil || report.Result != "GO" {
			t.Fatalf("synthetic all-pass executor failed: %#v %v", report, err)
		}
		if len(report.Phases) != len(requiredExecutionPhases) {
			t.Fatalf("executor did not report each phase: %#v", report.Phases)
		}
		for i, phase := range report.Phases {
			if phase.ID != requiredExecutionPhases[i] || phase.Status != StatusPass || phase.Evidence == "" {
				t.Fatalf("phase lacks verified state/evidence: %#v", phase)
			}
		}
		want := []string{"config", "manifest", "prepare", "health", "provision", "migrate", "ready", "identities", "tests"}
		if discard {
			want = append(want, "destroy")
		}
		want = append(want, "report:GO")
		if len(d.calls) != len(want) {
			t.Fatalf("unexpected phase sequence: %#v", d.calls)
		}
		for i := range want {
			if d.calls[i] != want[i] {
				t.Fatalf("phase %d: got %q want %q", i, d.calls[i], want[i])
			}
		}
	}
}

func TestExecutorFailureStopsBeforeLaterPhasesAndReportsBlocked(t *testing.T) {
	d := &fakeDriver{failAt: "health"}
	e := Executor{Driver: d, LockPath: filepath.Join(t.TempDir(), "run.lock"), DiscardAuthorized: true}
	report, err := e.Execute(context.Background(), reportRunID)
	if err == nil || report.Result != "NO-GO" || report.Blocked != len(RequiredScenarios()) {
		t.Fatalf("setup failure was not blocked: %#v %v", report, err)
	}
	if d.calls[len(d.calls)-1] != "report:NO-GO" {
		t.Fatalf("report missing: %#v", d.calls)
	}
	for _, call := range d.calls {
		if call == "health" || call == "report:NO-GO" || call == "destroy" {
			continue
		}
		if call == "provision" || call == "migrate" || call == "ready" || call == "identities" || call == "tests" {
			t.Fatalf("phase continued after failure: %#v", d.calls)
		}
	}
}

func TestExecutorDoesNotDestroyIfPreparationDidNotComplete(t *testing.T) {
	d := &fakeDriver{failAt: "prepare"}
	e := Executor{Driver: d, LockPath: filepath.Join(t.TempDir(), "run.lock"), DiscardAuthorized: true}
	_, _ = e.Execute(context.Background(), reportRunID)
	for _, call := range d.calls {
		if call == "destroy" {
			t.Fatal("executor attempted cleanup of environment it did not prepare")
		}
	}
}

func TestBlockedReportSanitizesUntrustedReadinessMetadata(t *testing.T) {
	secret := "postgres://user:password@host/db"
	meta := ExecutionMetadata{RunID: reportRunID, PostgreSQLVersion: secret, MigrationVersion: -1, Identities: []string{secret}}
	report := blockedReport(reportRunID, time.Now(), time.Now(), meta)
	if report.PostgreSQLVersion != "" || report.MigrationVersion != 0 || len(report.Identities) != 0 || report.Result != "NO-GO" {
		t.Fatalf("untrusted readiness metadata was retained: %#v", report)
	}
}
