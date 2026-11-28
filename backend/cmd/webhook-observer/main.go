// Command webhook-observer is a manually started, in-memory Sandbox experiment
// receiver. It is intentionally separate from the API and payment worker.
package main

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"example.com/loja-3d/backend/internal/webhookobserver"
)

func main() {
	if err := run(); err != nil {
		slog.Error("webhook observer stopped", "error", err.Error())
		os.Exit(1)
	}
}

func run() error {
	if os.Getenv("WEBHOOK_OBSERVER_ENV") != "sandbox" {
		return errors.New("WEBHOOK_OBSERVER_ENV must be sandbox")
	}
	shutdownSignal, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	callbackAddr := envOr("WEBHOOK_OBSERVER_CALLBACK_ADDR", "127.0.0.1:8090")
	controlAddr := envOr("WEBHOOK_OBSERVER_CONTROL_ADDR", "127.0.0.1:8091")
	if !isLoopbackAddress(callbackAddr) || !isLoopbackAddress(controlAddr) || callbackAddr == controlAddr {
		return errors.New("observer listeners must use distinct loopback addresses")
	}
	observer, err := webhookobserver.New(webhookobserver.Config{
		SandboxSecret: os.Getenv("WEBHOOK_OBSERVER_SANDBOX_SECRET"),
		ControlToken:  os.Getenv("WEBHOOK_OBSERVER_CONTROL_TOKEN"),
		MaxRecords:    100,
		MaxBodyBytes:  64 << 10,
	})
	if err != nil {
		return err
	}
	callbackListener, err := net.Listen("tcp", callbackAddr)
	if err != nil {
		return errors.New("could not bind observer callback listener")
	}
	defer callbackListener.Close()
	controlListener, err := net.Listen("tcp", controlAddr)
	if err != nil {
		return errors.New("could not bind observer control listener")
	}
	defer controlListener.Close()

	callbackServer := newServer(observer.WebhookHandler())
	controlServer := newServer(observer.ControlHandler())
	serverErrors := make(chan error, 2)
	go func() { serverErrors <- callbackServer.Serve(callbackListener) }()
	go func() { serverErrors <- controlServer.Serve(controlListener) }()
	slog.Info("sandbox webhook observer ready", "callback_listen", callbackAddr, "control_listen_loopback", controlAddr, "financial_processing", false, "persistence", false)

	select {
	case <-shutdownSignal.Done():
		return shutdownServers(callbackServer, controlServer)
	case err := <-serverErrors:
		if errors.Is(err, http.ErrServerClosed) {
			return shutdownServers(callbackServer, controlServer)
		}
		if shutdownErr := shutdownServers(callbackServer, controlServer); shutdownErr != nil {
			return errors.New("observer HTTP server failed; graceful shutdown was incomplete")
		}
		return errors.New("observer HTTP server failed")
	}
}

func shutdownServers(servers ...*http.Server) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for _, server := range servers {
		if err := server.Shutdown(ctx); err != nil {
			return errors.New("graceful HTTP shutdown failed")
		}
	}
	return nil
}

func newServer(handler http.Handler) *http.Server {
	return &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      10 * time.Second,
		IdleTimeout:       30 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}
}

func isLoopbackAddress(address string) bool {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return false
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func envOr(key, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(key)); value != "" {
		return value
	}
	return fallback
}
