package postgres

import (
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestLoadConfigRequiresDatabaseURL(t *testing.T) {
	t.Parallel()

	_, err := loadConfig(func(string) string { return "" })
	if err == nil || !strings.Contains(err.Error(), "DATABASE_URL") {
		t.Fatalf("expected missing DATABASE_URL error, got %v", err)
	}
}

func TestValidateHomologationPoolConfig(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		dsn  string
		want bool
	}{
		{name: "valid target", dsn: "postgres://formo3d_test:secret@localhost:5433/loja_3d_test", want: true},
		{name: "commercial port", dsn: "postgres://formo3d_test:secret@localhost:5432/loja_3d_test"},
		{name: "commercial database", dsn: "postgres://formo3d_test:secret@localhost:5433/loja_3d"},
		{name: "wrong user", dsn: "postgres://other:secret@localhost:5433/loja_3d_test"},
		{name: "external host", dsn: "postgres://formo3d_test:secret@example.invalid:5433/loja_3d_test"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			config, err := pgxpool.ParseConfig(tt.dsn)
			if err != nil {
				t.Fatalf("parse test config: %v", err)
			}
			err = ValidateHomologationPoolConfig(config)
			if tt.want && err != nil {
				t.Fatalf("expected valid target: %v", err)
			}
			if !tt.want && err == nil {
				t.Fatal("expected invalid target to be rejected")
			}
		})
	}

	if err := ValidateHomologationPoolConfig(nil); err == nil {
		t.Fatal("expected nil pool config to be rejected")
	}
}

func TestLoadConfigRejectsInvalidValues(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		key   string
		value string
	}{
		{name: "max connections", key: "DB_MAX_CONNS", value: "zero"},
		{name: "min connections", key: "DB_MIN_CONNS", value: "-1"},
		{name: "connect timeout", key: "DB_CONNECT_TIMEOUT", value: "soon"},
	}

	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			_, err := loadConfig(func(key string) string {
				if key == "DATABASE_URL" {
					return "postgres://user:password@localhost/database"
				}
				if key == test.key {
					return test.value
				}
				return ""
			})
			if err == nil {
				t.Fatal("expected configuration error")
			}
		})
	}
}

func TestLoadConfigRejectsMinGreaterThanMax(t *testing.T) {
	t.Parallel()

	_, err := loadConfig(func(key string) string {
		switch key {
		case "DATABASE_URL":
			return "postgres://user:password@localhost/database"
		case "DB_MAX_CONNS":
			return "2"
		case "DB_MIN_CONNS":
			return "3"
		default:
			return ""
		}
	})
	if err == nil {
		t.Fatal("expected min/max validation error")
	}
}

func TestLoadConfigUsesConfiguredValues(t *testing.T) {
	t.Parallel()

	config, err := loadConfig(func(key string) string {
		values := map[string]string{
			"DATABASE_URL":       "postgres://user:password@localhost/database",
			"DB_MAX_CONNS":       "12",
			"DB_MIN_CONNS":       "3",
			"DB_CONNECT_TIMEOUT": "750ms",
		}
		return values[key]
	})
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	if config.MaxConns != 12 || config.MinConns != 3 || config.ConnectTimeout != 750*time.Millisecond {
		t.Fatalf("unexpected config: %+v", config)
	}
}

func TestValidateHomologationDatabaseURL(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		dsn  string
		want bool
	}{
		{name: "valid local test database", dsn: "postgres://formo3d_test:secret@localhost:5433/loja_3d_test?sslmode=disable", want: true},
		{name: "valid IPv4 loopback", dsn: "postgres://formo3d_test:secret@127.0.0.1:5433/loja_3d_test", want: true},
		{name: "valid IPv6 loopback", dsn: "postgres://formo3d_test:secret@[::1]:5433/loja_3d_test", want: true},
		{name: "missing URL", dsn: "", want: false},
		{name: "commercial port", dsn: "postgres://formo3d_test:secret@localhost:5432/loja_3d_test", want: false},
		{name: "commercial database", dsn: "postgres://formo3d_test:secret@localhost:5433/loja_3d", want: false},
		{name: "wrong user", dsn: "postgres://other:secret@localhost:5433/loja_3d_test", want: false},
		{name: "external host", dsn: "postgres://formo3d_test:secret@db.example.com:5433/loja_3d_test", want: false},
		{name: "multiple hosts", dsn: "postgres://formo3d_test:secret@localhost,db.example.com:5433/loja_3d_test", want: false},
		{name: "query host override", dsn: "postgres://formo3d_test:secret@localhost:5433/loja_3d_test?host=db.example.com", want: false},
	}

	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			err := ValidateHomologationDatabaseURL(test.dsn)
			if test.want && err != nil {
				t.Fatalf("expected valid test database URL, got %v", err)
			}
			if !test.want && err == nil {
				t.Fatal("expected test database URL to be rejected")
			}
		})
	}
}

