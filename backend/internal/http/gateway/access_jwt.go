package gateway

import (
	"context"
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"
)

const (
	maxJWKSBytes = 1 << 20
	maxJWTBytes  = maxAccessAssertionBytes
	keyCacheTTL  = 10 * time.Minute
	clockSkew    = 60 * time.Second
)

var teamSlugPattern = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`)

// CloudflareAccessVerifier checks the signature, issuer, audience, and time
// claims on a Cloudflare Access JWT. It fetches signing keys only from the
// fixed Cloudflare Access certificate endpoint for the configured team.
type CloudflareAccessVerifier struct {
	issuer   string
	audience string
	keysURL  string
	client   *http.Client
	now      func() time.Time

	mu        sync.RWMutex
	keys      map[string]*rsa.PublicKey
	keysUntil time.Time
	refreshMu sync.Mutex
}

func NewCloudflareAccessVerifier(teamName, audience string, client *http.Client) (*CloudflareAccessVerifier, error) {
	teamName = strings.TrimSpace(teamName)
	audience = strings.TrimSpace(audience)
	if !teamSlugPattern.MatchString(teamName) || audience == "" || len(audience) > 512 || strings.ContainsAny(audience, "\r\n\x00") {
		return nil, errors.New("Cloudflare Access verifier configuration is invalid")
	}
	if client == nil {
		client = &http.Client{Timeout: 5 * time.Second}
	}
	clientCopy := *client
	clientCopy.CheckRedirect = func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }
	return newCloudflareAccessVerifier(
		"https://"+teamName+".cloudflareaccess.com",
		audience,
		"https://"+teamName+".cloudflareaccess.com/cdn-cgi/access/certs",
		&clientCopy,
		time.Now,
	), nil
}

func newCloudflareAccessVerifier(issuer, audience, keysURL string, client *http.Client, now func() time.Time) *CloudflareAccessVerifier {
	return &CloudflareAccessVerifier{issuer: issuer, audience: audience, keysURL: keysURL, client: client, now: now}
}

type accessJWTHeader struct {
	Algorithm string `json:"alg"`
	KeyID     string `json:"kid"`
}

type accessJWTClaims struct {
	Issuer    string          `json:"iss"`
	Audience  json.RawMessage `json:"aud"`
	Expires   json.Number     `json:"exp"`
	NotBefore json.Number     `json:"nbf,omitempty"`
	IssuedAt  json.Number     `json:"iat,omitempty"`
}

type accessJWKS struct {
	Keys []struct {
		KeyID     string `json:"kid"`
		KeyType   string `json:"kty"`
		Use       string `json:"use"`
		Algorithm string `json:"alg"`
		Modulus   string `json:"n"`
		Exponent  string `json:"e"`
	} `json:"keys"`
}

func (v *CloudflareAccessVerifier) Verify(ctx context.Context, token string) error {
	if v == nil || v.client == nil || v.now == nil || len(token) == 0 || len(token) > maxJWTBytes {
		return errors.New("Access assertion is invalid")
	}
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return errors.New("Access assertion is invalid")
	}
	headerBytes, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil || len(headerBytes) > 2048 {
		return errors.New("Access assertion is invalid")
	}
	var header accessJWTHeader
	if json.Unmarshal(headerBytes, &header) != nil || header.Algorithm != "RS256" || header.KeyID == "" || len(header.KeyID) > 256 {
		return errors.New("Access assertion is invalid")
	}
	claimsBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil || len(claimsBytes) > 8192 {
		return errors.New("Access assertion is invalid")
	}
	decoder := json.NewDecoder(strings.NewReader(string(claimsBytes)))
	decoder.UseNumber()
	var claims accessJWTClaims
	if decoder.Decode(&claims) != nil || claims.Issuer != v.issuer || !containsAudience(claims.Audience, v.audience) {
		return errors.New("Access assertion is invalid")
	}
	now := v.now()
	expires, err := claims.Expires.Int64()
	if err != nil || !now.Before(time.Unix(expires, 0).Add(clockSkew)) {
		return errors.New("Access assertion is invalid")
	}
	if claims.NotBefore != "" {
		notBefore, parseErr := claims.NotBefore.Int64()
		if parseErr != nil || now.Add(clockSkew).Before(time.Unix(notBefore, 0)) {
			return errors.New("Access assertion is invalid")
		}
	}
	if claims.IssuedAt != "" {
		issuedAt, parseErr := claims.IssuedAt.Int64()
		if parseErr != nil || now.Add(clockSkew).Before(time.Unix(issuedAt, 0)) {
			return errors.New("Access assertion is invalid")
		}
	}
	signature, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || len(signature) == 0 || len(signature) > 1024 {
		return errors.New("Access assertion is invalid")
	}
	key, err := v.publicKey(ctx, header.KeyID)
	if err != nil {
		return errors.New("Access assertion is invalid")
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if rsa.VerifyPKCS1v15(key, crypto.SHA256, digest[:], signature) != nil {
		return errors.New("Access assertion is invalid")
	}
	return nil
}

func containsAudience(raw json.RawMessage, expected string) bool {
	var single string
	if json.Unmarshal(raw, &single) == nil {
		return subtle.ConstantTimeCompare([]byte(single), []byte(expected)) == 1
	}
	var values []string
	if json.Unmarshal(raw, &values) != nil || len(values) > 32 {
		return false
	}
	for _, value := range values {
		if subtle.ConstantTimeCompare([]byte(value), []byte(expected)) == 1 {
			return true
		}
	}
	return false
}

func (v *CloudflareAccessVerifier) publicKey(ctx context.Context, keyID string) (*rsa.PublicKey, error) {
	v.mu.RLock()
	key := v.keys[keyID]
	valid := key != nil && v.now().Before(v.keysUntil)
	v.mu.RUnlock()
	if valid {
		return key, nil
	}
	if err := v.refreshKeys(ctx, key == nil || !valid); err != nil {
		return nil, err
	}
	v.mu.RLock()
	key = v.keys[keyID]
	v.mu.RUnlock()
	if key == nil {
		return nil, errors.New("Cloudflare Access signing key not found")
	}
	return key, nil
}

func (v *CloudflareAccessVerifier) refreshKeys(ctx context.Context, force bool) error {
	v.refreshMu.Lock()
	defer v.refreshMu.Unlock()
	v.mu.RLock()
	valid := len(v.keys) > 0 && v.now().Before(v.keysUntil)
	v.mu.RUnlock()
	if valid && !force {
		return nil
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, v.keysURL, nil)
	if err != nil {
		return errors.New("Cloudflare Access key request could not be created")
	}
	response, err := v.client.Do(request)
	if err != nil {
		return errors.New("Cloudflare Access signing keys unavailable")
	}
	defer response.Body.Close()
	if response.Request == nil || response.Request.URL.String() != v.keysURL {
		return errors.New("Cloudflare Access signing key endpoint changed unexpectedly")
	}
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("Cloudflare Access signing keys returned status %d", response.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, maxJWKSBytes+1))
	if err != nil || len(body) > maxJWKSBytes {
		return errors.New("Cloudflare Access signing key response is invalid")
	}
	var document accessJWKS
	if json.Unmarshal(body, &document) != nil || len(document.Keys) == 0 || len(document.Keys) > 64 {
		return errors.New("Cloudflare Access signing key response is invalid")
	}
	keys := make(map[string]*rsa.PublicKey, len(document.Keys))
	for _, item := range document.Keys {
		if item.KeyID == "" || len(item.KeyID) > 256 || item.KeyType != "RSA" || (item.Use != "" && item.Use != "sig") || (item.Algorithm != "" && item.Algorithm != "RS256") {
			continue
		}
		parsed, parseErr := parseRSAJWK(item.Modulus, item.Exponent)
		if parseErr == nil {
			keys[item.KeyID] = parsed
		}
	}
	if len(keys) == 0 {
		return errors.New("Cloudflare Access signing key response contains no usable keys")
	}
	v.mu.Lock()
	v.keys = keys
	v.keysUntil = v.now().Add(keyCacheTTL)
	v.mu.Unlock()
	return nil
}

func parseRSAJWK(modulus, exponent string) (*rsa.PublicKey, error) {
	nBytes, err := base64.RawURLEncoding.DecodeString(modulus)
	if err != nil || len(nBytes) < 256 || len(nBytes) > 1024 {
		return nil, errors.New("invalid RSA modulus")
	}
	eBytes, err := base64.RawURLEncoding.DecodeString(exponent)
	if err != nil || len(eBytes) == 0 || len(eBytes) > 4 {
		return nil, errors.New("invalid RSA exponent")
	}
	exponentValue := 0
	for _, value := range eBytes {
		exponentValue = exponentValue<<8 | int(value)
	}
	if exponentValue < 3 || exponentValue%2 == 0 {
		return nil, errors.New("invalid RSA exponent")
	}
	return &rsa.PublicKey{N: new(big.Int).SetBytes(nBytes), E: exponentValue}, nil
}
