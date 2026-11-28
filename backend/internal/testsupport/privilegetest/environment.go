package privilegetest

import "errors"

const (
	DisposableImage       = "postgres:17.6"
	DisposableHostPort    = uint16(5434)
	RunIDLabel            = "com.formo3d.privilege-test.run-id"
	ResourceKindLabel     = "com.formo3d.privilege-test.resource-kind"
	ResourceKindContainer = "postgres-container"
	ResourceKindVolume    = "postgres-volume"
	ResourceKindNetwork   = "postgres-network"
)

// EnvironmentPlan names only resources created for one homologation run. The
// database and host port remain fixed because migrations and runtime guards
// deliberately allowlist that tuple; a busy port must abort, never be reused.
type EnvironmentPlan struct {
	RunID         string
	Container     string
	Volume        string
	Network       string
	Database      string
	OtherDatabase string
	Host          string
	Port          uint16
	Image         string
	Migration     int64
	ServerVersion int
}

func PlanEnvironment(runID string) (EnvironmentPlan, error) {
	if !validUUID.MatchString(runID) {
		return EnvironmentPlan{}, errors.New("disposable environment requires a UUID run ID")
	}
	return EnvironmentPlan{
		RunID: runID, Container: "formo3d-privilege-run-" + runID,
		Volume: "formo3d-privilege-volume-" + runID, Network: "formo3d-privilege-network-" + runID,
		Database: ExpectedDatabase, OtherDatabase: "formo3d_privilege_other_test", Host: ExpectedHost, Port: DisposableHostPort,
		Image: DisposableImage, Migration: ExpectedMigration, ServerVersion: ExpectedVersionNum,
	}, nil
}

func validateEnvironmentPlan(plan EnvironmentPlan) error {
	expected, err := PlanEnvironment(plan.RunID)
	if err != nil || expected != plan {
		return errors.New("disposable environment plan is not the approved run-scoped target")
	}
	return nil
}

type ResourceObservation struct {
	Name   string
	Labels map[string]string
}

// ValidateOwnedResource is required before cleanup. A matching name alone is
// insufficient evidence that a Docker resource belongs to this run.
func ValidateOwnedResource(plan EnvironmentPlan, resource ResourceObservation, kind string) error {
	if err := validateEnvironmentPlan(plan); err != nil {
		return err
	}
	expectedName := ""
	switch kind {
	case ResourceKindContainer:
		expectedName = plan.Container
	case ResourceKindVolume:
		expectedName = plan.Volume
	case ResourceKindNetwork:
		expectedName = plan.Network
	default:
		return errors.New("unknown disposable resource kind")
	}
	if resource.Name != expectedName || resource.Labels[RunIDLabel] != plan.RunID || resource.Labels[ResourceKindLabel] != kind {
		return errors.New("refusing to use or remove a resource not owned by this run")
	}
	return nil
}

type EnvironmentReadiness struct {
	Database      string
	CurrentUser   string
	SessionUser   string
	Schema        string
	SearchPath    string
	ServerVersion int
	Migration     int64
	Dirty         bool
}

func ValidateEnvironmentReadiness(plan EnvironmentPlan, got EnvironmentReadiness, expectedUser string) error {
	if err := validateEnvironmentPlan(plan); err != nil {
		return err
	}
	knownUser := expectedUser == "formo3d_migrator"
	for _, user := range identityUser {
		if expectedUser == user {
			knownUser = true
			break
		}
	}
	if !knownUser ||
		got.Database != plan.Database || got.CurrentUser != expectedUser || got.SessionUser != expectedUser ||
		got.Schema != "public" || got.SearchPath != "public" || got.ServerVersion != ExpectedVersionNum ||
		got.Migration != ExpectedMigration || got.Dirty {
		return errors.New("disposable PostgreSQL readiness identity or migration state is not approved")
	}
	return nil
}
