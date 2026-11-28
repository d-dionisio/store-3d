package privilegetest

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base32"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	securityauth "example.com/loja-3d/backend/internal/security/auth"
)

// AdminBootstrapEvidence contains identifiers and boolean evidence only. It
// deliberately excludes the generated password, MFA secret, recovery codes,
// session cookie, CSRF token, and reauthentication token.
type AdminBootstrapEvidence struct {
	AdminFixture       OwnedFixture
	MFAFactorID        string
	MFAChallengeID     string
	SessionID          string
	ReauthenticationID string
	RecoveryCodeIDs    []string
	MFAEnabled         bool
	RBACChecked        bool
	ReauthOK           bool
	Revoked            bool
	Audited            bool
}

// BootstrapAdminHTTPJourney is the sole authentication-test bootstrap path.
// It creates one synthetic first administrator under the separately validated
// setup identity, then exercises the supplied loopback HTTP server. The server
// must be composed from the application's real NewRootHandler and handlers.
// No application Session, cookie, MFA factor, or token is fabricated here.
func (c *Connections) BootstrapAdminHTTPJourney(ctx context.Context, run *Run, client HTTPDoer, baseURL string) (AdminBootstrapEvidence, error) {
	if c == nil || !c.IdentityValidated() || c.Setup == nil || c.Setup.pool == nil || c.Integration == nil || run == nil || !validUUID.MatchString(run.ID()) {
		return AdminBootstrapEvidence{}, errors.New("validated privilege-test connections and run are required")
	}
	if client == nil || !isLoopbackURL(baseURL) {
		return AdminBootstrapEvidence{}, errors.New("admin bootstrap requires a loopback application HTTP server")
	}
	client, err := noRedirectDoer(client)
	if err != nil {
		return AdminBootstrapEvidence{}, errors.New("admin bootstrap requires an approved redirect-rejecting HTTP client")
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()

	fixtureID, err := run.NewFixtureID(FixtureAdmin)
	if err != nil {
		return AdminBootstrapEvidence{}, errors.New("could not allocate run-owned administrator fixture")
	}
	password, err := randomBootstrapPassword()
	if err != nil {
		run.unown(FixtureAdmin, fixtureID)
		return AdminBootstrapEvidence{}, errors.New("could not prepare synthetic administrator credential")
	}
	passwordHash, err := securityauth.HashPassword(password)
	if err != nil {
		run.unown(FixtureAdmin, fixtureID)
		return AdminBootstrapEvidence{}, errors.New("could not hash synthetic administrator credential")
	}
	email := "privilege-test+" + run.ID() + "@example.invalid"
	if err := c.Setup.bootstrapFirstAdmin(ctx, run.ID(), fixtureID, email, "Synthetic privilege-test administrator", passwordHash); err != nil {
		run.unown(FixtureAdmin, fixtureID)
		return AdminBootstrapEvidence{}, err
	}
	passwordHash = ""

	journey, err := completeInitialAdminMFA(ctx, client, baseURL, email, password)
	password = ""
	if err != nil {
		// Admin rows and append-only audit history are intentionally not deleted.
		// A failed HTTP journey blocks the run; only discarding its whole
		// disposable database is a safe recovery path.
		return AdminBootstrapEvidence{}, errors.New("synthetic administrator HTTP MFA journey failed; disposable run must be blocked")
	}

	evidence, err := c.verifyAdminBootstrap(ctx, run.ID(), fixtureID, journey)
	journey.cookie.Value = ""
	journey.csrf = ""
	journey.reauthHash = ""
	if err != nil {
		return AdminBootstrapEvidence{}, errors.New("synthetic administrator persistence verification failed")
	}
	for _, item := range []OwnedFixture{
		{Kind: FixtureAdminFactor, ID: evidence.MFAFactorID},
		{Kind: FixtureAdminChallenge, ID: evidence.MFAChallengeID},
		{Kind: FixtureAdminSession, ID: evidence.SessionID},
		{Kind: FixtureAdminReauth, ID: evidence.ReauthenticationID},
	} {
		if err := run.registerAdminSubresource(item.Kind, item.ID, fixtureID); err != nil {
			return AdminBootstrapEvidence{}, errors.New("administrator subresource ownership could not be recorded")
		}
	}
	for _, id := range evidence.RecoveryCodeIDs {
		if err := run.registerAdminSubresource(FixtureAdminRecovery, id, fixtureID); err != nil {
			return AdminBootstrapEvidence{}, errors.New("administrator recovery fixture ownership could not be recorded")
		}
	}
	return evidence, nil
}

type adminHTTPSecrets struct {
	cookie     *http.Cookie
	csrf       string
	reauthHash string
}

func (s *SetupManager) bootstrapFirstAdmin(ctx context.Context, runID, adminID, email, name, passwordHash string) error {
	if s == nil || s.pool == nil || !validUUID.MatchString(runID) || !validUUID.MatchString(adminID) || email != "privilege-test+"+runID+"@example.invalid" || len(passwordHash) < 50 {
		return errors.New("one-shot synthetic administrator bootstrap request is invalid")
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return errors.New("could not begin guarded administrator bootstrap")
	}
	defer tx.Rollback(ctx)
	var database, currentUser, sessionUser, searchPath string
	var version int
	if err := tx.QueryRow(ctx, `SELECT current_database(), current_user, session_user,
		current_setting('server_version_num')::int, current_setting('search_path')`).Scan(&database, &currentUser, &sessionUser, &version, &searchPath); err != nil ||
		!validateBootstrapIdentity(database, currentUser, sessionUser, version, searchPath) {
		return errors.New("administrator bootstrap refused: setup connection identity is not authorized")
	}
	// This is the same transaction-level lock used by the legacy one-shot
	// bootstrap path. It serializes all attempts, including concurrent runs.
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(74100321)`); err != nil {
		return errors.New("could not acquire administrator bootstrap lock")
	}
	var count int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM public.admin_users`).Scan(&count); err != nil || !adminBootstrapAllowedForCount(count) {
		return errors.New("administrator bootstrap is closed unless the disposable database has no administrators")
	}
	if _, err := tx.Exec(ctx, `INSERT INTO public.admin_users(id,email,full_name,password_hash,role,status)
		VALUES($1::uuid,$2,$3,$4,'admin','active')`, adminID, email, name, passwordHash); err != nil {
		return errors.New("could not create synthetic first administrator")
	}
	if _, err := tx.Exec(ctx, `INSERT INTO public.admin_audit_events(admin_user_id,action,resource_type,resource_id,outcome,metadata)
		VALUES($1::uuid,'admin.bootstrap','admin_user',$1::text,'success',jsonb_build_object('run_id',$2::text))`, adminID, runID); err != nil {
		return errors.New("could not record synthetic administrator bootstrap evidence")
	}
	if err := tx.Commit(ctx); err != nil {
		return errors.New("could not commit synthetic administrator bootstrap")
	}
	return nil
}

