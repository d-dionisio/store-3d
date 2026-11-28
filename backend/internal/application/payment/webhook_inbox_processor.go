package payment

import (
	"context"
	"errors"
	"net"

	domain "example.com/loja-3d/backend/internal/domain/payment"
)

type WebhookPaymentLookup interface {
	GetPayment(context.Context, string) (domain.ProviderPayment, error)
}

type WebhookInboxFinancialReconciler interface {
	ReconcileWebhookInbox(context.Context, domain.ClaimedWebhook, domain.ProviderPayment) (WebhookInboxDisposition, error)
}

type retryableProviderError interface{ Retryable() bool }

// MercadoPagoWebhookInboxProcessor uses only the already authenticated
// external resource ID. It ignores the notification body and finalizes the
// Inbox only through the repository's atomic financial transaction.
type MercadoPagoWebhookInboxProcessor struct {
	provider   WebhookPaymentLookup
	reconciler WebhookInboxFinancialReconciler
}

func NewMercadoPagoWebhookInboxProcessor(provider WebhookPaymentLookup, reconciler WebhookInboxFinancialReconciler) *MercadoPagoWebhookInboxProcessor {
	return &MercadoPagoWebhookInboxProcessor{provider: provider, reconciler: reconciler}
}

func (p *MercadoPagoWebhookInboxProcessor) ProcessWebhookInbox(ctx context.Context, item domain.ClaimedWebhook) (WebhookInboxProcessResult, error) {
	if p == nil || p.provider == nil || p.reconciler == nil {
		return WebhookInboxProcessResult{}, ErrWebhookInboxProcessorUnavailable
	}
	if item.Provider != "mercado_pago" || item.ExternalResourceID == "" {
		return WebhookInboxProcessResult{Disposition: WebhookInboxDeadLetter, ErrorCode: "unsupported_resource"}, nil
	}
	payment, err := p.provider.GetPayment(ctx, item.ExternalResourceID)
	if err != nil {
		if isRetryableProviderFailure(ctx, err) {
			return WebhookInboxProcessResult{Disposition: WebhookInboxRetryable, ErrorCode: "provider_unavailable"}, nil
		}
		return WebhookInboxProcessResult{Disposition: WebhookInboxDeadLetter, ErrorCode: "provider_lookup_rejected"}, nil
	}
	if payment.ID != item.ExternalResourceID {
		return WebhookInboxProcessResult{Disposition: WebhookInboxDeadLetter, ErrorCode: "resource_identity_mismatch"}, nil
	}
	disposition, err := p.reconciler.ReconcileWebhookInbox(ctx, item, payment)
	if err != nil {
		switch {
		case errors.Is(err, ErrValueMismatch):
			return WebhookInboxProcessResult{Disposition: WebhookInboxDeadLetter, ErrorCode: "payment_snapshot_mismatch"}, nil
		case errors.Is(err, ErrInvalidWebhook), errors.Is(err, ErrProviderSnapshotConflict):
			return WebhookInboxProcessResult{Disposition: WebhookInboxDeadLetter, ErrorCode: "provider_snapshot_conflict"}, nil
		case errors.Is(err, ErrConflict):
			return WebhookInboxProcessResult{Disposition: WebhookInboxDeadLetter, ErrorCode: "order_transition_conflict"}, nil
		case errors.Is(err, ErrProviderSnapshotUnordered):
			return WebhookInboxProcessResult{Disposition: WebhookInboxDeadLetter, ErrorCode: "provider_timestamp_missing"}, nil
		case errors.Is(err, ErrNotFound):
			return WebhookInboxProcessResult{Disposition: WebhookInboxRetryable, ErrorCode: "payment_not_ready"}, nil
		default:
			return WebhookInboxProcessResult{}, err
		}
	}
	if disposition != WebhookInboxProcessed && disposition != WebhookInboxIgnored {
		return WebhookInboxProcessResult{Disposition: WebhookInboxDeadLetter, ErrorCode: "invalid_reconciliation_result"}, nil
	}
	return WebhookInboxProcessResult{Disposition: disposition, CompletionHandled: true}, nil
}

func isRetryableProviderFailure(ctx context.Context, err error) bool {
	if ctx.Err() != nil || errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var retryable retryableProviderError
	if errors.As(err, &retryable) {
		return retryable.Retryable()
	}
	var network net.Error
	if errors.As(err, &network) {
		return true
	}
	return false
}
