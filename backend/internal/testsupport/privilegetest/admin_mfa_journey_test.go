package privilegetest

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAuthenticateAdminMFAUsesTwoRealHTTPPhases(t *testing.T) {
	var paths []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		body, _ := io.ReadAll(r.Body)
		switch r.URL.Path {
		case "/api/v1/admin/session":
			if r.Method != http.MethodPost || !strings.Contains(string(body), `"password":"synthetic-password"`) {
				t.Errorf("unexpected password phase request")
			}
			w.WriteHeader(http.StatusAccepted)
			_, _ = io.WriteString(w, `{"data":{"challenge_token":"challenge-from-handler"}}`)
		case "/api/v1/admin/session/mfa":
			if r.Method != http.MethodPost || !strings.Contains(string(body), `"challenge_token":"challenge-from-handler"`) || !strings.Contains(string(body), `"code":"123456"`) {
				t.Errorf("unexpected MFA phase request")
			}
			http.SetCookie(w, &http.Cookie{Name: adminSessionCookieName, Value: "session-token-from-handler", Path: "/", MaxAge: 3600, HttpOnly: true})
			_, _ = io.WriteString(w, `{"data":{"csrf_token":"csrf-from-handler"}}`)
		default:
			t.Errorf("unexpected endpoint: %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	session, err := AuthenticateAdminMFA(context.Background(), server.Client(), server.URL, "fixture@example.invalid", "synthetic-password", "123456")
	if err != nil {
		t.Fatal("MFA HTTP journey failed")
	}
	if session.Cookie == nil || session.Cookie.Value != "session-token-from-handler" || session.CSRFToken != "csrf-from-handler" {
		t.Fatalf("handler-issued auth material was not returned")
	}
	if len(paths) != 2 || paths[0] != "/api/v1/admin/session" || paths[1] != "/api/v1/admin/session/mfa" {
		t.Fatalf("unexpected authentication path sequence: %v", paths)
	}
}

type forbiddenHTTPDoer struct{ called bool }

func (d *forbiddenHTTPDoer) Do(*http.Request) (*http.Response, error) {
	d.called = true
	return nil, nil
}

func TestAuthenticateAdminMFARefusesNonLoopbackAndDoesNotSend(t *testing.T) {
	doer := &forbiddenHTTPDoer{}
	_, err := AuthenticateAdminMFA(context.Background(), doer, "https://example.com", "x@example.invalid", "password", "123456")
	if err == nil || doer.called {
		t.Fatalf("non-loopback authentication target was not rejected before send")
	}
}
