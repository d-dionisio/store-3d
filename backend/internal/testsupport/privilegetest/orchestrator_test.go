package privilegetest

import (
	"context"
	"errors"
	"testing"
)

func TestOrchestratorAlwaysAttemptsOwnedCleanup(t *testing.T) {
	deleter := &deleteRecorder{}
	err := (Orchestrator{Deleter: deleter}).Execute(context.Background(), func(_ context.Context, r *Run) error {
		if _, err := r.NewFixtureID(FixtureUser); err != nil {
			return err
		}
		return errors.New("synthetic scenario failure")
	})
	if err == nil || len(deleter.calls) != 1 {
		t.Fatal("orchestrator did not report scenario failure and attempt cleanup")
	}
}
