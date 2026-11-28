package privilegetest

import (
	"context"
	"encoding/base32"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestInitialAdminJourneyUsesEnrollmentRBACReauthenticationAndRevocationEndpoints(t *testing.T) {
	secret := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString([]byte("12345678901234567890"))
	var paths []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.Method+" "+r.URL.Path)
		switch r.URL.Path {
		case "/api/v1/admin/session":
			if r.Method == http.MethodPost {
				w.WriteHeader(http.StatusAccepted)
				_, _ = io.WriteString(w, `{"data":{"action":"mfa_setup_required","challenge_token":"challenge-secret","setup_secret":"`+secret+`"}}`)
			} else if r.Method == http.MethodDelete {
				assertAdminCookieAndCSRF(t, r, "http-issued-session", "http-issued-csrf")
				w.WriteHeader(http.StatusNoContent)
			} else {
				t.Errorf("unexpected session method = %s", r.Method)
			}
		case "/api/v1/admin/session/mfa":
			if r.Method != http.MethodPost {
				t.Errorf("MFA method = %s", r.Method)
			}
			body, _ := io.ReadAll(r.Body)
			if !strings.Contains(string(body), `"challenge_token":"challenge-secret"`) || !strings.Contains(string(body), `"code":"`) {
				t.Errorf("MFA request did not use handler challenge and generated code")
			}
			http.SetCookie(w, &http.Cookie{Name: adminSessionCookieName, Value: "http-issued-session", Path: "/", HttpOnly: true, MaxAge: 3600})
			_, _ = io.WriteString(w, `{"data":{"csrf_token":"http-issued-csrf","recovery_codes":["recovery-one","recovery-two"]}}`)
		case "/api/v1/admin/security":
			assertAdminCookieAndCSRF(t, r, "http-issued-session", "http-issued-csrf")
			_, _ = io.WriteString(w, `{"data":{"mfa_enabled":true}}`)
		case "/api/v1/admin/users":
			assertAdminCookieAndCSRF(t, r, "http-issued-session", "http-issued-csrf")
			_, _ = io.WriteString(w, `{"data":[]}`)
		case "/api/v1/admin/session/reauthenticate":
			assertAdminCookieAndCSRF(t, r, "http-issued-session", "http-issued-csrf")
			body, _ := io.ReadAll(r.Body)
			if !strings.Contains(string(body), `"recovery_code":"recovery-one"`) {
				t.Errorf("reauthentication did not use a real recovery code")
			}
			_, _ = io.WriteString(w, `{"data":{"reauthentication_token":"reauth-secret"}}`)
		case "/api/v1/admin/security/recovery-codes":
			assertAdminCookieAndCSRF(t, r, "http-issued-session", "http-issued-csrf")
			if r.Header.Get("X-Reauthentication-Token") != "reauth-secret" {
				t.Errorf("reauthentication evidence was not passed to protected mutation")
			}
			w.WriteHeader(http.StatusOK)
		default:
			t.Errorf("unexpected admin journey route %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	result, err := completeInitialAdminMFA(context.Background(), server.Client(), server.URL, "admin@example.invalid", "synthetic-password-never-logged")
	if err != nil {
		t.Fatal("initial admin HTTP journey failed")
	}
	if result.cookie == nil || result.csrf != "http-issued-csrf" {
		t.Fatal("HTTP-issued session or CSRF proof was not retained for the journey")
	}
	want := []string{
		"POST /api/v1/admin/session", "POST /api/v1/admin/session/mfa", "GET /api/v1/admin/security",
		"GET /api/v1/admin/users", "POST /api/v1/admin/session/reauthenticate",
		"POST /api/v1/admin/security/recovery-codes", "DELETE /api/v1/admin/session",
	}
	if strings.Join(paths, "|") != strings.Join(want, "|") {
		t.Fatalf("journey routes = %v", paths)
	}
}

func TestTOTPCodeMatchesRFC6238SHA1Vector(t *testing.T) {
	secret := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString([]byte("12345678901234567890"))
	code, err := totpCode(secret, time.Unix(59, 0))
	if err != nil {
		t.Fatal("TOTP generation failed")
	}
	if code != "287082" {
		t.Fatalf("RFC TOTP vector = %s", code)
	}
}

func TestBootstrapAdminHTTPJourneyFailsClosedBeforeNetworkWithoutValidatedConnections(t *testing.T) {
	client := &forbiddenHTTPDoer{}
	connections := &Connections{}
	run, err := NewRunForExecution(fixtureTestRunID)
	if err != nil {
		t.Fatal(err)
	}
	_, err = connections.BootstrapAdminHTTPJourney(context.Background(), run, client, "http://127.0.0.1:8080")
	if err == nil || client.called {
		t.Fatal("bootstrap proceeded without validated isolated connections")
	}
}

func TestBootstrapAdminHTTPJourneyRejectsExternalRouterBeforeNetwork(t *testing.T) {
	client := &forbiddenHTTPDoer{}
	_, err := completeInitialAdminMFA(context.Background(), client, "https://example.com", "admin@example.invalid", "synthetic-password")
	if err == nil || client.called {
		t.Fatal("non-loopback application endpoint was contacted")
	}
}

func TestInitialAdminJourneyDoesNotFollowRedirects(t *testing.T) {
	redirectTargetCalled := false
	redirectTarget := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { redirectTargetCalled = true }))
	defer redirectTarget.Close()
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, redirectTarget.URL, http.StatusTemporaryRedirect)
	}))
	defer origin.Close()
	_, err := completeInitialAdminMFA(context.Background(), origin.Client(), origin.URL, "admin@example.invalid", "synthetic-password")
	if err == nil || redirectTargetCalled {
		t.Fatal("admin bootstrap followed a redirect or disclosed credentials to another endpoint")
	}
}

