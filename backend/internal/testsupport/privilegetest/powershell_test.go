package privilegetest

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
)

type fakePowerShellInvoker struct {
	outputs []string
	args    [][]string
	err     error
}

func (f *fakePowerShellInvoker) Invoke(_ context.Context, executable string, args ...string) (string, error) {
	if executable != "pwsh" {
		return "", errors.New("unexpected executable")
	}
	f.args = append(f.args, append([]string(nil), args...))
	if f.err != nil {
		return "", errors.New("synthetic command failure")
	}
	if len(f.outputs) == 0 {
		return "", nil
	}
	out := f.outputs[0]
	f.outputs = f.outputs[1:]
	return out, nil
}

func TestPowerShellLifecycleAdapterBindsUUIDAndRequiresExplicitDestruction(t *testing.T) {
	fake := &fakePowerShellInvoker{outputs: []string{
		"validated=planned;run_id=" + reportRunID,
		"prepared",
		"validated=prepared;run_id=" + reportRunID + ";migration=31;dirty=false;postgres=17.6",
		"validated=owned;run_id=" + reportRunID,
		"destroyed",
	}}
	adapter := PowerShellLifecycleAdapter{ScriptPath: "privilege-homologation.ps1", Invoker: fake}
	if err := adapter.Prepare(context.Background(), reportRunID, false); err == nil {
		t.Fatal("preparation did not require explicit authorization")
	}
	if err := adapter.Prepare(context.Background(), reportRunID, true); err != nil {
		t.Fatal(err)
	}
	if err := adapter.Destroy(context.Background(), reportRunID, false); err == nil {
		t.Fatal("destroy did not require separate explicit authorization")
	}
	if err := adapter.Destroy(context.Background(), reportRunID, true); err != nil {
		t.Fatal(err)
	}
	if len(fake.args) != 5 {
		t.Fatalf("unexpected PowerShell phase count: %d", len(fake.args))
	}
	for _, args := range fake.args {
		joined := strings.Join(args, " ")
		if !strings.Contains(joined, "-RunId "+reportRunID) {
			t.Fatalf("run UUID was not passed to every phase: %#v", args)
		}
	}
	wantActions := []string{"Validate", "Prepare", "Validate", "ValidateOwned", "Destroy"}
	for i, want := range wantActions {
		if !reflect.DeepEqual(fake.args[i][4:6], []string{"-Action", want}) {
			t.Fatalf("phase %d action mismatch: %#v", i, fake.args[i])
		}
	}
	if !strings.Contains(strings.Join(fake.args[1], " "), "-ConfirmDisposableEnvironment") || !strings.Contains(strings.Join(fake.args[4], " "), "-ConfirmDisposableEnvironment") {
		t.Fatal("explicit confirmations were not passed to mutating PowerShell actions")
	}
}

func TestPowerShellLifecycleAdapterRejectsBadIDsAndUnverifiedManifests(t *testing.T) {
	fake := &fakePowerShellInvoker{outputs: []string{"validated=planned;run_id=" + reportRunID}}
	adapter := PowerShellLifecycleAdapter{ScriptPath: "privilege-homologation.ps1", Invoker: fake}
	if err := adapter.ValidatePlan(context.Background(), "not-a-uuid"); err == nil {
		t.Fatal("invalid run UUID was accepted")
	}
	if err := adapter.ValidatePrepared(context.Background(), reportRunID); err == nil {
		t.Fatal("unexpected validation output was accepted")
	}
	if len(fake.args) != 1 {
		t.Fatalf("invalid UUID reached external script: %#v", fake.args)
	}
}

func TestPowerShellExecutionDriverRequiresSeparatePrepareAndDiscardAuthorization(t *testing.T) {
	fake := &fakePowerShellInvoker{}
	driver := PowerShellExecutionDriver{
		Lifecycle: PowerShellLifecycleAdapter{ScriptPath: "privilege-homologation.ps1", Invoker: fake},
		Phases:    &fakeDriver{},
	}
	if err := driver.PrepareEnvironment(context.Background(), reportRunID); err == nil {
		t.Fatal("environment preparation did not require explicit authorization")
	}
	if err := driver.DestroyOwnedEnvironment(context.Background(), reportRunID); err == nil {
		t.Fatal("environment destruction did not require separate explicit authorization")
	}
	if len(fake.args) != 0 {
		t.Fatal("unauthorized lifecycle operation invoked PowerShell")
	}
}
