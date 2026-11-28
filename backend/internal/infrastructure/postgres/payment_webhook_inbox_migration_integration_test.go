package postgres

import (
	"context"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	testpostgres "example.com/loja-3d/backend/internal/testsupport/postgres"
	"github.com/golang-migrate/migrate/v4"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

func TestPaymentWebhookInboxMigrationPostgreSQL(t *testing.T) {
	if _, ok := os.LookupEnv(testpostgres.EnvDatabaseURL); !ok {
		t.Skip("TEST_DATABASE_URL is not configured for the dedicated integration database")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	t.Cleanup(cancel)
	schema, err := testpostgres.CreateSchema(ctx, t, "webhook_inbox")
	if err != nil {
		t.Fatalf("create isolated webhook inbox schema: %v", err)
	}
	if err = schema.ApplyOfficialMigrations(ctx); err != nil {
		t.Fatalf("apply official migrations to isolated webhook inbox schema: %v", err)
	}
	pool, err := schema.OpenPool(ctx)
	if err != nil {
		t.Fatalf("open isolated webhook inbox schema: %v", err)
	}
	defer pool.Close()

	var inboxTable, replayTable bool
	if err = pool.QueryRow(ctx, `
		SELECT to_regclass('payment_webhook_inbox') IS NOT NULL,
		       to_regclass('payment_webhook_replay_keys') IS NOT NULL`).Scan(&inboxTable, &replayTable); err != nil {
		t.Fatal("inspect isolated webhook inbox migration")
	}
	if !inboxTable || !replayTable {
		t.Fatal("migration 29 did not create both inbox tables in the owned schema")
	}

	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal("begin isolated constraint and rollback test")
	}
	var inboxID string
	err = tx.QueryRow(ctx, `
		INSERT INTO payment_webhook_inbox(
		    provider, external_resource_id, event_type, payload, payload_sha256
		) VALUES ('mercado_pago', 'resource-test-1', 'order', '{"data":{"id":"resource-test-1"}}'::jsonb,
		          repeat('a', 64))
		RETURNING id`).Scan(&inboxID)
	if err != nil {
		_ = tx.Rollback(ctx)
		t.Fatalf("insert valid inbox fixture: %v", err)
	}
	if _, err = tx.Exec(ctx, `
		INSERT INTO payment_webhook_replay_keys(provider, delivery_key_digest, inbox_id)
		VALUES ('mercado_pago', decode(repeat('01', 32), 'hex'), $1)`, inboxID); err != nil {
		_ = tx.Rollback(ctx)
		t.Fatalf("insert valid replay-key fixture: %v", err)
	}

	assertConstraint := func(name, query string, args ...any) {
		t.Helper()
		if _, e := tx.Exec(ctx, "SAVEPOINT "+pgx.Identifier{name}.Sanitize()); e != nil {
			t.Fatalf("create constraint savepoint: %v", e)
		}
		_, e := tx.Exec(ctx, query, args...)
		var pgErr *pgconn.PgError
		if e == nil || !errors.As(e, &pgErr) || (pgErr.Code != "23503" && pgErr.Code != "23505" && pgErr.Code != "23514" && pgErr.Code != "23502") {
			t.Fatalf("expected an integrity constraint violation, got %v", e)
		}
		if _, e = tx.Exec(ctx, "ROLLBACK TO SAVEPOINT "+pgx.Identifier{name}.Sanitize()); e != nil {
			t.Fatalf("rollback failed constraint statement: %v", e)
		}
		if _, e = tx.Exec(ctx, "RELEASE SAVEPOINT "+pgx.Identifier{name}.Sanitize()); e != nil {
			t.Fatalf("release constraint savepoint: %v", e)
		}
	}
	assertConstraint("replay_duplicate", `
		INSERT INTO payment_webhook_replay_keys(provider, delivery_key_digest, inbox_id)
		VALUES ('mercado_pago', decode(repeat('01', 32), 'hex'), $1)`, inboxID)
	assertConstraint("replay_foreign_key", `
		INSERT INTO payment_webhook_replay_keys(provider, delivery_key_digest, inbox_id)
		VALUES ('mercado_pago', decode(repeat('02', 32), 'hex'), gen_random_uuid())`)
	assertConstraint("replay_digest_length", `
		INSERT INTO payment_webhook_replay_keys(provider, delivery_key_digest, inbox_id)
		VALUES ('mercado_pago', decode('01', 'hex'), $1)`, inboxID)
	assertConstraint("inbox_processing_lease", `
		INSERT INTO payment_webhook_inbox(provider, external_resource_id, payload, payload_sha256, status)
		VALUES ('mercado_pago', 'invalid-lease', '{}'::jsonb, repeat('b', 64), 'processing')`)
	assertConstraint("inbox_raw_error", `
		INSERT INTO payment_webhook_inbox(provider, external_resource_id, payload, payload_sha256, last_error_code)
		VALUES ('mercado_pago', 'invalid-error', '{}'::jsonb, repeat('c', 64), 'sensitive raw error')`)

	if err = tx.Rollback(ctx); err != nil {
		t.Fatalf("rollback isolated webhook fixtures: %v", err)
	}
	var inboxCount, replayCount int
	if err = pool.QueryRow(ctx, `SELECT count(*) FROM payment_webhook_inbox`).Scan(&inboxCount); err != nil {
		t.Fatal("count inbox fixtures after rollback")
	}
	if err = pool.QueryRow(ctx, `SELECT count(*) FROM payment_webhook_replay_keys`).Scan(&replayCount); err != nil {
		t.Fatal("count replay fixtures after rollback")
	}
	if inboxCount != 0 || replayCount != 0 {
		t.Fatalf("transaction rollback left inbox=%d replay_keys=%d fixtures", inboxCount, replayCount)
	}

	if err = stepOwnedSchemaMigration(schema.Name(), -1); err != nil {
		t.Fatalf("rollback only the owned schema's latest migration: %v", err)
	}
	if err = pool.QueryRow(ctx, `
		SELECT to_regclass('payment_webhook_inbox') IS NULL,
		       to_regclass('payment_webhook_replay_keys') IS NULL`).Scan(&inboxTable, &replayTable); err != nil {
		t.Fatal("verify isolated down migration")
	}
	if !inboxTable || !replayTable {
		t.Fatal("migration down did not remove both inbox tables from the owned schema")
	}
	if err = stepOwnedSchemaMigration(schema.Name(), 1); err != nil {
		t.Fatalf("reapply only the owned schema's latest migration: %v", err)
	}
	if err = pool.QueryRow(ctx, `
		SELECT to_regclass('payment_webhook_inbox') IS NOT NULL,
		       to_regclass('payment_webhook_replay_keys') IS NOT NULL`).Scan(&inboxTable, &replayTable); err != nil {
		t.Fatal("verify isolated up migration after rollback")
	}
	if !inboxTable || !replayTable {
		t.Fatal("migration up did not restore both inbox tables in the owned schema")
	}
}

// stepOwnedSchemaMigration runs exactly one version step through golang-migrate
// while constraining both its migration state and DDL to the test-owned schema.
func stepOwnedSchemaMigration(schema string, direction int) error {
	if direction != -1 && direction != 1 {
		return errors.New("invalid migration step")
	}
	dsn, ok := os.LookupEnv(testpostgres.EnvDatabaseURL)
	if !ok {
		return errors.New("TEST_DATABASE_URL is required")
	}
	if _, err := testpostgres.ConfigFromEnv(); err != nil {
		return errors.New("dedicated integration database configuration is invalid")
	}
	u, err := url.Parse(dsn)
	if err != nil {
		return errors.New("dedicated integration database URL is invalid")
	}
	query := u.Query()
	query.Set("search_path", schema)
	query.Set("x-migrations-table", "schema_migrations")
	u.RawQuery = query.Encode()
	_, sourceFile, _, ok := runtime.Caller(0)
	if !ok {
		return errors.New("could not locate official migrations")
	}
	migrationDir := filepath.Clean(filepath.Join(filepath.Dir(sourceFile), "..", "..", "..", "migrations"))
	sourceURL := (&url.URL{Scheme: "file", Opaque: filepath.ToSlash(migrationDir)}).String()
	runner, err := migrate.New(sourceURL, u.String())
	if err != nil {
		return errors.New("could not initialize schema-scoped migration runner")
	}
	stepErr := runner.Steps(direction)
	sourceErr, databaseErr := runner.Close()
	if stepErr != nil {
		return errors.New("schema-scoped migration step failed")
	}
	if sourceErr != nil || databaseErr != nil {
		return errors.New("could not close schema-scoped migration runner")
	}
	return nil
}
