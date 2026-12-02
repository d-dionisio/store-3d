package main

import (
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
)

func TestProxyOnlyForwardsTheWebhookRoute(t *testing.T) {
	var calls int
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.Query().Get("data.id") != "ORDER1" || r.Header.Get("X-Signature") != "ts=1,v1=abc" || r.Header.Get("X-Request-Id") != "request-1" {
			t.Errorf("required Mercado Pago metadata was not preserved")
		}
		if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
			t.Errorf("browser credentials reached upstream")
		}
		body, _ := io.ReadAll(r.Body)
		if string(body) != `{"type":"order"}` {
			t.Errorf("unexpected body: %s", body)
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer upstream.Close()
	u, _ := url.Parse(upstream.URL)
	handler := newHandler(u, 10, 100, nil)

	req := httptest.NewRequest(http.MethodPost, webhookPath+"?data.id=ORDER1", strings.NewReader(`{"type":"order"}`))
	req.Header.Set("X-Signature", "ts=1,v1=abc")
	req.Header.Set("X-Request-Id", "request-1")
	req.Header.Set("Authorization", "Bearer must-not-forward")
	req.Header.Set("Cookie", "session=must-not-forward")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, req)
	if response.Code != http.StatusOK || calls != 1 {
		t.Fatalf("status=%d calls=%d", response.Code, calls)
	}

	for _, path := range []string{"/api/v1/health", "/api/v1/admin/quotes", "/api/v1/customer/profile", webhookPath + "/extra"} {
		response = httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest(http.MethodPost, path, nil))
		if response.Code != http.StatusNotFound {
			t.Errorf("path %q: got %d, want 404", path, response.Code)
		}
	}
	if calls != 1 {
		t.Fatalf("blocked routes reached upstream: calls=%d", calls)
	}
}

func TestProxyEnforcesMethodSizeAndRateLimit(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }))
	defer upstream.Close()
	u, _ := url.Parse(upstream.URL)

	handler := newHandler(u, 1, 10, nil)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, webhookPath, nil))
	if response.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET status=%d", response.Code)
	}

	response = httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodPost, webhookPath, strings.NewReader("ok")))
	if response.Code != http.StatusOK {
		t.Fatalf("first POST status=%d", response.Code)
	}
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodPost, webhookPath, strings.NewReader("again")))
	if response.Code != http.StatusTooManyRequests {
		t.Fatalf("rate-limited POST status=%d", response.Code)
	}

	handler = newHandler(u, 10, 100, nil)
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodPost, webhookPath, strings.NewReader(strings.Repeat("x", maxWebhookBody+1))))
	if response.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized POST status=%d", response.Code)
	}
}

func TestWebhookProxyEnforcesChunkedBodyLimit(t *testing.T) {
	var receivedCompleteBody bool
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		receivedCompleteBody = err == nil && len(body) > maxWebhookBody
		w.WriteHeader(http.StatusOK)
	}))
	defer upstream.Close()
	u, _ := url.Parse(upstream.URL)
	handler := newHandler(u, 10, 100, nil)
	request := httptest.NewRequest(http.MethodPost, webhookPath, strings.NewReader(strings.Repeat("x", maxWebhookBody+1)))
	request.ContentLength = -1 // exercise unknown-length/chunked request handling
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code == http.StatusOK || receivedCompleteBody {
		t.Fatalf("oversized chunked body accepted: status=%d complete=%t", response.Code, receivedCompleteBody)
	}
}

