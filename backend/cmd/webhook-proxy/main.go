package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	webhookPath       = "/api/v1/webhooks/mercado-pago"
	maxWebhookBody    = 64 << 10
	maxRateLimitKeys  = 1024
	maxConfiguredRate = 100000
)

type fixedWindowLimiter struct {
	mu       sync.Mutex
	window   time.Time
	requests map[string]int
	limit    int
	now      func() time.Time
}

func newLimiter(limit int) *fixedWindowLimiter {
	return &fixedWindowLimiter{window: time.Now(), requests: make(map[string]int), limit: limit, now: time.Now}
}

func (l *fixedWindowLimiter) allow(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	if now.Sub(l.window) >= time.Minute {
		l.window = now
		clear(l.requests)
	}
	if _, exists := l.requests[key]; !exists && len(l.requests) >= maxRateLimitKeys {
		return false
	}
	if l.requests[key] >= l.limit {
		return false
	}
	l.requests[key]++
	return true
}

func newHandler(upstream *url.URL, perClientLimit, globalLimit int, trustedProxyIP net.IP) http.Handler {
	proxy := &httputil.ReverseProxy{
		Rewrite: func(request *httputil.ProxyRequest) {
			request.SetURL(upstream)
			stripForwardingHeaders(request.Out.Header)
			request.Out.Host = upstream.Host
			request.Out.Header.Del("Authorization")
			request.Out.Header.Del("Cookie")
		},
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, _ error) {
			http.Error(w, "upstream unavailable", http.StatusBadGateway)
		},
	}
	clientLimiter := newLimiter(perClientLimit)
	globalLimiter := newLimiter(globalLimit)

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != webhookPath || r.URL.EscapedPath() != webhookPath {
			http.NotFound(w, r)
			return
		}
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if r.ContentLength > maxWebhookBody {
			http.Error(w, "request too large", http.StatusRequestEntityTooLarge)
			return
		}
		clientIP, status := clientIPForRateLimit(r, trustedProxyIP)
		if status != 0 {
			http.Error(w, http.StatusText(status), status)
			return
		}
		// Charge a per-client bucket first so a client already over its own
		// quota cannot consume the shared safety budget for other senders.
		if !clientLimiter.allow(clientIP) || !globalLimiter.allow("global") {
			http.Error(w, "rate limit exceeded", http.StatusTooManyRequests)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, maxWebhookBody)
		body, readErr := io.ReadAll(r.Body)
		if readErr != nil {
			var tooLarge *http.MaxBytesError
			if errors.As(readErr, &tooLarge) {
				http.Error(w, "request too large", http.StatusRequestEntityTooLarge)
			} else {
				http.Error(w, "invalid request body", http.StatusBadRequest)
			}
			return
		}
		_ = r.Body.Close()
		r.Body = io.NopCloser(bytes.NewReader(body))
		r.ContentLength = int64(len(body))
		proxy.ServeHTTP(w, r)
	})
}

