package postgres

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	testsupport "example.com/loja-3d/backend/internal/testsupport/postgres"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

const (
	inspectionQueryStart  = "<!-- payment-webhook-inbox-inspection-query:start -->"
	inspectionQueryEnd    = "<!-- payment-webhook-inbox-inspection-query:end -->"
	inspectionMaxAttempts = 8
)

func operationalInboxInspectionQuery(t *testing.T) string {
	t.Helper()
	_, sourceFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("could not locate integration test source")
	}
	document := filepath.Join(filepath.Dir(sourceFile), "..", "..", "..", "..", "docs", "payment-worker-operations.md")
	contents, err := os.ReadFile(document)
	if err != nil {
		t.Fatalf("read operational runbook: %v", err)
	}
	text := string(contents)
	start := strings.Index(text, inspectionQueryStart)
	if start < 0 {
		t.Fatal("operational inspection query start marker is missing")
	}
	start += len(inspectionQueryStart)
	end := strings.Index(text[start:], inspectionQueryEnd)
	if end < 0 {
		t.Fatal("operational inspection query end marker is missing")
	}
	block := strings.TrimSpace(text[start : start+end])
	if !strings.HasPrefix(block, "```sql\n") {
		t.Fatal("operational inspection query is not a SQL code block")
	}
	block = strings.TrimPrefix(block, "```sql\n")
	block = strings.TrimSuffix(block, "\n```")
	return strings.TrimSpace(block)
}

func TestPaymentWebhookInboxOperationalInspectionQueryDocumentation(t *testing.T) {
	query := operationalInboxInspectionQuery(t)
	for _, fragment := range []string{
		"WITH params AS MATERIALIZED",
		"SELECT 8::integer AS max_attempts",
		"FROM payment_webhook_inbox AS i",
		"i.available_at <= p.observed_at",
		"i.lease_expires_at <= p.observed_at",
		"i.attempts < p.max_attempts",
		"i.attempts >= p.max_attempts",
		"FILTER (WHERE i.is_claimable)",
		"oldest_eligible_age_seconds",
	} {
		if !strings.Contains(query, fragment) {
			t.Errorf("runbook query is missing a claim-alignment condition: %s", fragment)
		}
	}
	if strings.Contains(strings.ToLower(query), "public.payment_webhook_inbox") {
		t.Fatal("operational query must resolve through the explicitly restricted search_path")
	}
}

type inboxInspectionResult struct {
	received, retryable, processing, processed, ignored, deadLetter int64
	expiredLeases, eligible, attemptLimitDue, unexpected            int64
	oldestAgeSeconds                                                sql.NullFloat64
}

func readInboxInspection(t *testing.T, ctx context.Context, pool interface {
	Begin(context.Context) (pgx.Tx, error)
}) inboxInspectionResult {
	t.Helper()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal("begin read-only inspection transaction")
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, "SET TRANSACTION READ ONLY"); err != nil {
		t.Fatal("set inspection transaction read-only")
	}
	if _, err = tx.Exec(ctx, "SET LOCAL statement_timeout = '3s'"); err != nil {
		t.Fatal("set inspection statement timeout")
	}
	var schema, searchPath string
	var readOnly bool
	var timeout string
	if err = tx.QueryRow(ctx, `SELECT current_schema(), current_setting('search_path'), current_setting('transaction_read_only')::boolean, current_setting('statement_timeout')`).Scan(&schema, &searchPath, &readOnly, &timeout); err != nil {
		t.Fatal("verify isolated read-only transaction")
	}
	if !readOnly || timeout != "3s" || strings.Contains(searchPath, "public") || schema == "" {
		t.Fatalf("inspection transaction is not safely isolated: read_only=%t timeout=%q", readOnly, timeout)
	}
	var result inboxInspectionResult
	err = tx.QueryRow(ctx, operationalInboxInspectionQuery(t)).Scan(
		&result.received, &result.retryable, &result.processing,
		&result.processed, &result.ignored, &result.deadLetter,
		&result.expiredLeases, &result.eligible, &result.attemptLimitDue,
		&result.unexpected, &result.oldestAgeSeconds,
	)
	if err != nil {
		t.Fatal("execute documented operational inspection query")
	}
	return result
}

