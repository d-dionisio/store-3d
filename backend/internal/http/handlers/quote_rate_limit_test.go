package handlers

import (
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

func TestClientIPNormalizesSameIPv4AcrossPorts(t *testing.T) {
	first := httptest.NewRequest("GET", "/", nil)
	first.RemoteAddr = "192.0.2.10:41001"
	second := httptest.NewRequest("GET", "/", nil)
	second.RemoteAddr = "192.0.2.10:52002"

	if gotA, gotB := clientIP(first), clientIP(second); gotA != "192.0.2.10" || gotB != gotA {
		t.Fatalf("normalized client IPs = %q, %q; want same IPv4", gotA, gotB)
	}
}

func TestQuoteIPLimiterSharesQuotaAcrossTCPPorts(t *testing.T) {
	limiter := newQuoteIPLimiter(2, time.Minute)
	for _, remoteAddr := range []string{"192.0.2.10:41001", "192.0.2.10:52002"} {
		r := httptest.NewRequest("POST", "/", nil)
		r.RemoteAddr = remoteAddr
		if !limiter.Allow(clientIP(r)) {
			t.Fatalf("request from %q was rejected within the limit", remoteAddr)
		}
	}
	r := httptest.NewRequest("POST", "/", nil)
	r.RemoteAddr = "192.0.2.10:63003"
	if limiter.Allow(clientIP(r)) {
		t.Fatal("new TCP port bypassed the IP request limit")
	}
}

func TestClientIPSupportsIPv4AndIPv6(t *testing.T) {
	tests := []struct {
		name       string
		remoteAddr string
		want       string
	}{
		{name: "ipv4", remoteAddr: "198.51.100.8:32100", want: "198.51.100.8"},
		{name: "ipv6", remoteAddr: "[2001:db8::5]:32100", want: "2001:db8::5"},
		{name: "ipv4-mapped-ipv6", remoteAddr: "[::ffff:192.0.2.8]:32100", want: "192.0.2.8"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			r := httptest.NewRequest("GET", "/", nil)
			r.RemoteAddr = test.remoteAddr
			if got := clientIP(r); got != test.want {
				t.Fatalf("clientIP() = %q, want %q", got, test.want)
			}
		})
	}
}

func TestClientIPRejectsInvalidRemoteAddress(t *testing.T) {
	for _, remoteAddr := range []string{
		"",
		"not-an-ip:1234",
		"192.0.2.1",
		"2001:db8::1:1234",
		"[2001:db8::1]",
		"192.0.2.1:service",
		"192.0.2.1:0",
		"192.0.2.1:65536",
	} {
		r := httptest.NewRequest("GET", "/", nil)
		r.RemoteAddr = remoteAddr
		if got := clientIP(r); got != "" {
			t.Errorf("clientIP(%q) = %q, want invalid", remoteAddr, got)
		}
	}
	if newQuoteIPLimiter(1, time.Minute).Allow("") {
		t.Fatal("limiter accepted an invalid/empty client IP")
	}
}

func TestQuoteInitiateRejectsInvalidRemoteAddress(t *testing.T) {
	handler := NewQuoteHandler(nil)
	request := httptest.NewRequest("POST", "/api/v1/quotes/uploads", nil)
	request.RemoteAddr = "untrusted-peer"
	response := httptest.NewRecorder()

	handler.Initiate(response, request)
	if response.Code != 429 {
		t.Fatalf("invalid peer address status = %d, want 429", response.Code)
	}
}

func TestQuoteIPLimiterRejectsExcessRequests(t *testing.T) {
	limiter := newQuoteIPLimiter(2, time.Minute)
	if !limiter.Allow("192.0.2.1") || !limiter.Allow("192.0.2.1") {
		t.Fatal("limiter rejected a request within the configured limit")
	}
	if limiter.Allow("192.0.2.1") {
		t.Fatal("limiter accepted a request over the configured limit")
	}
}

func TestQuoteIPLimiterExpiresAndRemovesOldEntries(t *testing.T) {
	limiter := newQuoteIPLimiter(2, time.Minute)
	start := time.Unix(1_800_000_000, 0)
	if !limiter.allowAt("192.0.2.1", start) || !limiter.allowAt("192.0.2.2", start) {
		t.Fatal("failed to add initial IP entries")
	}
	if got := len(limiter.entries); got != 2 {
		t.Fatalf("entry count before expiry = %d, want 2", got)
	}

	if !limiter.allowAt("192.0.2.3", start.Add(2*time.Minute)) {
		t.Fatal("limiter did not admit a new IP after old entries expired")
	}
	if got := len(limiter.entries); got != 1 {
		t.Fatalf("entry count after expiry sweep = %d, want 1", got)
	}
}

func TestQuoteIPLimiterBoundsMapAndFailsClosedAtCapacity(t *testing.T) {
	limiter := newQuoteIPLimiter(2, time.Minute)
	limiter.maxEntries = 2
	start := time.Unix(1_800_000_000, 0)
	if !limiter.allowAt("192.0.2.1", start) || !limiter.allowAt("192.0.2.2", start) {
		t.Fatal("failed to add entries up to capacity")
	}
	if limiter.allowAt("192.0.2.3", start.Add(time.Second)) {
		t.Fatal("limiter evicted an active IP bucket instead of failing closed")
	}
	if got := len(limiter.entries); got != 2 {
		t.Fatalf("entry count at capacity = %d, want 2", got)
	}

	if !limiter.allowAt("192.0.2.3", start.Add(2*time.Minute)) {
		t.Fatal("limiter did not admit a new IP after sweeping expired buckets")
	}
	if got := len(limiter.entries); got != 1 {
		t.Fatalf("entry count after capacity recovery = %d, want 1", got)
	}
}

func TestQuoteIPLimiterConcurrentRequestsRespectLimit(t *testing.T) {
	const limit, requests = 25, 250
	limiter := newQuoteIPLimiter(limit, time.Minute)
	var wg sync.WaitGroup
	var mu sync.Mutex
	accepted := 0
	for i := 0; i < requests; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if limiter.Allow("192.0.2.50") {
				mu.Lock()
				accepted++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if accepted != limit {
		t.Fatalf("accepted %d concurrent requests, want exactly %d", accepted, limit)
	}
}

func TestQuoteIPLimiterIgnoresForwardedHeaders(t *testing.T) {
	limiter := newQuoteIPLimiter(2, time.Minute)
	for _, forwarded := range []string{"203.0.113.1", "198.51.100.9, 203.0.113.8"} {
		r := httptest.NewRequest("POST", "/", nil)
		r.RemoteAddr = "192.0.2.77:41000"
		r.Header.Set("X-Forwarded-For", forwarded)
		r.Header.Set("X-Real-IP", forwarded)
		if !limiter.Allow(clientIP(r)) {
			t.Fatalf("forwarding header %q changed the peer bucket within the limit", forwarded)
		}
	}
	r := httptest.NewRequest("POST", "/", nil)
	r.RemoteAddr = "192.0.2.77:51000"
	r.Header.Set("X-Forwarded-For", "127.0.0.1")
	r.Header.Set("X-Real-IP", "127.0.0.1")
	if limiter.Allow(clientIP(r)) {
		t.Fatal("client-controlled forwarding headers allowed bypassing the peer bucket")
	}
}
