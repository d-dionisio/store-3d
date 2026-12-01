package privilegetest

import (
	"context"
	"strings"
	"testing"
)

func testDSN(user string) string {
	return "postgres://" + user + ":not-a-real-secret@127.0.0.1:5435/formo3d_privilege_test?sslmode=disable"
}

func TestParseAllPrivilegeTestDSNsAndRoleMapping(t *testing.T) {
	for id, user := range identityUser {
		cfg, err := ParseDSN(testDSN(user), id)
		if err != nil {
			t.Fatalf("identity %d rejected: %v", id, err)
		}
		if cfg.Username() != user || cfg.Identity() != id {
			t.Fatalf("identity mapping mismatch for %s", identityEnv[id])
		}
	}
	if _, ok := IdentityForUsername(identityUser[Setup]); ok {
		t.Fatal("setup login was classified as a runtime identity")
	}
	if id, ok := IdentityForUsername(identityUser[PaymentWorker]); !ok || id != PaymentWorker {
		t.Fatal("runtime username lookup is incorrect")
	}
	if _, ok := IdentityForUsername(identityUser[Integration]); ok {
		t.Fatal("integration role was incorrectly classified as an application runtime")
	}
}

func TestIntegrationIdentityIsSeparateFromRuntimePool(t *testing.T) {
	if _, err := ParseDSN(testDSN(identityUser[Integration]), Integration); err != nil {
		t.Fatal("approved integration identity DSN rejected")
	}
	if _, err := ParseDSN(testDSN(identityUser[Integration]), API); err == nil {
		t.Fatal("integration identity was accepted as API identity")
	}
	if _, err := ParseDSN(testDSN(identityUser[Setup]), Integration); err == nil {
		t.Fatal("setup identity was accepted as integration identity")
	}
	if _, err := OpenRuntimePool(context.Background(), testDSN(identityUser[Integration]), Integration); err == nil {
		t.Fatal("integration identity was accepted by runtime pool opener")
	}
}

func TestDSNAllowlistRejectsUnexpectedTargetAndIdentity(t *testing.T) {
	cases := []struct {
		name, dsn string
		id        Identity
	}{
		{"wrong host", strings.Replace(testDSN(identityUser[API]), "127.0.0.1", "localhost", 1), API},
		{"legacy shared target is not run-scoped", strings.Replace(testDSN(identityUser[API]), ":5435/", ":5434/", 1), API},
		{"wrong database", strings.Replace(testDSN(identityUser[API]), ExpectedDatabase, "loja_3d_test", 1), API},
		{"wrong role", testDSN("formo3d_privilege_admin"), API},
		{"admin is setup only", testDSN(identityUser[Setup]), EmailWorker},
		{"host override", testDSN(identityUser[API]) + "&host=elsewhere", API},
		{"role override", testDSN(identityUser[API]) + "&role=formo3d_owner", API},
		{"wrong search path", testDSN(identityUser[API]) + "&search_path=public,other", API},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ParseDSN(tc.dsn, tc.id); err == nil {
				t.Fatal("unsafe DSN accepted")
			}
		})
	}
}

func TestMissingDSNHasNoFallbackAndSanitizedError(t *testing.T) {
	queried := []string{}
	lookup := func(key string) (string, bool) {
		queried = append(queried, key)
		if key == "DATABASE_URL" {
			return testDSN("formo3d_test"), true
		}
		return "", false
	}
	_, err := ConfigFromLookup(lookup, API)
	if err == nil || !strings.Contains(err.Error(), identityEnv[API]) {
		t.Fatal("missing dedicated DSN was not rejected")
	}
	if len(queried) != 1 || queried[0] != identityEnv[API] {
		t.Fatalf("unexpected environment lookup set: %v", queried)
	}
	if strings.Contains(err.Error(), "not-a-real-secret") {
		t.Fatal("error exposed secret")
	}
}

func TestAdminIdentityAcceptedOnlyForSetup(t *testing.T) {
	if _, err := ParseDSN(testDSN(identityUser[Setup]), Setup); err != nil {
		t.Fatal("setup identity rejected")
	}
	for id := API; id <= EmailWorker; id++ {
		if _, err := ParseDSN(testDSN(identityUser[Setup]), id); err == nil {
			t.Fatalf("setup identity accepted as runtime %d", id)
		}
	}
}

func TestValidateEffectiveServerIdentityAndMigrationState(t *testing.T) {
	if err := ValidateServerIdentity(ExpectedDatabase, identityUser[PaymentWorker], identityUser[PaymentWorker], "public", "public", ExpectedVersionNum, PaymentWorker); err != nil {
		t.Fatal("valid identity rejected")
	}
	for _, tc := range []struct {
		name, db, current, session, schema, path string
		version                                  int
		id                                       Identity
	}{
		{"wrong database", "loja_3d_test", identityUser[API], identityUser[API], "public", "public", ExpectedVersionNum, API},
		{"set role", ExpectedDatabase, "formo3d_owner", identityUser[API], "public", "public", ExpectedVersionNum, API},
		{"wrong session", ExpectedDatabase, identityUser[API], identityUser[Setup], "public", "public", ExpectedVersionNum, API},
		{"wrong schema", ExpectedDatabase, identityUser[API], identityUser[API], "other", "public", ExpectedVersionNum, API},
		{"wrong version", ExpectedDatabase, identityUser[API], identityUser[API], "public", "public", 170005, API},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := ValidateServerIdentity(tc.db, tc.current, tc.session, tc.schema, tc.path, tc.version, tc.id); err == nil {
				t.Fatal("invalid server identity accepted")
			}
		})
	}
	if ValidateMigrationState(31, false) != nil {
		t.Fatal("clean migration 31 rejected")
	}
	if ValidateMigrationState(30, false) == nil || ValidateMigrationState(31, true) == nil {
		t.Fatal("incompatible/dirty migration state accepted")
	}
}
