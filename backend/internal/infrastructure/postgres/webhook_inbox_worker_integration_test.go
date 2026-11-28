package postgres

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	app "example.com/loja-3d/backend/internal/application/payment"
	testpostgres "example.com/loja-3d/backend/internal/testsupport/postgres"
)

func TestPaymentWebhookInboxWorkerPostgreSQL(t *testing.T) {
	if _, ok := os.LookupEnv(testpostgres.EnvDatabaseURL); !ok {
		t.Skip("TEST_DATABASE_URL is not configured for the dedicated integration database")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	t.Cleanup(cancel)
	schema, err := testpostgres.CreateSchema(ctx, t, "webhook_worker")
	if err != nil {
		t.Fatalf("create isolated worker schema: %v", err)
	}
	if err = schema.ApplyOfficialMigrations(ctx); err != nil {
		t.Fatalf("apply official migrations: %v", err)
	}
	poolA, err := schema.OpenPool(ctx)
	if err != nil {
		t.Fatal("open worker pool A")
	}
	defer poolA.Close()
	poolB, err := schema.OpenPool(ctx)
	if err != nil {
		t.Fatal("open independent worker pool B")
	}
	defer poolB.Close()
	repoA, repoB := NewPaymentRepository(poolA), NewPaymentRepository(poolB)

	insert := func(resource string) string {
		t.Helper()
		var id string
		err := poolA.QueryRow(ctx, `INSERT INTO payment_webhook_inbox(provider,external_resource_id,payload,payload_sha256) VALUES('mercado_pago',$1,'{"data":{"id":"fixture"}}','aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa') RETURNING id::text`, resource).Scan(&id)
		if err != nil {
			t.Fatalf("insert isolated inbox fixture: %v", err)
		}
		return id
	}
	primaryID := insert("worker-race")
	if err = repoA.CompleteWebhookInbox(ctx, primaryID, "00000000-0000-0000-0000-000000000001", "processing"); !errors.Is(err, app.ErrWebhookInboxInvalidTransition) {
		t.Fatalf("invalid completion transition error=%v", err)
	}

	// Hold the candidate row on one independent connection. The other pool must
	// skip it immediately instead of waiting on the row lock.
	lockTx, err := poolA.Begin(ctx)
	if err != nil {
		t.Fatal("begin explicit row-lock fixture")
	}
	defer lockTx.Rollback(ctx)
	var lockedID string
	if err = lockTx.QueryRow(ctx, `SELECT id::text FROM payment_webhook_inbox WHERE id=$1 FOR UPDATE`, primaryID).Scan(&lockedID); err != nil {
		t.Fatal("lock eligible inbox row")
	}
	skipped, err := repoB.ClaimWebhookInbox(ctx, 1, time.Minute, 3)
	if err != nil || len(skipped) != 0 {
		t.Fatalf("SKIP LOCKED returned count=%d err=%v", len(skipped), err)
	}
	if err = lockTx.Rollback(ctx); err != nil {
		t.Fatal("release explicit row lock")
	}

	// Two independent pools start together against one eligible row. SKIP LOCKED
	// and the claim transaction permit exactly one result.
	start := make(chan struct{})
	results := make(chan struct {
		items int
		err   error
	}, 2)
	for _, repo := range []*PaymentRepository{repoA, repoB} {
		go func(repo *PaymentRepository) {
			<-start
			items, claimErr := repo.ClaimWebhookInbox(ctx, 1, time.Minute, 3)
			if claimErr == nil {
				results <- struct {
					items int
					err   error
				}{len(items), nil}
			} else {
				results <- struct {
					items int
					err   error
				}{0, claimErr}
			}
		}(repo)
	}
	close(start)
	twins := 0
	for range 2 {
		result := <-results
		if result.err != nil {
			t.Fatalf("concurrent claim failed: %v", result.err)
		}
		twins += result.items
	}
	if twins != 1 {
		t.Fatalf("concurrent independent workers claimed %d rows, want exactly one", twins)
	}

	claimed, err := repoA.ClaimWebhookInbox(ctx, 1, time.Minute, 3)
	if err != nil || len(claimed) != 0 {
		t.Fatalf("unexpired lease was reclaimed: count=%d err=%v", len(claimed), err)
	}
	var first appClaim
	if err = poolA.QueryRow(ctx, `SELECT id::text,lease_token::text,attempts FROM payment_webhook_inbox WHERE id=$1`, primaryID).Scan(&first.id, &first.token, &first.attempts); err != nil {
		t.Fatal("read first lease")
	}
	if first.attempts != 1 || first.token == "" {
		t.Fatalf("first claim attempts=%d token-present=%t", first.attempts, first.token != "")
	}
	if _, err = poolA.Exec(ctx, `UPDATE payment_webhook_inbox SET lease_expires_at=clock_timestamp()-interval '1 second' WHERE id=$1`, primaryID); err != nil {
		t.Fatal("expire isolated lease fixture")
	}
	recovered, err := repoB.ClaimWebhookInbox(ctx, 1, time.Minute, 3)
	if err != nil || len(recovered) != 1 {
		t.Fatalf("expired lease recovery count=%d err=%v", len(recovered), err)
	}
	if recovered[0].Attempts != 2 || recovered[0].LeaseToken == first.token {
		t.Fatal("recovery did not increment attempt and replace fencing token")
	}
	if err = repoA.CompleteWebhookInbox(ctx, primaryID, first.token, "ignored"); !errors.Is(err, app.ErrWebhookInboxLeaseLost) {
		t.Fatalf("stale worker completion error=%v", err)
	}
	if err = repoB.RetryWebhookInbox(ctx, primaryID, recovered[0].LeaseToken, time.Now().Add(time.Hour), "temporary_failure", 3); err != nil {
		t.Fatalf("schedule retry: %v", err)
	}
	if due, claimErr := repoA.ClaimWebhookInbox(ctx, 1, time.Minute, 3); claimErr != nil || len(due) != 0 {
		t.Fatalf("future retry claimed early count=%d err=%v", len(due), claimErr)
	}
	if _, err = poolA.Exec(ctx, `UPDATE payment_webhook_inbox SET available_at=clock_timestamp()-interval '1 second' WHERE id=$1`, primaryID); err != nil {
		t.Fatal("make isolated retry due")
	}
	third, err := repoA.ClaimWebhookInbox(ctx, 1, time.Minute, 3)
	if err != nil || len(third) != 1 || third[0].Attempts != 3 {
		t.Fatalf("third attempt claim=%d err=%v", len(third), err)
	}
	if err = repoA.RetryWebhookInbox(ctx, primaryID, third[0].LeaseToken, time.Now().Add(time.Minute), "temporary_failure", 3); err != nil {
		t.Fatalf("dead-letter at retry ceiling: %v", err)
	}
	var status, errorCode string
	if err = poolB.QueryRow(ctx, `SELECT status,last_error_code FROM payment_webhook_inbox WHERE id=$1`, primaryID).Scan(&status, &errorCode); err != nil || status != "dead_letter" || errorCode != "temporary_failure" {
		t.Fatalf("dead-letter status=%q code=%q err=%v", status, errorCode, err)
	}

	rollbackID := insert("worker-rollback")
	if _, err = poolA.Exec(ctx, `CREATE FUNCTION fail_worker_claim() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN IF NEW.status='processing' THEN RAISE EXCEPTION 'induced claim failure' USING ERRCODE='P0001'; END IF; RETURN NEW; END $$`); err != nil {
		t.Fatal("create isolated claim failure trigger")
	}
	if _, err = poolA.Exec(ctx, `CREATE TRIGGER fail_worker_claim BEFORE UPDATE ON payment_webhook_inbox FOR EACH ROW EXECUTE FUNCTION fail_worker_claim()`); err != nil {
		t.Fatal("attach isolated claim failure trigger")
	}
	if _, err = repoB.ClaimWebhookInbox(ctx, 1, time.Minute, 3); err == nil {
		t.Fatal("induced claim transaction failure was not propagated")
	}
	var rollbackStatus string
	var rollbackAttempts int
	if err = poolA.QueryRow(ctx, `SELECT status,attempts FROM payment_webhook_inbox WHERE id=$1`, rollbackID).Scan(&rollbackStatus, &rollbackAttempts); err != nil || rollbackStatus != "received" || rollbackAttempts != 0 {
		t.Fatalf("failed claim left partial state status=%q attempts=%d err=%v", rollbackStatus, rollbackAttempts, err)
	}
	if _, err = poolA.Exec(ctx, `DROP TRIGGER fail_worker_claim ON payment_webhook_inbox`); err != nil {
		t.Fatal("remove isolated failure trigger")
	}
	if _, err = poolA.Exec(ctx, `DROP FUNCTION fail_worker_claim()`); err != nil {
		t.Fatal("remove isolated failure function")
	}
	// A new repository/pool simulates process restart; the durable received row
	// remains claimable and can be completed with a current lease.
	poolC, err := schema.OpenPool(ctx)
	if err != nil {
		t.Fatal("open independent pool simulating restarted worker")
	}
	defer poolC.Close()
	restartedRepo := NewPaymentRepository(poolC)
	restarted, err := restartedRepo.ClaimWebhookInbox(ctx, 1, time.Minute, 3)
	if err != nil || len(restarted) != 1 || restarted[0].ID != rollbackID {
		t.Fatalf("restart recovery count=%d err=%v", len(restarted), err)
	}
	if err = restartedRepo.CompleteWebhookInbox(ctx, rollbackID, restarted[0].LeaseToken, "ignored"); err != nil {
		t.Fatalf("complete current lease: %v", err)
	}
	var total int
	if err = poolA.QueryRow(ctx, `SELECT count(*) FROM payment_webhook_inbox`).Scan(&total); err != nil || total != 2 {
		t.Fatalf("isolated events lost or duplicated total=%d err=%v", total, err)
	}
}

type appClaim struct {
	id, token string
	attempts  int
}
