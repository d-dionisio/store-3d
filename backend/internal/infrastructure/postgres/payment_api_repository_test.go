package postgres

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

type paymentPoolMarker struct{ marker string }

func (paymentPoolMarker) Begin(context.Context) (pgx.Tx, error) { return nil, nil }
func (paymentPoolMarker) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	return pgconn.CommandTag{}, nil
}
func (paymentPoolMarker) Query(context.Context, string, ...any) (pgx.Rows, error) { return nil, nil }
func (paymentPoolMarker) QueryRow(context.Context, string, ...any) pgx.Row        { return nil }

func TestPaymentAPIAdaptersRemainBoundToTheirResponsibilityPools(t *testing.T) {
	commandsPool := paymentPoolMarker{marker: "payment"}
	ingressPool := paymentPoolMarker{marker: "webhook"}
	commands := NewPaymentCommandRepository(commandsPool)
	ingress := NewPaymentWebhookIngressRepository(ingressPool)
	if got := commands.commands.pool.(paymentPoolMarker).marker; got != "payment" {
		t.Fatalf("payment commands bound to %q pool", got)
	}
	if got := ingress.repository.pool.(paymentPoolMarker).marker; got != "webhook" {
		t.Fatalf("webhook ingress bound to %q pool", got)
	}
}
