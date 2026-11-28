package main

import (
	"context"
	"errors"

	"example.com/loja-3d/backend/internal/infrastructure/postgres"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	apiDatabaseEnv            = "DATABASE_URL"
	paymentAPIDatabaseEnv     = "PAYMENT_API_DATABASE_URL"
	webhookIngressDatabaseEnv = "WEBHOOK_INGRESS_DATABASE_URL"
	apiDatabaseRole           = "formo3d_api"
	paymentAPIDatabaseRole    = "formo3d_payment_api"
	webhookIngressRole        = "formo3d_webhook_ingress"
)

type namedDatabase struct {
	env, role string
	config    postgres.Config
	pool      *pgxpool.Config
	target    postgres.DatabaseTarget
}

type apiDatabases struct {
	general, payment, webhook namedDatabase
}

func loadAPIDatabases(appEnv string, getenv func(string) string) (apiDatabases, error) {
	if getenv == nil {
		return apiDatabases{}, errors.New("database environment lookup is unavailable")
	}
	general, err := prepareNamedDatabase(appEnv, apiDatabaseEnv, apiDatabaseRole, getenv)
	if err != nil {
		return apiDatabases{}, err
	}
	payment, err := prepareNamedDatabase(appEnv, paymentAPIDatabaseEnv, paymentAPIDatabaseRole, getenv)
	if err != nil {
		return apiDatabases{}, err
	}
	webhook, err := prepareNamedDatabase(appEnv, webhookIngressDatabaseEnv, webhookIngressRole, getenv)
	if err != nil {
		return apiDatabases{}, err
	}
	if general.target.Host != payment.target.Host || general.target.Port != payment.target.Port || general.target.Database != payment.target.Database ||
		general.target.Host != webhook.target.Host || general.target.Port != webhook.target.Port || general.target.Database != webhook.target.Database {
		return apiDatabases{}, errors.New("API database pools must target the same approved database endpoint")
	}
	return apiDatabases{general: general, payment: payment, webhook: webhook}, nil
}

func prepareNamedDatabase(appEnv, dsnEnv, role string, getenv func(string) string) (namedDatabase, error) {
	config, err := postgres.LoadConfigFromLookup(dsnEnv, getenv)
	if err != nil {
		return namedDatabase{}, err
	}
	poolConfig, err := postgres.BuildPoolConfig(config)
	if err != nil {
		return namedDatabase{}, errors.New("database configuration is invalid")
	}
	if err = postgres.ValidateRuntimePoolConfig(poolConfig, appEnv, role); err != nil {
		return namedDatabase{}, err
	}
	return namedDatabase{env: dsnEnv, role: role, config: config, pool: poolConfig, target: postgres.TargetFromPoolConfig(poolConfig)}, nil
}

type poolCloser interface{ Close() }

// poolSet closes every successfully opened API pool, including partial startup.
type poolSet []poolCloser

func (p poolSet) Close() {
	for i := len(p) - 1; i >= 0; i-- {
		if p[i] != nil {
			p[i].Close()
		}
	}
}

func openVerifiedAPIPool(ctx context.Context, database namedDatabase, appEnv string) (*pgxpool.Pool, error) {
	pool, err := postgres.NewPoolWithConfig(ctx, database.config, database.pool)
	if err != nil {
		return nil, errors.New("database connection failed")
	}
	verifyCtx, cancel := context.WithTimeout(ctx, database.config.ConnectTimeout)
	defer cancel()
	if err = postgres.VerifyRuntimeIdentity(verifyCtx, pool, database.target, appEnv, database.role); err != nil {
		pool.Close()
		return nil, err
	}
	return pool, nil
}

var _ poolCloser = (*pgxpool.Pool)(nil)
