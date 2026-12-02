package gateway

import (
	"context"
	"crypto/subtle"
	"errors"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"path"
	"strconv"
	"strings"
)

type Config struct {
	NextUpstream, APIUpstream *url.URL
	PublicHost, AdminHost     string
	PublicPort, AdminPort     string
	ExternalScheme            string
	LocalAccessToken          string
	RequireAccess             bool
	AccessVerifier            AccessTokenVerifier
}

// AccessTokenVerifier verifies a Cloudflare Access assertion cryptographically.
// It deliberately returns no identity data: application authorization remains
// based on the application's own authenticated session and RBAC.
type AccessTokenVerifier interface {
	Verify(context.Context, string) error
}

const maxAccessAssertionBytes = 16 << 10

func ParseUpstream(raw string) (*url.URL, error) {
	u, err := parseUpstreamOrigin(raw)
	if err != nil {
		return nil, errors.New("invalid upstream")
	}
	host, _, err := net.SplitHostPort(u.Host)
	if err != nil || net.ParseIP(host) == nil || !net.ParseIP(host).IsLoopback() {
		return nil, errors.New("upstream must use an explicit loopback IP and port")
	}
	if err := validatePort(u.Port()); err != nil {
		return nil, errors.New("upstream must use an explicit loopback IP and port")
	}
	return u, nil
}

// ParseInternalUpstream permits only the explicitly configured Docker service
// origin passed by the production composition; callers must not derive these
// values from arbitrary request data.
func ParseInternalUpstream(raw, serviceName, servicePort string) (*url.URL, error) {
	u, err := parseUpstreamOrigin(raw)
	if err != nil || !validInternalServiceName(serviceName) || validatePort(servicePort) != nil {
		return nil, errors.New("invalid internal upstream")
	}
	if !strings.EqualFold(u.Hostname(), serviceName) || u.Port() != servicePort {
		return nil, errors.New("upstream is not an authorized internal service origin")
	}
	return u, nil
}

func parseUpstreamOrigin(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "http" || u.Host == "" || u.User != nil || u.Path != "" || u.RawPath != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Opaque != "" {
		return nil, errors.New("invalid upstream origin")
	}
	return u, nil
}

func validInternalServiceName(name string) bool {
	if name == "" || len(name) > 63 || name[0] == '-' || name[len(name)-1] == '-' {
		return false
	}
	for _, char := range name {
		if !(char >= 'a' && char <= 'z' || char >= 'A' && char <= 'Z' || char >= '0' && char <= '9' || char == '-') {
			return false
		}
	}
	return true
}

func validatePort(raw string) error {
	port, err := strconv.Atoi(raw)
	if err != nil || port < 1 || port > 65535 || strconv.Itoa(port) != raw {
		return errors.New("invalid TCP port")
	}
	return nil
}

func proxy(upstream *url.URL, canonicalHost, externalScheme string) http.Handler {
	if canonicalHost == "" {
		canonicalHost = upstream.Host
	}
	p := &httputil.ReverseProxy{
		Rewrite: func(request *httputil.ProxyRequest) {
			request.SetURL(upstream)
			request.SetXForwarded()
			stripUntrustedProxyHeaders(request.Out.Header)
			request.Out.Header.Set("X-Forwarded-Host", canonicalHost)
			if ip := peerIP(request.In.RemoteAddr); ip != "" {
				request.Out.Header.Set("X-Forwarded-For", ip)
			}
			request.Out.Header.Set("X-Forwarded-Proto", effectiveExternalScheme(request.In, externalScheme))
			request.Out.Host = canonicalHost
			request.Out.Header.Del("X-Local-Zero-Trust")
			request.Out.Header.Del("Authorization")
		},
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, _ error) {
			http.Error(w, "upstream unavailable", http.StatusBadGateway)
		},
	}
	return p
}

func stripUntrustedProxyHeaders(header http.Header) {
	for name := range header {
		lower := strings.ToLower(name)
		if strings.HasPrefix(lower, "x-forwarded-") || strings.HasPrefix(lower, "cf-access-") ||
			strings.HasPrefix(lower, "x-auth-request-") {
			delete(header, name)
		}
	}
	for _, name := range []string{
		"Forwarded", "X-Real-IP", "CF-Connecting-IP", "X-Local-Zero-Trust",
		"X-Remote-User", "Remote-User", "X-Authenticated-User", "X-Original-URL", "X-Rewrite-URL",
	} {
		header.Del(name)
	}
}

func normalized(raw string) (string, bool) {
	if raw == "" {
		return "/", true
	}
	if strings.ContainsAny(raw, "\\\x00") {
		return "", false
	}
	current := raw
	for range 3 {
		decoded, err := url.PathUnescape(current)
		if err != nil || strings.ContainsAny(decoded, "\\\x00") {
			return "", false
		}
		if decoded == current {
			break
		}
		current = decoded
	}
	if strings.Contains(current, "%") {
		return "", false
	}
	clean := path.Clean("/" + strings.TrimLeft(current, "/"))
	return clean, true
}

func adminPath(p string) bool {
	return p == "/admin" || strings.HasPrefix(p, "/admin/") || p == "/api/v1/admin" || strings.HasPrefix(p, "/api/v1/admin/")
}
func publicAPIPath(p string) bool {
	exact := map[string]bool{"/api/v1/health": true, "/api/v1/ready": true, "/api/v1/products": true, "/api/v1/categories": true, "/api/v1/editorial-catalogs": true, "/api/v1/quote-options": true}
	if exact[p] {
		return true
	}
	for _, prefix := range []string{"/api/v1/products", "/api/v1/editorial-catalogs", "/api/v1/quote-uploads", "/api/v1/quotes", "/api/v1/customer"} {
		if p == prefix || strings.HasPrefix(p, prefix+"/") {
			return true
		}
	}
	return false
}

func secureHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "same-origin")
		w.Header().Set("X-Frame-Options", "DENY")
		next.ServeHTTP(w, r)
	})
}
func hostAllowed(requestHost, configured, listenerPort string) bool {
	host, port, ok := canonicalRequestHost(requestHost)
	if !ok {
		return false
	}
	if port != "" && port != "80" && port != "443" && port != listenerPort {
		return false
	}
	if configured == "" {
		return true
	}
	configuredHost, _, configuredOK := canonicalRequestHost(configured)
	return configuredOK && strings.EqualFold(host, configuredHost)
}

func canonicalRequestHost(value string) (host, port string, ok bool) {
	if value == "" || strings.TrimSpace(value) != value || strings.ContainsAny(value, "\r\n\x00,/@\\?# \t") {
		return "", "", false
	}
	host = value
	if parsedHost, parsedPort, err := net.SplitHostPort(value); err == nil {
		host, port = parsedHost, parsedPort
		if port == "" {
			return "", "", false
		}
		parsed, parseErr := strconv.Atoi(port)
		if parseErr != nil || parsed < 1 || parsed > 65535 || strconv.Itoa(parsed) != port {
			return "", "", false
		}
	} else if strings.Contains(value, ":") {
		return "", "", false
	}
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	if host == "" {
		return "", "", false
	}
	if net.ParseIP(host) != nil {
		return host, port, true
	}
	if len(host) > 253 {
		return "", "", false
	}
	for _, label := range strings.Split(host, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return "", "", false
		}
		for _, char := range label {
			if !(char >= 'a' && char <= 'z' || char >= '0' && char <= '9' || char == '-') {
				return "", "", false
			}
		}
	}
	return host, port, true
}

func peerIP(remoteAddr string) string {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		return ""
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return ""
	}
	return ip.String()
}

func effectiveExternalScheme(request *http.Request, configured string) string {
	if configured == "https" || configured == "http" {
		return configured
	}
	if request.TLS != nil {
		return "https"
	}
	return "http"
}

func Public(config Config) http.Handler {
	nextProxy := proxy(config.NextUpstream, canonicalUpstreamHost(config.PublicHost, config.NextUpstream), config.ExternalScheme)
	apiProxy := proxy(config.APIUpstream, canonicalUpstreamHost(config.PublicHost, config.APIUpstream), config.ExternalScheme)
	return secureHeaders(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !hostAllowed(r.Host, config.PublicHost, config.PublicPort) {
			http.NotFound(w, r)
			return
		}
		p, ok := normalized(r.URL.EscapedPath())
		if !ok || adminPath(p) {
			http.NotFound(w, r)
			return
		}
		if strings.HasPrefix(p, "/api/") {
			if !publicAPIPath(p) {
				http.NotFound(w, r)
				return
			}
			r.URL.Path, r.URL.RawPath = p, ""
			apiProxy.ServeHTTP(w, r)
			return
		}
		r.URL.Path, r.URL.RawPath = p, ""
		nextProxy.ServeHTTP(w, r)
	}))
}

func canonicalUpstreamHost(configured string, upstream *url.URL) string {
	if configured != "" {
		return configured
	}
	return upstream.Host
}

func Admin(config Config) http.Handler {
	nextProxy := proxy(config.NextUpstream, canonicalUpstreamHost(config.AdminHost, config.NextUpstream), config.ExternalScheme)
	apiProxy := proxy(config.APIUpstream, canonicalUpstreamHost(config.AdminHost, config.APIUpstream), config.ExternalScheme)
	return secureHeaders(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !hostAllowed(r.Host, config.AdminHost, config.AdminPort) {
			http.NotFound(w, r)
			return
		}
		if config.RequireAccess {
			assertions := r.Header.Values("Cf-Access-Jwt-Assertion")
			if len(assertions) != 1 || assertions[0] == "" || len(assertions[0]) > maxAccessAssertionBytes || config.AccessVerifier == nil || config.AccessVerifier.Verify(r.Context(), assertions[0]) != nil {
				http.Error(w, "zero trust access required", http.StatusUnauthorized)
				return
			}
		} else if config.LocalAccessToken != "" {
			if subtle.ConstantTimeCompare([]byte(r.Header.Get("X-Local-Zero-Trust")), []byte(config.LocalAccessToken)) != 1 {
				http.Error(w, "zero trust access required", http.StatusUnauthorized)
				return
			}
		} else {
			// A misconfigured gateway must not expose the administrative surface.
			http.Error(w, "zero trust access is not configured", http.StatusUnauthorized)
			return
		}
		p, ok := normalized(r.URL.EscapedPath())
		if !ok {
			http.NotFound(w, r)
			return
		}
		if p == "/" {
			http.Redirect(w, r, "/admin", http.StatusTemporaryRedirect)
			return
		}
		if p == "/api/v1/admin" || strings.HasPrefix(p, "/api/v1/admin/") {
			r.URL.Path, r.URL.RawPath = p, ""
			apiProxy.ServeHTTP(w, r)
			return
		}
		if p == "/admin" || strings.HasPrefix(p, "/admin/") || strings.HasPrefix(p, "/_next/") || strings.HasPrefix(p, "/images/") || p == "/favicon.ico" {
			r.URL.Path, r.URL.RawPath = p, ""
			nextProxy.ServeHTTP(w, r)
			return
		}
		http.NotFound(w, r)
	}))
}
