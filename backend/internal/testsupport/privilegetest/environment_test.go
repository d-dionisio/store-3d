package privilegetest

import "testing"

func TestPlanEnvironmentUsesUniqueRunScopedResourcesAndPinnedTarget(t *testing.T) {
	run, err := NewRun()
	if err != nil {
		t.Fatal("could not create synthetic run ID")
	}
	plan, err := PlanEnvironment(run.ID())
	if err != nil {
		t.Fatal("valid UUID run ID rejected")
	}
	otherRun, err := NewRun()
	if err != nil {
		t.Fatal("could not create second synthetic run ID")
	}
	other, err := PlanEnvironment(otherRun.ID())
	if err != nil {
		t.Fatal("second valid UUID run ID rejected")
	}
	if plan.Container == other.Container || plan.Volume == other.Volume || plan.Port != 5435 ||
		plan.Database != "formo3d_privilege_test" || plan.Host != "127.0.0.1" ||
		plan.Image != "postgres:17.6" || plan.Migration != 31 || plan.ServerVersion != 170006 {
		t.Fatal("environment plan did not pin the isolated homologation target")
	}
	if _, err := PlanEnvironment("not-a-uuid"); err == nil {
		t.Fatal("non-UUID environment identifier accepted")
	}
}

func TestValidateOwnedResourceRequiresExactNameAndRunLabels(t *testing.T) {
	plan, err := PlanEnvironment("f47ac10b-58cc-4372-a567-0e02b2c3d479")
	if err != nil {
		t.Fatal("valid test plan rejected")
	}
	labels := map[string]string{RunIDLabel: plan.RunID, ResourceKindLabel: ResourceKindContainer, ProjectLabel: ProjectLabelValue, PurposeLabel: PurposeLabelValue, OwnerLabel: OwnerLabelValue, DatabaseLabel: plan.Database, HostPortLabel: "5435"}
	container := ResourceObservation{Name: plan.Container, Labels: labels, Image: plan.Image, PublishedHost: plan.Host, PublishedPort: plan.Port, Database: plan.Database, VolumeName: plan.Volume, NetworkName: plan.Network}
	if err := ValidateOwnedResource(plan, container, ResourceKindContainer); err != nil {
		t.Fatal("resource with exact run ownership rejected")
	}
	for _, got := range []ResourceObservation{
		{Name: plan.Container, Labels: map[string]string{RunIDLabel: "another-run", ResourceKindLabel: ResourceKindContainer, ProjectLabel: ProjectLabelValue, PurposeLabel: PurposeLabelValue, OwnerLabel: OwnerLabelValue, DatabaseLabel: plan.Database, HostPortLabel: "5435"}},
		{Name: "formo3d-postgres-privilege-test", Labels: labels},
		{Name: plan.Container, Labels: map[string]string{RunIDLabel: plan.RunID, ResourceKindLabel: ResourceKindVolume, ProjectLabel: ProjectLabelValue, PurposeLabel: PurposeLabelValue, OwnerLabel: OwnerLabelValue}},
		{Name: plan.Container, Labels: labels, Image: plan.Image, PublishedHost: plan.Host, PublishedPort: 5434, Database: plan.Database, VolumeName: plan.Volume, NetworkName: plan.Network},
	} {
		if err := ValidateOwnedResource(plan, got, ResourceKindContainer); err == nil {
			t.Fatal("unowned or preexisting resource accepted")
		}
	}
	if err := ValidateOwnedResource(plan, ResourceObservation{Name: plan.Volume, Labels: map[string]string{RunIDLabel: plan.RunID, ResourceKindLabel: ResourceKindVolume, ProjectLabel: ProjectLabelValue, PurposeLabel: PurposeLabelValue, OwnerLabel: OwnerLabelValue}}, ResourceKindVolume); err != nil {
		t.Fatal("owned volume rejected")
	}
	if err := ValidateOwnedResource(plan, ResourceObservation{Name: plan.Network, Labels: map[string]string{RunIDLabel: plan.RunID, ResourceKindLabel: ResourceKindNetwork, ProjectLabel: ProjectLabelValue, PurposeLabel: PurposeLabelValue, OwnerLabel: OwnerLabelValue}}, ResourceKindNetwork); err != nil {
		t.Fatal("owned network rejected")
	}
	forgedPlan := plan
	forgedPlan.Container = "formo3d-postgres-privilege-test"
	if err := ValidateOwnedResource(forgedPlan, ResourceObservation{Name: forgedPlan.Container, Labels: map[string]string{RunIDLabel: plan.RunID, ResourceKindLabel: ResourceKindContainer}}, ResourceKindContainer); err == nil {
		t.Fatal("forged plan accepted a pre-existing fixed container")
	}
}

func TestValidateEnvironmentReadinessFailsClosed(t *testing.T) {
	plan, err := PlanEnvironment("f47ac10b-58cc-4372-a567-0e02b2c3d479")
	if err != nil {
		t.Fatal("valid test plan rejected")
	}
	valid := EnvironmentReadiness{Database: plan.Database, CurrentUser: "formo3d_privilege_admin", SessionUser: "formo3d_privilege_admin", Schema: "public", SearchPath: "public", ServerVersion: 170006, Migration: 31}
	if err := ValidateEnvironmentReadiness(plan, valid, "formo3d_privilege_admin"); err != nil {
		t.Fatal("valid disposable environment rejected")
	}
	cases := []EnvironmentReadiness{
		{Database: "loja_3d_test", CurrentUser: valid.CurrentUser, SessionUser: valid.SessionUser, Schema: "public", SearchPath: "public", ServerVersion: 170006, Migration: 31},
		{Database: valid.Database, CurrentUser: "formo3d_api", SessionUser: valid.SessionUser, Schema: "public", SearchPath: "public", ServerVersion: 170006, Migration: 31},
		{Database: valid.Database, CurrentUser: valid.CurrentUser, SessionUser: valid.SessionUser, Schema: "other", SearchPath: "public", ServerVersion: 170006, Migration: 31},
		{Database: valid.Database, CurrentUser: valid.CurrentUser, SessionUser: valid.SessionUser, Schema: "public", SearchPath: "public, public", ServerVersion: 170006, Migration: 31},
		{Database: valid.Database, CurrentUser: valid.CurrentUser, SessionUser: valid.SessionUser, Schema: "public", SearchPath: "public", ServerVersion: 170006, Migration: 30},
		{Database: valid.Database, CurrentUser: valid.CurrentUser, SessionUser: valid.SessionUser, Schema: "public", SearchPath: "public", ServerVersion: 170006, Migration: 31, Dirty: true},
		{Database: valid.Database, CurrentUser: valid.CurrentUser, SessionUser: valid.SessionUser, Schema: "public", SearchPath: "public", ServerVersion: 170005, Migration: 31},
	}
	for i, got := range cases {
		if err := ValidateEnvironmentReadiness(plan, got, "formo3d_privilege_admin"); err == nil {
			t.Fatalf("unsafe readiness case %d accepted", i)
		}
	}
	if err := ValidateEnvironmentReadiness(plan, valid, "formo3d_api"); err == nil {
		t.Fatal("unexpected setup identity accepted")
	}
	if err := ValidateEnvironmentReadiness(plan, valid, "unapproved_user"); err == nil {
		t.Fatal("arbitrary effective user accepted")
	}
}
