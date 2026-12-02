package gateway

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestCloudflareAccessVerifierValidatesSignatureIssuerAudienceAndTime(t *testing.T) {
	privateKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1_800_000_000, 0)
	const issuer, audience, keyID = "https://team.cloudflareaccess.com", "synthetic-audience", "test-key"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": []map[string]string{{
			"kid": keyID, "kty": "RSA", "use": "sig", "alg": "RS256",
			"n": base64.RawURLEncoding.EncodeToString(privateKey.N.Bytes()),
			"e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(privateKey.E)).Bytes()),
		}}})
	}))
	defer server.Close()
	verifier := newCloudflareAccessVerifier(issuer, audience, server.URL, server.Client(), func() time.Time { return now })

	valid := signAccessJWT(t, privateKey, keyID, map[string]any{
		"iss": issuer, "aud": []string{"other-aud", audience}, "exp": now.Add(time.Minute).Unix(), "nbf": now.Add(-time.Minute).Unix(),
	})
	if err := verifier.Verify(context.Background(), valid); err != nil {
		t.Fatalf("valid Access assertion rejected: %v", err)
	}

	cases := map[string]map[string]any{
		"wrong issuer":   {"iss": "https://other.cloudflareaccess.com", "aud": audience, "exp": now.Add(time.Minute).Unix()},
		"wrong audience": {"iss": issuer, "aud": "other-aud", "exp": now.Add(time.Minute).Unix()},
		"expired":        {"iss": issuer, "aud": audience, "exp": now.Add(-2 * time.Minute).Unix()},
		"not yet valid":  {"iss": issuer, "aud": audience, "exp": now.Add(time.Minute).Unix(), "nbf": now.Add(2 * time.Minute).Unix()},
		"missing expiry": {"iss": issuer, "aud": audience},
	}
	for name, claims := range cases {
		t.Run(name, func(t *testing.T) {
			if err := verifier.Verify(context.Background(), signAccessJWT(t, privateKey, keyID, claims)); err == nil {
				t.Fatal("invalid Access assertion accepted")
			}
		})
	}

	t.Run("tampered signature", func(t *testing.T) {
		parts := strings.Split(valid, ".")
		parts[2] = base64.RawURLEncoding.EncodeToString([]byte("not a signature"))
		if err := verifier.Verify(context.Background(), strings.Join(parts, ".")); err == nil {
			t.Fatal("tampered signature accepted")
		}
	})
	t.Run("unsupported algorithm", func(t *testing.T) {
		if err := verifier.Verify(context.Background(), signAccessJWTWithAlgorithm(t, privateKey, keyID, "HS256", map[string]any{"iss": issuer, "aud": audience, "exp": now.Add(time.Minute).Unix()})); err == nil {
			t.Fatal("unsupported algorithm accepted")
		}
	})
	t.Run("unknown key id refresh rejected", func(t *testing.T) {
		if err := verifier.Verify(context.Background(), signAccessJWT(t, privateKey, "unknown", map[string]any{"iss": issuer, "aud": audience, "exp": now.Add(time.Minute).Unix()})); err == nil {
			t.Fatal("unknown signing key accepted")
		}
	})
	t.Run("oversized token rejected", func(t *testing.T) {
		if err := verifier.Verify(context.Background(), strings.Repeat("a", maxAccessAssertionBytes+1)); err == nil {
			t.Fatal("oversized assertion accepted")
		}
	})
}

func TestNewCloudflareAccessVerifierRejectsUnsafeConfiguration(t *testing.T) {
	for _, tc := range []struct{ team, audience string }{
		{"", "aud"}, {"team/path", "aud"}, {"team", ""}, {"team", strings.Repeat("a", 513)},
	} {
		if _, err := NewCloudflareAccessVerifier(tc.team, tc.audience, nil); err == nil {
			t.Errorf("accepted team=%q audience length=%d", tc.team, len(tc.audience))
		}
	}
}

