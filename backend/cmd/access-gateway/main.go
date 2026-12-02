package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"example.com/loja-3d/backend/internal/http/gateway"
)

func main() {
	config, err := loadRuntimeConfig(os.Getenv)
	if err != nil {
		slog.Error("access gateway configuration rejected", "reason", err.Error())
		os.Exit(1)
	}
	publicServer := &http.Server{Addr: config.publicAddress, Handler: gateway.Public(config.gateway), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 20 * time.Second, WriteTimeout: 30 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 32 << 10}
	adminServer := &http.Server{Addr: config.adminAddress, Handler: gateway.Admin(config.gateway), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 20 * time.Second, WriteTimeout: 30 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 32 << 10}
	errorsChannel := make(chan error, 2)
	go func() {
		slog.Info("public gateway listening", "address", config.publicAddress)
		errorsChannel <- publicServer.ListenAndServe()
	}()
	go func() {
		slog.Info("admin gateway listening", "address", config.adminAddress)
		errorsChannel <- adminServer.ListenAndServe()
	}()
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, syscall.SIGINT, syscall.SIGTERM)
	select {
	case <-signals:
	case err = <-errorsChannel:
		if !errors.Is(err, http.ErrServerClosed) {
			slog.Error("gateway stopped", "error", err)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = publicServer.Shutdown(ctx)
	_ = adminServer.Shutdown(ctx)
}