func TestWebhookProxyUsesTrustedPeerForwardedIPAndGlobalLimit(t *testing.T) {
	var calls int
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		for _, name := range []string{"X-Forwarded-For", "X-Forwarded-Host", "Forwarded", "CF-Connecting-IP", "Authorization", "Cookie"} {
			if r.Header.Get(name) != "" {
				t.Errorf("untrusted header %s reached webhook backend", name)
			}
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer upstream.Close()
	u, _ := url.Parse(upstream.URL)
	handler := newHandler(u, 1, 2, net.ParseIP("172.28.0.2"))
	makeRequest := func(peer, client string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, webhookPath, strings.NewReader("payload"))
		req.RemoteAddr = peer + ":49152"
		req.Header.Set("X-Forwarded-For", client)
		req.Header.Set("X-Forwarded-Host", "attacker.invalid")
		req.Header.Set("Forwarded", "for=attacker")
		req.Header.Set("CF-Connecting-IP", "198.51.100.9")
		req.Header.Set("Authorization", "Bearer browser-token")
		req.AddCookie(&http.Cookie{Name: "sid", Value: "browser-session"})
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, req)
		return response
	}
	if got := makeRequest("172.28.0.3", "203.0.113.4").Code; got != http.StatusForbidden {
		t.Fatalf("untrusted peer status=%d, want 403", got)
	}
	if got := makeRequest("172.28.0.2", "203.0.113.4").Code; got != http.StatusOK {
		t.Fatalf("trusted peer status=%d, want 200", got)
	}
	if got := makeRequest("172.28.0.2", "203.0.113.4").Code; got != http.StatusTooManyRequests {
		t.Fatalf("per-client limit status=%d, want 429", got)
	}
	if got := makeRequest("172.28.0.2", "198.51.100.5").Code; got != http.StatusOK {
		t.Fatalf("second client status=%d, want 200", got)
	}
	if got := makeRequest("172.28.0.2", "198.51.100.6").Code; got != http.StatusTooManyRequests {
		t.Fatalf("global limit status=%d, want 429", got)
	}
	if calls != 2 {
		t.Fatalf("upstream calls=%d, want 2", calls)
	}
}

func TestTrustedProxyRejectsMalformedForwardedClientAddress(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }))
	defer upstream.Close()
	u, _ := url.Parse(upstream.URL)
	handler := newHandler(u, 10, 20, net.ParseIP("172.28.0.2"))
	for _, value := range []string{"", "203.0.113.1, 198.51.100.2", "not-an-ip", " 203.0.113.1"} {
		req := httptest.NewRequest(http.MethodPost, webhookPath, nil)
		req.RemoteAddr = "172.28.0.2:1234"
		if value != "" {
			req.Header.Set("X-Forwarded-For", value)
		}
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, req)
		if response.Code != http.StatusBadRequest {
			t.Errorf("X-Forwarded-For %q status=%d, want 400", value, response.Code)
		}
	}
}

func TestWebhookRateLimiterBoundsAddressCardinality(t *testing.T) {
	limiter := newLimiter(maxRateLimitKeys + 1)
	for i := 0; i < maxRateLimitKeys; i++ {
		if !limiter.allow(strconv.Itoa(i)) {
			t.Fatalf("key %d unexpectedly denied", i)
		}
	}
	if limiter.allow("new-address") {
		t.Fatal("new address accepted after limiter key cap")
	}
	if len(limiter.requests) != maxRateLimitKeys {
		t.Fatalf("limiter map grew to %d entries", len(limiter.requests))
	}
}

func TestTrustedProxyConfigurationIsFailClosedInProduction(t *testing.T) {
	if _, err := parseTrustedProxyIP("", "production"); err == nil {
		t.Fatal("production accepted missing trusted proxy IP")
	}
	for _, raw := range []string{"0.0.0.0", "127.0.0.1", "198.51.100.4", "172.28.0.2/32", "invalid"} {
		if _, err := parseTrustedProxyIP(raw, "production"); err == nil {
			t.Errorf("production accepted unsafe trusted proxy IP %q", raw)
		}
	}
	if ip, err := parseTrustedProxyIP("172.28.0.2", "production"); err != nil || !ip.Equal(net.ParseIP("172.28.0.2")) {
		t.Fatalf("private trusted proxy rejected: ip=%v err=%v", ip, err)
	}
	if ip, err := parseTrustedProxyIP("", "development"); err != nil || ip != nil {
		t.Fatalf("development should default to socket peer: ip=%v err=%v", ip, err)
	}
}

func TestWebhookRateLimitConfigurationIsBounded(t *testing.T) {
	for _, raw := range []string{"", "0", "-1", "100001", "01", "1x"} {
		if _, err := parseRateLimit(raw); err == nil {
			t.Errorf("accepted invalid rate limit %q", raw)
		}
	}
	for _, raw := range []string{"1", "60", "600", "100000"} {
		if got, err := parseRateLimit(raw); err != nil || got < 1 {
			t.Errorf("rejected valid rate limit %q: %d, %v", raw, got, err)
		}
	}
}

