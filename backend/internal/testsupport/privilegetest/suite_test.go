package privilegetest

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestRequiredGoTestPatternContainsUniqueRegisteredFunctions(t *testing.T) {
	pattern, err := regexp.Compile(RequiredGoTestPattern())
	if err != nil {
		t.Fatalf("required suite regexp is invalid: %v", err)
	}
	seen := map[string]bool{}
	for _, scenario := range RequiredScenarios() {
		if seen[scenario.GoTestName] {
			continue
		}
		seen[scenario.GoTestName] = true
		if !pattern.MatchString(scenario.GoTestName) {
			t.Fatalf("registered test %s absent from runner pattern", scenario.GoTestName)
		}
	}
	if pattern.MatchString("TestCardSandboxRealWebhookDelivery") || pattern.MatchString("TestUnregisteredPostgreSQL") {
		t.Fatal("runner pattern included an unregistered or external test")
	}
}

func TestEveryMandatoryScenarioMapsToARealPostgreSQLTestFunction(t *testing.T) {
	files, err := filepath.Glob(filepath.Join("..", "..", "infrastructure", "postgres", "*_test.go"))
	if err != nil || len(files) == 0 {
		t.Fatalf("could not inspect PostgreSQL test sources: %v", err)
	}
	sources := make([]string, 0, len(files))
	for _, file := range files {
		content, readErr := os.ReadFile(file)
		if readErr != nil {
			t.Fatalf("could not read PostgreSQL test source %s: %v", file, readErr)
		}
		sources = append(sources, string(content))
	}
	for _, scenario := range RequiredScenarios() {
		declaration := "func " + scenario.GoTestName + "("
		found := false
		for _, source := range sources {
			found = found || strings.Contains(source, declaration)
		}
		if !found {
			t.Errorf("mandatory scenario %s does not map to a real Go test function %s", scenario.ID, scenario.GoTestName)
		}
	}
}

func TestRequiredScenariosReturnsDefensiveCopy(t *testing.T) {
	scenarios := RequiredScenarios()
	scenarios[0].ID = "weakened"
	scenarios[0].Dependencies[0] = "weakened"
	if RequiredScenarios()[0].ID == "weakened" {
		t.Fatal("caller mutated mandatory scenario registry")
	}
	if RequiredScenarios()[0].Dependencies[0] == "weakened" {
		t.Fatal("caller mutated mandatory scenario dependencies")
	}
}

func TestEveryRequiredScenarioHasExecutionContractAndExplicitReadiness(t *testing.T) {
	for _, scenario := range RequiredScenarios() {
		if scenario.Service == "" || scenario.Adapter == "" || scenario.ProviderMock == "" || scenario.Authentication == "" ||
			scenario.Bootstrap == "" || scenario.Fixtures == "" || scenario.Identity == "" || scenario.Pool == "" ||
			len(scenario.Dependencies) == 0 || scenario.Persistence == "" ||
			scenario.Concurrency == "" || scenario.Rollback == "" || scenario.Acceptance == "" || scenario.Readiness == "" {
			t.Errorf("scenario %s has incomplete execution contract", scenario.ID)
		}
		if scenario.Readiness != "READY" && !strings.HasPrefix(scenario.Readiness, "BLOCKED:") {
			t.Errorf("scenario %s readiness must be READY or explicitly BLOCKED, got %q", scenario.ID, scenario.Readiness)
		}
	}
}

func completeSuiteEnvForTest() map[string]string {
	env := map[string]string{}
	env["PRIVILEGE_TEST_RUN_ID"] = reportRunID
	env["PRIVILEGE_TEST_MFA_ENCRYPTION_KEY"] = SyntheticMFAEncryptionKey
	for name, identity := range suiteDSNEnvironment {
		env[name] = fmt.Sprintf("postgres://%s:synthetic-secret@127.0.0.1:5435/formo3d_privilege_test?sslmode=disable", identityUser[identity])
	}
	for _, name := range suiteFixtureVariables {
		if strings.HasSuffix(name, "_ID") {
			env[name] = reportRunID
		} else {
			env[name] = "fixture-order-01"
		}
	}
	return env
}

func TestSuiteEnvironmentRequiresExplicitDedicatedDSNsAndFixtures(t *testing.T) {
	base := []string{"PATH=system-path", "DATABASE_URL=postgres://ambient", "TEST_DATABASE_URL=postgres://ambient-test", "MIGRATOR_DATABASE_URL=postgres://ambient-migrator", "PRIVILEGE_TEST_API_DATABASE_URL=postgres://ambient"}
	if _, err := buildSuiteEnvironment(base, nil); err == nil {
		t.Fatal("missing explicit DSNs/fixtures were accepted")
	}

	child, err := buildSuiteEnvironment(base, completeSuiteEnvForTest())
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(child, "\n")
	if strings.Contains(joined, "DATABASE_URL=postgres://ambient") || strings.Contains(joined, "TEST_DATABASE_URL=postgres://ambient-test") || strings.Contains(joined, "MIGRATOR_DATABASE_URL=postgres://ambient-migrator") {
		t.Fatal("ambient database fallback survived environment sanitization")
	}
	for name := range suiteDSNEnvironment {
		if !strings.Contains(joined, name+"=postgres://") {
			t.Fatalf("explicit DSN %s was not passed", name)
		}
	}
}

func TestSuiteEnvironmentRejectsAlternateDestinationsAndUnownedFixtures(t *testing.T) {
	env := completeSuiteEnvForTest()
	env["PRIVILEGE_TEST_PAYMENT_API_DATABASE_URL"] = "postgres://formo3d_payment_api:synthetic-secret@127.0.0.1:5433/loja_3d_test?sslmode=disable"
	if _, err := buildSuiteEnvironment(nil, env); err == nil {
		t.Fatal("shared database DSN was accepted")
	}
	env = completeSuiteEnvForTest()
	env["PRIVILEGE_TEST_API_USER_ID"] = "not-a-uuid"
	if _, err := buildSuiteEnvironment(nil, env); err == nil {
		t.Fatal("unowned fixture ID was accepted")
	}
	env = completeSuiteEnvForTest()
	env["PRIVILEGE_TEST_CARD_ORDER_NUMBER"] = "bad order/number"
	if _, err := buildSuiteEnvironment(nil, env); err == nil {
		t.Fatal("unsafe fixture order number was accepted")
	}
}

func TestSuiteEnvironmentRequiresSyntheticAdminBootstrapMaterial(t *testing.T) {
	env := completeSuiteEnvForTest()
	delete(env, "PRIVILEGE_TEST_RUN_ID")
	if _, err := buildSuiteEnvironment(nil, env); err == nil {
		t.Fatal("missing run UUID for admin bootstrap was accepted")
	}
	env = completeSuiteEnvForTest()
	env["PRIVILEGE_TEST_RUN_ID"] = "not-a-uuid"
	if _, err := buildSuiteEnvironment(nil, env); err == nil {
		t.Fatal("invalid run UUID for admin bootstrap was accepted")
	}
	env = completeSuiteEnvForTest()
	env["PRIVILEGE_TEST_MFA_ENCRYPTION_KEY"] = "production-like-secret"
	if _, err := buildSuiteEnvironment(nil, env); err == nil {
		t.Fatal("non-synthetic MFA key was accepted by privilege-test suite")
	}
}
