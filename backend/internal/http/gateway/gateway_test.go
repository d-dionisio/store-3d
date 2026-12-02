package gateway

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func upstream(t *testing.T, status int) (*url.URL, *httptest.Server) {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(status)
		_, _ = io.WriteString(w, r.URL.Path)
	}))
	u, _ := url.Parse(server.URL)
	return u, server
}
func TestPublicGatewayBlocksAdministrativeSurface(t *testing.T) {
	next, ns := upstream(t, 200)
	defer ns.Close()
	api, as := upstream(t, 204)
	defer as.Close()
	h := Public(Config{NextUpstream: next, APIUpstream: api})
	blocked := []string{"/admin", "/admin/login?next=/", "/api/v1/admin", "/api/v1/admin/users", "/%61dmin", "/api/v1/%61dmin/users", "/api%2fv1%2fadmin", "/api/v1/customer/../admin/users", `/admin\\login`}
	for _, target := range blocked {
		for _, method := range []string{http.MethodGet, http.MethodPost, http.MethodDelete} {
			req := httptest.NewRequest(method, target, nil)
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != http.StatusNotFound {
				t.Errorf("%s %s status=%d", method, target, rec.Code)
			}
		}
	}
	for _, target := range []string{"/", "/produtos", "/checkout", "/minha-conta", "/catalogo/edicao"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, target, nil))
		if rec.Code != 200 {
			t.Errorf("public page %s=%d", target, rec.Code)
		}
	}
	for _, target := range []string{"/api/v1/products", "/api/v1/customer/profile", "/api/v1/quotes/ORC-1"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, target, nil))
		if rec.Code != 204 {
			t.Errorf("public api %s=%d", target, rec.Code)
		}
	}
	for _, target := range []string{"/api/v1/webhooks/mercado-pago", "/api/v1/internal", "/api/v1/payments", "/api/v1/quotes-evil", "/api/v1/customer-evil"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, target, nil))
		if rec.Code != 404 {
			t.Errorf("private api %s=%d", target, rec.Code)
		}
	}
}
func TestAdminGatewayFailsClosedAndAllowlistsRoutes(t *testing.T) {
	next, ns := upstream(t, 200)
	defer ns.Close()
	api, as := upstream(t, 401)
	defer as.Close()
	h := Admin(Config{NextUpstream: next, APIUpstream: api, LocalAccessToken: "test-edge-secret"})
	request := func(method, target, token string) int {
		req := httptest.NewRequest(method, target, nil)
		if token != "" {
			req.Header.Set("X-Local-Zero-Trust", token)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code
	}
	if got := request(http.MethodGet, "/admin", ""); got != 401 {
		t.Fatalf("missing access=%d", got)
	}
	if got := request(http.MethodGet, "/admin", "wrong"); got != 401 {
		t.Fatalf("invalid access=%d", got)
	}
	if got := request(http.MethodGet, "/admin", "test-edge-secret"); got != 200 {
		t.Fatalf("admin page=%d", got)
	}
	if got := request(http.MethodGet, "/api/v1/admin/dashboard", "test-edge-secret"); got != 401 {
		t.Fatalf("internal login must remain required=%d", got)
	}
	for _, target := range []string{"/produtos", "/api/v1/customer/profile", "/api/v1/webhooks/mercado-pago", "/api/v1/admin/../customer/profile"} {
		if got := request(http.MethodGet, target, "test-edge-secret"); got != 404 {
			t.Errorf("route %s=%d", target, got)
		}
	}
}
func TestConfiguredHostCannotBeSpoofed(t *testing.T) {
	next, ns := upstream(t, 200)
	defer ns.Close()
	api, as := upstream(t, 200)
	defer as.Close()
	h := Admin(Config{NextUpstream: next, APIUpstream: api, AdminHost: "admin.localhost", LocalAccessToken: "secret"})
	req := httptest.NewRequest(http.MethodGet, "http://evil.local/admin", nil)
	req.Header.Set("X-Local-Zero-Trust", "secret")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("spoofed host=%d", rec.Code)
	}
}