func socketPeerIP(remoteAddr string) string {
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

func clientIPForRateLimit(r *http.Request, trustedProxyIP net.IP) (string, int) {
	peer := net.ParseIP(socketPeerIP(r.RemoteAddr))
	if peer == nil {
		return "", http.StatusBadRequest
	}
	if trustedProxyIP == nil {
		return peer.String(), 0
	}
	if !peer.Equal(trustedProxyIP) {
		return "", http.StatusForbidden
	}
	values := r.Header.Values("X-Forwarded-For")
	if len(values) != 1 || strings.Contains(values[0], ",") || strings.TrimSpace(values[0]) != values[0] {
		return "", http.StatusBadRequest
	}
	client := net.ParseIP(values[0])
	if client == nil || client.IsUnspecified() || client.IsMulticast() {
		return "", http.StatusBadRequest
	}
	return client.String(), 0
}

func stripForwardingHeaders(header http.Header) {
	for name := range header {
		lower := strings.ToLower(name)
		if strings.HasPrefix(lower, "x-forwarded-") || strings.HasPrefix(lower, "cf-access-") || strings.HasPrefix(lower, "x-auth-request-") {
			delete(header, name)
		}
	}
	for _, name := range []string{"Forwarded", "X-Real-IP", "CF-Connecting-IP", "X-Local-Zero-Trust"} {
		header.Del(name)
	}
}

func parseTrustedProxyIP(raw, appEnv string) (net.IP, error) {
	if raw == "" {
		if appEnv == "production" {
			return nil, errors.New("WEBHOOK_PROXY_TRUSTED_PROXY_IP is required in production")
		}
		return nil, nil
	}
	if strings.TrimSpace(raw) != raw {
		return nil, errors.New("trusted proxy IP is invalid")
	}
	ip := net.ParseIP(raw)
	if ip == nil || ip.IsUnspecified() || ip.IsMulticast() || (appEnv == "production" && (!ip.IsPrivate() || ip.IsLoopback())) {
		return nil, errors.New("trusted proxy IP is invalid")
	}
	return ip, nil
}

func main() {
	appEnv := envOrDefault("APP_ENV", "development")
	if appEnv != "development" && appEnv != "homologation" && appEnv != "production" {
		slog.Error("unsupported APP_ENV")
		os.Exit(1)
	}
	trustedProxyIP, err := parseTrustedProxyIP(os.Getenv("WEBHOOK_PROXY_TRUSTED_PROXY_IP"), appEnv)
	if err != nil {
		slog.Error("invalid webhook proxy trust configuration", "error", err)
		os.Exit(1)
	}
	listenHost := envOrDefault("WEBHOOK_PROXY_HOST", "127.0.0.1")
	port := envOrDefault("WEBHOOK_PROXY_PORT", "8090")
	listenAddress, err := parseWebhookListenAddress(listenHost, port, appEnv)
	if err != nil {
		slog.Error("invalid webhook proxy listen address", "error", err)
		os.Exit(1)
	}
	defaultUpstream := "http://127.0.0.1:8080"
	if appEnv == "production" {
		defaultUpstream = "http://api:8080"
	}
	upstream, err := parseWebhookUpstream(envOrDefault("WEBHOOK_PROXY_UPSTREAM", defaultUpstream), appEnv)
	if err != nil {
		slog.Error("invalid webhook proxy configuration", "error", err)
		os.Exit(1)
	}
	perClientLimit, err := parseRateLimit(envOrDefault("WEBHOOK_PROXY_RATE_PER_MINUTE", "60"))
	if err != nil {
		slog.Error("invalid webhook proxy rate limit")
		os.Exit(1)
	}
	globalLimit, err := parseRateLimit(envOrDefault("WEBHOOK_PROXY_GLOBAL_RATE_PER_MINUTE", "600"))
	if err != nil {
		slog.Error("invalid webhook proxy global rate limit")
		os.Exit(1)
	}

	server := &http.Server{
		Addr:              listenAddress,
		Handler:           newHandler(upstream, perClientLimit, globalLimit, trustedProxyIP),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      15 * time.Second,
		IdleTimeout:       30 * time.Second,
	}
	errorsChannel := make(chan error, 1)
	go func() {
		slog.Info("restricted webhook proxy listening", "address", server.Addr, "allowed_path", webhookPath)
		errorsChannel <- server.ListenAndServe()
	}()

	signals := make(chan os.Signal, 1)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(signals)
	select {
	case <-signals:
	case err := <-errorsChannel:
		if !errors.Is(err, http.ErrServerClosed) {
			slog.Error("webhook proxy stopped unexpectedly", "error", err)
			os.Exit(1)
		}
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := server.Shutdown(ctx); err != nil {
		slog.Error("webhook proxy shutdown failed")
		os.Exit(1)
	}
}

func parseRateLimit(raw string) (int, error) {
	limit, err := strconv.Atoi(raw)
	if err != nil || limit < 1 || limit > maxConfiguredRate || strconv.Itoa(limit) != raw {
		return 0, errors.New("rate limit must be between 1 and 100000 per minute")
	}
	return limit, nil
}

func parseLoopbackListenAddress(host, rawPort string) (string, error) {
	return parseWebhookListenAddress(host, rawPort, "development")
}

func parseWebhookListenAddress(host, rawPort, appEnv string) (string, error) {
	ip := net.ParseIP(strings.TrimSpace(host))
	containerBind := appEnv == "production" && host == "0.0.0.0"
	if ip == nil || strings.TrimSpace(host) != host || (!ip.IsLoopback() && !containerBind) {
		return "", errors.New("WEBHOOK_PROXY_HOST may bind container interfaces only in production")
	}
	port, err := strconv.Atoi(rawPort)
	if err != nil || port < 1 || port > 65535 || strconv.Itoa(port) != rawPort {
		return "", errors.New("WEBHOOK_PROXY_PORT must be a valid TCP port")
	}
	return net.JoinHostPort(ip.String(), strconv.Itoa(port)), nil
}

func parseWebhookUpstream(raw, appEnv string) (*url.URL, error) {
	if appEnv == "production" {
		u, err := url.Parse(raw)
		if err == nil && u.Scheme == "http" && strings.EqualFold(u.Hostname(), "api") && u.Port() == "8080" && u.User == nil && u.Path == "" && u.RawPath == "" && u.RawQuery == "" && !u.ForceQuery && u.Fragment == "" && u.Opaque == "" {
			return u, nil
		}
	}
	return parseLoopbackUpstream(raw)
}

func parseLoopbackUpstream(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "http" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return nil, fmt.Errorf("WEBHOOK_PROXY_UPSTREAM must be a plain loopback HTTP origin")
	}
	host := strings.Trim(strings.ToLower(u.Hostname()), "[]")
	ip := net.ParseIP(host)
	if host != "localhost" && (ip == nil || !ip.IsLoopback()) {
		return nil, fmt.Errorf("WEBHOOK_PROXY_UPSTREAM must use localhost or a loopback IP")
	}
	return u, nil
}

func envOrDefault(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}
