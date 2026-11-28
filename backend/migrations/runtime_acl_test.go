package migrations

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRuntimeACLMigrationIsExplicitAndDownIsNonExpansive(t *testing.T) {
	up, err := os.ReadFile(filepath.Join("000030_runtime_least_privilege.up.sql"))
	if err != nil {
		t.Fatal(err)
	}
	down, err := os.ReadFile(filepath.Join("000030_runtime_least_privilege.down.sql"))
	if err != nil {
		t.Fatal(err)
	}
	upSQL, downSQL := strings.ToUpper(string(up)), strings.ToUpper(string(down))
	if !strings.Contains(upSQL, "BEGIN;") || !strings.Contains(upSQL, "COMMIT;") {
		t.Fatal("UP must wrap its ACL changes in one explicit transaction")
	}
	if strings.Contains(upSQL, "GRANT ALL ON ALL TABLES") || strings.Contains(upSQL, "SECURITY DEFINER") {
		t.Fatal("UP must not use broad table grants or introduce SECURITY DEFINER")
	}
	for _, required := range []string{
		"CURRENT_USER <> 'FORMO3D_OWNER'", "SESSION_USER <> 'FORMO3D_MIGRATOR'",
		"REVOKE EXECUTE ON ALL FUNCTIONS IN SCHEMA PUBLIC FROM PUBLIC",
		"REVOKE CREATE ON SCHEMA PUBLIC FROM PUBLIC",
		"SET LOCAL SEARCH_PATH = PG_CATALOG, PUBLIC",
		"ALTER DEFAULT PRIVILEGES FOR ROLE FORMO3D_OWNER IN SCHEMA PUBLIC REVOKE ALL ON SEQUENCES FROM PUBLIC",
		"ALTER DEFAULT PRIVILEGES FOR ROLE FORMO3D_OWNER REVOKE EXECUTE ON FUNCTIONS FROM PUBLIC",
		"FORMO3D_WEBHOOK_INGRESS", "FORMO3D_PAYMENT_WORKER", "FORMO3D_EMAIL_WORKER",
		"GRANT SELECT (VERSION,DIRTY) ON SCHEMA_MIGRATIONS TO FORMO3D_PAYMENT_WORKER",
	} {
		if !strings.Contains(upSQL, required) {
			t.Errorf("UP missing required hardening clause %q", required)
		}
	}
	if !strings.Contains(downSQL, "BEGIN;") || !strings.Contains(downSQL, "COMMIT;") {
		t.Fatal("DOWN must wrap revocations in one explicit transaction")
	}
	if strings.Contains(downSQL, "GRANT ") || strings.Contains(downSQL, "DROP TABLE") || strings.Contains(downSQL, "ALTER TABLE") {
		t.Fatal("DOWN must not restore broad grants or modify business objects")
	}
}
