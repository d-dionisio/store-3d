package migrations

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestFinancialPrivilegeBoundaryMigrationIsNarrowAndPinned(t *testing.T) {
	up, err := os.ReadFile(filepath.Join("000031_financial_privilege_boundaries.up.sql"))
	if err != nil {
		t.Fatal(err)
	}
	down, err := os.ReadFile(filepath.Join("000031_financial_privilege_boundaries.down.sql"))
	if err != nil {
		t.Fatal(err)
	}
	upSQL, downSQL := strings.ToUpper(string(up)), strings.ToUpper(string(down))
	for _, required := range []string{
		"SECURITY DEFINER", "SET SEARCH_PATH = PG_CATALOG, PUBLIC, PG_TEMP",
		"FROM PUBLIC,", "GRANT EXECUTE ON FUNCTION PUBLIC.LOCK_PAYMENT_ORDER_FOR_PAYMENT(UUID,TEXT) TO FORMO3D_PAYMENT_API",
		"GRANT EXECUTE ON FUNCTION PUBLIC.CREATE_PRODUCTION_JOBS_FOR_PAID_ORDER(UUID) TO FORMO3D_API, FORMO3D_PAYMENT_WORKER",
		"PUBLIC.ORDERS", "PUBLIC.PAYMENTS", "PUBLIC.PRODUCTION_JOBS",
		"CURRENT_USER <> 'FORMO3D_OWNER'", "SESSION_USER <> 'FORMO3D_MIGRATOR'",
	} {
		if !strings.Contains(upSQL, required) {
			t.Errorf("UP missing required safe boundary clause %q", required)
		}
	}
	if strings.Contains(upSQL, "EXECUTE FORMAT") || strings.Contains(upSQL, "GRANT ALL") {
		t.Fatal("financial definer migration must not use dynamic SQL or broad grants")
	}
	grantStatement := regexp.MustCompile(`(?m)^\s*GRANT\s`)
	if grantStatement.MatchString(downSQL) || strings.Contains(downSQL, "DROP TABLE") || strings.Contains(downSQL, "ALTER TABLE") {
		t.Fatal("DOWN must not restore broad access or modify business objects")
	}
	if !strings.Contains(downSQL, "DROP FUNCTION PUBLIC.LOCK_PAYMENT_ORDER_FOR_PAYMENT") || !strings.Contains(downSQL, "SECURITY INVOKER") {
		t.Fatal("DOWN must remove the lock helper and restore invoker behavior")
	}
}
