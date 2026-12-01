package privilegetest

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
)

var suiteOrderNumber = regexp.MustCompile(`^[A-Za-z0-9._-]{1,80}$`)

var suiteDSNEnvironment = map[string]Identity{
		"PRIVILEGE_TEST_SETUP_DATABASE_URL":           Setup,
	"PRIVILEGE_TEST_MIGRATOR_DATABASE_URL":        Migrator,
	"PRIVILEGE_TEST_API_DATABASE_URL":             API,
	"PRIVILEGE_TEST_PAYMENT_API_DATABASE_URL":     PaymentAPI,
	"PRIVILEGE_TEST_WEBHOOK_INGRESS_DATABASE_URL": WebhookIngress,
	"PRIVILEGE_TEST_PAYMENT_WORKER_DATABASE_URL":  PaymentWorker,
	"PRIVILEGE_TEST_EMAIL_WORKER_DATABASE_URL":    EmailWorker,
	"PRIVILEGE_TEST_INTEGRATION_DATABASE_URL":     Integration,
}

var suiteFixtureVariables = []string{
	"PRIVILEGE_TEST_PIX_USER_ID", "PRIVILEGE_TEST_PIX_ORDER_NUMBER",
	"PRIVILEGE_TEST_CARD_USER_ID", "PRIVILEGE_TEST_CARD_ORDER_NUMBER",
	"PRIVILEGE_TEST_PAID_ORDER_ID", "PRIVILEGE_TEST_UNPAID_ORDER_ID",
	"PRIVILEGE_TEST_API_USER_ID", "PRIVILEGE_TEST_WORKER_ORDER_NUMBER",
}

// SyntheticMFAEncryptionKey is public test material used only by the
// disposable privilege-test suite. It is never an application credential.
const SyntheticMFAEncryptionKey = "MDAwMDAwMDAwMDAwMDAwMDAwMDAwMDAwMDAwMDA="

// RequiredGoTestPattern returns the exact allowlisted tests used by the
// acceptance gate. No broad ./... run can silently expand the operational
// scope or invoke unrelated integration/sandbox tests.
func RequiredGoTestPattern() string {
	scenarios := RequiredScenarios()
	names := make([]string, 0, len(scenarios))
	seen := map[string]bool{}
	for _, scenario := range scenarios {
		if !seen[scenario.GoTestName] {
			names = append(names, scenario.GoTestName)
			seen[scenario.GoTestName] = true
		}
	}
	return "^(" + strings.Join(names, "|") + ")$"
}

// RunRequiredPostgreSQLSuite is the concrete test-runner adapter. It only
// invokes the allowlisted PostgreSQL acceptance tests and returns go test's
// JSON event stream for BuildRunReport. stderr and raw output are never logged.
// Callers must first prepare/validate the disposable environment and runtime
// DSNs; merely calling this helper does not connect by itself.
func RunRequiredPostgreSQLSuite(ctx context.Context, backendDir string, suiteEnvironment map[string]string) (io.Reader, error) {
	if backendDir == "" {
		return nil, errors.New("backend working directory is required")
	}
	childEnv, err := buildSuiteEnvironment(os.Environ(), suiteEnvironment)
	if err != nil {
		return nil, err
	}
	abs, err := filepath.Abs(backendDir)
	if err != nil {
		return nil, errors.New("backend working directory is invalid")
	}
	cmd := exec.CommandContext(ctx, "go", "test", "-json", "-p", "1", "./internal/infrastructure/postgres", "-run", RequiredGoTestPattern(), "-count=1")
	cmd.Dir = abs
	cmd.Env = childEnv
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = io.Discard
	err = cmd.Run()
	if ctx.Err() != nil {
		return bytes.NewReader(stdout.Bytes()), errors.New("PostgreSQL acceptance suite was cancelled")
	}
	if err != nil {
		return bytes.NewReader(stdout.Bytes()), errors.New("PostgreSQL acceptance suite failed; inspect sanitized event report")
	}
	return bytes.NewReader(stdout.Bytes()), nil
}

// buildSuiteEnvironment removes every ambient database DSN before adding the
// explicit allowlisted privilege-test destinations. TEST_DATABASE_URL and
// DATABASE_URL are never accepted, preventing fallback to shared databases.
func buildSuiteEnvironment(base []string, supplied map[string]string) ([]string, error) {
	for name := range supplied {
		if _, ok := suiteDSNEnvironment[name]; ok {
			continue
		}
		switch name {
		case "PRIVILEGE_TEST_PIX_USER_ID", "PRIVILEGE_TEST_PIX_ORDER_NUMBER",
			"PRIVILEGE_TEST_CARD_USER_ID", "PRIVILEGE_TEST_CARD_ORDER_NUMBER",
			"PRIVILEGE_TEST_PAID_ORDER_ID", "PRIVILEGE_TEST_UNPAID_ORDER_ID",
			"PRIVILEGE_TEST_API_USER_ID", "PRIVILEGE_TEST_WORKER_ORDER_NUMBER",
			"PRIVILEGE_TEST_RUN_ID", "PRIVILEGE_TEST_MFA_ENCRYPTION_KEY":
		default:
			return nil, errors.New("suite environment contains an unapproved variable")
		}
	}
	for name, identity := range suiteDSNEnvironment {
		dsn := strings.TrimSpace(supplied[name])
		if dsn == "" {
			return nil, errors.New("all dedicated privilege-test identity DSNs are required")
		}
		if _, err := ParseDSN(dsn, identity); err != nil {
			return nil, errors.New("suite DSN is not the approved disposable target")
		}
	}
	for _, name := range suiteFixtureVariables {
		value := strings.TrimSpace(supplied[name])
		if value == "" {
			return nil, errors.New("all run-owned suite fixtures are required")
		}
		if strings.HasSuffix(name, "_ID") && !validUUID.MatchString(value) {
			return nil, errors.New("suite fixture ID is invalid")
		}
		if strings.HasSuffix(name, "_NUMBER") && !suiteOrderNumber.MatchString(value) {
			return nil, errors.New("suite fixture order number is invalid")
		}
	}
	if !validUUID.MatchString(strings.TrimSpace(supplied["PRIVILEGE_TEST_RUN_ID"])) || supplied["PRIVILEGE_TEST_MFA_ENCRYPTION_KEY"] != SyntheticMFAEncryptionKey {
		return nil, errors.New("privilege-test administrator bootstrap configuration is invalid")
	}
	filtered := make([]string, 0, len(base)+len(supplied))
	for _, item := range base {
		key, _, ok := strings.Cut(item, "=")
		if !ok {
			continue
		}
		upper := strings.ToUpper(key)
		if strings.Contains(upper, "DATABASE_URL") || strings.HasPrefix(upper, "PRIVILEGE_TEST_") || upper == "MIGRATOR_DATABASE_URL" {
			continue
		}
		filtered = append(filtered, item)
	}
	for name, value := range supplied {
		filtered = append(filtered, name+"="+value)
	}
	return filtered, nil
}
