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
