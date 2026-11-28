package postgres

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	paymentapp "example.com/loja-3d/backend/internal/application/payment"
	domain "example.com/loja-3d/backend/internal/domain/payment"
	"github.com/jackc/pgx/v5/pgxpool"
)

func inboxClaimFixture(t *testing.T, ctx context.Context, pool *pgxpool.Pool, repo *PaymentRepository, resource string) domain.ClaimedWebhook {
	t.Helper()
	if _, err := pool.Exec(ctx, `INSERT INTO payment_webhook_inbox(provider,external_resource_id,payload,payload_sha256) VALUES('mercado_pago',$1,'{"data":{"id":"untrusted-body-state"}}','aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa')`, resource); err != nil {
		t.Fatalf("insert isolated Inbox fixture: %v", err)
	}
	items, err := repo.ClaimWebhookInbox(ctx, 1, time.Minute, 8)
	if err != nil || len(items) != 1 || items[0].ExternalResourceID != resource {
		t.Fatalf("claim isolated Inbox fixture count=%d err=%v", len(items), err)
	}
	return items[0]
}

func createPendingPIXFixture(t *testing.T) (conversionFixture, string, *PaymentRepository, domain.CreateRequest, string, time.Time) {
	t.Helper()
	ctx := context.Background()
	f, reference, repo := paymentFixture(t)
	readyPaymentOrder(t, f, reference)
	req, _, err := repo.ReservePIX(ctx, f.userID, reference, time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal("reserve isolated PIX fixture")
	}
	base := time.Now().UTC().Truncate(time.Microsecond)
	resource := "test-inbox-pix-" + reference
	if _, err = repo.CompletePIX(ctx, req, domain.ProviderPayment{ID: resource, Status: "pending", StatusDetail: "pending_waiting_transfer", Currency: "BRL", ExternalReference: reference, AmountCents: req.AmountCents, UpdatedAt: &base}); err != nil {
		t.Fatal("complete isolated PIX fixture")
	}
	return f, reference, repo, req, resource, base
}

