package postgres

import (
	"context"
	"time"

	app "example.com/loja-3d/backend/internal/application/payment"
	domain "example.com/loja-3d/backend/internal/domain/payment"
)

// PaymentCommandRepository exposes only API payment commands and status reads.
// Inbox receiving and worker reconciliation use separate constructors/pools.
type PaymentCommandRepository struct{ commands *PaymentRepository }

func NewPaymentCommandRepository(pool DBTXPool) *PaymentCommandRepository {
	return &PaymentCommandRepository{commands: NewPaymentRepository(pool)}
}

func (r *PaymentCommandRepository) ReservePIX(ctx context.Context, userID, ref string, expires time.Time) (domain.CreateRequest, *domain.PIX, error) {
	return r.commands.ReservePIX(ctx, userID, ref, expires)
}
func (r *PaymentCommandRepository) CompletePIX(ctx context.Context, request domain.CreateRequest, result domain.ProviderPayment) (domain.PIX, error) {
	return r.commands.CompletePIX(ctx, request, result)
}
func (r *PaymentCommandRepository) ReserveCard(ctx context.Context, userID, ref string, input domain.CardInput) (domain.CreateCardRequest, *domain.Card, error) {
	return r.commands.ReserveCard(ctx, userID, ref, input)
}
func (r *PaymentCommandRepository) CompleteCard(ctx context.Context, request domain.CreateCardRequest, result domain.ProviderPayment) (domain.Card, error) {
	return r.commands.CompleteCard(ctx, request, result)
}
func (r *PaymentCommandRepository) FailAttempt(ctx context.Context, attemptID, code string) error {
	return r.commands.FailAttempt(ctx, attemptID, code)
}
func (r *PaymentCommandRepository) Status(ctx context.Context, userID, ref string) (domain.Status, error) {
	return r.commands.Status(ctx, userID, ref)
}

// PaymentWebhookIngressRepository has only the durable receive/dedup operation.
// It cannot invoke payment reconciliation or worker claim methods through its
// application-facing interface.
type PaymentWebhookIngressRepository struct{ repository *PaymentRepository }

func NewPaymentWebhookIngressRepository(pool DBTXPool) *PaymentWebhookIngressRepository {
	return &PaymentWebhookIngressRepository{repository: NewPaymentRepository(pool)}
}

func (r *PaymentWebhookIngressRepository) ReceiveWebhook(ctx context.Context, delivery domain.WebhookInboxDelivery) (bool, error) {
	return r.repository.ReceiveWebhook(ctx, delivery)
}

var _ app.Repository = (*PaymentCommandRepository)(nil)
var _ app.WebhookInboxRepository = (*PaymentWebhookIngressRepository)(nil)