func TestPaymentWebhookInboxOperationalInspectionPostgreSQL(t *testing.T) {
	if strings.TrimSpace(os.Getenv(testsupport.EnvDatabaseURL)) == "" {
		t.Skip("TEST_DATABASE_URL is not configured for the dedicated integration database")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	schema, err := testsupport.CreateSchema(ctx, t, "webhook_inspection")
	if err != nil {
		t.Fatalf("create isolated inspection schema: %v", err)
	}
	if err = schema.ApplyOfficialMigrations(ctx); err != nil {
		t.Fatalf("apply official migrations to isolated inspection schema: %v", err)
	}
	pool, err := schema.OpenPool(ctx)
	if err != nil {
		t.Fatal("open schema-scoped inspection pool")
	}
	defer pool.Close()

	empty := readInboxInspection(t, ctx, pool)
	if empty.received != 0 || empty.retryable != 0 || empty.processing != 0 || empty.processed != 0 || empty.ignored != 0 || empty.deadLetter != 0 || empty.expiredLeases != 0 || empty.eligible != 0 || empty.attemptLimitDue != 0 || empty.unexpected != 0 || empty.oldestAgeSeconds.Valid {
		t.Fatalf("empty Inbox summary mismatch: %+v", empty)
	}

	insert := func(status, provider, resource string, attempts int, availableOffset, leaseOffset, receivedOffset time.Duration) error {
		_, insertErr := pool.Exec(ctx, `
			INSERT INTO payment_webhook_inbox (
				provider, external_resource_id, payload, payload_sha256, status, attempts,
				available_at, lease_token, lease_expires_at, received_at, completed_at
			) VALUES (
				$1, $2, '{}'::jsonb, repeat('a', 64), $3, $4,
				clock_timestamp() + ($5 * interval '1 second'),
				CASE WHEN $3 = 'processing' THEN gen_random_uuid() END,
				CASE WHEN $3 = 'processing' THEN clock_timestamp() + ($6 * interval '1 second') END,
				clock_timestamp() + ($7 * interval '1 second'),
				CASE WHEN $3 IN ('processed', 'ignored', 'dead_letter') THEN clock_timestamp() END
			)`, provider, resource, status, attempts,
			availableOffset.Seconds(), leaseOffset.Seconds(), receivedOffset.Seconds())
		return insertErr
	}

	fixtures := []struct {
		name string
		args []any
	}{
		{"received_due", []any{"received", "mercado_pago", "inspection-received-due", 0, -60 * time.Second, 0 * time.Second, -20 * time.Minute}},
		{"received_future", []any{"received", "mercado_pago", "inspection-received-future", 0, time.Hour, 0 * time.Second, -24 * time.Hour}},
		{"retryable_due", []any{"retryable", "mercado_pago", "inspection-retry-due", 1, -60 * time.Second, 0 * time.Second, -10 * time.Minute}},
		{"retryable_future", []any{"retryable", "mercado_pago", "inspection-retry-future", 1, time.Hour, 0 * time.Second, -48 * time.Hour}},
		{"processing_lease_live", []any{"processing", "mercado_pago", "inspection-live-lease", 2, 0 * time.Second, time.Minute, -72 * time.Hour}},
		{"processing_lease_expired", []any{"processing", "mercado_pago", "inspection-expired-lease", 2, 0 * time.Second, -time.Minute, -5 * time.Minute}},
		{"processed", []any{"processed", "mercado_pago", "inspection-processed", 1, 0 * time.Second, 0 * time.Second, -90 * 24 * time.Hour}},
		{"ignored", []any{"ignored", "mercado_pago", "inspection-ignored", 1, 0 * time.Second, 0 * time.Second, -90 * 24 * time.Hour}},
		{"dead_letter", []any{"dead_letter", "mercado_pago", "inspection-dead-letter", inspectionMaxAttempts, 0 * time.Second, 0 * time.Second, -90 * 24 * time.Hour}},
		{"received_at_attempt_limit", []any{"received", "mercado_pago", "inspection-received-limit", inspectionMaxAttempts, -time.Minute, 0 * time.Second, -30 * 24 * time.Hour}},
		{"processing_expired_at_attempt_limit", []any{"processing", "mercado_pago", "inspection-processing-limit", inspectionMaxAttempts, 0 * time.Second, -time.Minute, -31 * 24 * time.Hour}},
		{"unexpected_provider", []any{"received", "unexpected_provider", "inspection-unexpected-provider", 0, -time.Minute, 0 * time.Second, -time.Minute}},
	}
	for _, fixture := range fixtures {
		t.Run(fixture.name, func(t *testing.T) {
			if err := insert(fixture.args[0].(string), fixture.args[1].(string), fixture.args[2].(string), fixture.args[3].(int), fixture.args[4].(time.Duration), fixture.args[5].(time.Duration), fixture.args[6].(time.Duration)); err != nil {
				t.Fatalf("insert isolated %s fixture: %v", fixture.name, err)
			}
		})
	}

	missingResourceErr := insert("received", "mercado_pago", "", 0, -time.Second, 0, 0)
	var pgErr *pgconn.PgError
	if !errors.As(missingResourceErr, &pgErr) || pgErr.Code != "23514" {
		t.Fatalf("schema should reject an empty resource ID by constraint; error=%v", missingResourceErr)
	}

	got := readInboxInspection(t, ctx, pool)
	if got.received != 4 || got.retryable != 2 || got.processing != 3 || got.processed != 1 || got.ignored != 1 || got.deadLetter != 1 {
		t.Fatalf("state counts mismatch: %+v", got)
	}
	if got.expiredLeases != 2 || got.eligible != 4 || got.attemptLimitDue != 2 || got.unexpected != 1 {
		t.Fatalf("eligibility/attempt/provider counts mismatch: %+v", got)
	}
	if !got.oldestAgeSeconds.Valid || got.oldestAgeSeconds.Float64 < 1200 || got.oldestAgeSeconds.Float64 >= 1260 {
		t.Fatalf("oldest eligible age should derive from the eligible 20-minute fixture only; got=%+v", got.oldestAgeSeconds)
	}
}