func validateBootstrapIdentity(database, currentUser, sessionUser string, version int, searchPath string) bool {
	return database == ExpectedDatabase && currentUser == identityUser[Setup] && sessionUser == identityUser[Setup] &&
		version == ExpectedVersionNum && searchPath == "public"
}

func adminBootstrapAllowedForCount(count int) bool { return count == 0 }

type initialLoginResponse struct {
	Data struct {
		Action         string `json:"action"`
		ChallengeToken string `json:"challenge_token"`
		SetupSecret    string `json:"setup_secret"`
	} `json:"data"`
}

type initialMFAResponse struct {
	Data struct {
		CSRFToken     string   `json:"csrf_token"`
		RecoveryCodes []string `json:"recovery_codes"`
	} `json:"data"`
}

func completeInitialAdminMFA(ctx context.Context, client HTTPDoer, baseURL, email, password string) (adminHTTPSecrets, error) {
	base, err := url.Parse(baseURL)
	if err != nil || !isLoopbackURL(baseURL) {
		return adminHTTPSecrets{}, errors.New("invalid loopback admin application URL")
	}
	client, err = noRedirectDoer(client)
	if err != nil {
		return adminHTTPSecrets{}, errors.New("admin journey requires a redirect-rejecting HTTP client")
	}
	base.Path = strings.TrimRight(base.Path, "/")
	loginBody, _ := json.Marshal(map[string]string{"email": email, "password": password})
	login, err := postJSON(ctx, client, base.String()+"/api/v1/admin/session", loginBody)
	clearBytes(loginBody)
	if err != nil {
		return adminHTTPSecrets{}, errors.New("initial admin password login request failed")
	}
	defer login.Body.Close()
	if login.StatusCode != http.StatusAccepted {
		return adminHTTPSecrets{}, errors.New("initial admin password login was rejected")
	}
	var challenge initialLoginResponse
	if err := json.NewDecoder(io.LimitReader(login.Body, 16<<10)).Decode(&challenge); err != nil || challenge.Data.Action != "mfa_setup_required" || challenge.Data.ChallengeToken == "" || len(challenge.Data.ChallengeToken) > 512 || challenge.Data.SetupSecret == "" || len(challenge.Data.SetupSecret) > 128 {
		return adminHTTPSecrets{}, errors.New("initial admin MFA enrollment challenge was invalid")
	}
	code, err := totpCode(challenge.Data.SetupSecret, time.Now())
	challenge.Data.SetupSecret = ""
	if err != nil {
		return adminHTTPSecrets{}, errors.New("initial admin MFA secret was invalid")
	}
	completeBody, _ := json.Marshal(map[string]string{"challenge_token": challenge.Data.ChallengeToken, "code": code})
	code = ""
	challenge.Data.ChallengeToken = ""
	complete, err := postJSON(ctx, client, base.String()+"/api/v1/admin/session/mfa", completeBody)
	clearBytes(completeBody)
	if err != nil {
		return adminHTTPSecrets{}, errors.New("initial admin MFA completion request failed")
	}
	defer complete.Body.Close()
	if complete.StatusCode != http.StatusOK {
		return adminHTTPSecrets{}, errors.New("initial admin MFA enrollment was rejected")
	}
	var result initialMFAResponse
	if err := json.NewDecoder(io.LimitReader(complete.Body, 16<<10)).Decode(&result); err != nil || result.Data.CSRFToken == "" || len(result.Data.CSRFToken) > 512 || len(result.Data.RecoveryCodes) < 2 {
		return adminHTTPSecrets{}, errors.New("initial admin MFA response was invalid")
	}
	var cookie *http.Cookie
	for _, candidate := range complete.Cookies() {
		if candidate.Name == adminSessionCookieName && candidate.Value != "" && len(candidate.Value) <= 512 {
			copy := *candidate
			cookie = &copy
			break
		}
	}
	if cookie == nil {
		return adminHTTPSecrets{}, errors.New("initial admin MFA did not issue an application session")
	}
	secrets := adminHTTPSecrets{cookie: cookie, csrf: result.Data.CSRFToken}

	// Exercise authenticated read and RBAC through the actual router, then
	// consume a genuine one-time recovery code for reauthentication and revoke
	// the HTTP-issued session through the application's logout handler.
	securityBody, securityStatus, err := adminRequest(ctx, client, base, http.MethodGet, "/api/v1/admin/security", secrets, "", nil)
	if err != nil || securityStatus != http.StatusOK {
		return adminHTTPSecrets{}, errors.New("authenticated admin security endpoint failed")
	}
	var securityResult struct {
		Data struct {
			MFAEnabled bool `json:"mfa_enabled"`
		} `json:"data"`
	}
	if json.Unmarshal(securityBody, &securityResult) != nil || !securityResult.Data.MFAEnabled {
		return adminHTTPSecrets{}, errors.New("admin MFA state was not confirmed by the application")
	}
	_, usersStatus, err := adminRequest(ctx, client, base, http.MethodGet, "/api/v1/admin/users", secrets, "", nil)
	if err != nil || usersStatus != http.StatusOK {
		return adminHTTPSecrets{}, errors.New("admin RBAC read check failed")
	}
	recoveryCode := result.Data.RecoveryCodes[0]
	for i := range result.Data.RecoveryCodes {
		result.Data.RecoveryCodes[i] = ""
	}
	result.Data.RecoveryCodes = nil
	reauthBody, _ := json.Marshal(map[string]string{"password": password, "recovery_code": recoveryCode})
	recoveryCode = ""
	password = ""
	reauthResponse, reauthStatus, err := adminRequest(ctx, client, base, http.MethodPost, "/api/v1/admin/session/reauthenticate", secrets, "", reauthBody)
	clearBytes(reauthBody)
	if err != nil || reauthStatus != http.StatusOK {
		return adminHTTPSecrets{}, errors.New("admin reauthentication endpoint failed")
	}
	var reauthResult struct {
		Data struct {
			Token string `json:"reauthentication_token"`
		} `json:"data"`
	}
	if json.Unmarshal(reauthResponse, &reauthResult) != nil || reauthResult.Data.Token == "" || len(reauthResult.Data.Token) > 512 {
		clearBytes(reauthResponse)
		return adminHTTPSecrets{}, errors.New("admin reauthentication response was invalid")
	}
	reauthToken := reauthResult.Data.Token
	reauthHash := securityauth.TokenHash(reauthToken)
	reauthResult.Data.Token = ""
	clearBytes(reauthResponse)
	recoveryBody, recoveryStatus, err := adminRequest(ctx, client, base, http.MethodPost, "/api/v1/admin/security/recovery-codes", secrets, reauthToken, nil)
	clearBytes(recoveryBody)
	reauthToken = ""
	if err != nil || recoveryStatus != http.StatusOK {
		return adminHTTPSecrets{}, errors.New("reauthenticated admin mutation was rejected")
	}
	secrets.reauthHash = reauthHash
	_, logoutStatus, err := adminRequest(ctx, client, base, http.MethodDelete, "/api/v1/admin/session", secrets, "", nil)
	if err != nil || logoutStatus != http.StatusNoContent {
		return adminHTTPSecrets{}, errors.New("admin session revocation endpoint failed")
	}
	return secrets, nil
}

