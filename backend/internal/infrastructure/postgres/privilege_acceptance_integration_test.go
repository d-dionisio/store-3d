package postgres

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	paymentapp "example.com/loja-3d/backend/internal/application/payment"
	domain "example.com/loja-3d/backend/internal/domain/payment"
	mailinfra "example.com/loja-3d/backend/internal/infrastructure/mail"
	privilegetest "example.com/loja-3d/backend/internal/testsupport/privilegetest"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

const privilegeTestDatabase = "formo3d_privilege_test"
const privilegeTestOtherDatabase = "formo3d_privilege_other_test"

type privilegeProbe struct {
	name        string
	env         string
	user        string
	checks      []string
	noPublicDDL bool
}

// The catalog probes are read-only. Configure them only after a disposable
// database has been provisioned through the reviewed migrations and ACLs.
func TestRuntimePrivilegeMatrixPostgreSQL(t *testing.T) {
	probes := []privilegeProbe{
		{name: "api", env: "PRIVILEGE_TEST_API_DATABASE_URL", user: "formo3d_api", noPublicDDL: true, checks: []string{
			"has_table_privilege(current_user,'public.products','SELECT')",
			"has_column_privilege(current_user,'public.orders','order_number','INSERT')",
			"has_table_privilege(current_user,'public.production_jobs','UPDATE')",
			"NOT has_table_privilege(current_user,'public.production_jobs','INSERT')",
			"NOT has_table_privilege(current_user,'public.payments','UPDATE')",
			"NOT has_table_privilege(current_user,'public.payment_webhook_inbox','SELECT')",
			"has_function_privilege(current_user,'public.create_production_jobs_for_paid_order(uuid)'::regprocedure,'EXECUTE')",
			"NOT has_table_privilege(current_user,'public.addresses','DELETE')",
		}},
		{name: "payment_api", env: "PRIVILEGE_TEST_PAYMENT_API_DATABASE_URL", user: "formo3d_payment_api", noPublicDDL: true, checks: []string{
			"has_column_privilege(current_user,'public.orders','order_number','SELECT')",
			"has_function_privilege(current_user,'public.lock_payment_order_for_payment(uuid,text)'::regprocedure,'EXECUTE')",
			"has_column_privilege(current_user,'public.payments','order_id','INSERT')",
			"has_column_privilege(current_user,'public.payment_attempts','status','UPDATE')",
			"NOT has_table_privilege(current_user,'public.orders','UPDATE')",
			"NOT has_table_privilege(current_user,'public.payment_webhook_inbox','SELECT')",
		}},
		{name: "webhook_ingress", env: "PRIVILEGE_TEST_WEBHOOK_INGRESS_DATABASE_URL", user: "formo3d_webhook_ingress", noPublicDDL: true, checks: []string{
			"has_column_privilege(current_user,'public.payment_webhook_inbox','external_resource_id','SELECT')",
			"has_column_privilege(current_user,'public.payment_webhook_inbox','payload','INSERT')",
			"has_column_privilege(current_user,'public.payment_webhook_replay_keys','delivery_key_digest','INSERT')",
			"NOT has_table_privilege(current_user,'public.payment_webhook_inbox','UPDATE')",
			"NOT has_function_privilege(current_user,'public.lock_payment_order_for_payment(uuid,text)'::regprocedure,'EXECUTE')",
			"NOT has_function_privilege(current_user,'public.create_production_jobs_for_paid_order(uuid)'::regprocedure,'EXECUTE')",
			"NOT has_table_privilege(current_user,'public.payments','SELECT')",
			"NOT has_table_privilege(current_user,'public.users','SELECT')",
		}},
		{name: "payment_worker", env: "PRIVILEGE_TEST_PAYMENT_WORKER_DATABASE_URL", user: "formo3d_payment_worker", noPublicDDL: true, checks: []string{
			"has_table_privilege(current_user,'public.payment_webhook_inbox','UPDATE')",
			"has_table_privilege(current_user,'public.payments','UPDATE')",
			"has_column_privilege(current_user,'public.order_status_events','order_id','INSERT')",
			"NOT has_table_privilege(current_user,'public.production_jobs','INSERT')",
			"has_function_privilege(current_user,'public.create_production_jobs_for_paid_order(uuid)'::regprocedure,'EXECUTE')",
			"has_column_privilege(current_user,'public.schema_migrations','version','SELECT')",
			"NOT has_table_privilege(current_user,'public.email_outbox','SELECT')",
			"NOT has_table_privilege(current_user,'public.admin_users','SELECT')",
			"NOT has_function_privilege(current_user,'public.transition_production_job(uuid,text,uuid,text,bigint)','EXECUTE')",
		}},
		{name: "email_worker", env: "PRIVILEGE_TEST_EMAIL_WORKER_DATABASE_URL", user: "formo3d_email_worker", noPublicDDL: true, checks: []string{
			"has_table_privilege(current_user,'public.email_outbox','SELECT')",
			"has_table_privilege(current_user,'public.email_outbox','UPDATE')",
			"has_table_privilege(current_user,'public.email_delivery_events','DELETE')",
			"NOT has_table_privilege(current_user,'public.orders','SELECT')",
			"NOT has_table_privilege(current_user,'public.payments','SELECT')",
		}},
	}

	for _, probe := range probes {
		probe := probe
		t.Run(probe.name, func(t *testing.T) {
			dsn := os.Getenv(probe.env)
			if dsn == "" {
				t.Skip("dedicated privilege-test DSN is not configured")
			}
			pool := openPrivilegeTestPool(t, dsn, probe.user)
			defer pool.Close()
			var safeAttributes bool
			if err := pool.QueryRow(context.Background(), `
				SELECT rolcanlogin AND NOT rolsuper AND NOT rolcreatedb AND NOT rolcreaterole
				   AND NOT rolreplication AND NOT rolbypassrls
				   AND NOT EXISTS (SELECT 1 FROM pg_catalog.pg_auth_members m
				     JOIN pg_catalog.pg_roles member_role ON member_role.oid=m.member
				     WHERE member_role.rolname=current_user)
				  FROM pg_catalog.pg_roles WHERE rolname=current_user
			`).Scan(&safeAttributes); err != nil || !safeAttributes {
				t.Fatalf("runtime role %s has unsafe cluster attributes", probe.name)
			}
			for _, expression := range probe.checks {
				var allowed bool
				if err := pool.QueryRow(context.Background(), "SELECT "+expression).Scan(&allowed); err != nil {
					t.Fatalf("privilege catalog probe failed for %s", probe.name)
				}
				if !allowed {
					t.Errorf("required privilege assertion failed for %s: %s", probe.name, expression)
				}
			}
			if probe.noPublicDDL {
				var canCreateSchema, canCreateDatabase bool
				if err := pool.QueryRow(context.Background(), `SELECT has_schema_privilege(current_user,'public','CREATE'), has_database_privilege(current_user,current_database(),'CREATE')`).Scan(&canCreateSchema, &canCreateDatabase); err != nil {
					t.Fatal("DDL privilege probe failed")
				}
				if canCreateSchema || canCreateDatabase {
					t.Errorf("runtime %s unexpectedly has schema/database creation privilege", probe.name)
				}
			}
		})
	}
}

