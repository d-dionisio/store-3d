package main

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"example.com/loja-3d/backend/internal/infrastructure/postgres"
	"github.com/jackc/pgx/v5"
)

func validEnvironment() map[string]string {
	return map[string]string{
		"PAYMENT_WEBHOOK_WORKER_ENABLED":           "true",
		"APP_ENV":                                  "homologation",
		"MERCADO_PAGO_ENVIRONMENT":                 "sandbox",
		"PAYMENT_WORKER_DATABASE_URL":              "postgres://formo3d_payment_worker:fake@127.0.0.1:5433/loja_3d_test?sslmode=disable",
		"DATABASE_URL":                             "postgres://formo3d_test:legacy-superuser@127.0.0.1:5433/loja_3d_test?sslmode=disable",
		"MERCADO_PAGO_SANDBOX_ACCESS_TOKEN":        "test-token-placeholder",
		"MERCADO_PAGO_SANDBOX_WEBHOOK_SECRET":      "test-secret-placeholder",
		"MERCADO_PAGO_WEBHOOK_SIGNATURE_TOLERANCE": "5m",
	}
}

func TestLoadWorkerConfigRequiresExplicitHomologationSandboxAndCredentials(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(map[string]string)
	}{
		{"valid", func(map[string]string) {}},
		{"disabled", func(e map[string]string) { e["PAYMENT_WEBHOOK_WORKER_ENABLED"] = "false" }},
		{"production", func(e map[string]string) { e["APP_ENV"] = "production" }},
		{"implicit provider environment", func(e map[string]string) { delete(e, "MERCADO_PAGO_ENVIRONMENT") }},
		{"production provider", func(e map[string]string) { e["MERCADO_PAGO_ENVIRONMENT"] = "production" }},
		{"missing database without fallback", func(e map[string]string) { delete(e, "PAYMENT_WORKER_DATABASE_URL") }},
		{"wrong database", func(e map[string]string) {
			e["PAYMENT_WORKER_DATABASE_URL"] = "postgres://formo3d_payment_worker:fake@127.0.0.1:5433/loja_3d?sslmode=disable"
		}},
		{"wrong runtime identity", func(e map[string]string) {
			e["PAYMENT_WORKER_DATABASE_URL"] = "postgres://formo3d_test:fake@127.0.0.1:5433/loja_3d_test?sslmode=disable"
		}},
		{"missing sandbox credential", func(e map[string]string) { delete(e, "MERCADO_PAGO_SANDBOX_ACCESS_TOKEN") }},
		{"missing webhook secret", func(e map[string]string) { delete(e, "MERCADO_PAGO_SANDBOX_WEBHOOK_SECRET") }},
		{"invalid signature tolerance", func(e map[string]string) { e["MERCADO_PAGO_WEBHOOK_SIGNATURE_TOLERANCE"] = "0s" }},
		{"lease shorter than processing timeout", func(e map[string]string) {
			e["PAYMENT_WEBHOOK_WORKER_LEASE_DURATION"] = "10s"
			e["PAYMENT_WEBHOOK_WORKER_PROCESS_TIMEOUT"] = "20s"
		}},
		{"excessive batch", func(e map[string]string) { e["PAYMENT_WEBHOOK_WORKER_BATCH_SIZE"] = "11" }},
		{"concurrency exceeds batch", func(e map[string]string) { e["PAYMENT_WEBHOOK_WORKER_CONCURRENCY"] = "2" }},
		{"excessive concurrency", func(e map[string]string) {
			e["PAYMENT_WEBHOOK_WORKER_BATCH_SIZE"] = "5"
			e["PAYMENT_WEBHOOK_WORKER_CONCURRENCY"] = "5"
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := validEnvironment()
			tc.mutate(env)
			config, err := loadWorkerConfig(func(key string) string { return env[key] })
			if tc.name == "valid" {
				if err != nil {
					t.Fatalf("valid config rejected: %v", err)
				}
				if config.worker.BatchSize != 1 || config.worker.Concurrency != 1 || config.worker.MaxAttempts != 8 || config.target.Database != "loja_3d_test" {
					t.Fatalf("unexpected sanitized worker config")
				}
			} else if err == nil {
				t.Fatal("unsafe configuration accepted")
			}
		})
	}
}

func TestLoadWorkerConfigAllowsBoundedConcurrencyWithinBatch(t *testing.T) {
	env := validEnvironment()
	env["PAYMENT_WEBHOOK_WORKER_BATCH_SIZE"] = "3"
	env["PAYMENT_WEBHOOK_WORKER_CONCURRENCY"] = "2"
	env["PAYMENT_WEBHOOK_WORKER_LEASE_DURATION"] = "30s"
	config, err := loadWorkerConfig(func(key string) string { return env[key] })
	if err != nil || config.worker.BatchSize != 3 || config.worker.Concurrency != 2 {
		t.Fatalf("bounded concurrency config batch=%d concurrency=%d err=%v", config.worker.BatchSize, config.worker.Concurrency, err)
	}
}

type fakeRuntime struct {
	runErr error
	closed bool
}

func (r *fakeRuntime) Run(context.Context) error { return r.runErr }
func (r *fakeRuntime) Close()                    { r.closed = true }

func TestRunConfiguredClosesRuntimeAfterCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	runtime := &fakeRuntime{}
	if err := runConfigured(ctx, workerConfig{}, func(context.Context, workerConfig) (workerRuntime, error) {
		return runtime, nil
	}); err != nil {
		t.Fatalf("run returned error: %v", err)
	}
	if !runtime.closed {
		t.Fatal("runtime was not closed")
	}
}

func TestRunConfiguredPropagatesConnectionFailureWithoutRuntime(t *testing.T) {
	want := errors.New("database unavailable")
	called := false
	err := runConfigured(context.Background(), workerConfig{}, func(context.Context, workerConfig) (workerRuntime, error) {
		called = true
		return nil, want
	})
	if !called || !errors.Is(err, want) {
		t.Fatalf("open failure not propagated: called=%v err=%v", called, err)
	}
}

type identityRow struct {
	database, user string
	version        int
	migration      sql.NullInt64
	dirty          sql.NullBool
	err            error
}

func (r identityRow) Scan(dest ...any) error {
	if r.err != nil {
		return r.err
	}
	if len(dest) != 5 {
		return errors.New("unexpected identity query shape")
	}
	*dest[0].(*string) = r.database
	*dest[1].(*string) = r.user
	*dest[2].(*int) = r.version
	*dest[3].(*sql.NullInt64) = r.migration
	*dest[4].(*sql.NullBool) = r.dirty
	return nil
}

type identityPool struct{ row pgx.Row }

func (p identityPool) QueryRow(context.Context, string, ...any) pgx.Row { return p.row }
func (identityPool) Close()                                             {}

func TestVerifyDatabaseIdentityAllowsOnlyMigrations29And31OnApprovedTargets(t *testing.T) {
	commercial := postgres.DatabaseTarget{Host: "127.0.0.1", Port: 5433, Database: "loja_3d_test", User: "formo3d_payment_worker"}
	disposable := postgres.DatabaseTarget{Host: "127.0.0.1", Port: 5435, Database: "formo3d_privilege_test", User: "formo3d_payment_worker"}
	legacyDisposable := postgres.DatabaseTarget{Host: "127.0.0.1", Port: 5434, Database: "formo3d_privilege_test", User: "formo3d_payment_worker"}
	for _, tc := range []struct {
		name   string
		target postgres.DatabaseTarget
		row    identityRow
		valid  bool
	}{
		{"legacy homologation schema 29", commercial, identityRow{database: commercial.Database, user: commercial.User, version: 170006, migration: sql.NullInt64{Int64: 29, Valid: true}, dirty: sql.NullBool{Bool: false, Valid: true}}, true},
		{"disposable schema 31", disposable, identityRow{database: disposable.Database, user: disposable.User, version: 170006, migration: sql.NullInt64{Int64: 31, Valid: true}, dirty: sql.NullBool{Bool: false, Valid: true}}, true},
		{"legacy disposable endpoint remains explicit", legacyDisposable, identityRow{database: legacyDisposable.Database, user: legacyDisposable.User, version: 170006, migration: sql.NullInt64{Int64: 31, Valid: true}, dirty: sql.NullBool{Bool: false, Valid: true}}, true},
		{"unexpected schema 30", disposable, identityRow{database: disposable.Database, user: disposable.User, version: 170006, migration: sql.NullInt64{Int64: 30, Valid: true}, dirty: sql.NullBool{Bool: false, Valid: true}}, false},
		{"unexpected future schema", disposable, identityRow{database: disposable.Database, user: disposable.User, version: 170006, migration: sql.NullInt64{Int64: 32, Valid: true}, dirty: sql.NullBool{Bool: false, Valid: true}}, false},
		{"wrong database", disposable, identityRow{database: "other_test", user: disposable.User, version: 170006, migration: sql.NullInt64{Int64: 31, Valid: true}, dirty: sql.NullBool{Bool: false, Valid: true}}, false},
		{"wrong user", disposable, identityRow{database: disposable.Database, user: "formo3d_privilege_admin", version: 170006, migration: sql.NullInt64{Int64: 31, Valid: true}, dirty: sql.NullBool{Bool: false, Valid: true}}, false},
		{"unsupported PostgreSQL", disposable, identityRow{database: disposable.Database, user: disposable.User, version: 160000, migration: sql.NullInt64{Int64: 31, Valid: true}, dirty: sql.NullBool{Bool: false, Valid: true}}, false},
		{"dirty migration", disposable, identityRow{database: disposable.Database, user: disposable.User, version: 170006, migration: sql.NullInt64{Int64: 31, Valid: true}, dirty: sql.NullBool{Bool: true, Valid: true}}, false},
		{"missing migration state", disposable, identityRow{database: disposable.Database, user: disposable.User, version: 170006}, false},
		{"wrong target port", postgres.DatabaseTarget{Host: "127.0.0.1", Port: 5433, Database: disposable.Database, User: disposable.User}, identityRow{database: disposable.Database, user: disposable.User, version: 170006, migration: sql.NullInt64{Int64: 31, Valid: true}, dirty: sql.NullBool{Bool: false, Valid: true}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := verifyDatabaseIdentity(context.Background(), identityPool{row: tc.row}, tc.target)
			if (err == nil) != tc.valid {
				t.Fatalf("valid=%v err=%v", tc.valid, err)
			}
		})
	}
	if err := verifyDatabaseIdentity(context.Background(), identityPool{row: identityRow{err: errors.New("private db details")}}, disposable); err == nil {
		t.Fatal("identity query failure accepted")
	}
}
