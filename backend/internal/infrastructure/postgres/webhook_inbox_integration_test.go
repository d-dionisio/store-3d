package postgres

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	paymentapp "example.com/loja-3d/backend/internal/application/payment"
	domain "example.com/loja-3d/backend/internal/domain/payment"
	"example.com/loja-3d/backend/internal/infrastructure/payment/mercadopago"
	testpostgres "example.com/loja-3d/backend/internal/testsupport/postgres"
)

func TestPaymentWebhookInboxReceivePostgreSQL(t *testing.T) {
	if _, ok := os.LookupEnv(testpostgres.EnvDatabaseURL); !ok {
		t.Skip("TEST_DATABASE_URL is not configured for the dedicated integration database")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	t.Cleanup(cancel)
	schema, err := testpostgres.CreateSchema(ctx, t, "webhook_receive")
	if err != nil {
		t.Fatalf("create isolated webhook receive schema: %v", err)
	}
	if err = schema.ApplyOfficialMigrations(ctx); err != nil {
		t.Fatalf("apply official migrations to webhook receive schema: %v", err)
	}
	poolA, err := schema.OpenPool(ctx)
	if err != nil {
		t.Fatal("open first isolated webhook pool")
	}
	defer poolA.Close()
	poolB, err := schema.OpenPool(ctx)
	if err != nil {
		t.Fatal("open independent isolated webhook pool")
	}
	defer poolB.Close()
	var backendA, backendB int
	if err = poolA.QueryRow(ctx, `SELECT pg_backend_pid()`).Scan(&backendA); err != nil {
		t.Fatal("identify first isolated PostgreSQL backend")
	}
	if err = poolB.QueryRow(ctx, `SELECT pg_backend_pid()`).Scan(&backendB); err != nil {
		t.Fatal("identify independent isolated PostgreSQL backend")
	}
	if backendA == backendB {
		t.Fatal("webhook concurrency test did not obtain independent PostgreSQL backends")
	}

	provider, err := mercadopago.New("https://api.example.test", "unused-test-token", "test-webhook-secret", http.DefaultClient, 5*time.Minute)
	if err != nil {
		t.Fatal("configure local webhook signature verifier")
	}
	repoA, repoB := NewPaymentRepository(poolA), NewPaymentRepository(poolB)
	receiverA := paymentapp.NewWebhookInboxService(provider, repoA)
	receiverB := paymentapp.NewWebhookInboxService(provider, repoB)
	makeWebhook := func(resourceID, requestID, payload string) domain.Webhook {
		t.Helper()
		timestamp := fmt.Sprint(time.Now().UnixMilli())
		manifest := "id:" + strings.ToLower(resourceID) + ";request-id:" + requestID + ";ts:" + timestamp + ";"
		mac := hmac.New(sha256.New, []byte("test-webhook-secret"))
		_, _ = mac.Write([]byte(manifest))
		return domain.Webhook{
			EventID: "untrusted-event", EventType: "untrusted-type", ExternalPaymentID: resourceID,
			RequestID: requestID, Signature: "ts=" + timestamp + ",v1=" + hex.EncodeToString(mac.Sum(nil)),
			Payload: []byte(payload),
		}
	}

	valid := makeWebhook("ORDER-1", "request-valid", `{"type":"order","data":{"id":"ORDER-1"}}`)
	created, err := receiverA.Receive(ctx, valid)
	if err != nil || !created {
		t.Fatalf("valid delivery created=%t err=%v", created, err)
	}
	var inboxCount, replayCount int
	if err = poolA.QueryRow(ctx, `SELECT count(*) FROM payment_webhook_inbox WHERE external_resource_id='ORDER-1'`).Scan(&inboxCount); err != nil {
		t.Fatal("verify committed inbox receipt")
	}
	if err = poolA.QueryRow(ctx, `SELECT count(*) FROM payment_webhook_replay_keys`).Scan(&replayCount); err != nil {
		t.Fatal("verify committed replay identity")
	}
	if inboxCount != 1 || replayCount != 1 {
		t.Fatalf("committed rows inbox=%d replay=%d want 1 each", inboxCount, replayCount)
	}
	if duplicate, duplicateErr := receiverA.Receive(ctx, valid); duplicateErr != nil || duplicate {
		t.Fatalf("exact duplicate created=%t err=%v", duplicate, duplicateErr)
	}
	conflictingPayload := valid
	conflictingPayload.Payload = []byte(`{"type":"payment","data":{"id":"ORDER-1"}}`)
	if _, conflictErr := receiverA.Receive(ctx, conflictingPayload); conflictErr != paymentapp.ErrWebhookIdentityConflict {
		t.Fatalf("same authenticated key with different payload error=%v", conflictErr)
	}
	if err = poolA.QueryRow(ctx, `SELECT count(*) FROM payment_webhook_inbox`).Scan(&inboxCount); err != nil || inboxCount != 1 {
		t.Fatalf("identity conflict left extra inbox row count=%d err=%v", inboxCount, err)
	}
	if err = poolA.QueryRow(ctx, `SELECT count(*) FROM payment_webhook_events`).Scan(&inboxCount); err != nil || inboxCount != 0 {
		t.Fatalf("receipt unexpectedly invoked legacy financial webhook processing count=%d err=%v", inboxCount, err)
	}

	concurrent := makeWebhook("ORDER-2", "request-concurrent", `{"data":{"id":"ORDER-2"}}`)
	start := make(chan struct{})
	type result struct {
		created bool
		err     error
	}
	results := make(chan result, 2)
	var ready sync.WaitGroup
	ready.Add(2)
	for _, receiver := range []*paymentapp.WebhookInboxService{receiverA, receiverB} {
		receiver := receiver
		go func() {
			ready.Done()
			<-start
			created, receiveErr := receiver.Receive(ctx, concurrent)
			results <- result{created: created, err: receiveErr}
		}()
	}
	ready.Wait()
	close(start)
	createdCount, duplicateCount := 0, 0
	for i := 0; i < 2; i++ {
		result := <-results
		if result.err != nil {
			t.Fatalf("concurrent receipt failed: %v", result.err)
		}
		if result.created {
			createdCount++
		} else {
			duplicateCount++
		}
	}
	if createdCount != 1 || duplicateCount != 1 {
		t.Fatalf("concurrent deliveries created=%d duplicates=%d", createdCount, duplicateCount)
	}
	if err = poolA.QueryRow(ctx, `SELECT count(*) FROM payment_webhook_inbox WHERE external_resource_id='ORDER-2'`).Scan(&inboxCount); err != nil || inboxCount != 1 {
		t.Fatalf("concurrent receipt persisted %d inbox rows err=%v", inboxCount, err)
	}

	if _, err = poolA.Exec(ctx, `
		CREATE FUNCTION reject_test_replay_insert() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN RAISE EXCEPTION 'induced replay-key persistence failure' USING ERRCODE='P0001'; END;
		$$`); err != nil {
		t.Fatal("install isolated failure trigger")
	}
	if _, err = poolA.Exec(ctx, `CREATE TRIGGER reject_test_replay_insert BEFORE INSERT ON payment_webhook_replay_keys FOR EACH ROW EXECUTE FUNCTION reject_test_replay_insert()`); err != nil {
		t.Fatal("attach isolated failure trigger")
	}
	failing := makeWebhook("ORDER-RECOVERY", "request-recovery", `{"data":{"id":"ORDER-RECOVERY"}}`)
	if _, err = receiverA.Receive(ctx, failing); err == nil {
		t.Fatal("induced replay persistence failure was not propagated")
	}
	if err = poolA.QueryRow(ctx, `SELECT count(*) FROM payment_webhook_inbox WHERE external_resource_id='ORDER-RECOVERY'`).Scan(&inboxCount); err != nil || inboxCount != 0 {
		t.Fatalf("failed transaction left partial inbox rows=%d err=%v", inboxCount, err)
	}
	if _, err = poolA.Exec(ctx, `DROP TRIGGER reject_test_replay_insert ON payment_webhook_replay_keys`); err != nil {
		t.Fatal("remove isolated failure trigger")
	}
	if _, err = poolA.Exec(ctx, `DROP FUNCTION reject_test_replay_insert()`); err != nil {
		t.Fatal("remove isolated failure trigger")
	}
	if recovered, recoveryErr := receiverA.Receive(ctx, failing); recoveryErr != nil || !recovered {
		t.Fatalf("retry after rollback created=%t err=%v", recovered, recoveryErr)
	}
	if err = poolA.QueryRow(ctx, `
		SELECT (SELECT count(*) FROM payment_webhook_inbox WHERE external_resource_id='ORDER-RECOVERY'),
		       (SELECT count(*) FROM payment_webhook_replay_keys k JOIN payment_webhook_inbox i ON i.id=k.inbox_id WHERE i.external_resource_id='ORDER-RECOVERY')`).Scan(&inboxCount, &replayCount); err != nil || inboxCount != 1 || replayCount != 1 {
		t.Fatalf("recovery rows inbox=%d replay=%d err=%v", inboxCount, replayCount, err)
	}
}
