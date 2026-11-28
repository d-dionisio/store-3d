package postgres

import (
	"context"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	security "example.com/loja-3d/backend/internal/security/auth"
	testpostgres "example.com/loja-3d/backend/internal/testsupport/postgres"
)

func TestIdentityRepositoryIntegration(t *testing.T) {
	if _, ok := os.LookupEnv(testpostgres.EnvDatabaseURL); !ok {
		t.Skip("TEST_DATABASE_URL is not configured")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	t.Cleanup(cancel)
	schema, e := testpostgres.CreateSchema(ctx, t, "identity_repository")
	if e != nil {
		t.Fatalf("create isolated identity schema: %v", e)
	}
	if e = schema.ApplyOfficialMigrations(ctx); e != nil {
		t.Fatalf("apply official migrations to identity schema: %v", e)
	}
	pool, e := schema.OpenPool(ctx)
	if e != nil {
		t.Fatalf("open isolated identity pool: %v", e)
	}
	repo := NewIdentityRepository(pool)
	nonce := time.Now().Format("20060102150405.000000000")
	email := "identity-" + nonce + "@example.com"
	tokenHash := func(value string) string { return security.TokenHash(nonce + "-" + value) }
	passwordHash, e := security.HashPassword("uma passphrase de integracao segura")
	if e != nil {
		t.Fatal(e)
	}
	identity, e := repo.RegisterCustomer(ctx, "Cliente Teste", email, passwordHash, tokenHash("verify-token"), time.Now().Add(time.Hour))
	if e != nil {
		t.Fatal(e)
	}
	if e = repo.ConsumeEmailVerification(ctx, tokenHash("verify-token")); e != nil {
		t.Fatal(e)
	}
	found, e := repo.FindIdentity(ctx, "customer", email)
	if e != nil || !found.EmailVerified {
		t.Fatalf("verified=%v err=%v", found.EmailVerified, e)
	}
	factor, e := repo.UpsertPendingFactor(ctx, "customer", identity.ID, []byte(strings.Repeat("x", 40)), 1)
	if e != nil {
		t.Fatal(e)
	}
	challengeHash := tokenHash("setup-challenge")
	if e = repo.CreateChallenge(ctx, "customer", identity.ID, "customer_mfa_setup", challengeHash, "", "127.0.0.1", "test", time.Now().Add(time.Minute)); e != nil {
		t.Fatal(e)
	}
	session, e := repo.EnableFactorAndSession(ctx, challengeHash, factor.ID, 123, []string{tokenHash("RECOVERY"), tokenHash("CONCURRENT")}, tokenHash("session"), tokenHash("csrf"), "127.0.0.1", "test", time.Now().Add(time.Hour))
	if e != nil || session.ID == "" {
		t.Fatalf("enable err=%v", e)
	}
	if _, e = repo.EnableFactorAndSession(ctx, challengeHash, factor.ID, 124, nil, tokenHash("other"), tokenHash("other-csrf"), "127.0.0.1", "test", time.Now().Add(time.Hour)); e == nil {
		t.Fatal("reused setup challenge accepted")
	}
	loginHash := tokenHash("login-challenge")
	if e = repo.CreateChallenge(ctx, "customer", identity.ID, "customer_mfa_login", tokenHash("stale-password-challenge"), passwordHash+"stale", "127.0.0.1", "test", time.Now().Add(time.Minute)); e == nil {
		t.Fatal("challenge issued after password verifier changed")
	}
	if e = repo.CreateChallenge(ctx, "customer", identity.ID, "customer_mfa_login", loginHash, passwordHash, "127.0.0.1", "test", time.Now().Add(time.Minute)); e != nil {
		t.Fatal(e)
	}
	if _, e = repo.CompleteMFAAndSession(ctx, loginHash, nil, tokenHash("RECOVERY"), tokenHash("session-2"), tokenHash("csrf-2"), "127.0.0.1", "test", time.Now().Add(time.Hour)); e != nil {
		t.Fatal(e)
	}
	secondHash := tokenHash("login-challenge-2")
	_ = repo.CreateChallenge(ctx, "customer", identity.ID, "customer_mfa_login", secondHash, passwordHash, "127.0.0.1", "test", time.Now().Add(time.Minute))
	if _, e = repo.CompleteMFAAndSession(ctx, secondHash, nil, tokenHash("RECOVERY"), tokenHash("session-3"), tokenHash("csrf-3"), "127.0.0.1", "test", time.Now().Add(time.Hour)); e == nil {
		t.Fatal("reused recovery code accepted")
	}
	var successes atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			raw := "concurrent-challenge-" + string(rune('a'+index))
			hash := tokenHash(raw)
			if repo.CreateChallenge(ctx, "customer", identity.ID, "customer_mfa_login", hash, passwordHash, "127.0.0.1", "test", time.Now().Add(time.Minute)) != nil {
				return
			}
			if _, err := repo.CompleteMFAAndSession(ctx, hash, nil, tokenHash("CONCURRENT"), tokenHash(raw+"-session"), tokenHash(raw+"-csrf"), "127.0.0.1", "test", time.Now().Add(time.Hour)); err == nil {
				successes.Add(1)
			}
		}(i)
	}
	wg.Wait()
	if successes.Load() != 1 {
		t.Fatalf("concurrent recovery successes=%d", successes.Load())
	}
	reauthHash := tokenHash("reauth")
	if e = repo.CreateReauthEvidence(ctx, "customer", identity.ID, session.ID, nil, "", reauthHash, time.Now().Add(time.Minute)); e != nil {
		t.Fatal(e)
	}
	if e = repo.ConsumeReauthEvidence(ctx, "customer", session.ID, reauthHash); e != nil {
		t.Fatal(e)
	}
	if e = repo.ConsumeReauthEvidence(ctx, "customer", session.ID, reauthHash); e == nil {
		t.Fatal("reused reauthentication evidence accepted")
	}
	expiredHash := tokenHash("expired-reauth")
	if e = repo.CreateReauthEvidence(ctx, "customer", identity.ID, session.ID, nil, "", expiredHash, time.Now().Add(20*time.Millisecond)); e != nil {
		t.Fatal(e)
	}
	time.Sleep(30 * time.Millisecond)
	if e = repo.ConsumeReauthEvidence(ctx, "customer", session.ID, expiredHash); e == nil {
		t.Fatal("expired reauthentication evidence accepted")
	}
	var allowed atomic.Int32
	wg = sync.WaitGroup{}
	for range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ok, err := repo.AllowRateLimit(ctx, "mfa", tokenHash("rate-subject"), 5, time.Minute)
			if err == nil && ok {
				allowed.Add(1)
			}
		}()
	}
	wg.Wait()
	if allowed.Load() != 5 {
		t.Fatalf("concurrent distributed rate limit allowed=%d", allowed.Load())
	}
}