func TestBootstrapIdentityAndOneShotPolicyFailClosed(t *testing.T) {
	if !validateBootstrapIdentity(ExpectedDatabase, identityUser[Setup], identityUser[Setup], ExpectedVersionNum, "public") {
		t.Fatal("approved setup identity was rejected")
	}
	for _, identity := range [][5]any{
		{"loja_3d_test", identityUser[Setup], identityUser[Setup], ExpectedVersionNum, "public"},
		{ExpectedDatabase, identityUser[API], identityUser[API], ExpectedVersionNum, "public"},
		{ExpectedDatabase, identityUser[Setup], identityUser[API], ExpectedVersionNum, "public"},
		{ExpectedDatabase, identityUser[Setup], identityUser[Setup], 170000, "public"},
		{ExpectedDatabase, identityUser[Setup], identityUser[Setup], ExpectedVersionNum, "public,other"},
	} {
		if validateBootstrapIdentity(identity[0].(string), identity[1].(string), identity[2].(string), identity[3].(int), identity[4].(string)) {
			t.Fatalf("unapproved bootstrap identity accepted: %#v", identity)
		}
	}
	if !adminBootstrapAllowedForCount(0) {
		t.Fatal("empty database should permit first administrator bootstrap")
	}
	for _, count := range []int{-1, 1, 2, 100} {
		if adminBootstrapAllowedForCount(count) {
			t.Fatalf("bootstrap re-execution with %d administrators was accepted", count)
		}
	}
}

func TestBusinessFixtureBuilderCannotCreateAdministratorDirectly(t *testing.T) {
	run, err := NewRunForExecution(fixtureTestRunID)
	if err != nil {
		t.Fatal(err)
	}
	inserter, err := NewPGXFixtureInserter(run)
	if err != nil {
		t.Fatal(err)
	}
	builder := BusinessFixtureBuilder{Run: run, Setup: &SetupManager{}, Inserter: inserter}
	if _, err := builder.Admin(context.Background()); err == nil {
		t.Fatal("generic admin builder was accepted")
	}
	if _, err := builder.Build(context.Background(), FixtureAdmin); err == nil {
		t.Fatal("generic Build accepted admin fixture")
	}
	if len(run.fixtures[FixtureAdmin]) != 0 {
		t.Fatal("blocked generic builder registered an administrator")
	}
}

func TestRunTracksIdentitySubresourcesOnlyForItsAdminAndBlocksRowCleanup(t *testing.T) {
	run, err := NewRunForExecution(fixtureTestRunID)
	if err != nil {
		t.Fatal(err)
	}
	adminID, err := run.NewFixtureID(FixtureAdmin)
	if err != nil {
		t.Fatal(err)
	}
	sessionID, err := newUUID()
	if err != nil {
		t.Fatal(err)
	}
	if err := run.registerAdminSubresource(FixtureAdminSession, sessionID, adminID); err != nil {
		t.Fatal("run-owned session identifier was rejected")
	}
	if !run.OwnsFixture(OwnedFixture{Kind: FixtureAdminSession, ID: sessionID}) {
		t.Fatal("session identifier was not recorded")
	}
	otherRun, err := NewRun()
	if err != nil {
		t.Fatal(err)
	}
	if err := otherRun.registerAdminSubresource(FixtureAdminSession, sessionID, adminID); err == nil {
		t.Fatal("foreign administrator parent was accepted")
	}
	if _, err := run.CleanupPlan(); err == nil {
		t.Fatal("identity rows requiring disposable database reset were eligible for row cleanup")
	}
}

func assertAdminCookieAndCSRF(t *testing.T, r *http.Request, cookie, csrf string) {
	t.Helper()
	got, err := r.Cookie(adminSessionCookieName)
	if err != nil || got.Value != cookie {
		t.Errorf("handler-issued cookie missing from %s", r.URL.Path)
	}
	if r.Header.Get("X-CSRF-Token") != csrf {
		t.Errorf("handler-issued CSRF missing from %s", r.URL.Path)
	}
}
