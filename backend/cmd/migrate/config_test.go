package main

import (
	"net/url"
	"strings"
	"testing"
)

func TestMigrationURLRequiresDedicatedDSNWithoutFallback(t *testing.T) {
	if _, err := migrationURL(func(string) string { return "" }); err == nil {
		t.Fatal("expected missing migrator DSN to fail")
	}
	if _, err := migrationURL(func(key string) string {
		if key == "DATABASE_URL" {
			return "postgres://legacy:secret@localhost:5432/store"
		}
		return ""
	}); err == nil {
		t.Fatal("DATABASE_URL must not be used as a fallback")
	}
}

func TestMigrationURLEnforcesOwnerRoleForAllRunnerConnections(t *testing.T) {
	raw := "postgres://formo3d_migrator:secret@127.0.0.1:5432/store?sslmode=disable"
	got, err := migrationURL(func(key string) string {
		if key == "MIGRATOR_DATABASE_URL" {
			return raw
		}
		if key == "APP_ENV" {
			return "development"
		}
		return ""
	})
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(got)
	if err != nil {
		t.Fatal(err)
	}
	if u.Query().Get("options") != "-c role=formo3d_owner" || u.Query().Get("sslmode") != "disable" {
		t.Fatalf("unexpected safe migration connection options: %q", u.Query().Get("options"))
	}
	if strings.Contains(got, "DATABASE_URL") {
		t.Fatal("migration URL unexpectedly contains environment variable name")
	}
}

func TestMigrationURLRejectsCallerSuppliedStartupOptions(t *testing.T) {
	for _, raw := range []string{
		"postgres://formo3d_migrator:secret@127.0.0.1:5432/store?options=-c+role%3Dother",
		"postgres://formo3d_migrator:secret@127.0.0.1:5432/store?OPTIONS=-c+role%3Dother",
		"postgres://formo3d_migrator:secret@127.0.0.1:5432/store?hostaddr=192.0.2.1",
	} {
		if _, err := migrationURL(func(key string) string {
			if key == "MIGRATOR_DATABASE_URL" {
				return raw
			}
			if key == "APP_ENV" {
				return "development"
			}
			return ""
		}); err == nil {
			t.Fatal("caller-controlled PostgreSQL destination/startup override must be rejected")
		}
	}
}

func TestMigrationURLPinsHomologationTarget(t *testing.T) {
	valid := "postgres://formo3d_migrator:secret@localhost:5433/loja_3d_test?sslmode=disable"
	if _, err := migrationURL(func(key string) string {
		if key == "MIGRATOR_DATABASE_URL" {
			return valid
		}
		if key == "APP_ENV" {
			return "homologation"
		}
		return ""
	}); err != nil {
		t.Fatalf("valid isolated homologation target rejected: %v", err)
	}
	wrong := "postgres://formo3d_migrator:secret@localhost:5432/loja_3d_test"
	if _, err := migrationURL(func(key string) string {
		if key == "MIGRATOR_DATABASE_URL" {
			return wrong
		}
		if key == "APP_ENV" {
			return "homologation"
		}
		return ""
	}); err == nil {
		t.Fatal("homologation migrator accepted a non-isolated target")
	}
}

func TestMigrationURLPinsDisposablePrivilegeTarget(t *testing.T) {
	valid := "postgres://formo3d_migrator:secret@127.0.0.1:5434/formo3d_privilege_test?sslmode=disable"
	lookup := func(raw, env string) func(string) string {
		return func(key string) string {
			if key == "MIGRATOR_DATABASE_URL" {
				return raw
			}
			if key == "APP_ENV" {
				return env
			}
			return ""
		}
	}
	got, err := migrationURL(lookup(valid, "privilege-test"))
	if err != nil {
		t.Fatalf("valid disposable migration target rejected: %v", err)
	}
	u, err := url.Parse(got)
	if err != nil || u.Query().Get("options") != "-c role=formo3d_owner" {
		t.Fatal("privilege-test migration did not pin the owner role")
	}
	for _, raw := range []string{
		"postgres://formo3d_migrator:secret@localhost:5434/formo3d_privilege_test",
		"postgres://formo3d_migrator:secret@127.0.0.1:5433/formo3d_privilege_test",
		"postgres://formo3d_migrator:secret@127.0.0.1:5434/loja_3d_test",
		"postgres://formo3d_api:secret@127.0.0.1:5434/formo3d_privilege_test",
		"postgres://formo3d_migrator:secret@127.0.0.1:5434/formo3d_privilege_test?host=attacker.invalid",
	} {
		if _, err := migrationURL(lookup(raw, "privilege-test")); err == nil {
			t.Fatalf("unsafe privilege-test destination accepted: %s", strings.ReplaceAll(raw, "secret", "[redacted]"))
		}
	}
}

func TestRunScopedPrivilegeTestMigrationTargetIsExplicitAndIsolated(t *testing.T) {
	valid := "postgres://formo3d_migrator:secret@127.0.0.1:5435/formo3d_privilege_test?sslmode=disable"
	if _, err := migrationURL(func(key string) string {
		if key == "APP_ENV" {
			return "privilege-test-run"
		}
		if key == "MIGRATOR_DATABASE_URL" {
			return valid
		}
		return ""
	}); err != nil {
		t.Fatalf("approved UUID-run target rejected: %v", err)
	}
	for _, dsn := range []string{
		"postgres://formo3d_migrator:secret@127.0.0.1:5434/formo3d_privilege_test?sslmode=disable",
		"postgres://formo3d_migrator:secret@127.0.0.1:5435/loja_3d_test?sslmode=disable",
		"postgres://formo3d_migrator:secret@localhost:5435/formo3d_privilege_test?sslmode=disable",
	} {
		if _, err := migrationURL(func(key string) string {
			if key == "APP_ENV" {
				return "privilege-test-run"
			}
			if key == "MIGRATOR_DATABASE_URL" {
				return dsn
			}
			return ""
		}); err == nil {
			t.Fatalf("unapproved run-scoped migration target accepted: %s", strings.ReplaceAll(dsn, "secret", "[redacted]"))
		}
	}
}

func TestRunScopedPrivilegeTestMigrationProfileRejectsLegacyEndpoint(t *testing.T) {
	dsn := "postgres://formo3d_migrator:secret@127.0.0.1:5434/formo3d_privilege_test?sslmode=disable"
	_, err := migrationURL(func(key string) string {
		switch key {
		case "APP_ENV":
			return "privilege-test-run"
		case "MIGRATOR_DATABASE_URL":
			return dsn
		default:
			return ""
		}
	})
	if err == nil {
		t.Fatal("legacy shared target crossed into the UUID-run migration profile")
	}
}

func TestMigrationURLRequiresEnvironmentAndRejectsCommercialDevelopmentTarget(t *testing.T) {
	url := "postgres://formo3d_migrator:secret@localhost:5432/loja_3d"
	for _, env := range []string{"", "development"} {
		if _, err := migrationURL(func(key string) string {
			if key == "MIGRATOR_DATABASE_URL" {
				return url
			}
			if key == "APP_ENV" {
				return env
			}
			return ""
		}); err == nil {
			t.Fatalf("APP_ENV=%q accepted the commercial migration target", env)
		}
	}
}