func TestHostValidationRejectsSpoofedMalformedAndUnexpectedPorts(t *testing.T) {
	tests := []struct {
		name string
		host string
		want bool
	}{
		{name: "canonical hostname", host: "admin.example.test", want: true},
		{name: "case and trailing dot normalize", host: "ADMIN.EXAMPLE.TEST.", want: true},
		{name: "https default port", host: "admin.example.test:443", want: true},
		{name: "http default port", host: "admin.example.test:80", want: true},
		{name: "listener port", host: "admin.example.test:8082", want: true},
		{name: "unexpected port", host: "admin.example.test:8443", want: false},
		{name: "host spoof", host: "evil.example.test", want: false},
		{name: "malformed empty port", host: "admin.example.test:", want: false},
		{name: "malformed nonnumeric port", host: "admin.example.test:https", want: false},
		{name: "untrusted host list", host: "admin.example.test,evil.example.test", want: false},
		{name: "space injection", host: "admin.example.test evil.example.test", want: false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := hostAllowed(test.host, "admin.example.test", "8082"); got != test.want {
				t.Fatalf("hostAllowed(%q)=%t, want %t", test.host, got, test.want)
			}
		})
	}
}

type accessVerifierStub struct {
	want string
	err  error
}

func (v accessVerifierStub) Verify(_ context.Context, token string) error {
	if v.err != nil || token != v.want {
		return errors.New("invalid assertion")
	}
	return nil
}

func TestAdminGatewayRequiresVerifiedAccessAndStripsIdentityHeaders(t *testing.T) {
	var forwarded http.Header
	next := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		forwarded = r.Header.Clone()
		w.WriteHeader(http.StatusOK)
	}))
	defer next.Close()
	nextURL, _ := url.Parse(next.URL)
	api, apiServer := upstream(t, http.StatusOK)
	defer apiServer.Close()
	handler := Admin(Config{
		NextUpstream: nextURL, APIUpstream: api,
		RequireAccess: true, AccessVerifier: accessVerifierStub{want: "signed-valid-token"},
	})

	for _, assertion := range []string{"", "forged-token"} {
		req := httptest.NewRequest(http.MethodGet, "/admin", nil)
		if assertion != "" {
			req.Header.Set("Cf-Access-Jwt-Assertion", assertion)
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("unverified assertion %q returned %d", assertion, rec.Code)
		}
	}
	req := httptest.NewRequest(http.MethodGet, "/admin", nil)
	req.Header.Set("Cf-Access-Jwt-Assertion", "signed-valid-token")
	req.Header.Set("Cf-Access-Authenticated-User-Email", "forged@example.test")
	req.Header.Set("X-Forwarded-User", "forged@example.test")
	req.Header.Set("Authorization", "Bearer browser-token")
	req.AddCookie(&http.Cookie{Name: "admin_session", Value: "session"})
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("valid assertion returned %d", rec.Code)
	}
	for _, header := range []string{"Cf-Access-Jwt-Assertion", "Cf-Access-Authenticated-User-Email", "X-Forwarded-User", "Authorization"} {
		if forwarded.Get(header) != "" {
			t.Errorf("untrusted identity header %s reached Next upstream", header)
		}
	}
	if forwarded.Get("Cookie") == "" {
		t.Fatal("application session cookie must remain available to the application")
	}
}