func TestMigratorCanSetOwnerRolePostgreSQL(t *testing.T) {
	dsn := os.Getenv("PRIVILEGE_TEST_MIGRATOR_DATABASE_URL")
	if dsn == "" {
		t.Skip("dedicated privilege-test migrator DSN is not configured")
	}
	pool := openPrivilegeTestPool(t, dsn, "formo3d_migrator")
	defer pool.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	conn, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatal("could not acquire dedicated migrator connection")
	}
	defer conn.Release()
	if _, err = conn.Exec(ctx, "SET ROLE formo3d_owner"); err != nil {
		t.Fatal("migrator cannot SET ROLE to the restricted owner")
	}
	var sessionUser, currentUser string
	if err = conn.QueryRow(ctx, "SELECT session_user,current_user").Scan(&sessionUser, &currentUser); err != nil {
		t.Fatal("could not verify effective migration role")
	}
	if sessionUser != "formo3d_migrator" || currentUser != "formo3d_owner" {
		t.Fatal("migration connection did not use the expected migrator/owner identity")
	}
}

// Runtime identities must remain unable to take direct row locks on protected
// rows; the narrow helper is the only permitted reservation path for orders.
func TestPaymentAndWebhookRolesCannotLockProtectedRowsPostgreSQL(t *testing.T) {
	for _, probe := range []struct {
		name, env, user, query string
	}{
		{"payment_api_order_reservation", "PRIVILEGE_TEST_PAYMENT_API_DATABASE_URL", "formo3d_payment_api", "SELECT id FROM public.orders FOR UPDATE LIMIT 1"},
		{"webhook_ingress_no_direct_inbox_lock", "PRIVILEGE_TEST_WEBHOOK_INGRESS_DATABASE_URL", "formo3d_webhook_ingress", "SELECT id FROM public.payment_webhook_inbox FOR UPDATE LIMIT 1"},
	} {
		t.Run(probe.name, func(t *testing.T) {
			dsn := os.Getenv(probe.env)
			if dsn == "" {
				t.Skip("dedicated privilege-test DSN is not configured")
			}
			pool := openPrivilegeTestPool(t, dsn, probe.user)
			defer pool.Close()
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			tx, err := pool.Begin(ctx)
			if err != nil {
				t.Fatal("could not begin disposable lock-privilege probe")
			}
			defer tx.Rollback(ctx)
			var id string
			err = tx.QueryRow(ctx, probe.query).Scan(&id)
			var pgErr *pgconn.PgError
			if !errors.As(err, &pgErr) || pgErr.Code != "42501" {
				t.Fatalf("expected SQLSTATE 42501 for the reviewed no-UPDATE lock boundary; got %v", err)
			}
		})
	}
}

