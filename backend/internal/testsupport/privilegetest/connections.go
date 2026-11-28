package privilegetest

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type SetupManager struct{ pool *pgxpool.Pool }

// RuntimeConnections intentionally has no setup/admin field: test business
// repositories receive only the pool for their own PostgreSQL identity.
type RuntimeConnections struct {
	API            *pgxpool.Pool
	PaymentAPI     *pgxpool.Pool
	WebhookIngress *pgxpool.Pool
	PaymentWorker  *pgxpool.Pool
	EmailWorker    *pgxpool.Pool
}

type Connections struct {
	Setup       *SetupManager
	Migrator    *pgxpool.Pool
	Runtime     RuntimeConnections
	Integration *pgxpool.Pool
	validated   bool
}

// IdentityValidated reports whether Open completed all required identity and
// migration guards. A manually assembled Connections value is never trusted.
func (c *Connections) IdentityValidated() bool { return c != nil && c.validated }

func (c *Connections) Close() {
	if c == nil {
		return
	}
	c.validated = false
	if c.Runtime.API != nil {
		c.Runtime.API.Close()
	}
	if c.Runtime.PaymentAPI != nil {
		c.Runtime.PaymentAPI.Close()
	}
	if c.Runtime.WebhookIngress != nil {
		c.Runtime.WebhookIngress.Close()
	}
	if c.Runtime.PaymentWorker != nil {
		c.Runtime.PaymentWorker.Close()
	}
	if c.Runtime.EmailWorker != nil {
		c.Runtime.EmailWorker.Close()
	}
	if c.Integration != nil {
		c.Integration.Close()
	}
	if c.Setup != nil && c.Setup.pool != nil {
		c.Setup.pool.Close()
		c.Setup.pool = nil
	}
	if c.Migrator != nil {
		c.Migrator.Close()
	}
}

func Open(ctx context.Context, lookup LookupEnv) (*Connections, error) {
	var opened []*pgxpool.Pool
	closeOpened := func() {
		for _, p := range opened {
			p.Close()
		}
	}
	open := func(id Identity) (*pgxpool.Pool, error) {
		cfg, err := ConfigFromLookup(lookup, id)
		if err != nil {
			return nil, err
		}
		cfg.pool.MaxConns = 2
		cfg.pool.MinConns = 0
		pool, err := openIdentityPoolConfig(ctx, cfg)
		if err != nil {
			return nil, fmt.Errorf("could not open %s connection", cfg.Variable())
		}
		opened = append(opened, pool)
		return pool, nil
	}
	setup, err := open(Setup)
	if err != nil {
		closeOpened()
		return nil, err
	}
	if err := verifyMigration(ctx, setup); err != nil {
		closeOpened()
		return nil, err
	}
	migrator, err := open(Migrator)
	if err != nil {
		closeOpened()
		return nil, err
	}
	api, err := open(API)
	if err != nil {
		closeOpened()
		return nil, err
	}
	paymentAPI, err := open(PaymentAPI)
	if err != nil {
		closeOpened()
		return nil, err
	}
	ingress, err := open(WebhookIngress)
	if err != nil {
		closeOpened()
		return nil, err
	}
	worker, err := open(PaymentWorker)
	if err != nil {
		closeOpened()
		return nil, err
	}
	email, err := open(EmailWorker)
	if err != nil {
		closeOpened()
		return nil, err
	}
	integration, err := open(Integration)
	if err != nil {
		closeOpened()
		return nil, err
	}
	return &Connections{Setup: &SetupManager{pool: setup}, Migrator: migrator, Runtime: RuntimeConnections{API: api, PaymentAPI: paymentAPI, WebhookIngress: ingress, PaymentWorker: worker, EmailWorker: email}, Integration: integration, validated: true}, nil
}

// OpenRuntimePool opens and verifies exactly one of the five runtime roles.
// It is useful to acceptance tests that exercise one role at a time. Setup and
// auxiliary identities are intentionally not accepted by this function.
func OpenRuntimePool(ctx context.Context, dsn string, id Identity) (*pgxpool.Pool, error) {
	if !isRuntimeIdentity(id) {
		return nil, errors.New("only approved runtime identities may open a runtime pool")
	}
	cfg, err := ParseDSN(dsn, id)
	if err != nil {
		return nil, err
	}
	return openIdentityPoolConfig(ctx, cfg)
}

func openIdentityPoolConfig(ctx context.Context, cfg Config) (*pgxpool.Pool, error) {
	cfg.pool.MaxConns = 2
	cfg.pool.MinConns = 0
	pool, err := pgxpool.NewWithConfig(ctx, cfg.pool)
	if err != nil {
		return nil, fmt.Errorf("could not open %s connection", cfg.Variable())
	}
	if err := verifyIdentity(ctx, pool, cfg.identity); err != nil {
		pool.Close()
		return nil, err
	}
	return pool, nil
}

func verifyIdentity(ctx context.Context, pool *pgxpool.Pool, id Identity) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var database, currentUser, sessionUser string
	var version int
	var schema, searchPath string
	err := pool.QueryRow(ctx, `SELECT current_database(), current_user, session_user,
	 current_setting('server_version_num')::int, current_schema(), current_setting('search_path')`).Scan(&database, &currentUser, &sessionUser, &version, &schema, &searchPath)
	if err != nil {
		return errors.New("could not verify privilege-test connection identity")
	}
	return ValidateServerIdentity(database, currentUser, sessionUser, schema, searchPath, version, id)
}

func ValidateServerIdentity(database, currentUser, sessionUser, schema, searchPath string, version int, id Identity) error {
	if identityUser[id] == "" || database != ExpectedDatabase || currentUser != identityUser[id] || sessionUser != identityUser[id] || schema != "public" || searchPath != "public" || version != ExpectedVersionNum {
		return errors.New("effective privilege-test connection identity or PostgreSQL version is not approved")
	}
	return nil
}

func ValidateMigrationState(version int64, dirty bool) error {
	if version != ExpectedMigration || dirty {
		return errors.New("privilege-test database must be at clean migration 31")
	}
	return nil
}

func verifyMigration(ctx context.Context, pool *pgxpool.Pool) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var version int64
	var dirty bool
	err := pool.QueryRow(ctx, `SELECT version, dirty FROM public.schema_migrations`).Scan(&version, &dirty)
	if err != nil || ValidateMigrationState(version, dirty) != nil {
		return errors.New("privilege-test database must be at clean migration 31")
	}
	return nil
}

func (s *SetupManager) WithTx(ctx context.Context, fn func(pgx.Tx) error) error {
	if s == nil || s.pool == nil || fn == nil {
		return errors.New("setup manager is unavailable")
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return errors.New("could not begin setup transaction")
	}
	defer tx.Rollback(ctx)
	if err := fn(tx); err != nil {
		return errors.New("setup transaction operation failed")
	}
	if err := tx.Commit(ctx); err != nil {
		return errors.New("could not commit setup transaction")
	}
	return nil
}
