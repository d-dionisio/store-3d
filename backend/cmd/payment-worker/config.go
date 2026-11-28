package main

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	paymentapp "example.com/loja-3d/backend/internal/application/payment"
	mercadopago "example.com/loja-3d/backend/internal/infrastructure/payment/mercadopago"
	"example.com/loja-3d/backend/internal/infrastructure/postgres"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	workerEnabledEnv = "PAYMENT_WEBHOOK_WORKER_ENABLED"
	workerBatchMax   = 10
)

type workerConfig struct {
	appEnv, token, webhookSecret string
	database                     postgres.Config
	pool                         *pgxpool.Config
	target                       postgres.DatabaseTarget
	worker                       paymentapp.WebhookInboxWorkerConfig
	providerTimeout              time.Duration
	webhookTolerance             time.Duration
}

func loadWorkerConfig(getenv func(string) string) (workerConfig, error) {
	if strings.TrimSpace(getenv(workerEnabledEnv)) != "true" {
		return workerConfig{}, errors.New("payment webhook worker is not explicitly enabled")
	}
	appEnv := strings.TrimSpace(getenv("APP_ENV"))
	if appEnv != "homologation" {
		return workerConfig{}, errors.New("payment webhook worker is restricted to homologation in this release")
	}
	if strings.TrimSpace(getenv("MERCADO_PAGO_ENVIRONMENT")) != "sandbox" {
		return workerConfig{}, errors.New("payment webhook worker requires the explicit Mercado Pago sandbox environment")
	}
	databaseURL := strings.TrimSpace(getenv("PAYMENT_WORKER_DATABASE_URL"))
	if databaseURL == "" {
		return workerConfig{}, errors.New("PAYMENT_WORKER_DATABASE_URL is required; no fallback is available")
	}
	pgConfig, err := pgxpool.ParseConfig(databaseURL)
	if err != nil {
		return workerConfig{}, errors.New("PAYMENT_WORKER_DATABASE_URL is invalid")
	}
	if err := postgres.ValidateRuntimePoolConfig(pgConfig, appEnv, "formo3d_payment_worker"); err != nil {
		return workerConfig{}, errors.New("effective PostgreSQL target is not approved for the payment worker")
	}
	target := postgres.TargetFromPoolConfig(pgConfig)
	dbConfig := postgres.Config{
		DatabaseURL: databaseURL, MaxConns: 2, MinConns: 0,
		ConnectTimeout: 5 * time.Second, MaxConnLifetime: 30 * time.Minute,
		MaxConnIdleTime: 5 * time.Minute, HealthCheckPeriod: time.Minute,
	}
	pgConfig.MaxConns = dbConfig.MaxConns
	pgConfig.MinConns = dbConfig.MinConns
	pgConfig.ConnConfig.ConnectTimeout = dbConfig.ConnectTimeout
	pgConfig.MaxConnLifetime = dbConfig.MaxConnLifetime
	pgConfig.MaxConnIdleTime = dbConfig.MaxConnIdleTime
	pgConfig.HealthCheckPeriod = dbConfig.HealthCheckPeriod

	token := strings.TrimSpace(getenv("MERCADO_PAGO_SANDBOX_ACCESS_TOKEN"))
	secret := strings.TrimSpace(getenv("MERCADO_PAGO_SANDBOX_WEBHOOK_SECRET"))
	if token == "" || secret == "" {
		return workerConfig{}, errors.New("sandbox payment credentials are required")
	}
	providerTimeout, err := positiveDuration(getenv("MERCADO_PAGO_TIMEOUT"), 8*time.Second, "MERCADO_PAGO_TIMEOUT")
	if err != nil {
		return workerConfig{}, err
	}
	tolerance, err := mercadopago.ParseWebhookTolerance(getenv("MERCADO_PAGO_WEBHOOK_SIGNATURE_TOLERANCE"))
	if err != nil {
		return workerConfig{}, errors.New("Mercado Pago webhook signature tolerance is required and must be positive")
	}

	batch, err := positiveInt(getenv("PAYMENT_WEBHOOK_WORKER_BATCH_SIZE"), 1, workerBatchMax)
	if err != nil {
		return workerConfig{}, errors.New("PAYMENT_WEBHOOK_WORKER_BATCH_SIZE must be between 1 and 10")
	}
	concurrency, err := positiveInt(getenv("PAYMENT_WEBHOOK_WORKER_CONCURRENCY"), 1, 4)
	if err != nil || concurrency > batch {
		return workerConfig{}, errors.New("worker concurrency must be between 1 and the configured batch size (maximum 4)")
	}
	poll, err := positiveDuration(getenv("PAYMENT_WEBHOOK_WORKER_POLL_INTERVAL"), time.Second, "PAYMENT_WEBHOOK_WORKER_POLL_INTERVAL")
	if err != nil {
		return workerConfig{}, err
	}
	lease, err := positiveDuration(getenv("PAYMENT_WEBHOOK_WORKER_LEASE_DURATION"), 30*time.Second, "PAYMENT_WEBHOOK_WORKER_LEASE_DURATION")
	if err != nil {
		return workerConfig{}, err
	}
	processTimeout, err := positiveDuration(getenv("PAYMENT_WEBHOOK_WORKER_PROCESS_TIMEOUT"), 20*time.Second, "PAYMENT_WEBHOOK_WORKER_PROCESS_TIMEOUT")
	minimumLease := processTimeout + 5*time.Second
	if err != nil || lease <= minimumLease {
		return workerConfig{}, errors.New("worker lease must cover every claimed processing wave plus safety margin")
	}
	maxAttempts, err := positiveInt(getenv("PAYMENT_WEBHOOK_WORKER_MAX_ATTEMPTS"), 8, 20)
	if err != nil {
		return workerConfig{}, errors.New("PAYMENT_WEBHOOK_WORKER_MAX_ATTEMPTS must be between 1 and 20")
	}
	backoffBase, err := positiveDuration(getenv("PAYMENT_WEBHOOK_WORKER_BACKOFF_BASE"), time.Second, "PAYMENT_WEBHOOK_WORKER_BACKOFF_BASE")
	if err != nil {
		return workerConfig{}, err
	}
	backoffMax, err := positiveDuration(getenv("PAYMENT_WEBHOOK_WORKER_BACKOFF_MAX"), 5*time.Minute, "PAYMENT_WEBHOOK_WORKER_BACKOFF_MAX")
	if err != nil || backoffMax < backoffBase {
		return workerConfig{}, errors.New("worker maximum backoff must be at least its base backoff")
	}
	return workerConfig{
		appEnv: appEnv, token: token, webhookSecret: secret,
		database: dbConfig, pool: pgConfig, target: target,
		providerTimeout: providerTimeout, webhookTolerance: tolerance,
		worker: paymentapp.WebhookInboxWorkerConfig{
			BatchSize: batch, Concurrency: concurrency, PollInterval: poll, LeaseDuration: lease,
			ProcessTimeout: processTimeout, MaxAttempts: maxAttempts,
			BackoffBase: backoffBase, BackoffMax: backoffMax,
		},
	}, nil
}

func positiveDuration(raw string, fallback time.Duration, name string) (time.Duration, error) {
	if strings.TrimSpace(raw) == "" {
		return fallback, nil
	}
	d, err := time.ParseDuration(strings.TrimSpace(raw))
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("%s must be a positive duration", name)
	}
	return d, nil
}

func positiveInt(raw string, fallback, maximum int) (int, error) {
	if strings.TrimSpace(raw) == "" {
		return fallback, nil
	}
	n, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || n < 1 || n > maximum {
		return 0, errors.New("integer configuration is outside its permitted range")
	}
	return n, nil
}

func newProvider(config workerConfig) (*mercadopago.Client, error) {
	return mercadopago.New(
		"https://api.mercadopago.com", config.token, config.webhookSecret,
		&http.Client{Timeout: config.providerTimeout}, config.webhookTolerance,
	)
}