func TestUnknownKIDFloodIsSerializedAndBounded(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	var now = time.Unix(1_800_000_000, 0)
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		writeTestJWKS(w, testSigningKey{key: key, kid: "known"})
	}))
	defer server.Close()
	verifier := newCloudflareAccessVerifier("https://team.cloudflareaccess.com", "aud", server.URL, server.Client(), func() time.Time { return now })
	valid := signAccessJWT(t, key, "known", map[string]any{"iss": verifier.issuer, "aud": verifier.audience, "exp": now.Add(time.Hour).Unix()})
	if err := verifier.Verify(context.Background(), valid); err != nil {
		t.Fatalf("initial key fetch failed: %v", err)
	}
	now = now.Add(unknownKIDCooldown + time.Second)

	const attempts = 80
	var wg sync.WaitGroup
	for i := 0; i < attempts; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			kid := "unknown-" + big.NewInt(int64(i)).String()
			token := signAccessJWT(t, key, kid, map[string]any{"iss": verifier.issuer, "aud": verifier.audience, "exp": now.Add(time.Hour).Unix()})
			if verifier.Verify(context.Background(), token) == nil {
				t.Errorf("unknown key %q accepted", kid)
			}
		}(i)
	}
	wg.Wait()
	if got := requests.Load(); got != 2 {
		t.Fatalf("JWKS request count=%d, want initial fetch plus one cooldown refresh", got)
	}
	verifier.refreshMu.Lock()
	negativeCount := len(verifier.negativeKIDs)
	verifier.refreshMu.Unlock()
	if negativeCount > maxNegativeKIDs {
		t.Fatalf("negative cache grew to %d entries", negativeCount)
	}
}

func TestUnknownKIDNegativeCacheExpiresAndLegitimateRotationRefreshes(t *testing.T) {
	key1, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	key2, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1_800_000_000, 0)
	var mu sync.RWMutex
	published := []testSigningKey{{key: key1, kid: "key-1"}}
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		mu.RLock()
		defer mu.RUnlock()
		writeTestJWKS(w, published...)
	}))
	defer server.Close()
	verifier := newCloudflareAccessVerifier("https://team.cloudflareaccess.com", "aud", server.URL, server.Client(), func() time.Time { return now })
	initial := signAccessJWT(t, key1, "key-1", map[string]any{"iss": verifier.issuer, "aud": verifier.audience, "exp": now.Add(time.Hour).Unix()})
	if err := verifier.Verify(context.Background(), initial); err != nil {
		t.Fatalf("initial key rejected: %v", err)
	}

	now = now.Add(unknownKIDCooldown + time.Second)
	unknown := signAccessJWT(t, key1, "rotated-key", map[string]any{"iss": verifier.issuer, "aud": verifier.audience, "exp": now.Add(time.Hour).Unix()})
	if err := verifier.Verify(context.Background(), unknown); err == nil {
		t.Fatal("unknown key unexpectedly accepted")
	}
	if err := verifier.Verify(context.Background(), unknown); err == nil {
		t.Fatal("negative cached key unexpectedly accepted")
	}
	if got := requests.Load(); got != 2 {
		t.Fatalf("negative cache did not suppress refresh: JWKS requests=%d, want 2", got)
	}

	now = now.Add(unknownKIDCacheTTL + time.Second)
	mu.Lock()
	published = append(published, testSigningKey{key: key2, kid: "rotated-key"})
	mu.Unlock()
	rotated := signAccessJWT(t, key2, "rotated-key", map[string]any{"iss": verifier.issuer, "aud": verifier.audience, "exp": now.Add(time.Hour).Unix()})
	if err := verifier.Verify(context.Background(), rotated); err != nil {
		t.Fatalf("legitimate rotation rejected after cooldown: %v", err)
	}
	if got := requests.Load(); got != 3 {
		t.Fatalf("legitimate key rotation did not refresh JWKS: requests=%d", got)
	}

	now = now.Add(keyCacheTTL + time.Second)
	key3, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	published = []testSigningKey{{key: key3, kid: "key-3"}}
	mu.Unlock()
	expiredCacheToken := signAccessJWT(t, key3, "key-3", map[string]any{"iss": verifier.issuer, "aud": verifier.audience, "exp": now.Add(time.Hour).Unix()})
	if err := verifier.Verify(context.Background(), expiredCacheToken); err != nil {
		t.Fatalf("cache-expiry refresh was incorrectly blocked by unknown-kid cooldown: %v", err)
	}
	if got := requests.Load(); got != 4 {
		t.Fatalf("expired cache refresh count=%d, want 4", got)
	}
}