func TestRuntimeRolesCannotExecuteFinancialHelpersOutsideTheirBoundaryPostgreSQL(t *testing.T) {
	for _, probe := range []struct {
		name, env, user, query string
	}{
		{"api_cannot_lock_payment_order", "PRIVILEGE_TEST_API_DATABASE_URL", "formo3d_api", `SELECT * FROM public.lock_payment_order_for_payment('00000000-0000-0000-0000-000000000001','none')`},
		{"payment_api_cannot_create_jobs", "PRIVILEGE_TEST_PAYMENT_API_DATABASE_URL", "formo3d_payment_api", `SELECT public.create_production_jobs_for_paid_order('00000000-0000-0000-0000-000000000001')`},
		{"ingress_cannot_lock_payment_order", "PRIVILEGE_TEST_WEBHOOK_INGRESS_DATABASE_URL", "formo3d_webhook_ingress", `SELECT * FROM public.lock_payment_order_for_payment('00000000-0000-0000-0000-000000000001','none')`},
		{"ingress_cannot_create_jobs", "PRIVILEGE_TEST_WEBHOOK_INGRESS_DATABASE_URL", "formo3d_webhook_ingress", `SELECT public.create_production_jobs_for_paid_order('00000000-0000-0000-0000-000000000001')`},
		{"email_worker_cannot_create_jobs", "PRIVILEGE_TEST_EMAIL_WORKER_DATABASE_URL", "formo3d_email_worker", `SELECT public.create_production_jobs_for_paid_order('00000000-0000-0000-0000-000000000001')`},
	} {
		probe := probe
		t.Run(probe.name, func(t *testing.T) {
			dsn := os.Getenv(probe.env)
			if dsn == "" {
				t.Skip("dedicated privilege-test DSN is not configured")
			}
			pool := openPrivilegeTestPool(t, dsn, probe.user)
			defer pool.Close()
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			_, err := pool.Exec(ctx, probe.query)
			var pgErr *pgconn.PgError
			if !errors.As(err, &pgErr) || pgErr.Code != "42501" {
				t.Fatalf("expected SQLSTATE 42501 for unauthorized financial helper invocation; got %v", err)
			}
		})
	}
}

// Exercises the unique replay-key constraint under the actual ingress role.
// It writes only into the explicitly disposable privilege-test database.
func TestWebhookIngressConcurrentDuplicateReceiptPostgreSQL(t *testing.T) {
	dsn := os.Getenv("PRIVILEGE_TEST_WEBHOOK_INGRESS_DATABASE_URL")
	if dsn == "" {
		t.Skip("dedicated privilege-test ingress DSN is not configured")
	}
	pool := openPrivilegeTestPool(t, dsn, "formo3d_webhook_ingress")
	defer pool.Close()

	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		t.Fatal("could not generate disposable webhook test identity")
	}
	resource := "privilege-test-" + hex.EncodeToString(nonce[:])
	payload := []byte(fmt.Sprintf(`{"data":{"id":"%s"}}`, resource))
	payloadDigest := sha256.Sum256(payload)
	keyMaterial := append([]byte("privilege-test-delivery:"), nonce[:]...)
	delivery := domain.WebhookInboxDelivery{
		Provider: "mercado_pago", ExternalResourceID: resource,
		Payload: payload, PayloadSHA256: hex.EncodeToString(payloadDigest[:]),
		DeliveryKeyDigest: sha256.Sum256(keyMaterial), SignatureTimestamp: time.Now().UTC(),
	}
	repo := NewPaymentWebhookIngressRepository(pool)
	const contenders = 8
	type result struct {
		created bool
		err     error
	}
	results := make(chan result, contenders)
	var wg sync.WaitGroup
	for i := 0; i < contenders; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			created, err := repo.ReceiveWebhook(context.Background(), delivery)
			results <- result{created: created, err: err}
		}()
	}
	wg.Wait()
	close(results)
	createdCount := 0
	for result := range results {
		if result.err != nil {
			t.Fatal("concurrent webhook duplicate receipt failed under the ingress role")
		}
		if result.created {
			createdCount++
		}
	}
	if createdCount != 1 {
		t.Fatalf("expected exactly one durable inbox receipt, got %d", createdCount)
	}
	created, err := repo.ReceiveWebhook(context.Background(), delivery)
	if err != nil || created {
		t.Fatal("an identical replay must be acknowledged as an existing delivery without creating another inbox row")
	}
	conflict := delivery
	conflict.ExternalResourceID += "-different"
	conflict.Payload = []byte(fmt.Sprintf(`{"data":{"id":"%s"}}`, conflict.ExternalResourceID))
	conflict.PayloadSHA256 = func() string { sum := sha256.Sum256(conflict.Payload); return hex.EncodeToString(sum[:]) }()
	if _, err := repo.ReceiveWebhook(context.Background(), conflict); !errors.Is(err, paymentapp.ErrWebhookIdentityConflict) {
		t.Fatal("reused replay identity with a different notification must be rejected")
	}
	var conflictingRows int
	if err := pool.QueryRow(context.Background(), `SELECT count(*) FROM public.payment_webhook_inbox WHERE external_resource_id=$1`, conflict.ExternalResourceID).Scan(&conflictingRows); err != nil || conflictingRows != 0 {
		t.Fatal("conflicting replay must roll back its provisional inbox row")
	}
}