func TestPaymentWebhookInboxReconciliationOrderingAndStatusesPostgreSQL(t *testing.T) {
	ctx := context.Background()
	f, reference, repo, req, resource, base := createPendingPIXFixture(t)
	approvedAt := base.Add(time.Minute)
	approved := domain.ProviderPayment{ID: resource, Status: "approved", StatusDetail: "accredited", Currency: "BRL", ExternalReference: reference, AmountCents: req.AmountCents, ApprovedAt: &approvedAt, UpdatedAt: &approvedAt}
	first := inboxClaimFixture(t, ctx, f.pool, repo, resource)
	if disposition, err := repo.ReconcileWebhookInbox(ctx, first, approved); err != nil || disposition != paymentapp.WebhookInboxProcessed {
		t.Fatalf("approval disposition=%q err=%v", disposition, err)
	}

	// Identical timestamp+snapshot is idempotent and completes the second event
	// without repeating order confirmation or production effects.
	identical := inboxClaimFixture(t, ctx, f.pool, repo, resource)
	if disposition, err := repo.ReconcileWebhookInbox(ctx, identical, approved); err != nil || disposition != paymentapp.WebhookInboxProcessed {
		t.Fatalf("identical snapshot disposition=%q err=%v", disposition, err)
	}

	olderSnapshot := domain.ProviderPayment{ID: resource, Status: "pending", StatusDetail: "pending_waiting_transfer", Currency: "BRL", ExternalReference: reference, AmountCents: req.AmountCents, UpdatedAt: &base}
	older := inboxClaimFixture(t, ctx, f.pool, repo, resource)
	if disposition, err := repo.ReconcileWebhookInbox(ctx, older, olderSnapshot); err != nil || disposition != paymentapp.WebhookInboxIgnored {
		t.Fatalf("older snapshot disposition=%q err=%v", disposition, err)
	}

	divergentSnapshot := olderSnapshot
	divergentSnapshot.UpdatedAt = &approvedAt
	divergent := inboxClaimFixture(t, ctx, f.pool, repo, resource)
	if _, err := repo.ReconcileWebhookInbox(ctx, divergent, divergentSnapshot); !errors.Is(err, paymentapp.ErrProviderSnapshotConflict) {
		t.Fatalf("same-time divergence error=%v", err)
	}
	if err := repo.DeadLetterWebhookInbox(ctx, divergent.ID, divergent.LeaseToken, "provider_snapshot_conflict"); err != nil {
		t.Fatal("dead-letter same-time divergence")
	}

	missingTime := divergentSnapshot
	missingTime.UpdatedAt = nil
	unordered := inboxClaimFixture(t, ctx, f.pool, repo, resource)
	if _, err := repo.ReconcileWebhookInbox(ctx, unordered, missingTime); !errors.Is(err, paymentapp.ErrProviderSnapshotUnordered) {
		t.Fatalf("missing timestamp with divergent snapshot error=%v", err)
	}
	if err := repo.DeadLetterWebhookInbox(ctx, unordered.ID, unordered.LeaseToken, "provider_timestamp_missing"); err != nil {
		t.Fatal("dead-letter unordered snapshot")
	}

	// A byte-for-byte financial snapshot without a timestamp is safe as a no-op;
	// a different one is rejected above rather than assigned local time.
	missingIdentical := approved
	missingIdentical.UpdatedAt = nil
	identicalWithoutTime := inboxClaimFixture(t, ctx, f.pool, repo, resource)
	if disposition, err := repo.ReconcileWebhookInbox(ctx, identicalWithoutTime, missingIdentical); err != nil || disposition != paymentapp.WebhookInboxProcessed {
		t.Fatalf("timestamp-free identical snapshot disposition=%q err=%v", disposition, err)
	}

	refundAt := approvedAt.Add(time.Minute)
	refund := domain.ProviderPayment{ID: resource, Status: "refunded", StatusDetail: "refunded", Currency: "BRL", ExternalReference: reference, AmountCents: req.AmountCents, RefundedCents: req.AmountCents, ApprovedAt: &approvedAt, UpdatedAt: &refundAt}
	refundClaim := inboxClaimFixture(t, ctx, f.pool, repo, resource)
	if disposition, err := repo.ReconcileWebhookInbox(ctx, refundClaim, refund); err != nil || disposition != paymentapp.WebhookInboxProcessed {
		t.Fatalf("refund disposition=%q err=%v", disposition, err)
	}
	var paymentStatus string
	var orderEvents, jobs, refunds int
	if err := f.pool.QueryRow(ctx, `SELECT p.status FROM payments p JOIN orders o ON o.id=p.order_id WHERE o.order_number=$1`, reference).Scan(&paymentStatus); err != nil || paymentStatus != "refunded" {
		t.Fatalf("payment status=%q err=%v", paymentStatus, err)
	}
	if err := f.pool.QueryRow(ctx, `SELECT count(*) FROM order_status_events e JOIN orders o ON o.id=e.order_id WHERE o.order_number=$1 AND e.status='confirmed'`, reference).Scan(&orderEvents); err != nil {
		t.Fatal("count order events")
	}
	if err := f.pool.QueryRow(ctx, `SELECT count(*) FROM production_jobs j JOIN order_items oi ON oi.id=j.order_item_id JOIN orders o ON o.id=oi.order_id WHERE o.order_number=$1 AND j.parent_job_id IS NULL`, reference).Scan(&jobs); err != nil {
		t.Fatal("count production jobs")
	}
	if err := f.pool.QueryRow(ctx, `SELECT count(*) FROM payment_refunds pr JOIN payments p ON p.id=pr.payment_id JOIN orders o ON o.id=p.order_id WHERE o.order_number=$1`, reference).Scan(&refunds); err != nil {
		t.Fatal("count refunds")
	}
	if orderEvents != 1 || jobs != 1 || refunds != 1 {
		t.Fatalf("duplicate effects orderEvents=%d jobs=%d refunds=%d", orderEvents, jobs, refunds)
	}

	for _, tc := range []struct{ providerStatus, detail, want string }{{"rejected", "cc_rejected", "failed"}, {"cancelled", "cancelled", "cancelled"}} {
		t.Run(tc.providerStatus, func(t *testing.T) {
			f2, ref2, repo2, req2, resource2, base2 := createPendingPIXFixture(t)
			at := base2.Add(time.Minute)
			claim := inboxClaimFixture(t, ctx, f2.pool, repo2, resource2)
			snapshot := domain.ProviderPayment{ID: resource2, Status: tc.providerStatus, StatusDetail: tc.detail, Currency: "BRL", ExternalReference: ref2, AmountCents: req2.AmountCents, UpdatedAt: &at}
			if disposition, err := repo2.ReconcileWebhookInbox(ctx, claim, snapshot); err != nil || disposition != paymentapp.WebhookInboxProcessed {
				t.Fatalf("disposition=%q err=%v", disposition, err)
			}
			var actual string
			if err := f2.pool.QueryRow(ctx, `SELECT p.status FROM payments p JOIN orders o ON o.id=p.order_id WHERE o.order_number=$1`, ref2).Scan(&actual); err != nil || actual != tc.want {
				t.Fatalf("payment status=%q want=%q err=%v", actual, tc.want, err)
			}
		})
	}
}

