package main

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	paymentapp "example.com/loja-3d/backend/internal/application/payment"
	"example.com/loja-3d/backend/internal/infrastructure/postgres"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type workerRuntime interface {
	Run(context.Context) error
	Close()
}

type databasePool interface {
	QueryRow(context.Context, string, ...any) pgx.Row
	Close()
}

type runningWorker struct {
	pool   *pgxpool.Pool
	worker *paymentapp.WebhookInboxWorker
}

func (r *runningWorker) Run(ctx context.Context) error { return r.worker.Run(ctx) }
func (r *runningWorker) Close()                        { r.pool.Close() }

func main() {
	if err := run(os.Getenv); err != nil {
		slog.Error("payment webhook worker stopped", "reason", err.Error())
		os.Exit(1)
	}
}

func run(getenv func(string) string) error {
	config, err := loadWorkerConfig(getenv)
	if err != nil {
		return err
	}
	provider, err := newProvider(config)
	if err != nil {
		return errors.New("payment webhook worker provider configuration rejected")
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	runtime, err := openRuntime(ctx, config, provider)
	if err != nil {
		return errors.New("payment webhook worker startup failed")
	}
	defer runtime.Close()
	slog.Info("payment webhook worker started",
		"app_env", config.appEnv,
		"database_host", config.target.Host,
		"database_port", config.target.Port,
		"database_name", config.target.Database,
		"database_user", config.target.User,
		"provider_environment", "sandbox",
		"batch_size", config.worker.BatchSize,
		"concurrency", config.worker.Concurrency,
		"max_attempts", config.worker.MaxAttempts,
	)
	if err := runtime.Run(ctx); err != nil && !errors.Is(err, context.Canceled) {
		return errors.New("payment webhook worker run failed")
	}
	slog.Info("payment webhook worker stopped", "reason", "signal_or_context_cancelled")
	return nil
}

func openRuntime(ctx context.Context, config workerConfig, provider paymentapp.WebhookPaymentLookup) (workerRuntime, error) {
	pool, err := postgres.NewPoolWithConfig(ctx, config.database, config.pool)
	if err != nil {
		return nil, errors.New("could not connect to the approved homologation database")
	}
	verifyCtx, cancel := context.WithTimeout(ctx, config.database.ConnectTimeout)
	defer cancel()
	if err := verifyDatabaseIdentity(verifyCtx, pool, config.target); err != nil {
		pool.Close()
		return nil, err
	}
	repository := postgres.NewPaymentRepository(pool)
	processor := paymentapp.NewMercadoPagoWebhookInboxProcessor(provider, repository)
	worker := paymentapp.NewWebhookInboxWorker(repository, processor, config.worker)
	return &runningWorker{pool: pool, worker: worker}, nil
}

func verifyDatabaseIdentity(ctx context.Context, pool databasePool, target postgres.DatabaseTarget) error {
	var database, user string
	var version int
	var migrationVersion sql.NullInt64
	var migrationDirty sql.NullBool
	if err := pool.QueryRow(ctx, `
		SELECT current_database(), current_user,
		       current_setting('server_version_num')::integer,
		       (SELECT version::bigint FROM public.schema_migrations LIMIT 1),
	       (SELECT dirty FROM public.schema_migrations LIMIT 1)
	`).Scan(&database, &user, &version, &migrationVersion, &migrationDirty); err != nil {
		return errors.New("could not verify the connected PostgreSQL identity")
	}
	if err := validateWorkerIdentity(database, user, version, migrationVersion, migrationDirty, target); err != nil {
		return errors.New("connected PostgreSQL identity is outside the approved homologation target")
	}
	return nil
}

func validateWorkerIdentity(database, user string, serverVersion int, migrationVersion sql.NullInt64, migrationDirty sql.NullBool, target postgres.DatabaseTarget) error {
	if user != "formo3d_payment_worker" || target.User != user || database != target.Database ||
		postgres.ValidateHomologationRuntimeTarget(target) != nil || serverVersion < 170000 || serverVersion >= 180000 ||
		!migrationVersion.Valid || !supportedInboxMigrationVersion(migrationVersion.Int64) ||
		!migrationDirty.Valid || migrationDirty.Bool {
		return errors.New("payment worker database identity is not approved")
	}
	return nil
}

func supportedInboxMigrationVersion(version int64) bool {
	return version == 29 || version == 31
}

func runConfigured(ctx context.Context, config workerConfig, open func(context.Context, workerConfig) (workerRuntime, error)) error {
	runtime, err := open(ctx, config)
	if err != nil {
		return err
	}
	defer runtime.Close()
	return runtime.Run(ctx)
}
