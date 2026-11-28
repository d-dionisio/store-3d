package privilegetest

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5/pgxpool"
)

type PGXFixtureDeleter struct{ pool *pgxpool.Pool }

func NewPGXFixtureDeleter(pool *pgxpool.Pool) (*PGXFixtureDeleter, error) {
	if pool == nil {
		return nil, errors.New("setup pool is required for fixture cleanup")
	}
	return &PGXFixtureDeleter{pool: pool}, nil
}

// DeleteExact uses a fixed allowlist of table statements and a UUID predicate.
// Production fixtures are deliberately rejected because migration triggers
// and RESTRICT relationships can produce immutable history implicitly.
func (d *PGXFixtureDeleter) DeleteExact(ctx context.Context, kind FixtureKind, id string) error {
	if d == nil || d.pool == nil || !validUUID.MatchString(id) || cleanupBlocked[kind] {
		return errors.New("refusing unowned or unsafe fixture cleanup")
	}
	tx, err := d.pool.Begin(ctx)
	if err != nil {
		return errors.New("could not begin fixture cleanup transaction")
	}
	defer tx.Rollback(ctx)
	if kind == FixtureInbox {
		if _, err = tx.Exec(ctx, `DELETE FROM public.payment_webhook_replay_keys WHERE inbox_id=$1::uuid`, id); err != nil {
			return errors.New("could not clean owned webhook replay keys")
		}
		if _, err = tx.Exec(ctx, `DELETE FROM public.payment_webhook_inbox WHERE id=$1::uuid`, id); err != nil {
			return errors.New("could not clean owned inbox event")
		}
	} else {
		table, ok := cleanupTable[kind]
		if !ok {
			return errors.New("fixture kind has no reviewed cleanup statement")
		}
		if _, err = tx.Exec(ctx, "DELETE FROM public."+table+" WHERE id=$1::uuid", id); err != nil {
			return errors.New("could not clean exact owned fixture")
		}
	}
	if err = tx.Commit(ctx); err != nil {
		return errors.New("could not commit fixture cleanup")
	}
	return nil
}

var cleanupTable = map[FixtureKind]string{
	FixtureUser: "users", FixtureAddress: "addresses", FixtureOrderItem: "order_items",
	FixtureOrderEvent: "order_status_events", FixtureOrder: "orders", FixturePayment: "payments",
	FixtureAttempt: "payment_attempts", FixturePaymentEvent: "payment_status_events",
	FixturePaymentRefund: "payment_refunds", FixturePaymentWebhookEvent: "payment_webhook_events",
	FixtureOutbox: "email_outbox", FixtureEmailDeliveryEvent: "email_delivery_events",
}

func (s *SetupManager) CleanupRun(ctx context.Context, run *Run) error {
	if s == nil || s.pool == nil || run == nil {
		return errors.New("setup manager or fixture run is unavailable")
	}
	deleter, err := NewPGXFixtureDeleter(s.pool)
	if err != nil {
		return err
	}
	return run.Cleanup(ctx, deleter)
}
