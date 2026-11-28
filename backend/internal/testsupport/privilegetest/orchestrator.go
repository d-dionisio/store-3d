package privilegetest

import (
	"context"
	"errors"
	"time"
)

type Scenario func(context.Context, *Run) error

// Orchestrator serializes complete test runs in this process and attempts
// exact-ID cleanup whether scenario setup or execution succeeds or fails.
// A concrete deleter must contain only fixed, reviewed table statements.
type Orchestrator struct{ Deleter FixtureDeleter }

func (o Orchestrator) Execute(ctx context.Context, scenario Scenario) error {
	if scenario == nil || o.Deleter == nil {
		return errors.New("privilege-test orchestrator is not configured")
	}
	return Serialized(ctx, func(ctx context.Context) error {
		run, err := NewRun()
		if err != nil {
			return err
		}
		scenarioErr := scenario(ctx, run)
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		cleanupErr := run.Cleanup(cleanupCtx, o.Deleter)
		cancel()
		if scenarioErr != nil && cleanupErr != nil {
			return errors.New("test scenario failed and owned-fixture cleanup also failed")
		}
		if scenarioErr != nil {
			return errors.New("test scenario failed")
		}
		if cleanupErr != nil {
			return cleanupErr
		}
		return nil
	})
}