func TestGatewayRebuildsForwardingHeadersAndCanonicalHost(t *testing.T) {
	var forwarded http.Header
	var forwardedHost string
	upstreamServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		forwarded = r.Header.Clone()
		forwardedHost = r.Host
		w.WriteHeader(http.StatusOK)
	}))
	defer upstreamServer.Close()
	upstreamURL, _ := url.Parse(upstreamServer.URL)
	apiURL, apiServer := upstream(t, http.StatusOK)
	defer apiServer.Close()
	handler := Admin(Config{
		NextUpstream: upstreamURL, APIUpstream: apiURL, AdminHost: "admin.example.test", AdminPort: "8082",
		ExternalScheme: "https", LocalAccessToken: "test-edge-token",
	})
	request := httptest.NewRequest(http.MethodGet, "http://admin.example.test:443/admin", nil)
	request.RemoteAddr = "192.0.2.44:49152"
	request.Header.Set("X-Forwarded-For", "198.51.100.77")
	request.Header.Set("X-Forwarded-Host", "evil.example.test")
	request.Header.Set("X-Forwarded-Proto", "javascript")
	request.Header.Set("X-Forwarded-User", "attacker")
	request.Header.Set("X-Auth-Request-Email", "attacker@example.test")
	request.Header.Set("Forwarded", "host=evil.example.test;proto=http")
	request.Header.Set("X-Real-IP", "198.51.100.77")
	request.Header.Set("CF-Connecting-IP", "198.51.100.77")
	request.Header.Set("Cf-Access-Jwt-Assertion", "forged-edge-assertion")
	request.Header.Set("X-Local-Zero-Trust", "test-edge-token")
	request.AddCookie(&http.Cookie{Name: "admin_session", Value: "legitimate-session"})
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("gateway returned %d", response.Code)
	}
	if forwardedHost != "admin.example.test" {
		t.Errorf("upstream Host=%q, want canonical hostname", forwardedHost)
	}
	if got := forwarded.Get("X-Forwarded-Host"); got != "admin.example.test" {
		t.Errorf("X-Forwarded-Host=%q", got)
	}
	if got := forwarded.Get("X-Forwarded-Proto"); got != "https" {
		t.Errorf("X-Forwarded-Proto=%q", got)
	}
	if got := forwarded.Get("X-Forwarded-For"); got != "192.0.2.44" {
		t.Errorf("X-Forwarded-For=%q", got)
	}
	for _, name := range []string{
		"Forwarded", "X-Real-IP", "CF-Connecting-IP", "X-Forwarded-User", "X-Auth-Request-Email",
		"Cf-Access-Jwt-Assertion", "X-Local-Zero-Trust", "Authorization",
	} {
		if forwarded.Get(name) != "" {
			t.Errorf("untrusted header %s reached upstream", name)
		}
	}
	if forwarded.Get("Cookie") == "" {
		t.Fatal("legitimate application session cookie was removed")
	}
}

func TestAdminGatewayFailsClosedWithoutAnAuthenticationMechanism(t *testing.T) {
	next, ns := upstream(t, http.StatusOK)
	defer ns.Close()
	api, as := upstream(t, http.StatusOK)
	defer as.Close()
	rec := httptest.NewRecorder()
	Admin(Config{NextUpstream: next, APIUpstream: api}).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/admin", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unconfigured admin gateway returned %d", rec.Code)
	}
}
func TestParseUpstreamRequiresLoopbackAndCleanOrigin(t *testing.T) {
	for _, raw := range []string{"https://example.com:8080", "http://api:8080", "http://127.0.0.1", "http://user:pass@127.0.0.1:8080", "http://127.0.0.1:8080?x=y", "http://127.0.0.1:8080?", "http://127.0.0.1:8080#fragment", "http://127.0.0.1:0"} {
		if _, err := ParseUpstream(raw); err == nil {
			t.Errorf("accepted %s", raw)
		}
	}
	if u, err := ParseUpstream("http://127.0.0.1:8080"); err != nil || !strings.Contains(u.Host, "8080") {
		t.Fatalf("loopback rejected: %v", err)
	}
}

func TestParseInternalUpstreamAcceptsOnlyExplicitServiceOrigin(t *testing.T) {
	if _, err := ParseInternalUpstream("http://frontend:3000", "frontend", "3000"); err != nil {
		t.Fatalf("valid internal frontend upstream rejected: %v", err)
	}
	for _, raw := range []string{
		"http://attacker:3000", "http://frontend.example.test:3000", "http://frontend:3001",
		"http://user:pass@frontend:3000", "http://frontend:3000?target=api", "http://frontend:3000#frag",
		"https://frontend:3000", "http://frontend:3000/path",
	} {
		if _, err := ParseInternalUpstream(raw, "frontend", "3000"); err == nil {
			t.Errorf("accepted unauthorized internal upstream %q", raw)
		}
	}
	for _, tc := range []struct{ service, port string }{{"frontend.example", "3000"}, {"frontend", "0"}, {"-frontend", "3000"}} {
		if _, err := ParseInternalUpstream("http://frontend:3000", tc.service, tc.port); err == nil {
			t.Errorf("accepted invalid service allowlist entry %q:%q", tc.service, tc.port)
		}
	}
}