func TestPaymentAPIConcurrentPIXReservationIsIdempotentPostgreSQL(t *testing.T) {
	dsn := os.Getenv("PRIVILEGE_TEST_PAYMENT_API_DATABASE_URL")
	userID, orderNumber := os.Getenv("PRIVILEGE_TEST_PIX_USER_ID"), os.Getenv("PRIVILEGE_TEST_PIX_ORDER_NUMBER")
	if dsn == "" || userID == "" || orderNumber == "" {
		t.Skip("dedicated payment API DSN and disposable ready PIX order fixture are required")
	}
	pool := openPrivilegeTestPool(t, dsn, "formo3d_payment_api")
	defer pool.Close()
	var eligible bool
	if err := pool.QueryRow(context.Background(), `SELECT EXISTS (
		SELECT 1 FROM public.orders o WHERE o.user_id=$1::uuid AND o.order_number=$2
		AND o.status='pending_payment' AND o.payment_readiness='ready'
		AND NOT EXISTS (SELECT 1 FROM public.payments p WHERE p.order_id=o.id)
	)`, userID, orderNumber).Scan(&eligible); err != nil || !eligible {
		t.Skip("configured PIX fixture is not a fresh ready order in the disposable database")
	}
	repo := NewPaymentRepository(pool)
	const contenders = 8
	type result struct {
		attempt string
		err     error
	}
	results := make(chan result, contenders)
	var wg sync.WaitGroup
	for i := 0; i < contenders; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			req, existing, err := repo.ReservePIX(context.Background(), userID, orderNumber, time.Now().Add(time.Hour))
			if err != nil {
				results <- result{err: err}
				return
			}
			if existing != nil {
				results <- result{attempt: existing.AttemptID}
				return
			}
			results <- result{attempt: req.AttemptID}
		}()
	}
	wg.Wait()
	close(results)
	var attempt string
	for result := range results {
		if result.err != nil {
			t.Fatal("concurrent PIX reservation failed under payment API role")
		}
		if attempt == "" {
			attempt = result.attempt
		} else if result.attempt != attempt {
			t.Fatal("concurrent PIX requests did not converge on one attempt")
		}
	}
	var payments, attempts int
	if err := pool.QueryRow(context.Background(), `SELECT count(*) FROM public.payments WHERE order_id=(SELECT id FROM public.orders WHERE user_id=$1::uuid AND order_number=$2)`, userID, orderNumber).Scan(&payments); err != nil {
		t.Fatal("could not inspect disposable PIX reservation count")
	}
	if err := pool.QueryRow(context.Background(), `SELECT count(*) FROM public.payment_attempts WHERE payment_id=(SELECT p.id FROM public.payments p JOIN public.orders o ON o.id=p.order_id WHERE o.user_id=$1::uuid AND o.order_number=$2)`, userID, orderNumber).Scan(&attempts); err != nil || payments != 1 || attempts != 1 {
		t.Fatal("concurrent PIX requests created more than one payment attempt")
	}
	status, err := repo.Status(context.Background(), userID, orderNumber)
	if err != nil || status.Status != "pending" || status.AmountCents != 1001 {
		t.Fatalf("payment API could not read the permitted status projection (err=%T)", err)
	}
}

func TestPaymentAPIConcurrentCardReservationHasSingleWinnerPostgreSQL(t *testing.T) {
	dsn := os.Getenv("PRIVILEGE_TEST_PAYMENT_API_DATABASE_URL")
	userID, orderNumber := os.Getenv("PRIVILEGE_TEST_CARD_USER_ID"), os.Getenv("PRIVILEGE_TEST_CARD_ORDER_NUMBER")
	if dsn == "" || userID == "" || orderNumber == "" {
		t.Skip("dedicated payment API DSN and disposable ready card order fixture are required")
	}
	pool := openPrivilegeTestPool(t, dsn, "formo3d_payment_api")
	defer pool.Close()
	var eligible bool
	if err := pool.QueryRow(context.Background(), `SELECT EXISTS (
		SELECT 1 FROM public.orders o WHERE o.user_id=$1::uuid AND o.order_number=$2
		AND o.status='pending_payment' AND o.payment_readiness='ready'
		AND NOT EXISTS (SELECT 1 FROM public.payments p WHERE p.order_id=o.id)
	)`, userID, orderNumber).Scan(&eligible); err != nil || !eligible {
		t.Skip("configured card fixture is not a fresh ready order in the disposable database")
	}
	repo := NewPaymentRepository(pool)
	const contenders = 8
	type result struct{ err error }
	results := make(chan result, contenders)
	var wg sync.WaitGroup
	for i := 0; i < contenders; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _, err := repo.ReserveCard(context.Background(), userID, orderNumber, domain.CardInput{
				IdempotencyKey: "privilege-test-card-reservation-" + orderNumber, Installments: 1,
				PaymentMethodID: "sandbox-test-method", Token: "non-provider-test-token",
			})
			results <- result{err: err}
		}()
	}
	wg.Wait()
	close(results)
	winners, conflicts := 0, 0
	for result := range results {
		switch {
		case result.err == nil:
			winners++
		case errors.Is(result.err, paymentapp.ErrConflict):
			conflicts++
		default:
			t.Fatalf("concurrent card reservation failed with unexpected %T: %v", result.err, result.err)
		}
	}
	if winners != 1 || conflicts != contenders-1 {
		t.Fatalf("expected one card reservation winner and %d conflicts; got %d and %d", contenders-1, winners, conflicts)
	}
	var payments, attempts int
	if err := pool.QueryRow(context.Background(), `SELECT count(*) FROM public.payments WHERE order_id=(SELECT id FROM public.orders WHERE user_id=$1::uuid AND order_number=$2)`, userID, orderNumber).Scan(&payments); err != nil {
		t.Fatal("could not inspect disposable card reservation count")
	}
	if err := pool.QueryRow(context.Background(), `SELECT count(*) FROM public.payment_attempts WHERE payment_id=(SELECT p.id FROM public.payments p JOIN public.orders o ON o.id=p.order_id WHERE o.user_id=$1::uuid AND o.order_number=$2)`, userID, orderNumber).Scan(&attempts); err != nil || payments != 1 || attempts != 1 {
		t.Fatal("concurrent card requests created more than one payment attempt")
	}
}