func TestLoadConfigFromLookupUsesOnlyNamedDSN(t *testing.T) {
	values := map[string]string{"DATABASE_URL": "postgres://formo3d_test:must-not-fallback@localhost:5432/loja_3d"}
	if _, err := LoadConfigFromLookup("PAYMENT_WORKER_DATABASE_URL", func(key string) string { return values[key] }); err == nil || !strings.Contains(err.Error(), "PAYMENT_WORKER_DATABASE_URL") {
		t.Fatal("named DSN loader used another environment variable as fallback")
	}
	values["PAYMENT_WORKER_DATABASE_URL"] = "postgres://formo3d_payment_worker:secret@localhost:5433/loja_3d_test"
	config, err := LoadConfigFromLookup("PAYMENT_WORKER_DATABASE_URL", func(key string) string { return values[key] })
	if err != nil || !strings.Contains(config.DatabaseURL, "formo3d_payment_worker") {
		t.Fatal("named DSN was not loaded")
	}
}

func TestValidateRuntimePoolConfigRequiresProcessIdentityAndExpectedEnvironment(t *testing.T) {
	cases := []struct {
		name, env, dsn, role string
		valid                bool
	}{
		{"homologation API", "homologation", "postgres://formo3d_api:x@127.0.0.1:5433/loja_3d_test", "formo3d_api", true},
		{"homologation disposable privilege database", "homologation", "postgres://formo3d_api:x@127.0.0.1:5434/formo3d_privilege_test", "formo3d_api", true},
		{"payment worker disposable privilege database", "homologation", "postgres://formo3d_payment_worker:x@127.0.0.1:5434/formo3d_privilege_test", "formo3d_payment_worker", true},
		{"homologation rejects superuser", "homologation", "postgres://formo3d_test:x@127.0.0.1:5433/loja_3d_test", "formo3d_api", false},
		{"homologation rejects privilege bootstrap admin", "homologation", "postgres://formo3d_privilege_admin:x@127.0.0.1:5434/formo3d_privilege_test", "formo3d_privilege_admin", false},
		{"homologation rejects wrong process", "homologation", "postgres://formo3d_payment_api:x@127.0.0.1:5433/loja_3d_test", "formo3d_api", false},
		{"homologation rejects commercial DB", "homologation", "postgres://formo3d_api:x@127.0.0.1:5433/loja_3d", "formo3d_api", false},
		{"homologation rejects unrelated database on allowed port", "homologation", "postgres://formo3d_api:x@127.0.0.1:5434/other_test", "formo3d_api", false},
		{"homologation rejects disposable DB on wrong port", "homologation", "postgres://formo3d_api:x@127.0.0.1:5433/formo3d_privilege_test", "formo3d_api", false},
		{"homologation rejects approved database on wrong port", "homologation", "postgres://formo3d_api:x@127.0.0.1:5434/loja_3d_test", "formo3d_api", false},
		{"homologation rejects localhost alias", "homologation", "postgres://formo3d_api:x@localhost:5433/loja_3d_test", "formo3d_api", false},
		{"homologation rejects external host", "homologation", "postgres://formo3d_api:x@db.example.invalid:5434/formo3d_privilege_test", "formo3d_api", false},
		{"production rejects test DB", "production", "postgres://formo3d_api:x@127.0.0.1:5433/loja_3d_test", "formo3d_api", false},
		{"production rejects privilege-test DB", "production", "postgres://formo3d_api:x@127.0.0.1:5434/formo3d_privilege_test", "formo3d_api", false},
		{"production runtime identity", "production", "postgres://formo3d_api:x@db.internal:5432/store", "formo3d_api", true},
		{"development requires named identity", "development", "postgres://formo3d_api:x@localhost:5432/store", "formo3d_api", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			config, err := pgxpool.ParseConfig(tc.dsn)
			if err == nil {
				err = ValidateRuntimePoolConfig(config, tc.env, tc.role)
			}
			if (err == nil) != tc.valid {
				t.Fatalf("valid=%v error=%v", tc.valid, err)
			}
		})
	}
}

func TestRuntimeRoleAllowlistExcludesAdministrativeAndFallbackIdentities(t *testing.T) {
	for _, role := range []string{"formo3d_test", "formo3d_privilege_admin", "formo3d_migrator", "formo3d_restore", "formo3d_integration_test", "postgres"} {
		config, err := pgxpool.ParseConfig("postgres://" + role + ":x@127.0.0.1:5434/formo3d_privilege_test")
		if err != nil {
			t.Fatal("fixture DSN failed to parse")
		}
		if err := ValidateRuntimePoolConfig(config, "homologation", role); err == nil {
			t.Errorf("non-runtime role %q was accepted", role)
		}
	}
}
