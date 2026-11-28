package postgres

import (
	"context"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	adminapp "example.com/loja-3d/backend/internal/application/admin"
	identityapp "example.com/loja-3d/backend/internal/application/identity"
	apihttp "example.com/loja-3d/backend/internal/http"
	"example.com/loja-3d/backend/internal/http/handlers"
	security "example.com/loja-3d/backend/internal/security/auth"
	privilegetest "example.com/loja-3d/backend/internal/testsupport/privilegetest"
)

// TestPrivilegeAdminBootstrapHTTPJourneyPostgreSQL is intentionally part of
// the allowlisted privilege-test suite. Outside that executor it skips unless
// every explicit identity DSN and run UUID is supplied; it never falls back to
// TEST_DATABASE_URL or DATABASE_URL.
func TestPrivilegeAdminBootstrapHTTPJourneyPostgreSQL(t *testing.T) {
	runID := strings.TrimSpace(os.Getenv("PRIVILEGE_TEST_RUN_ID"))
	if runID == "" {
		for _, name := range []string{
			"PRIVILEGE_TEST_SETUP_DATABASE_URL", "PRIVILEGE_TEST_MIGRATOR_DATABASE_URL",
			"PRIVILEGE_TEST_API_DATABASE_URL", "PRIVILEGE_TEST_PAYMENT_API_DATABASE_URL",
			"PRIVILEGE_TEST_WEBHOOK_INGRESS_DATABASE_URL", "PRIVILEGE_TEST_PAYMENT_WORKER_DATABASE_URL",
			"PRIVILEGE_TEST_EMAIL_WORKER_DATABASE_URL", "PRIVILEGE_TEST_INTEGRATION_DATABASE_URL",
		} {
			if strings.TrimSpace(os.Getenv(name)) == "" {
				t.Skip("privilege-test PostgreSQL bootstrap requires the disposable executor contract")
			}
		}
		t.Skip("privilege-test run UUID is required")
	}
	if strings.TrimSpace(os.Getenv("PRIVILEGE_TEST_MFA_ENCRYPTION_KEY")) != privilegetest.SyntheticMFAEncryptionKey {
		t.Fatal("privilege-test synthetic MFA key is invalid")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	connections, err := privilegetest.Open(ctx, os.LookupEnv)
	if err != nil {
		t.Fatal("open explicitly guarded privilege-test connections")
	}
	defer connections.Close()
	run, err := privilegetest.NewRunForExecution(runID)
	if err != nil {
		t.Fatal("bind administrator fixture to privilege-test run")
	}
	cipher, err := security.NewCipher(privilegetest.SyntheticMFAEncryptionKey, 1)
	if err != nil {
		t.Fatal("initialize synthetic MFA cipher")
	}
	identityRepository := NewIdentityRepository(connections.Runtime.API)
	identityService := identityapp.New(identityRepository, nil, cipher, "")
	adminRepository := NewAdminRepository(connections.Runtime.API)
	adminService := adminapp.New(adminRepository)
	adminHandler := handlers.NewAdminHandler(adminService, false, identityService)
	root := apihttp.NewRootHandler("http://localhost", nil, nil, nil, adminHandler, nil, nil, nil, nil, nil)
	server := httptest.NewServer(root)
	defer server.Close()

	evidence, err := connections.BootstrapAdminHTTPJourney(ctx, run, server.Client(), server.URL)
	if err != nil {
		t.Fatal("guarded administrator HTTP bootstrap journey failed")
	}
	if evidence.AdminFixture.Kind != privilegetest.FixtureAdmin || !run.OwnsFixture(evidence.AdminFixture) ||
		!evidence.MFAEnabled || !evidence.RBACChecked || !evidence.ReauthOK || !evidence.Revoked || !evidence.Audited {
		t.Fatal("administrator bootstrap evidence did not satisfy required security assertions")
	}
}
