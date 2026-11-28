package privilegetest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
)

const adminSessionCookieName = "loja3d_admin_session"

type HTTPDoer interface {
	Do(*http.Request) (*http.Response, error)
}

// AdminMFASession contains credentials returned by the real login/MFA HTTP
// flow. It is not an application Session and must only be used with requests
// to the same local test server.
type AdminMFASession struct {
	Cookie    *http.Cookie
	CSRFToken string
}

// AuthenticateAdminMFA performs the application's password challenge and MFA
// completion endpoints. It refuses non-loopback URLs, does not log secrets,
// and never constructs an authenticated domain session itself. The MFA code
// must come from the test fixture's real TOTP secret or recovery code.
func AuthenticateAdminMFA(ctx context.Context, client HTTPDoer, baseURL, email, password, code string) (AdminMFASession, error) {
	if client == nil || email == "" || password == "" || code == "" || len(email) > 320 || len(password) > 1024 || len(code) > 128 {
		return AdminMFASession{}, errors.New("admin MFA journey input is invalid")
	}
	base, err := url.Parse(baseURL)
	if err != nil || (base.Scheme != "http" && base.Scheme != "https") || base.User != nil || base.RawQuery != "" || base.Fragment != "" || !loopbackHost(base.Hostname()) {
		return AdminMFASession{}, errors.New("admin MFA journey requires a loopback URL")
	}
	base.Path = strings.TrimRight(base.Path, "/")
	challengeBody, err := json.Marshal(map[string]string{"email": email, "password": password})
	if err != nil {
		return AdminMFASession{}, errors.New("admin login request could not be prepared")
	}
	challengeResponse, err := postJSON(ctx, client, base.String()+"/api/v1/admin/session", challengeBody)
	if err != nil {
		return AdminMFASession{}, errors.New("admin password challenge failed")
	}
	defer challengeResponse.Body.Close()
	if challengeResponse.StatusCode != http.StatusAccepted {
		return AdminMFASession{}, errors.New("admin password challenge was rejected")
	}
	var challenge struct {
		Data struct {
			ChallengeToken string `json:"challenge_token"`
		} `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(challengeResponse.Body, 16<<10)).Decode(&challenge); err != nil || challenge.Data.ChallengeToken == "" {
		return AdminMFASession{}, errors.New("admin password challenge response was invalid")
	}
	completionBody, err := json.Marshal(map[string]string{"challenge_token": challenge.Data.ChallengeToken, "code": code})
	if err != nil {
		return AdminMFASession{}, errors.New("admin MFA request could not be prepared")
	}
	completionResponse, err := postJSON(ctx, client, base.String()+"/api/v1/admin/session/mfa", completionBody)
	if err != nil {
		return AdminMFASession{}, errors.New("admin MFA completion failed")
	}
	defer completionResponse.Body.Close()
	if completionResponse.StatusCode != http.StatusOK {
		return AdminMFASession{}, errors.New("admin MFA completion was rejected")
	}
	var completion struct {
		Data struct {
			CSRFToken string `json:"csrf_token"`
		} `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(completionResponse.Body, 16<<10)).Decode(&completion); err != nil || completion.Data.CSRFToken == "" {
		return AdminMFASession{}, errors.New("admin MFA response was invalid")
	}
	for _, cookie := range completionResponse.Cookies() {
		if cookie.Name == adminSessionCookieName && cookie.Value != "" && cookie.MaxAge >= 0 {
			return AdminMFASession{Cookie: cookie, CSRFToken: completion.Data.CSRFToken}, nil
		}
	}
	return AdminMFASession{}, errors.New("admin MFA response did not establish a session cookie")
}

func postJSON(ctx context.Context, client HTTPDoer, endpoint string, body []byte) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, errors.New("admin authentication request is invalid")
	}
	req.Header.Set("Content-Type", "application/json")
	return client.Do(req)
}

func loopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