func TestPaymentWebhookInboxAtomicCompletionAndConcurrentWorkersPostgreSQL(t *testing.T) {
	ctx := context.Background()
	f, reference, repo, req, resource, base := createPendingPIXFixture(t)
	approvedAt := base.Add(time.Minute)
	snapshot := domain.ProviderPayment{ID: resource, Status: "approved", StatusDetail: "accredited", Currency: "BRL", ExternalReference: reference, AmountCents: req.AmountCents, ApprovedAt: &approvedAt, UpdatedAt: &approvedAt}

	// A failure at the Inbox terminal update occurs after the financial writes
	// in the same tx; it must roll all those writes back.
	claim := inboxClaimFixture(t, ctx, f.pool, repo, resource)
	if _, err := f.pool.Exec(ctx, `CREATE FUNCTION reject_inbox_finalize() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN IF NEW.status IN ('processed','ignored') THEN RAISE EXCEPTION 'induced finalization failure' USING ERRCODE='P0001'; END IF; RETURN NEW; END $$`); err != nil {
		t.Fatal("create isolated finalization failure trigger")
	}
	if _, err := f.pool.Exec(ctx, `CREATE TRIGGER reject_inbox_finalize BEFORE UPDATE ON payment_webhook_inbox FOR EACH ROW EXECUTE FUNCTION reject_inbox_finalize()`); err != nil {
		t.Fatal("attach isolated finalization failure trigger")
	}
	if _, err := repo.ReconcileWebhookInbox(ctx, claim, snapshot); err == nil {
		t.Fatal("inbox finalization failure was not propagated")
	}
	var paymentStatus, orderStatus, inboxStatus string
	var jobs int
	if err := f.pool.QueryRow(ctx, `SELECT p.status,o.status FROM payments p JOIN orders o ON o.id=p.order_id WHERE o.order_number=$1`, reference).Scan(&paymentStatus, &orderStatus); err != nil {
		t.Fatal("read rollback state")
	}
	if err := f.pool.QueryRow(ctx, `SELECT status FROM payment_webhook_inbox WHERE id=$1`, claim.ID).Scan(&inboxStatus); err != nil {
		t.Fatal("read inbox rollback state")
	}
	if err := f.pool.QueryRow(ctx, `SELECT count(*) FROM production_jobs j JOIN order_items oi ON oi.id=j.order_item_id JOIN orders o ON o.id=oi.order_id WHERE o.order_number=$1`, reference).Scan(&jobs); err != nil {
		t.Fatal("read jobs rollback state")
	}
	if paymentStatus != "pending" || orderStatus != "pending_payment" || inboxStatus != "processing" || jobs != 0 {
		t.Fatalf("partial commit payment=%q order=%q inbox=%q jobs=%d", paymentStatus, orderStatus, inboxStatus, jobs)
	}
	if _, err := f.pool.Exec(ctx, `DROP TRIGGER reject_inbox_finalize ON payment_webhook_inbox`); err != nil {
		t.Fatal("remove isolated finalization trigger")
	}
	if _, err := f.pool.Exec(ctx, `DROP FUNCTION reject_inbox_finalize()`); err != nil {
		t.Fatal("remove isolated finalization function")
	}
	if disposition, err := repo.ReconcileWebhookInbox(ctx, claim, snapshot); err != nil || disposition != paymentapp.WebhookInboxProcessed {
		t.Fatalf("reprocess after rollback disposition=%q err=%v", disposition, err)
	}

	poolA, err := f.schema.OpenPool(ctx)
	if err != nil {
		t.Fatal("open concurrent worker A pool")
	}
	defer poolA.Close()
	poolB, err := f.schema.OpenPool(ctx)
	if err != nil {
		t.Fatal("open concurrent worker B pool")
	}
	defer poolB.Close()
	repoA, repoB := NewPaymentRepository(poolA), NewPaymentRepository(poolB)
	claimA := inboxClaimFixture(t, ctx, poolA, repoA, resource)
	claimB := inboxClaimFixture(t, ctx, poolB, repoB, resource)
	var pidA, pidB int
	if err = poolA.QueryRow(ctx, `SELECT pg_backend_pid()`).Scan(&pidA); err != nil {
		t.Fatal("identify worker A backend")
	}
	if err = poolB.QueryRow(ctx, `SELECT pg_backend_pid()`).Scan(&pidB); err != nil {
		t.Fatal("identify worker B backend")
	}
	if pidA == pidB {
		t.Fatal("concurrent financial workers did not use independent PostgreSQL backends")
	}
	start := make(chan struct{})
	results := make(chan error, 2)
	var wg sync.WaitGroup
	for _, pair := range []struct {
		repo  *PaymentRepository
		claim domain.ClaimedWebhook
	}{{repoA, claimA}, {repoB, claimB}} {
		wg.Add(1)
		go func(repo *PaymentRepository, item domain.ClaimedWebhook) {
			defer wg.Done()
			<-start
			_, reconcileErr := repo.ReconcileWebhookInbox(ctx, item, snapshot)
			results <- reconcileErr
		}(pair.repo, pair.claim)
	}
	close(start)
	wg.Wait()
	close(results)
	for err := range results {
		if err != nil {
			t.Fatalf("concurrent financial reconciliation: %v", err)
		}
	}
	var confirmedEvents, productionJobs int
	if err = f.pool.QueryRow(ctx, `SELECT count(*) FROM order_status_events e JOIN orders o ON o.id=e.order_id WHERE o.order_number=$1 AND e.status='confirmed'`, reference).Scan(&confirmedEvents); err != nil {
		t.Fatal(err)
	}
	if err = f.pool.QueryRow(ctx, `SELECT count(*) FROM production_jobs j JOIN order_items oi ON oi.id=j.order_item_id JOIN orders o ON o.id=oi.order_id WHERE o.order_number=$1 AND j.parent_job_id IS NULL`, reference).Scan(&productionJobs); err != nil {
		t.Fatal(err)
	}
	if confirmedEvents != 1 || productionJobs != 1 {
		t.Fatalf("concurrent duplicate effects confirmed=%d jobs=%d", confirmedEvents, productionJobs)
	}
}

