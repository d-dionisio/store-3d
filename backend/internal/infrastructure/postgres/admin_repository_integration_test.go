package postgres

import (
	"context"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	app "example.com/loja-3d/backend/internal/application/admin"
	domain "example.com/loja-3d/backend/internal/domain/admin"
	testpostgres "example.com/loja-3d/backend/internal/testsupport/postgres"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/crypto/bcrypt"
)

func newAdminRepositoryIntegrationPool(t *testing.T, label string) (*pgxpool.Pool, context.Context) {
	t.Helper()
	if dsn, ok := os.LookupEnv(testpostgres.EnvDatabaseURL); !ok || strings.TrimSpace(dsn) == "" {
		t.Skip("Admin repository PostgreSQL integration requires the dedicated TEST_DATABASE_URL")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	t.Cleanup(cancel)
	schema, err := testpostgres.CreateSchema(ctx, t, label)
	if err != nil {
		t.Fatalf("create isolated admin schema: %v", err)
	}
	if err = schema.ApplyOfficialMigrations(ctx); err != nil {
		t.Fatalf("apply official migrations to isolated admin schema: %v", err)
	}
	pool, err := schema.OpenPool(ctx)
	if err != nil {
		t.Fatalf("open isolated admin pool: %v", err)
	}
	return pool, ctx
}

func uniqueAdminFixtureSuffix(t *testing.T) string {
	t.Helper()
	id, err := testpostgres.NewFixtureID()
	if err != nil {
		t.Fatal("create unique admin fixture identifier")
	}
	return strings.ReplaceAll(id, "-", "")
}

func insertAdminFixture(t *testing.T, ctx context.Context, pool *pgxpool.Pool, suffix, label, role string) string {
	t.Helper()
	var id string
	email := label + "-" + suffix + "@example.invalid"
	if err := pool.QueryRow(ctx, `INSERT INTO admin_users(email,full_name,password_hash,role,status)
		VALUES($1,$2,repeat('x',60),$3,'active') RETURNING id::text`, email, "Admin fixture "+suffix, role).Scan(&id); err != nil {
		t.Fatalf("insert isolated administrator fixture: %v", err)
	}
	return id
}

// These repository/authorization tests need an authenticated fixture, not an
// MFA issuance test. The real MFA issuance flow is covered by the dedicated
// identity integration suite.
func insertAdminMFASessionFixture(t *testing.T, ctx context.Context, pool *pgxpool.Pool, userID, suffix string) (token, csrf string) {
	t.Helper()
	token, csrf = "admin-session-fixture-"+suffix, "admin-csrf-fixture-"+suffix
	if _, err := pool.Exec(ctx, `INSERT INTO admin_sessions(admin_user_id,token_hash,csrf_token_hash,expires_at,authentication_level)
		VALUES($1,$2,$3,now()+interval '1 hour','mfa')`, userID, app.Hash(token), app.Hash(csrf)); err != nil {
		t.Fatalf("insert isolated authenticated admin fixture: %v", err)
	}
	return token, csrf
}

func TestLastActiveAdministratorGuardIntegration(t *testing.T) {
	pool, ctx := newAdminRepositoryIntegrationPool(t, "admin_last")
	suffix := uniqueAdminFixtureSuffix(t)
	onlyAdminID := insertAdminFixture(t, ctx, pool, suffix, "only-admin", "admin")
	repo := NewAdminRepository(pool)
	if _, err := repo.UpdateInternalUser(ctx, onlyAdminID, "quote_viewer", "active", onlyAdminID); !errors.Is(err, app.ErrLastAdmin) {
		t.Fatalf("last administrator was not protected: %v", err)
	}
	secondAdminID := insertAdminFixture(t, ctx, pool, suffix, "second-admin", "admin")
	if _, err := repo.UpdateInternalUser(ctx, onlyAdminID, "quote_viewer", "active", secondAdminID); err != nil {
		t.Fatalf("demotion with another active administrator failed: %v", err)
	}
}

func TestConcurrentLastAdministratorDemotionsKeepOneActivePostgreSQL(t *testing.T) {
	pool, ctx := newAdminRepositoryIntegrationPool(t, "admin_last_concurrent")
	suffix := uniqueAdminFixtureSuffix(t)
	first := insertAdminFixture(t, ctx, pool, suffix, "first-admin", "admin")
	second := insertAdminFixture(t, ctx, pool, suffix, "second-admin", "admin")
	repo := NewAdminRepository(pool)
	start := make(chan struct{})
	results := make(chan error, 2)
	var wg sync.WaitGroup
	for _, id := range []string{first, second} {
		wg.Add(1)
		go func(target string) {
			defer wg.Done()
			<-start
			_, err := repo.UpdateInternalUser(ctx, target, "quote_viewer", "active", first)
			results <- err
		}(id)
	}
	close(start)
	wg.Wait()
	close(results)
	succeeded, blocked := 0, 0
	for err := range results {
		if err == nil {
			succeeded++
		} else if errors.Is(err, app.ErrLastAdmin) {
			blocked++
		} else {
			t.Fatalf("unexpected concurrent last-admin result: %v", err)
		}
	}
	var active int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM admin_users WHERE role='admin' AND status='active'`).Scan(&active); err != nil {
		t.Fatal("count remaining administrators:", err)
	}
	if succeeded != 1 || blocked != 1 || active != 1 {
		t.Fatalf("demotions succeeded=%d blocked=%d active=%d; want 1/1/1", succeeded, blocked, active)
	}
}

func TestBootstrapAdminOneShotIntegration(t *testing.T) {
	pool, ctx := newAdminRepositoryIntegrationPool(t, "admin_bootstrap")
	suffix := uniqueAdminFixtureSuffix(t)
	hash, err := bcrypt.GenerateFromPassword([]byte("Bootstrap-Integration-2026!"), bcrypt.MinCost)
	if err != nil {
		t.Fatal("hash isolated bootstrap fixture password")
	}
	repo := NewAdminRepository(pool)
	created, err := repo.BootstrapAdmin(ctx, "bootstrap-"+suffix+"@example.invalid", "Bootstrap fixture "+suffix, string(hash))
	if err != nil || created.Role != "admin" || created.Status != "active" {
		t.Fatalf("bootstrap failed: role=%q status=%q err=%v", created.Role, created.Status, err)
	}
	if _, err = repo.BootstrapAdmin(ctx, "second-"+suffix+"@example.invalid", "Second bootstrap fixture", string(hash)); !errors.Is(err, app.ErrForbidden) {
		t.Fatalf("second bootstrap not blocked: %v", err)
	}
}

func TestInternalUserManagementAndBootstrapGuardIntegration(t *testing.T) {
	pool, ctx := newAdminRepositoryIntegrationPool(t, "admin_management")
	suffix := uniqueAdminFixtureSuffix(t)
	actorID := insertAdminFixture(t, ctx, pool, suffix, "actor", "admin")
	repo := NewAdminRepository(pool)
	service := app.New(repo)
	actor := adminSession(actorID, "admin")
	created, err := service.CreateInternalUser(ctx, actor, "operator-"+suffix+"@example.invalid", "Production Operator", "Operator-Password-2026!", "production_operator", "127.0.0.1")
	if err != nil {
		t.Fatalf("create operator: %v", err)
	}
	token, _ := insertAdminMFASessionFixture(t, ctx, pool, created.ID, suffix)
	operatorSession, err := service.Authenticate(ctx, token)
	if err != nil {
		t.Fatalf("authenticate operator fixture: %v", err)
	}
	if _, err = service.CreateInternalUser(ctx, operatorSession, "forbidden-"+suffix+"@example.invalid", "Forbidden fixture", "Forbidden-Password-2026!", "admin", "127.0.0.1"); !errors.Is(err, app.ErrForbidden) {
		t.Fatalf("privilege escalation not blocked: %v", err)
	}
	if _, err = service.UpdateInternalUser(ctx, actor, actorID, "quote_viewer", "active", "127.0.0.1"); !errors.Is(err, app.ErrInvalid) {
		t.Fatalf("self demotion not blocked: %v", err)
	}
	if err = service.ResetInternalUserPassword(ctx, actor, created.ID, "New-Operator-Password-2026!", "127.0.0.1"); err != nil {
		t.Fatal("reset isolated operator password:", err)
	}
	if _, err = service.Authenticate(ctx, token); !errors.Is(err, app.ErrUnauthorized) {
		t.Fatalf("password reset did not revoke session: %v", err)
	}
	updated, err := service.UpdateInternalUser(ctx, actor, created.ID, "production_operator", "blocked", "127.0.0.1")
	if err != nil || updated.Status != "blocked" {
		t.Fatalf("block user: status=%q err=%v", updated.Status, err)
	}
	if _, err = service.Authenticate(ctx, token); !errors.Is(err, app.ErrUnauthorized) {
		t.Fatalf("blocked account session remained valid: %v", err)
	}
	hash, err := bcrypt.GenerateFromPassword([]byte("Bootstrap-Password-2026!"), bcrypt.MinCost)
	if err != nil {
		t.Fatal("hash isolated bootstrap fixture password")
	}
	if _, err = repo.BootstrapAdmin(ctx, "bootstrap-"+suffix+"@example.invalid", "Bootstrap fixture", string(hash)); !errors.Is(err, app.ErrForbidden) {
		t.Fatalf("bootstrap guard failed: %v", err)
	}
	var auditCount int
	if err = pool.QueryRow(ctx, `SELECT count(*) FROM admin_audit_events WHERE admin_user_id=$1 AND action LIKE 'admin_user.%'`, actorID).Scan(&auditCount); err != nil || auditCount < 3 {
		t.Fatalf("missing management audit: count=%d err=%v", auditCount, err)
	}
}

func adminSession(id, role string) (session domain.Session) {
	session.UserID, session.Role = id, role
	return
}

func TestAdminAuthenticationAuthorizationAndAuditIntegration(t *testing.T) {
	pool, ctx := newAdminRepositoryIntegrationPool(t, "admin_auth")
	suffix := uniqueAdminFixtureSuffix(t)
	hash, err := bcrypt.GenerateFromPassword([]byte("Integration-Password-2026!"), bcrypt.MinCost)
	if err != nil {
		t.Fatal("hash isolated authentication fixture password")
	}
	email := "admin-auth-" + suffix + "@example.invalid"
	var userID string
	err = pool.QueryRow(ctx, `INSERT INTO admin_users(email,full_name,password_hash,role) VALUES($1,$2,$3,'quote_viewer') RETURNING id::text`, email, "Admin auth fixture "+suffix, string(hash)).Scan(&userID)
	if err != nil {
		t.Fatal("insert isolated authentication fixture:", err)
	}
	repo := NewAdminRepository(pool)
	service := app.New(repo)
	token, csrf := insertAdminMFASessionFixture(t, ctx, pool, userID, suffix)
	session, err := service.Authenticate(ctx, token)
	if err != nil || token == "" || csrf == "" {
		t.Fatalf("authenticate isolated MFA session fixture: %v", err)
	}
	authenticated, err := service.Authenticate(ctx, token)
	if err != nil || authenticated.UserID != userID {
		t.Fatalf("authentication failed: err=%v", err)
	}
	if _, err = service.Authenticate(ctx, "another-users-token"); !errors.Is(err, app.ErrUnauthorized) {
		t.Fatalf("expected isolated unauthorized result, got %v", err)
	}
	if _, err = service.Stats(ctx, session, "127.0.0.1"); err != nil {
		t.Fatalf("stats: %v", err)
	}
	if err = service.StartAnalysis(ctx, session, "ORC-NOT-USED-"+suffix, "127.0.0.1"); !errors.Is(err, app.ErrForbidden) {
		t.Fatalf("quote_viewer should not mutate proposals: %v", err)
	}
	if err = service.Logout(ctx, session, "127.0.0.1"); err != nil {
		t.Fatal("logout isolated session:", err)
	}
	if _, err = service.Authenticate(ctx, token); !errors.Is(err, app.ErrUnauthorized) {
		t.Fatalf("revoked session still valid: %v", err)
	}
	var audits int
	if err = pool.QueryRow(ctx, `SELECT count(*) FROM admin_audit_events WHERE admin_user_id=$1`, userID).Scan(&audits); err != nil || audits < 3 {
		t.Fatalf("expected audit events, count=%d err=%v", audits, err)
	}
}

func TestAdminSessionOperationsSerializeWithRoleChangeAndRevocationPostgreSQL(t *testing.T) {
	if dsn, ok := os.LookupEnv(testpostgres.EnvDatabaseURL); !ok || strings.TrimSpace(dsn) == "" {
		t.Skip("Admin session concurrency requires the dedicated TEST_DATABASE_URL")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	schema, err := testpostgres.CreateSchema(ctx, t, "admin_lock_order")
	if err != nil {
		t.Fatal("create isolated admin lock-order schema:", err)
	}
	if err = schema.ApplyOfficialMigrations(ctx); err != nil {
		t.Fatal("apply official migrations:", err)
	}
	poolA, err := schema.OpenPoolWithApplicationName(ctx, "admin-lock-a")
	if err != nil {
		t.Fatal("open first independent pool:", err)
	}
	poolB, err := schema.OpenPoolWithApplicationName(ctx, "admin-lock-b")
	if err != nil {
		t.Fatal("open second independent pool:", err)
	}
	suffix := uniqueAdminFixtureSuffix(t)
	actorID := insertAdminFixture(t, ctx, poolA, suffix, "lock-actor", "admin")
	targetID := insertAdminFixture(t, ctx, poolA, suffix, "lock-target", "production_operator")
	issueSession := func(pool *pgxpool.Pool, label string) string {
		t.Helper()
		token := "lock-session-" + suffix + "-" + label
		if _, e := pool.Exec(ctx, `INSERT INTO admin_sessions(admin_user_id,token_hash,csrf_token_hash,expires_at,authentication_level) VALUES($1,$2,$3,now()+interval '1 hour','mfa')`, targetID, app.Hash(token), app.Hash("csrf-"+token)); e != nil {
			t.Fatalf("insert isolated MFA session fixture: %v", e)
		}
		return token
	}
	token := issueSession(poolA, "role-change")
	repoA, repoB := NewAdminRepository(poolA), NewAdminRepository(poolB)
	start := make(chan struct{})
	var wg sync.WaitGroup
	results := make(chan error, 2)
	wg.Add(2)
	go func() {
		defer wg.Done()
		<-start
		_, authErr := repoA.GetSession(ctx, app.Hash(token))
		results <- authErr
	}()
	go func() {
		defer wg.Done()
		<-start
		_, updateErr := repoB.UpdateInternalUser(ctx, targetID, "production_manager", "active", actorID)
		results <- updateErr
	}()
	close(start)
	wg.Wait()
	close(results)
	for result := range results {
		if result != nil && !errors.Is(result, app.ErrUnauthorized) {
			t.Fatalf("concurrent authentication/role-change error: %v", result)
		}
	}
	if _, err = repoA.GetSession(ctx, app.Hash(token)); !errors.Is(err, app.ErrUnauthorized) {
		t.Fatalf("role change did not revoke prior-role session: %v", err)
	}

	token = issueSession(poolA, "explicit-revoke")
	sessionID := sessionIDForToken(t, ctx, poolA, app.Hash(token))
	var revokeWG sync.WaitGroup
	revokeStart := make(chan struct{})
	revokeResults := make(chan error, 2)
	revokeWG.Add(2)
	go func() {
		defer revokeWG.Done()
		<-revokeStart
		revokeResults <- repoA.RevokeSession(ctx, sessionID)
	}()
	go func() {
		defer revokeWG.Done()
		<-revokeStart
		revokeResults <- repoB.ResetInternalUserPassword(ctx, targetID, "test-only-password-hash", actorID)
	}()
	close(revokeStart)
	revokeWG.Wait()
	close(revokeResults)
	for result := range revokeResults {
		if result != nil {
			t.Fatalf("concurrent session revoke/password reset: %v", result)
		}
	}
	if _, err = repoA.GetSession(ctx, app.Hash(token)); !errors.Is(err, app.ErrUnauthorized) {
		t.Fatalf("revoked session remained valid after concurrent reset: %v", err)
	}
}

func sessionIDForToken(t *testing.T, ctx context.Context, pool *pgxpool.Pool, tokenHash string) string {
	t.Helper()
	var id string
	if err := pool.QueryRow(ctx, `SELECT id::text FROM admin_sessions WHERE token_hash=$1`, tokenHash).Scan(&id); err != nil {
		t.Fatal("find isolated admin session fixture:", err)
	}
	return id
}