func adminRequest(ctx context.Context, client HTTPDoer, base *url.URL, method, path string, secrets adminHTTPSecrets, reauth string, body []byte) ([]byte, int, error) {
	req, err := http.NewRequestWithContext(ctx, method, base.String()+path, bytes.NewReader(body))
	if err != nil {
		return nil, 0, errors.New("admin HTTP request could not be prepared")
	}
	req.Header.Set("Accept", "application/json")
	if len(body) > 0 {
		req.Header.Set("Content-Type", "application/json")
	}
	if secrets.cookie != nil {
		req.AddCookie(secrets.cookie)
	}
	if secrets.csrf != "" {
		req.Header.Set("X-CSRF-Token", secrets.csrf)
	}
	if reauth != "" {
		req.Header.Set("X-Reauthentication-Token", reauth)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, 0, errors.New("admin HTTP request failed")
	}
	defer resp.Body.Close()
	responseBody, err := io.ReadAll(io.LimitReader(resp.Body, 16<<10))
	if err != nil {
		return nil, resp.StatusCode, errors.New("admin HTTP response could not be read")
	}
	return responseBody, resp.StatusCode, nil
}

func noRedirectDoer(doer HTTPDoer) (HTTPDoer, error) {
	client, ok := doer.(*http.Client)
	if !ok || client == nil {
		return nil, errors.New("HTTP client type is not approved")
	}
	copy := *client
	copy.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &copy, nil
}