func TestPaymentWebhookInboxCardApprovalPostgreSQL(t *testing.T) {
	ctx := context.Background()
	f, reference, repo := paymentFixture(t)
	readyPaymentOrder(t, f, reference)
	input := domain.CardInput{Token: "isolated-transient-card-token", PaymentMethodID: "master", Installments: 1, IdempotencyKey: "inbox-card-" + reference}
	req, _, err := repo.ReserveCard(ctx, f.userID, reference, input)
	if err != nil {
		t.Fatal("reserve isolated card fixture")
	}
	base := time.Now().UTC().Truncate(time.Microsecond)
	resource := "test-inbox-card-" + reference
	if _, err = repo.CompleteCard(ctx, req, domain.ProviderPayment{ID: resource, Status: "pending", StatusDetail: "pending_challenge", Currency: "BRL", ExternalReference: reference, AmountCents: req.AmountCents, UpdatedAt: &base}); err != nil {
		t.Fatal("complete isolated card fixture")
	}
	claim := inboxClaimFixture(t, ctx, f.pool, repo, resource)
	approvedAt := base.Add(time.Minute)
	snapshot := domain.ProviderPayment{ID: resource, Status: "approved", StatusDetail: "accredited", Currency: "BRL", ExternalReference: reference, AmountCents: req.AmountCents, ApprovedAt: &approvedAt, UpdatedAt: &approvedAt}
	if disposition, err := repo.ReconcileWebhookInbox(ctx, claim, snapshot); err != nil || disposition != paymentapp.WebhookInboxProcessed {
		t.Fatalf("card approval disposition=%q err=%v", disposition, err)
	}
	var paymentStatus, orderStatus string
	if err = f.pool.QueryRow(ctx, `SELECT p.status,o.status FROM payments p JOIN orders o ON o.id=p.order_id WHERE o.order_number=$1`, reference).Scan(&paymentStatus, &orderStatus); err != nil || paymentStatus != "paid" || orderStatus != "confirmed" {
		t.Fatalf("card payment=%q order=%q err=%v", paymentStatus, orderStatus, err)
	}
}
