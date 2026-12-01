package main

import (
	"strings"
	"testing"
)

func validAPIDatabaseEnvironment() map[string]string {
	return map[string]string{
		apiDatabaseEnv:            "postgres://formo3d_api:secret@127.0.0.1:5433/loja_3d_test?sslmode=disable",
		paymentAPIDatabaseEnv:     "postgres://formo3d_payment_api:secret@127.0.0.1:5433/loja_3d_test?sslmode=disable",
		webhookIngressDatabaseEnv: "postgres://formo3d_webhook_ingress:secret@127.0.0.1:5433/loja_3d_test?sslmode=disable",
	}
}

func TestLoadAPIDatabasesRequiresEachExplicitDSNWithoutFallback(t *testing.T) {
	for _, missing := range []string{apiDatabaseEnv, paymentAPIDatabaseEnv, webhookIngressDatabaseEnv} {
		t.Run(missing, func(t *testing.T) {
			env := validAPIDatabaseEnvironment()
			delete(env, missing)
			_, err := loadAPIDatabases("homologation", func(key string) string { return env[key] })
			if err == nil || !strings.Contains(err.Error(), missing) || strings.Contains(err.Error(), "superuser") {
				t.Fatalf("missing DSN was not safely rejected: %v", err)
			}
		})
	}
}

func TestLoadAPIDatabasesDoesNotUseGeneralURLForFinancialPools(t *testing.T) {
	for _, missing := range []string{paymentAPIDatabaseEnv, webhookIngressDatabaseEnv} {
		env := validAPIDatabaseEnvironment()
		delete(env, missing)
		_, err := loadAPIDatabases("homologation", func(key string) string { return env[key] })
		if err == nil || !strings.Contains(err.Error(), missing) {
			t.Fatalf("%s was silently sourced from another DSN: %v", missing, err)
		}
	}
}

func TestLoadAPIDatabasesValidatesDistinctProcessIdentities(t *testing.T) {
	env := validAPIDatabaseEnvironment()
	databases, err := loadAPIDatabases("homologation", func(key string) string { return env[key] })
	if err != nil {
		t.Fatalf("valid process-specific configuration rejected: %v", err)
	}
	if databases.general.target.User != apiDatabaseRole || databases.payment.target.User != paymentAPIDatabaseRole || databases.webhook.target.User != webhookIngressRole {
		t.Fatalf("process identities were not separated: %+v", []string{databases.general.target.User, databases.payment.target.User, databases.webhook.target.User})
	}
	if databases.general.target.Database != "loja_3d_test" || databases.payment.target.Database != "loja_3d_test" || databases.webhook.target.Database != "loja_3d_test" {
		t.Fatal("homologation configuration escaped the isolated database")
	}
}

func TestLoadAPIDatabasesAcceptsDisposablePrivilegeTargetForAllPools(t *testing.T) {
	env := validAPIDatabaseEnvironment()
	env[apiDatabaseEnv] = "postgres://formo3d_api:secret@127.0.0.1:5434/formo3d_privilege_test?sslmode=disable"
	env[paymentAPIDatabaseEnv] = "postgres://formo3d_payment_api:secret@127.0.0.1:5434/formo3d_privilege_test?sslmode=disable"
	env[webhookIngressDatabaseEnv] = "postgres://formo3d_webhook_ingress:secret@127.0.0.1:5434/formo3d_privilege_test?sslmode=disable"
	databases, err := loadAPIDatabases("homologation", func(key string) string { return env[key] })
	if err != nil {
		t.Fatalf("explicit disposable target rejected: %v", err)
	}
	for _, database := range []namedDatabase{databases.general, databases.payment, databases.webhook} {
		if database.target.Host != "127.0.0.1" || database.target.Port != 5434 || database.target.Database != "formo3d_privilege_test" {
			t.Fatal("pool did not retain the exact disposable target")
		}
	}
}

func TestLoadAPIDatabasesAcceptsOnlyExplicitRunScopedPrivilegeTarget(t *testing.T) {
	env := validAPIDatabaseEnvironment()
	env[apiDatabaseEnv] = "postgres://formo3d_api:secret@127.0.0.1:5435/formo3d_privilege_test?sslmode=disable"
	env[paymentAPIDatabaseEnv] = "postgres://formo3d_payment_api:secret@127.0.0.1:5435/formo3d_privilege_test?sslmode=disable"
	env[webhookIngressDatabaseEnv] = "postgres://formo3d_webhook_ingress:secret@127.0.0.1:5435/formo3d_privilege_test?sslmode=disable"
	databases, err := loadAPIDatabases("homologation", func(key string) string { return env[key] })
	if err != nil {
		t.Fatalf("explicit run-scoped destination rejected: %v", err)
	}
	for _, database := range []namedDatabase{databases.general, databases.payment, databases.webhook} {
		if database.target.Host != "127.0.0.1" || database.target.Port != 5435 || database.target.Database != "formo3d_privilege_test" {
			t.Fatal("pool did not retain the exact UUID-run destination")
		}
	}
	env[webhookIngressDatabaseEnv] = strings.Replace(env[webhookIngressDatabaseEnv], ":5435/", ":5434/", 1)
	if _, err := loadAPIDatabases("homologation", func(key string) string { return env[key] }); err == nil {
		t.Fatal("mixed run-scoped and legacy environments were accepted")
	}
}

func TestLoadAPIDatabasesRejectsWrongRoleTargetAndDoesNotFallBack(t *testing.T) {
	cases := []struct{ name, key, value string }{
		{"wrong role", paymentAPIDatabaseEnv, "postgres://formo3d_api:secret@localhost:5433/loja_3d_test"},
		{"superuser role", webhookIngressDatabaseEnv, "postgres://formo3d_test:secret@localhost:5433/loja_3d_test"},
		{"wrong database", apiDatabaseEnv, "postgres://formo3d_api:secret@localhost:5433/loja_3d"},
		{"wrong port", apiDatabaseEnv, "postgres://formo3d_api:secret@localhost:5432/loja_3d_test"},
		{"external host", apiDatabaseEnv, "postgres://formo3d_api:secret@db.example.invalid:5433/loja_3d_test"},
		{"invalid DSN", apiDatabaseEnv, "postgres://bad"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := validAPIDatabaseEnvironment()
			env[tc.key] = tc.value
			_, err := loadAPIDatabases("homologation", func(key string) string { return env[key] })
			if err == nil {
				t.Fatal("invalid DSN was accepted")
			}
			if strings.Contains(err.Error(), "secret") {
				t.Fatal("error exposed a credential")
			}
		})
	}
}

func TestLoadAPIDatabasesRejectsDifferentDatabasePerResponsibility(t *testing.T) {
	env := validAPIDatabaseEnvironment()
	env[webhookIngressDatabaseEnv] = "postgres://formo3d_webhook_ingress:secret@127.0.0.1:5433/other_test?sslmode=disable"
	if _, err := loadAPIDatabases("development", func(key string) string { return env[key] }); err == nil {
		t.Fatal("process-specific pools targeting different databases were accepted")
	}
}

type closeCounter struct{ calls int }

func (c *closeCounter) Close() { c.calls++ }

func TestPoolSetClosesEveryOpenedConnectionPoolExactlyOnce(t *testing.T) {
	a, b, c := &closeCounter{}, &closeCounter{}, &closeCounter{}
	poolSet{a, b, c}.Close()
	if a.calls != 1 || b.calls != 1 || c.calls != 1 {
		t.Fatalf("pool close counts = %d,%d,%d", a.calls, b.calls, c.calls)
	}
}