func TestWebhookProxyReturnsBadGatewayWhenUpstreamUnavailable(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	u, _ := url.Parse(upstream.URL)
	upstream.Close()
	handler := newHandler(u, 10, 20, nil)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodPost, webhookPath, strings.NewReader("payload")))
	if response.Code != http.StatusBadGateway {
		t.Fatalf("upstream failure status=%d, want 502", response.Code)
	}
}

func TestUpstreamMustBeLoopback(t *testing.T) {
	for _, raw := range []string{"https://127.0.0.1:8080", "http://example.com", "http://127.0.0.1:8080/path", "http://user:pass@127.0.0.1:8080"} {
		if _, err := parseLoopbackUpstream(raw); err == nil {
			t.Errorf("accepted unsafe upstream %q", raw)
		}
	}
	if _, err := parseLoopbackUpstream("http://127.0.0.1:8080"); err != nil {
		t.Fatalf("rejected loopback upstream: %v", err)
	}
}

func TestWebhookProxyListenerMustBeLoopback(t *testing.T) {
	for _, tc := range []struct {
		host string
		port string
	}{
		{"0.0.0.0", "8090"}, {"192.0.2.10", "8090"}, {"localhost", "8090"}, {"127.0.0.1", "0"},
		{"127.0.0.1", "65536"}, {"127.0.0.1", "8090x"}, {" 127.0.0.1", "8090"},
	} {
		if _, err := parseLoopbackListenAddress(tc.host, tc.port); err == nil {
			t.Errorf("accepted unsafe listen host=%q port=%q", tc.host, tc.port)
		}
	}
	for _, tc := range []struct{ host, port, want string }{
		{"127.0.0.1", "8090", "127.0.0.1:8090"}, {"::1", "8090", "[::1]:8090"},
	} {
		got, err := parseLoopbackListenAddress(tc.host, tc.port)
		if err != nil || got != tc.want {
			t.Errorf("parseLoopbackListenAddress(%q,%q)=(%q,%v), want %q", tc.host, tc.port, got, err, tc.want)
		}
	}
}

func TestWebhookProxyAllowsContainerBindOnlyInProduction(t *testing.T) {
	if got, err := parseWebhookListenAddress("127.0.0.1", "8090", "development"); err != nil || got != "127.0.0.1:8090" {
		t.Fatalf("development loopback = %q, %v", got, err)
	}
	if got, err := parseWebhookListenAddress("0.0.0.0", "8090", "production"); err != nil || got != "0.0.0.0:8090" {
		t.Fatalf("production container bind = %q, %v", got, err)
	}
	for _, tc := range []struct{ host, env string }{
		{"0.0.0.0", "development"}, {"0.0.0.0", "homologation"}, {"192.0.2.10", "production"}, {"::", "production"},
	} {
		if _, err := parseWebhookListenAddress(tc.host, "8090", tc.env); err == nil {
			t.Errorf("accepted bind host=%q APP_ENV=%q", tc.host, tc.env)
		}
	}
}

func TestWebhookProxyProductionUpstreamIsOnlyAuthorizedAPIService(t *testing.T) {
	if _, err := parseWebhookUpstream("http://api:8080", "production"); err != nil {
		t.Fatalf("authorized API service upstream rejected: %v", err)
	}
	for _, raw := range []string{
		"http://attacker:8080", "http://api.example.test:8080", "http://api:8081",
		"http://user:pass@api:8080", "http://api:8080?target=external", "http://api:8080?", "https://api:8080",
	} {
		if _, err := parseWebhookUpstream(raw, "production"); err == nil {
			t.Errorf("accepted unsafe production upstream %q", raw)
		}
	}
	if _, err := parseWebhookUpstream("http://api:8080", "development"); err == nil {
		t.Fatal("Docker service DNS accepted outside production")
	}
	if _, err := parseWebhookUpstream("http://127.0.0.1:8080", "production"); err != nil {
		t.Fatalf("explicit loopback upstream must remain valid: %v", err)
	}
}
