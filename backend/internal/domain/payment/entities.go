package payment

import "time"

type CreateRequest struct {
	AttemptID, IdempotencyKey, OrderReference, PayerEmail string
	AmountCents                                           int64
	ExpiresAt                                             time.Time
}
type CardInput struct {
	Token, PaymentMethodID, IdentificationType, IdentificationNumber, IdempotencyKey string
	Installments                                                                     int
}
type CreateCardRequest struct {
	AttemptID, IdempotencyKey, OrderReference, PayerEmail            string
	Token, PaymentMethodID, IdentificationType, IdentificationNumber string
	AmountCents                                                      int64
	Installments                                                     int
}
type ProviderPayment struct {
	ID, Status, StatusDetail, Currency, ExternalReference, QRCode, QRCodeBase64, TicketURL string
	AmountCents, RefundedCents                                                             int64
	ExpiresAt                                                                              *time.Time
	ApprovedAt, UpdatedAt                                                                  *time.Time
	CardBrand, CardLastFour, AuthenticationURL                                             string
}
type PIX struct {
	AttemptID, Status, QRCode, QRCodeBase64, TicketURL string `json:",omitempty"`
	AmountCents                                        int64
	ExpiresAt                                          *time.Time
}
type Card struct {
	AttemptID, Status, StatusDetail, Brand, LastFour, AuthenticationURL string `json:",omitempty"`
	AmountCents                                                         int64
	Installments                                                        int
	RequiresAction                                                      bool
}
type Status struct {
	AttemptID, OrderReference, Method, Status         string
	AmountCents, PaidAmountCents, RefundedAmountCents int64
	ExpiresAt                                         *time.Time
	PaidAt                                            *time.Time
}
type Webhook struct {
	EventID, EventType, ExternalPaymentID, RequestID, Signature string
	Payload                                                     []byte
}

// WebhookInboxDelivery is the authenticated HTTP delivery persisted before any
// financial reconciliation. Its notification metadata is untrusted and must
// never be used as a payment identity.
type WebhookInboxDelivery struct {
	Provider, ExternalResourceID, NotificationID, EventType string
	Payload                                                 []byte
	PayloadSHA256                                           string
	DeliveryKeyDigest                                       [32]byte
	SignatureTimestamp                                      time.Time
}

// ClaimedWebhook is an inbox envelope held under a time-bounded lease. Payload
// is passed only to an explicitly configured processor and must not be logged.
type ClaimedWebhook struct {
	ID, Provider, ExternalResourceID, EventType string
	Payload                                     []byte
	Attempts                                    int
	LeaseToken                                  string
	LeaseUntil                                  time.Time
}