func TestJWKSRefreshFailureAndTimeoutFailClosed(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1_800_000_000, 0)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "unavailable", http.StatusServiceUnavailable)
	}))
	defer server.Close()
	verifier := newCloudflareAccessVerifier("https://team.cloudflareaccess.com", "aud", server.URL, server.Client(), func() time.Time { return now })
	token := signAccessJWT(t, key, "key", map[string]any{"iss": verifier.issuer, "aud": verifier.audience, "exp": now.Add(time.Hour).Unix()})
	if err := verifier.Verify(context.Background(), token); err == nil {
		t.Fatal("token accepted while JWKS endpoint returned an error")
	}

	blockingServer := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() }))
	defer blockingServer.Close()
	timeoutVerifier := newCloudflareAccessVerifier("https://team.cloudflareaccess.com", "aud", blockingServer.URL, blockingServer.Client(), func() time.Time { return now })
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Millisecond)
	defer cancel()
	if err := timeoutVerifier.Verify(ctx, token); err == nil {
		t.Fatal("token accepted when JWKS request timed out")
	}
}

func TestVerifierCapsSuppliedHTTPClientTimeout(t *testing.T) {
	client := &http.Client{}
	verifier, err := NewCloudflareAccessVerifier("team", "aud", client)
	if err != nil {
		t.Fatal(err)
	}
	if verifier.client.Timeout != jwksTimeout {
		t.Fatalf("JWKS HTTP timeout=%s, want %s", verifier.client.Timeout, jwksTimeout)
	}
}

type testSigningKey struct {
	key *rsa.PrivateKey
	kid string
}

func writeTestJWKS(w http.ResponseWriter, keys ...testSigningKey) {
	w.Header().Set("Content-Type", "application/json")
	items := make([]map[string]string, 0, len(keys))
	for _, item := range keys {
		items = append(items, map[string]string{
			"kid": item.kid, "kty": "RSA", "use": "sig", "alg": "RS256",
			"n": base64.RawURLEncoding.EncodeToString(item.key.N.Bytes()),
			"e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(item.key.E)).Bytes()),
		})
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"keys": items})
}

func signAccessJWT(t *testing.T, key *rsa.PrivateKey, kid string, claims map[string]any) string {
	t.Helper()
	return signAccessJWTWithAlgorithm(t, key, kid, "RS256", claims)
}

func signAccessJWTWithAlgorithm(t *testing.T, key *rsa.PrivateKey, kid, algorithm string, claims map[string]any) string {
	t.Helper()
	header, err := json.Marshal(map[string]string{"alg": algorithm, "kid": kid, "typ": "JWT"})
	if err != nil {
		t.Fatal(err)
	}
	payload, err := json.Marshal(claims)
	if err != nil {
		t.Fatal(err)
	}
	encodedHeader := base64.RawURLEncoding.EncodeToString(header)
	encodedPayload := base64.RawURLEncoding.EncodeToString(payload)
	unsigned := encodedHeader + "." + encodedPayload
	digest := sha256.Sum256([]byte(unsigned))
	signature, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, digest[:])
	if err != nil {
		t.Fatal(err)
	}
	return unsigned + "." + base64.RawURLEncoding.EncodeToString(signature)
}
