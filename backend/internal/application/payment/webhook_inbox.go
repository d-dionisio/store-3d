package payment

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"time"

	domain "example.com/loja-3d/backend/internal/domain/payment"
)

var (
	ErrWebhookIdentityConflict = errors.New("webhook delivery identity conflict")
	ErrWebhookInboxUnavailable = errors.New("webhook inbox unavailable")
)

type WebhookAuthenticator interface {
	ValidateWebhook(signature, requestID, dataID string) bool
	WebhookSignatureTimestamp(signature string) (time.Time, bool)
}

type WebhookInboxRepository interface {
	ReceiveWebhook(context.Context, domain.WebhookInboxDelivery) (bool, error)
}

// WebhookInboxService authenticates a provider delivery and durably records it.
// It intentionally does not fetch provider state or reconcile payment records.
type WebhookInboxService struct {
	auth WebhookAuthenticator
	repo WebhookInboxRepository
}

func NewWebhookInboxService(auth WebhookAuthenticator, repo WebhookInboxRepository) *WebhookInboxService {
	return &WebhookInboxService{auth: auth, repo: repo}
}

// Receive returns true only when this delivery was newly committed. A false,
// nil result means the exact authenticated delivery was already persisted.
func (s *WebhookInboxService) Receive(ctx context.Context, webhook domain.Webhook) (bool, error) {
	if s == nil || s.auth == nil || s.repo == nil {
		return false, ErrWebhookInboxUnavailable
	}
	resourceID := strings.TrimSpace(webhook.ExternalPaymentID)
	if resourceID == "" || len(resourceID) > 255 || strings.TrimSpace(webhook.RequestID) == "" ||
		!s.auth.ValidateWebhook(webhook.Signature, webhook.RequestID, resourceID) {
		return false, ErrInvalidWebhook
	}
	issuedAt, ok := s.auth.WebhookSignatureTimestamp(webhook.Signature)
	if !ok || issuedAt.IsZero() {
		return false, ErrInvalidWebhook
	}
	var object map[string]json.RawMessage
	if !json.Valid(webhook.Payload) || json.Unmarshal(webhook.Payload, &object) != nil || object == nil {
		return false, ErrInvalidWebhook
	}

	payloadHash := sha256.Sum256(webhook.Payload)
	deliveryDigest := webhookDeliveryDigest("mercado_pago", strings.ToLower(resourceID), webhook.RequestID, issuedAt.UnixMilli())
	notificationID := webhook.EventID
	eventType := webhook.EventType
	if len(notificationID) > 255 {
		notificationID = ""
	}
	if len(eventType) > 120 {
		eventType = ""
	}
	return s.repo.ReceiveWebhook(ctx, domain.WebhookInboxDelivery{
		Provider:           "mercado_pago",
		ExternalResourceID: resourceID,
		NotificationID:     notificationID,
		EventType:          eventType,
		Payload:            append([]byte(nil), webhook.Payload...),
		PayloadSHA256:      hex.EncodeToString(payloadHash[:]),
		DeliveryKeyDigest:  deliveryDigest,
		SignatureTimestamp: issuedAt,
	})
}

// webhookDeliveryDigest hashes the complete authenticated manifest identity.
// Length prefixes avoid ambiguous concatenations; raw signatures/request IDs
// are never persisted.
func webhookDeliveryDigest(provider, dataID, requestID string, timestampMillis int64) [32]byte {
	h := sha256.New()
	for _, value := range []string{provider, dataID, requestID} {
		var size [4]byte
		binary.BigEndian.PutUint32(size[:], uint32(len(value)))
		_, _ = h.Write(size[:])
		_, _ = h.Write([]byte(value))
	}
	var timestamp [8]byte
	binary.BigEndian.PutUint64(timestamp[:], uint64(timestampMillis))
	_, _ = h.Write(timestamp[:])
	var digest [32]byte
	copy(digest[:], h.Sum(nil))
	return digest
}