// A caller-controlled search_path and a temporary shadow relation must not
// influence the definer lock helper. No real order fixture is required.
func TestPaymentOrderLockHelperIgnoresSearchPathShadowPostgreSQL(t *testing.T) {
	dsn := os.Getenv("PRIVILEGE_TEST_PAYMENT_API_DATABASE_URL")
	if dsn == "" {
		t.Skip("dedicated privilege-test payment API DSN is not configured")
	}
	pool := openPrivilegeTestPool(t, dsn, "formo3d_payment_api")
	defer pool.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatal("could not acquire disposable payment API connection")
	}
	defer conn.Release()
	if _, err = conn.Exec(ctx, `SET search_path = pg_temp, public`); err != nil {
		t.Fatal("could not set hostile test search_path")
	}
	if _, err = conn.Exec(ctx, `CREATE TEMP TABLE orders (
		id uuid, user_id uuid, order_number text, customer_email text,
		payment_readiness text, status text, currency text, total_cents bigint
	)`); err != nil {
		t.Fatal("disposable database must permit a temporary shadow relation for this security test")
	}
	if _, err = conn.Exec(ctx, `INSERT INTO pg_temp.orders VALUES
		('00000000-0000-0000-0000-000000000001','00000000-0000-0000-0000-000000000002',
		 'shadow-only','shadow@example.invalid','ready','pending_payment','BRL',1)`); err != nil {
		t.Fatal("could not prepare temporary shadow row")
	}
	var id string
	err = conn.QueryRow(ctx, `SELECT order_id::text FROM public.lock_payment_order_for_payment(
		'00000000-0000-0000-0000-000000000002','shadow-only')`).Scan(&id)
	if !errors.Is(err, pgx.ErrNoRows) {
		t.Fatal("lock helper resolved a temporary shadow relation instead of the owned public table")
	}
}