func (c *Connections) verifyAdminBootstrap(ctx context.Context, runID, adminID string, secrets adminHTTPSecrets) (AdminBootstrapEvidence, error) {
	base := AdminBootstrapEvidence{AdminFixture: OwnedFixture{Kind: FixtureAdmin, ID: adminID}}
	// HTTP requests are performed before this readback. The login-issued cookie
	// is hashed exactly as the identity repository does; only its digest enters SQL.
	if secrets.cookie == nil {
		return AdminBootstrapEvidence{}, errors.New("admin session proof is missing")
	}
	digest := sha256.Sum256([]byte(secrets.cookie.Value))
	tokenHash := hex.EncodeToString(digest[:])
	var role, status, factorID, challengeID, reauthID string
	var mfaEnabled, revoked, reauthConsumed bool
	var sessionID string
	var bootstrapAuditCount, logoutAuditCount int
	var recoveryCodeIDs []string
	query := `SELECT au.role, au.status, COALESCE(f.enabled_at IS NOT NULL,false), s.id::text,
		COALESCE(s.revoked_at IS NOT NULL,false),
		(SELECT count(*) FROM public.admin_audit_events a WHERE a.admin_user_id=au.id AND a.action='admin.bootstrap' AND a.metadata->>'run_id'=$2),
		(SELECT count(*) FROM public.admin_audit_events a WHERE a.admin_user_id=au.id AND a.session_id=s.id AND a.action='admin.logout' AND a.outcome='success'),
		EXISTS (SELECT 1 FROM public.auth_reauthentication_evidence r WHERE r.admin_session_id=s.id AND r.token_hash=$4 AND r.consumed_at IS NOT NULL),
		COALESCE((SELECT f2.id::text FROM public.auth_mfa_factors f2 WHERE f2.admin_user_id=au.id LIMIT 1),''),
		COALESCE((SELECT c.id::text FROM public.auth_challenges c WHERE c.admin_user_id=au.id AND c.purpose='admin_mfa_setup' AND c.consumed_at IS NOT NULL ORDER BY c.created_at DESC LIMIT 1),''),
		COALESCE((SELECT r2.id::text FROM public.auth_reauthentication_evidence r2 WHERE r2.admin_session_id=s.id AND r2.token_hash=$4 AND r2.consumed_at IS NOT NULL LIMIT 1),''),
		COALESCE((SELECT array_agg(rc.id::text) FROM public.auth_recovery_codes rc JOIN public.auth_mfa_factors f3 ON f3.id=rc.factor_id WHERE f3.admin_user_id=au.id),ARRAY[]::text[])
	FROM public.admin_users au
	LEFT JOIN public.auth_mfa_factors f ON f.admin_user_id=au.id
	JOIN public.admin_sessions s ON s.admin_user_id=au.id AND s.token_hash=$3
	WHERE au.id=$1::uuid`
	if secrets.reauthHash == "" {
		return AdminBootstrapEvidence{}, errors.New("consumed reauthentication proof is missing")
	}
	if err := c.Integration.QueryRow(ctx, query, adminID, runID, tokenHash, secrets.reauthHash).Scan(&role, &status, &mfaEnabled, &sessionID, &revoked, &bootstrapAuditCount, &logoutAuditCount, &reauthConsumed, &factorID, &challengeID, &reauthID, &recoveryCodeIDs); err != nil {
		return AdminBootstrapEvidence{}, err
	}
	if role != "admin" || status != "active" || !mfaEnabled || !revoked || !reauthConsumed || bootstrapAuditCount != 1 || logoutAuditCount != 1 ||
		!validUUID.MatchString(sessionID) || !validUUID.MatchString(factorID) || !validUUID.MatchString(challengeID) || !validUUID.MatchString(reauthID) || len(recoveryCodeIDs) == 0 {
		return AdminBootstrapEvidence{}, errors.New("admin bootstrap persistence invariants failed")
	}
	base.SessionID = sessionID
	base.MFAFactorID = factorID
	base.MFAChallengeID = challengeID
	base.ReauthenticationID = reauthID
	base.RecoveryCodeIDs = recoveryCodeIDs
	base.MFAEnabled = mfaEnabled
	base.RBACChecked = true
	base.ReauthOK = true
	base.Revoked = revoked
	base.Audited = true
	return base, nil
}

// randomBootstrapPassword is retained only in process memory for the immediate
// real login/MFA sequence. It is never written to reports, SQL text or logs.
func randomBootstrapPassword() (string, error) {
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(raw[:]), nil
}

func clearBytes(value []byte) {
	for i := range value {
		value[i] = 0
	}
}

func isLoopbackURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.User == nil && u.RawQuery == "" && u.Fragment == "" && loopbackHost(u.Hostname())
}

func totpCode(secret string, now time.Time) (string, error) {
	decoded, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(strings.TrimRight(strings.ToUpper(secret), "="))
	if err != nil || len(decoded) < 10 || len(decoded) > 64 {
		return "", errors.New("invalid test TOTP secret")
	}
	counter := uint64(now.Unix() / 30)
	var message [8]byte
	binary.BigEndian.PutUint64(message[:], counter)
	mac := hmac.New(sha1.New, decoded)
	_, _ = mac.Write(message[:])
	digest := mac.Sum(nil)
	offset := digest[len(digest)-1] & 0x0f
	value := (binary.BigEndian.Uint32(digest[offset:offset+4]) & 0x7fffffff) % 1_000_000
	return fmt.Sprintf("%06d", value), nil
}