// The SQL function owns only the paid-order/job operation and remains in the
// caller transaction. This verifies both the settlement gate and rollback on
// a disposable database using the general API identity.
func TestProductionJobDefinerRequiresSettlementAndRollsBackPostgreSQL(t *testing.T) {
	dsn := os.Getenv("PRIVILEGE_TEST_API_DATABASE_URL")
	paidOrderID := os.Getenv("PRIVILEGE_TEST_PAID_ORDER_ID")
	unpaidOrderID := os.Getenv("PRIVILEGE_TEST_UNPAID_ORDER_ID")
	if dsn == "" || paidOrderID == "" || unpaidOrderID == "" {
		t.Skip("dedicated API DSN and disposable settled/unsettled order fixtures are required")
	}
	pool := openPrivilegeTestPool(t, dsn, "formo3d_api")
	defer pool.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var before int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM public.production_jobs pj
		JOIN public.order_items oi ON oi.id=pj.order_item_id WHERE oi.order_id=$1::uuid`, paidOrderID).Scan(&before); err != nil {
		t.Fatal("could not inspect disposable production fixture")
	}
	if before != 0 {
		t.Skip("settled production fixture already has jobs; use a fresh disposable order")
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal("could not begin paid-job rollback probe")
	}
	var inserted int
	if err = tx.QueryRow(ctx, `SELECT public.create_production_jobs_for_paid_order($1::uuid)`, paidOrderID).Scan(&inserted); err != nil || inserted <= 0 {
		_ = tx.Rollback(ctx)
		t.Fatalf("settled disposable order was not accepted by the job-creation boundary (inserted=%d, err=%T)", inserted, err)
	}
	if err = tx.Rollback(ctx); err != nil {
		t.Fatal("could not roll back paid-job test fixture")
	}
	var after int
	if err = pool.QueryRow(ctx, `SELECT count(*) FROM public.production_jobs pj
		JOIN public.order_items oi ON oi.id=pj.order_item_id WHERE oi.order_id=$1::uuid`, paidOrderID).Scan(&after); err != nil || after != 0 {
		t.Fatal("paid-job operation escaped the caller transaction")
	}
	tx, err = pool.Begin(ctx)
	if err != nil {
		t.Fatal("could not begin unpaid-order rejection probe")
	}
	err = tx.QueryRow(ctx, `SELECT public.create_production_jobs_for_paid_order($1::uuid)`, unpaidOrderID).Scan(&inserted)
	_ = tx.Rollback(ctx)
	if err == nil {
		t.Fatal("unsettled order was allowed to create production jobs")
	}
}

func TestIntegrationRoleCannotConnectToOtherDatabasePostgreSQL(t *testing.T) {
	dsn := os.Getenv("PRIVILEGE_TEST_INTEGRATION_DATABASE_URL")
	if dsn == "" {
		t.Skip("dedicated privilege-test integration DSN is not configured")
	}
	pool := openPrivilegeTestPool(t, dsn, "formo3d_integration_test")
	defer pool.Close()
	var canConnect, canCreateSchemas, denied bool
	if err := pool.QueryRow(context.Background(), `
		SELECT has_database_privilege(current_user,current_database(),'CONNECT'),
		       has_database_privilege(current_user,current_database(),'CREATE'),
		       NOT has_database_privilege('formo3d_integration_test','formo3d_privilege_other_test','CONNECT')
	`).Scan(&canConnect, &canCreateSchemas, &denied); err != nil {
		t.Fatal("could not inspect integration database CONNECT ACL")
	}
	if !canConnect || !canCreateSchemas || !denied {
		t.Fatal("integration role must connect/create isolated schemas only in its dedicated database and be denied access to the other disposable database")
	}
	tx, err := pool.Begin(context.Background())
	if err != nil {
		t.Fatal("integration identity could not begin isolated schema probe")
	}
	schemaName := "privilege_it_" + strings.ReplaceAll(strings.ToLower(fmt.Sprintf("%x", time.Now().UnixNano())), "-", "")
	if _, err = tx.Exec(context.Background(), `CREATE SCHEMA `+pgx.Identifier{schemaName}.Sanitize()); err != nil {
		_ = tx.Rollback(context.Background())
		t.Fatal("integration identity could not create its disposable schema")
	}
	if _, err = tx.Exec(context.Background(), `DROP SCHEMA `+pgx.Identifier{schemaName}.Sanitize()); err != nil {
		_ = tx.Rollback(context.Background())
		t.Fatal("integration identity could not drop its own disposable schema")
	}
	if err = tx.Commit(context.Background()); err != nil {
		t.Fatal("integration schema probe did not finish cleanly")
	}
	otherConfig, err := pgx.ParseConfig(dsn)
	if err != nil || otherConfig.Host == "" || otherConfig.Port != 5434 || otherConfig.User != "formo3d_integration_test" || otherConfig.Database != privilegeTestDatabase {
		t.Fatal("integration negative-connection DSN did not match the local privilege-test database")
	}
	otherConfig.Database = privilegeTestOtherDatabase
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	otherConn, connectErr := pgx.ConnectConfig(ctx, otherConfig)
	if connectErr == nil {
		_ = otherConn.Close(ctx)
		t.Fatal("integration identity unexpectedly connected to another database in the disposable cluster")
	}
	var safeAttributes bool
	if err := pool.QueryRow(context.Background(), `
		SELECT NOT rolsuper AND NOT rolcreatedb AND NOT rolcreaterole AND NOT rolreplication AND NOT rolbypassrls
		   AND NOT EXISTS (SELECT 1 FROM pg_catalog.pg_auth_members m
		     JOIN pg_catalog.pg_roles member_role ON member_role.oid=m.member
		     WHERE member_role.rolname=current_user)
		  FROM pg_catalog.pg_roles WHERE rolname=current_user
	`).Scan(&safeAttributes); err != nil || !safeAttributes {
		t.Fatal("integration role has unsafe cluster attributes")
	}
}

func TestAPICanCreateOrderButCannotMutatePaymentsPostgreSQL(t *testing.T) {
	dsn := os.Getenv("PRIVILEGE_TEST_API_DATABASE_URL")
	userID := os.Getenv("PRIVILEGE_TEST_API_USER_ID")
	if dsn == "" || userID == "" {
		t.Skip("dedicated API DSN and disposable user fixture are required")
	}
	pool := openPrivilegeTestPool(t, dsn, "formo3d_api")
	defer pool.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	orderNumber := "PRIV-API-" + time.Now().UTC().Format("20060102150405.000000")
	var orderID string
	err := pool.QueryRow(ctx, `INSERT INTO public.orders(order_number,user_id,status,customer_name,customer_email,
		subtotal_cents,shipping_cents,discount_cents,total_cents,payment_readiness)
		VALUES($1,$2::uuid,'pending_payment','Privilege Test','privilege-test@example.invalid',1001,0,0,1001,'ready')
		RETURNING id`, orderNumber, userID).Scan(&orderID)
	if err != nil || orderID == "" {
		t.Fatal("API could not perform the permitted checkout order insert")
	}
	_, err = pool.Exec(ctx, `UPDATE public.payments SET status='paid' WHERE order_id=$1::uuid`, orderID)
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "42501" {
		t.Fatal("general API identity unexpectedly received direct payment update privilege")
	}
}

func TestRuntimeRolesCannotReadRestrictedObjectsOrCreatePublicDDLPostgreSQL(t *testing.T) {
	probes := []struct{ name, env, user, query string }{
		{"api_no_payment_sensitive_column_read", "PRIVILEGE_TEST_API_DATABASE_URL", "formo3d_api", `SELECT paid_at FROM public.payments LIMIT 0`},
		{"webhook_no_payment_read", "PRIVILEGE_TEST_WEBHOOK_INGRESS_DATABASE_URL", "formo3d_webhook_ingress", `SELECT id FROM public.payments LIMIT 0`},
		{"webhook_no_user_read", "PRIVILEGE_TEST_WEBHOOK_INGRESS_DATABASE_URL", "formo3d_webhook_ingress", `SELECT id FROM public.users LIMIT 0`},
		{"email_no_order_read", "PRIVILEGE_TEST_EMAIL_WORKER_DATABASE_URL", "formo3d_email_worker", `SELECT id FROM public.orders LIMIT 0`},
		{"email_no_payment_read", "PRIVILEGE_TEST_EMAIL_WORKER_DATABASE_URL", "formo3d_email_worker", `SELECT id FROM public.payments LIMIT 0`},
		{"worker_no_admin_read", "PRIVILEGE_TEST_PAYMENT_WORKER_DATABASE_URL", "formo3d_payment_worker", `SELECT id FROM public.admin_users LIMIT 0`},
	}
	for _, probe := range probes {
		probe := probe
		t.Run(probe.name, func(t *testing.T) {
			dsn := os.Getenv(probe.env)
			if dsn == "" {
				t.Skip("dedicated runtime DSN is not configured")
			}
			pool := openPrivilegeTestPool(t, dsn, probe.user)
			defer pool.Close()
			_, err := pool.Exec(context.Background(), probe.query)
			var pgErr *pgconn.PgError
			if !errors.As(err, &pgErr) || pgErr.Code != "42501" {
				t.Fatalf("expected SQLSTATE 42501 for a forbidden read; got %v", err)
			}
			_, err = pool.Exec(context.Background(), `CREATE TABLE public.privilege_runtime_ddl_probe(id integer)`)
			if !errors.As(err, &pgErr) || pgErr.Code != "42501" {
				t.Fatalf("expected SQLSTATE 42501 for persistent public DDL; got %v", err)
			}
		})
	}
}

func TestPaymentWorkerReconciliationAtomicityAndRefundPostgreSQL(t *testing.T) {
	setupDSN := os.Getenv("PRIVILEGE_TEST_SETUP_DATABASE_URL")
	ingressDSN := os.Getenv("PRIVILEGE_TEST_WEBHOOK_INGRESS_DATABASE_URL")
	workerDSN := os.Getenv("PRIVILEGE_TEST_PAYMENT_WORKER_DATABASE_URL")
	orderNumber := os.Getenv("PRIVILEGE_TEST_WORKER_ORDER_NUMBER")
	if setupDSN == "" || ingressDSN == "" || workerDSN == "" || orderNumber == "" {
		t.Skip("disposable setup, ingress, worker DSNs and worker order fixture are required")
	}
	setup := openPrivilegeTestPool(t, setupDSN, "formo3d_privilege_admin")
	defer setup.Close()
	ingress := openPrivilegeTestPool(t, ingressDSN, "formo3d_webhook_ingress")
	defer ingress.Close()
	worker := openPrivilegeTestPool(t, workerDSN, "formo3d_payment_worker")
	defer worker.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	// Claim is global to the Inbox. Never remove prior rows by a shared prefix,
	// and do not start when any other event could be claimed or terminalized.
	var eligible int
	if err := setup.QueryRow(ctx, `SELECT count(*) FROM public.payment_webhook_inbox
		WHERE ((status IN ('received','retryable') AND available_at <= clock_timestamp()) OR
		       (status='processing' AND lease_expires_at <= clock_timestamp()))`).Scan(&eligible); err != nil {
		t.Fatal("could not verify that the disposable Inbox is isolated")
	}
	if eligible != 0 {
		t.Skip("disposable Inbox contains eligible events; refusing to claim another run's fixture")
	}
	run, err := privilegetest.NewRun()
	if err != nil {
		t.Fatal("could not allocate isolated webhook test run")
	}

	resource := "privilege-worker-" + run.ID()
	makeDelivery := func(suffix string) domain.WebhookInboxDelivery {
		payload := []byte(fmt.Sprintf(`{"data":{"id":%q}}`, resource))
		payloadSum := sha256.Sum256(payload)
		keySum := sha256.Sum256([]byte(resource + ":" + suffix))
		return domain.WebhookInboxDelivery{Provider: "mercado_pago", ExternalResourceID: resource, EventType: "order.updated",
			Payload: payload, PayloadSHA256: hex.EncodeToString(payloadSum[:]), DeliveryKeyDigest: keySum, SignatureTimestamp: time.Now().UTC()}
	}
	ingressRepo := NewPaymentWebhookIngressRepository(ingress)
	if created, err := ingressRepo.ReceiveWebhook(ctx, makeDelivery("approved")); err != nil || !created {
		t.Fatal("ingress role could not durably receive worker reconciliation fixture")
	}
	workerRepo := NewPaymentRepository(worker)
	claimed, err := workerRepo.ClaimWebhookInbox(ctx, 1, 2*time.Minute, 8)
	if err != nil || len(claimed) != 1 {
		t.Fatal("payment worker could not claim the received inbox event")
	}
	approvedAt, updatedAt := time.Now().UTC().Truncate(time.Microsecond), time.Now().UTC().Add(time.Second).Truncate(time.Microsecond)
	provider := domain.ProviderPayment{ID: resource, Status: "approved", Currency: "BRL", ExternalReference: orderNumber,
		AmountCents: 1001, ApprovedAt: &approvedAt, UpdatedAt: &updatedAt}
	wrong := provider
	wrong.AmountCents++
	if _, err := workerRepo.ReconcileWebhookInbox(ctx, claimed[0], wrong); !errors.Is(err, paymentapp.ErrValueMismatch) {
		t.Fatalf("invalid amount was not rejected by the worker reconciliation transaction (err=%T: %v)", err, err)
	}
	var linkedExternalID *string
	var inboxStatus string
	if err := setup.QueryRow(ctx, `SELECT a.external_payment_id FROM public.payment_attempts a JOIN public.payments p ON p.id=a.payment_id JOIN public.orders o ON o.id=p.order_id WHERE o.order_number=$1`, orderNumber).Scan(&linkedExternalID); err != nil || linkedExternalID != nil {
		t.Fatal("failed reconciliation leaked its provisional payment update")
	}
	if err := setup.QueryRow(ctx, `SELECT status FROM public.payment_webhook_inbox WHERE id=$1`, claimed[0].ID).Scan(&inboxStatus); err != nil || inboxStatus != "processing" {
		t.Fatal("failed reconciliation did not preserve the leased Inbox event for retry")
	}
	if _, err := workerRepo.ReconcileWebhookInbox(ctx, claimed[0], provider); err != nil {
		t.Fatal("worker could not reconcile the approved payment and complete its lease atomically")
	}
	var paymentStatus, orderStatus, finalInboxStatus string
	var jobs int
	if err := setup.QueryRow(ctx, `SELECT p.status,o.status,i.status,
		(SELECT count(*) FROM public.production_jobs pj JOIN public.order_items oi ON oi.id=pj.order_item_id WHERE oi.order_id=o.id)
		FROM public.orders o JOIN public.payments p ON p.order_id=o.id JOIN public.payment_webhook_inbox i ON i.id=$2 WHERE o.order_number=$1`, orderNumber, claimed[0].ID).Scan(&paymentStatus, &orderStatus, &finalInboxStatus, &jobs); err != nil || paymentStatus != "paid" || orderStatus != "confirmed" || finalInboxStatus != "processed" || jobs != 1 {
		t.Fatal("payment, order, production job, and inbox completion did not commit as one operation")
	}

	if created, err := ingressRepo.ReceiveWebhook(ctx, makeDelivery("refund")); err != nil || !created {
		t.Fatal("ingress role could not receive the refund reconciliation event")
	}
	claimed, err = workerRepo.ClaimWebhookInbox(ctx, 1, 2*time.Minute, 8)
	if err != nil || len(claimed) != 1 {
		t.Fatal("payment worker could not claim the refund event")
	}
	refundedAt := updatedAt.Add(time.Minute)
	provider.Status = "refunded"
	provider.RefundedCents = 1001
	provider.UpdatedAt = &refundedAt
	if _, err = workerRepo.ReconcileWebhookInbox(ctx, claimed[0], provider); err != nil {
		t.Fatalf("payment worker could not record the authoritative refund state (err=%T: %v)", err, err)
	}
	var refundedStatus string
	var refunds int
	if err := setup.QueryRow(ctx, `SELECT p.status,(SELECT count(*) FROM public.payment_refunds r WHERE r.payment_id=p.id) FROM public.payments p JOIN public.orders o ON o.id=p.order_id WHERE o.order_number=$1`, orderNumber).Scan(&refundedStatus, &refunds); err != nil || refundedStatus != "refunded" || refunds != 1 {
		t.Fatal("refund reconciliation did not persist the refund and payment state")
	}
}

func TestEmailWorkerClaimsAndCompletesOutboxPostgreSQL(t *testing.T) {
	dsn := os.Getenv("PRIVILEGE_TEST_EMAIL_WORKER_DATABASE_URL")
	if dsn == "" {
		t.Skip("dedicated email worker DSN is not configured")
	}
	pool := openPrivilegeTestPool(t, dsn, "formo3d_email_worker")
	defer pool.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	outbox := mailinfra.NewOutbox(pool, nil)
	items, err := outbox.Claim(ctx, 1)
	if err != nil || len(items) != 1 {
		t.Fatal("email worker could not claim the disposable outbox message")
	}
	providerMessageID := "privilege-test-provider-" + time.Now().UTC().Format("20060102150405.000000")
	if err := outbox.Sent(ctx, items[0].ID, providerMessageID); err != nil {
		t.Fatal("email worker could not complete the claimed outbox message")
	}
	var status string
	if err := pool.QueryRow(ctx, `SELECT status FROM public.email_outbox WHERE id=$1`, items[0].ID).Scan(&status); err != nil || status != "sent" {
		t.Fatal("email outbox state did not reflect successful worker completion")
	}
}

func openPrivilegeTestPool(t *testing.T, dsn, expectedUser string) *pgxpool.Pool {
	t.Helper()
	if identity, ok := privilegetest.IdentityForUsername(expectedUser); ok {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		pool, err := privilegetest.OpenRuntimePool(ctx, dsn, identity)
		if err != nil {
			t.Fatal("could not open validated disposable runtime identity")
		}
		return pool
	}
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil || cfg.User != expectedUser || cfg.Database != privilegeTestDatabase || cfg.Port != 5434 ||
		(cfg.Host != "127.0.0.1" && cfg.Host != "::1" && cfg.Host != "localhost") {
		t.Fatal("privilege-test DSN is not the approved disposable local target")
	}
	poolConfig, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal("could not parse privilege-test pool configuration")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	pool, err := pgxpool.NewWithConfig(ctx, poolConfig)
	if err != nil {
		t.Fatal("could not connect to dedicated privilege-test database")
	}
	var database, user string
	if err := pool.QueryRow(ctx, "SELECT current_database(),session_user").Scan(&database, &user); err != nil || database != privilegeTestDatabase || user != expectedUser {
		pool.Close()
		t.Fatal("effective privilege-test identity did not match the approved target")
	}
	return pool
}
