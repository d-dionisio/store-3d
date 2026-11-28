package postgres

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	app "example.com/loja-3d/backend/internal/application/payment"
	domain "example.com/loja-3d/backend/internal/domain/payment"
	"example.com/loja-3d/backend/internal/infrastructure/mail"
	"github.com/jackc/pgx/v5"
	"regexp"
	"strings"
	"time"
)

type PaymentRepository struct {
	pool        DBTXPool
	emailOutbox *mail.Outbox
}

func NewPaymentRepository(pool DBTXPool) *PaymentRepository    { return &PaymentRepository{pool: pool} }
func (r *PaymentRepository) SetEmailOutbox(value *mail.Outbox) { r.emailOutbox = value }

// lockPaymentAttemptRows establishes the financial lock order used by
// reservations, provider completions, failures and reconciliation:
// orders -> payments -> payment_attempts.
func lockPaymentAttemptRows(ctx context.Context, tx pgx.Tx, attemptID string) (orderID, paymentID string, err error) {
	err = tx.QueryRow(ctx, `SELECT p.order_id,p.id FROM payment_attempts a JOIN payments p ON p.id=a.payment_id WHERE a.id=$1`, attemptID).Scan(&orderID, &paymentID)
	if err != nil {
		return "", "", err
	}
	var lockedID string
	if err = tx.QueryRow(ctx, `SELECT id FROM orders WHERE id=$1 FOR UPDATE`, orderID).Scan(&lockedID); err != nil {
		return "", "", err
	}
	if err = tx.QueryRow(ctx, `SELECT id FROM payments WHERE id=$1 AND order_id=$2 FOR UPDATE`, paymentID, orderID).Scan(&lockedID); err != nil {
		return "", "", err
	}
	if err = tx.QueryRow(ctx, `SELECT id FROM payment_attempts WHERE id=$1 AND payment_id=$2 FOR UPDATE`, attemptID, paymentID).Scan(&lockedID); err != nil {
		return "", "", err
	}
	return orderID, paymentID, nil
}

func (r *PaymentRepository) ReserveCard(ctx context.Context, userID, ref string, input domain.CardInput) (domain.CreateCardRequest, *domain.Card, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return domain.CreateCardRequest{}, nil, err
	}
	defer tx.Rollback(ctx)
	var orderID, email, readiness, status, currency string
	var amount int64
	err = tx.QueryRow(ctx, `SELECT order_id,customer_email,payment_readiness,order_status,currency,total_cents FROM public.lock_payment_order_for_payment($1,$2)`, userID, ref).Scan(&orderID, &email, &readiness, &status, &currency, &amount)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.CreateCardRequest{}, nil, app.ErrNotFound
	}
	if err != nil {
		return domain.CreateCardRequest{}, nil, err
	}
	if status != "pending_payment" || readiness != "ready" || currency != "BRL" || amount <= 0 {
		return domain.CreateCardRequest{}, nil, app.ErrNotReady
	}
	var paymentID, attemptID, method, external, state, detail, brand, last4, authURL string
	var installments int
	err = tx.QueryRow(ctx, `SELECT p.id,a.id,a.method,coalesce(a.external_payment_id,''),a.status,coalesce(a.provider_status_detail,''),coalesce(a.card_brand,''),coalesce(a.card_last_four,''),coalesce(a.card_authentication_url,''),coalesce(a.card_installments,0) FROM payments p JOIN payment_attempts a ON a.payment_id=p.id WHERE p.order_id=$1 AND p.status IN ('pending','processing','authorized','paid','partially_refunded') ORDER BY a.created_at DESC LIMIT 1`, orderID).Scan(&paymentID, &attemptID, &method, &external, &state, &detail, &brand, &last4, &authURL, &installments)
	if err == nil {
		if _, _, err = lockPaymentAttemptRows(ctx, tx, attemptID); err != nil {
			return domain.CreateCardRequest{}, nil, err
		}
		if method != "card" {
			return domain.CreateCardRequest{}, nil, app.ErrConflict
		}
		if external != "" {
			card := domain.Card{AttemptID: attemptID, Status: state, StatusDetail: detail, Brand: brand, LastFour: last4, AuthenticationURL: authURL, AmountCents: amount, Installments: installments, RequiresAction: authURL != "" && state == "pending"}
			if err = tx.Commit(ctx); err != nil {
				return domain.CreateCardRequest{}, nil, err
			}
			return domain.CreateCardRequest{}, &card, nil
		}
		return domain.CreateCardRequest{}, nil, app.ErrConflict
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return domain.CreateCardRequest{}, nil, err
	}
	err = tx.QueryRow(ctx, `INSERT INTO payments(order_id,method,status,amount_cents,currency) VALUES($1,'card','pending',$2,'BRL') RETURNING id`, orderID, amount).Scan(&paymentID)
	if err != nil {
		return domain.CreateCardRequest{}, nil, err
	}
	err = tx.QueryRow(ctx, `INSERT INTO payment_attempts(payment_id,provider,method,idempotency_key,status,amount_cents,card_installments,card_payment_method_id) VALUES($1,'mercado_pago','card',$2,'pending',$3,$4,$5) RETURNING id`, paymentID, input.IdempotencyKey, amount, input.Installments, input.PaymentMethodID).Scan(&attemptID)
	if err != nil {
		return domain.CreateCardRequest{}, nil, err
	}
	_, err = tx.Exec(ctx, `INSERT INTO payment_status_events(payment_id,payment_attempt_id,new_status,source,metadata) VALUES($1,$2,'pending','system',jsonb_build_object('order_reference',$3::text,'method','card'))`, paymentID, attemptID, ref)
	if err != nil {
		return domain.CreateCardRequest{}, nil, err
	}
	if err = tx.Commit(ctx); err != nil {
		return domain.CreateCardRequest{}, nil, err
	}
	return domain.CreateCardRequest{AttemptID: attemptID, IdempotencyKey: input.IdempotencyKey, OrderReference: ref, PayerEmail: email, Token: input.Token, PaymentMethodID: input.PaymentMethodID, IdentificationType: input.IdentificationType, IdentificationNumber: input.IdentificationNumber, AmountCents: amount, Installments: input.Installments}, nil, nil
}

func (r *PaymentRepository) ReservePIX(ctx context.Context, userID, ref string, expires time.Time) (domain.CreateRequest, *domain.PIX, error) {
	tx, e := r.pool.Begin(ctx)
	if e != nil {
		return domain.CreateRequest{}, nil, e
	}
	defer tx.Rollback(ctx)
	var orderID, email, readiness, status, currency string
	var amount int64
	e = tx.QueryRow(ctx, `SELECT order_id,customer_email,payment_readiness,order_status,currency,total_cents FROM public.lock_payment_order_for_payment($1,$2)`, userID, ref).Scan(&orderID, &email, &readiness, &status, &currency, &amount)
	if errors.Is(e, pgx.ErrNoRows) {
		return domain.CreateRequest{}, nil, app.ErrNotFound
	}
	if e != nil {
		return domain.CreateRequest{}, nil, e
	}
	if status != "pending_payment" || readiness != "ready" || currency != "BRL" || amount <= 0 {
		return domain.CreateRequest{}, nil, app.ErrNotReady
	}
	var paymentID, attemptID, key, external, attemptStatus, method, qr, qr64, ticket string
	var attemptExpires *time.Time
	e = tx.QueryRow(ctx, `SELECT p.id,a.id,a.idempotency_key,coalesce(a.external_payment_id,''),a.status,a.method,coalesce(a.pix_qr_code,''),coalesce(a.pix_qr_code_base64,''),coalesce(a.pix_ticket_url,''),a.pix_expires_at FROM payments p JOIN payment_attempts a ON a.payment_id=p.id WHERE p.order_id=$1 AND p.status IN ('pending','processing','authorized','paid','partially_refunded') ORDER BY a.created_at DESC LIMIT 1`, orderID).Scan(&paymentID, &attemptID, &key, &external, &attemptStatus, &method, &qr, &qr64, &ticket, &attemptExpires)
	if e == nil {
		if _, _, e = lockPaymentAttemptRows(ctx, tx, attemptID); e != nil {
			return domain.CreateRequest{}, nil, e
		}
	}
	if e == nil && method != "pix" {
		return domain.CreateRequest{}, nil, app.ErrConflict
	}
	if e == nil {
		if external != "" && attemptExpires != nil && !attemptExpires.After(time.Now()) && (attemptStatus == "pending" || attemptStatus == "processing") {
			if _, e = tx.Exec(ctx, `UPDATE payment_attempts SET status='expired',updated_at=now() WHERE id=$1`, attemptID); e != nil {
				return domain.CreateRequest{}, nil, e
			}
			if _, e = tx.Exec(ctx, `UPDATE payments SET status='cancelled',updated_at=now() WHERE id=$1`, paymentID); e != nil {
				return domain.CreateRequest{}, nil, e
			}
			e = pgx.ErrNoRows
		}
	}
	if e == nil {
		if external != "" {
			pix := domain.PIX{AttemptID: attemptID, Status: attemptStatus, QRCode: qr, QRCodeBase64: qr64, TicketURL: ticket, AmountCents: amount, ExpiresAt: attemptExpires}
			if e = tx.Commit(ctx); e != nil {
				return domain.CreateRequest{}, nil, e
			}
			return domain.CreateRequest{}, &pix, nil
		}
		if e = tx.Commit(ctx); e != nil {
			return domain.CreateRequest{}, nil, e
		}
		return domain.CreateRequest{AttemptID: attemptID, IdempotencyKey: key, OrderReference: ref, PayerEmail: email, AmountCents: amount, ExpiresAt: expires}, nil, nil
	}
	if !errors.Is(e, pgx.ErrNoRows) {
		return domain.CreateRequest{}, nil, e
	}
	e = tx.QueryRow(ctx, `INSERT INTO payments(order_id,method,status,amount_cents,currency) VALUES($1,'pix','pending',$2,'BRL') RETURNING id`, orderID, amount).Scan(&paymentID)
	if e != nil {
		return domain.CreateRequest{}, nil, e
	}
	e = tx.QueryRow(ctx, `INSERT INTO payment_attempts(payment_id,provider,method,idempotency_key,status,amount_cents,pix_expires_at) VALUES($1,'mercado_pago','pix',gen_random_uuid()::text,'pending',$2,$3) RETURNING id,idempotency_key`, paymentID, amount, expires).Scan(&attemptID, &key)
	if e != nil {
		return domain.CreateRequest{}, nil, e
	}
	_, e = tx.Exec(ctx, `INSERT INTO payment_status_events(payment_id,payment_attempt_id,new_status,source,metadata) VALUES($1,$2,'pending','system',jsonb_build_object('order_reference',$3::text))`, paymentID, attemptID, ref)
	if e != nil {
		return domain.CreateRequest{}, nil, e
	}
	if e = tx.Commit(ctx); e != nil {
		return domain.CreateRequest{}, nil, e
	}
	return domain.CreateRequest{AttemptID: attemptID, IdempotencyKey: key, OrderReference: ref, PayerEmail: email, AmountCents: amount, ExpiresAt: expires}, nil, nil
}

func internalStatus(provider string, refunded int64) string {
	switch provider {
	case "pending":
		return "pending"
	case "in_process":
		return "processing"
	case "authorized":
		return "authorized"
	case "approved":
		if refunded > 0 {
			return "partially_refunded"
		}
		return "paid"
	case "rejected":
		return "failed"
	case "cancelled":
		return "cancelled"
	case "refunded", "charged_back":
		return "refunded"
	default:
		return "processing"
	}
}
func attemptStatus(provider, detail string, refunded int64) string {
	if provider == "cancelled" && detail == "expired" {
		return "expired"
	}
	status := internalStatus(provider, refunded)
	if status == "partially_refunded" || status == "refunded" {
		return "paid"
	}
	return status
}
func (r *PaymentRepository) CompletePIX(ctx context.Context, req domain.CreateRequest, p domain.ProviderPayment) (domain.PIX, error) {
	tx, e := r.pool.Begin(ctx)
	if e != nil {
		return domain.PIX{}, e
	}
	defer tx.Rollback(ctx)
	if _, _, e = lockPaymentAttemptRows(ctx, tx, req.AttemptID); e != nil {
		return domain.PIX{}, e
	}
	status := attemptStatus(p.Status, p.StatusDetail, p.RefundedCents)
	paymentStatus := internalStatus(p.Status, p.RefundedCents)
	expires := p.ExpiresAt
	if expires == nil {
		expires = &req.ExpiresAt
	}
	tag, e := tx.Exec(ctx, `UPDATE payment_attempts SET external_payment_id=$2,status=$3,provider_status=$4,provider_status_detail=nullif($5,''),pix_qr_code=nullif($6,''),pix_qr_code_base64=nullif($7,''),pix_ticket_url=nullif($8,''),pix_expires_at=$9,provider_updated_at=$10,updated_at=now() WHERE id=$1 AND external_payment_id IS NULL AND amount_cents=$11`, req.AttemptID, p.ID, status, p.Status, p.StatusDetail, p.QRCode, p.QRCodeBase64, p.TicketURL, expires, p.UpdatedAt, req.AmountCents)
	if e != nil {
		return domain.PIX{}, e
	}
	if tag.RowsAffected() != 1 {
		return domain.PIX{}, app.ErrConflict
	}
	_, e = tx.Exec(ctx, `UPDATE payments SET status=$2,updated_at=now() WHERE id=(SELECT payment_id FROM payment_attempts WHERE id=$1)`, req.AttemptID, paymentStatus)
	if e != nil {
		return domain.PIX{}, e
	}
	if e = tx.Commit(ctx); e != nil {
		return domain.PIX{}, e
	}
	return domain.PIX{AttemptID: req.AttemptID, Status: status, QRCode: p.QRCode, QRCodeBase64: p.QRCodeBase64, TicketURL: p.TicketURL, AmountCents: req.AmountCents, ExpiresAt: expires}, nil
}
func (r *PaymentRepository) CompleteCard(ctx context.Context, req domain.CreateCardRequest, p domain.ProviderPayment) (domain.Card, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return domain.Card{}, err
	}
	defer tx.Rollback(ctx)
	if _, _, err = lockPaymentAttemptRows(ctx, tx, req.AttemptID); err != nil {
		return domain.Card{}, err
	}
	state, paymentState := attemptStatus(p.Status, p.StatusDetail, p.RefundedCents), internalStatus(p.Status, p.RefundedCents)
	// A synchronous provider response is not the final order confirmation. Keep
	// the aggregate processing until the signed webhook is reconciled.
	if paymentState == "paid" {
		paymentState, state = "processing", "processing"
	}
	tag, err := tx.Exec(ctx, `UPDATE payment_attempts SET external_payment_id=$2,status=$3,provider_status=$4,provider_status_detail=nullif($5,''),card_brand=nullif($6,''),card_last_four=nullif($7,''),card_authentication_url=nullif($8,''),provider_updated_at=$9,updated_at=now() WHERE id=$1 AND external_payment_id IS NULL AND amount_cents=$10`, req.AttemptID, p.ID, state, p.Status, p.StatusDetail, p.CardBrand, p.CardLastFour, p.AuthenticationURL, p.UpdatedAt, req.AmountCents)
	if err != nil {
		return domain.Card{}, err
	}
	if tag.RowsAffected() != 1 {
		return domain.Card{}, app.ErrConflict
	}
	_, err = tx.Exec(ctx, `UPDATE payments SET status=$2,updated_at=now() WHERE id=(SELECT payment_id FROM payment_attempts WHERE id=$1)`, req.AttemptID, paymentState)
	if err != nil {
		return domain.Card{}, err
	}
	if err = tx.Commit(ctx); err != nil {
		return domain.Card{}, err
	}
	return domain.Card{AttemptID: req.AttemptID, Status: state, StatusDetail: p.StatusDetail, Brand: p.CardBrand, LastFour: p.CardLastFour, AuthenticationURL: p.AuthenticationURL, AmountCents: req.AmountCents, Installments: req.Installments, RequiresAction: p.AuthenticationURL != "" && p.Status == "pending"}, nil
}
func (r *PaymentRepository) FailAttempt(ctx context.Context, id, code string) error {
	tx, e := r.pool.Begin(ctx)
	if e != nil {
		return e
	}
	defer tx.Rollback(ctx)
	if _, _, e = lockPaymentAttemptRows(ctx, tx, id); e != nil {
		return e
	}
	if _, e = tx.Exec(ctx, `UPDATE payment_attempts SET status='failed',failure_code=$2,updated_at=now() WHERE id=$1`, id, code); e != nil {
		return e
	}
	if _, e = tx.Exec(ctx, `UPDATE payments SET status='failed',updated_at=now() WHERE id=(SELECT payment_id FROM payment_attempts WHERE id=$1)`, id); e != nil {
		return e
	}
	return tx.Commit(ctx)
}
func (r *PaymentRepository) Status(ctx context.Context, userID, ref string) (domain.Status, error) {
	var v domain.Status
	e := r.pool.QueryRow(ctx, `SELECT a.id,o.order_number,a.method,a.status,p.amount_cents,p.paid_amount_cents,p.refunded_amount_cents,a.pix_expires_at,p.paid_at FROM orders o JOIN payments p ON p.order_id=o.id JOIN payment_attempts a ON a.payment_id=p.id WHERE o.user_id=$1 AND o.order_number=$2 ORDER BY a.created_at DESC LIMIT 1`, userID, ref).Scan(&v.AttemptID, &v.OrderReference, &v.Method, &v.Status, &v.AmountCents, &v.PaidAmountCents, &v.RefundedAmountCents, &v.ExpiresAt, &v.PaidAt)
	if errors.Is(e, pgx.ErrNoRows) {
		return v, app.ErrNotFound
	}
	return v, e
}
func (r *PaymentRepository) RecordWebhook(ctx context.Context, w domain.Webhook) (bool, error) {
	sum := sha256.Sum256(w.Payload)
	var payload any
	if json.Unmarshal(w.Payload, &payload) != nil {
		return false, app.ErrInvalidWebhook
	}
	raw, _ := json.Marshal(payload)
	tag, e := r.pool.Exec(ctx, `INSERT INTO payment_webhook_events(provider,external_event_id,event_type,external_payment_id,payload,payload_sha256) VALUES('mercado_pago',$1,$2,$3,$4::jsonb,$5) ON CONFLICT(provider,external_event_id) DO UPDATE SET event_type=excluded.event_type,external_payment_id=excluded.external_payment_id,payload=excluded.payload,payload_sha256=excluded.payload_sha256,processing_status='pending',processed_at=null,processing_error=null WHERE payment_webhook_events.processing_status='failed'`, w.EventID, w.EventType, w.ExternalPaymentID, string(raw), hex.EncodeToString(sum[:]))
	if e != nil {
		return false, e
	}
	return tag.RowsAffected() == 1, nil
}

// ReceiveWebhook atomically stores the durable inbox envelope and its replay
// digest. A conflict is acknowledged as a duplicate only when both the signed
// resource identity and exact payload digest match the previously committed
// delivery; otherwise it is surfaced as an identity conflict.
func (r *PaymentRepository) ReceiveWebhook(ctx context.Context, delivery domain.WebhookInboxDelivery) (bool, error) {
	if delivery.Provider != "mercado_pago" || strings.TrimSpace(delivery.ExternalResourceID) == "" ||
		delivery.SignatureTimestamp.IsZero() || !json.Valid(delivery.Payload) {
		return false, app.ErrInvalidWebhook
	}
	var payloadObject map[string]json.RawMessage
	if err := json.Unmarshal(delivery.Payload, &payloadObject); err != nil || payloadObject == nil {
		return false, app.ErrInvalidWebhook
	}
	payloadSum := sha256.Sum256(delivery.Payload)
	if delivery.PayloadSHA256 != hex.EncodeToString(payloadSum[:]) {
		return false, app.ErrInvalidWebhook
	}

	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)
	var inboxID string
	err = tx.QueryRow(ctx, `
		INSERT INTO payment_webhook_inbox(
		    provider, external_resource_id, notification_id, event_type, payload,
		    payload_sha256, signature_timestamp
		) VALUES ($1,$2,NULLIF($3,''),NULLIF($4,''),$5::jsonb,$6,$7)
		RETURNING id`, delivery.Provider, delivery.ExternalResourceID, delivery.NotificationID,
		delivery.EventType, string(delivery.Payload), delivery.PayloadSHA256, delivery.SignatureTimestamp).Scan(&inboxID)
	if err != nil {
		return false, err
	}
	tag, err := tx.Exec(ctx, `
		INSERT INTO payment_webhook_replay_keys(provider, delivery_key_digest, inbox_id)
		VALUES ($1,$2,$3)
		ON CONFLICT (provider, delivery_key_digest) DO NOTHING`, delivery.Provider, delivery.DeliveryKeyDigest[:], inboxID)
	if err != nil {
		return false, err
	}
	if tag.RowsAffected() == 1 {
		if err = tx.Commit(ctx); err != nil {
			return false, err
		}
		return true, nil
	}

	var existingResourceID, existingPayloadHash string
	err = tx.QueryRow(ctx, `
		SELECT i.external_resource_id, i.payload_sha256
		FROM payment_webhook_replay_keys k
		JOIN payment_webhook_inbox i ON i.id=k.inbox_id AND i.provider=k.provider
		WHERE k.provider=$1 AND k.delivery_key_digest=$2`, delivery.Provider, delivery.DeliveryKeyDigest[:]).Scan(&existingResourceID, &existingPayloadHash)
	if err != nil {
		return false, err
	}
	if err = tx.Rollback(ctx); err != nil {
		return false, err
	}
	if existingResourceID != delivery.ExternalResourceID || existingPayloadHash != delivery.PayloadSHA256 {
		return false, app.ErrWebhookIdentityConflict
	}
	return false, nil
}

var inboxErrorCodePattern = regexp.MustCompile(`^[a-z0-9_:-]{1,100}$`)

func validInboxErrorCode(code string) bool { return inboxErrorCodePattern.MatchString(code) }

// ClaimWebhookInbox atomically claims ready work and recovers expired leases.
// available_at is the durable next-attempt time; the partial claim indexes from
// migration 29 serve both fresh and retryable deliveries. Expired items at the
// attempt ceiling are terminalized rather than run an extra time.
func (r *PaymentRepository) ClaimWebhookInbox(ctx context.Context, limit int, lease time.Duration, maxAttempts int) ([]domain.ClaimedWebhook, error) {
	if limit <= 0 || lease <= 0 || maxAttempts <= 0 {
		return nil, app.ErrWebhookInboxInvalidTransition
	}
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	_, err = tx.Exec(ctx, `
		UPDATE payment_webhook_inbox
		SET status='dead_letter', lease_token=NULL, lease_expires_at=NULL,
		    last_error_code=COALESCE(last_error_code,'attempt_limit_reached'),
		    completed_at=clock_timestamp(), updated_at=clock_timestamp()
		WHERE attempts >= $1 AND (
		    (status IN ('received','retryable') AND available_at <= clock_timestamp()) OR
		    (status='processing' AND lease_expires_at <= clock_timestamp())
		)`, maxAttempts)
	if err != nil {
		return nil, err
	}
	rows, err := tx.Query(ctx, `
		WITH eligible AS (
		    SELECT id
		    FROM payment_webhook_inbox
		    WHERE attempts < $3 AND (
		        (status IN ('received','retryable') AND available_at <= clock_timestamp()) OR
		        (status='processing' AND lease_expires_at <= clock_timestamp())
		    )
	    ORDER BY available_at, received_at, id
	    FOR UPDATE SKIP LOCKED
	    LIMIT $1
		)
		UPDATE payment_webhook_inbox AS i
		SET status='processing', attempts=i.attempts+1,
		    lease_token=gen_random_uuid(),
		    lease_expires_at=clock_timestamp() + ($2 * interval '1 millisecond'),
		    completed_at=NULL, updated_at=clock_timestamp()
		FROM eligible e
		WHERE i.id=e.id
		RETURNING i.id::text, i.provider, i.external_resource_id, COALESCE(i.event_type,''),
		          i.payload::text, i.attempts, i.lease_token::text, i.lease_expires_at`,
		limit, max(int64(1), lease.Milliseconds()), maxAttempts)
	if err != nil {
		return nil, err
	}
	claimed := make([]domain.ClaimedWebhook, 0, limit)
	for rows.Next() {
		var item domain.ClaimedWebhook
		var payload string
		if err = rows.Scan(&item.ID, &item.Provider, &item.ExternalResourceID, &item.EventType, &payload, &item.Attempts, &item.LeaseToken, &item.LeaseUntil); err != nil {
			rows.Close()
			return nil, err
		}
		item.Payload = []byte(payload)
		claimed = append(claimed, item)
	}
	if err = rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	if err = tx.Commit(ctx); err != nil {
		return nil, err
	}
	return claimed, nil
}

// CompleteWebhookInbox uses the lease token as a fencing token. A lease that
// expired or was recovered by another worker cannot complete stale work.
func (r *PaymentRepository) CompleteWebhookInbox(ctx context.Context, id, leaseToken, status string) error {
	if status != "processed" && status != "ignored" {
		return app.ErrWebhookInboxInvalidTransition
	}
	tag, err := r.pool.Exec(ctx, `
		UPDATE payment_webhook_inbox
		SET status=$3, lease_token=NULL, lease_expires_at=NULL,
		    completed_at=clock_timestamp(), updated_at=clock_timestamp()
		WHERE id=$1 AND status='processing' AND lease_token=$2::uuid
		  AND lease_expires_at > clock_timestamp()`, id, leaseToken, status)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return app.ErrWebhookInboxLeaseLost
	}
	return nil
}

// RetryWebhookInbox schedules a bounded retry or moves the event to
// dead-letter at the configured ceiling. Only a current, unexpired lease can
// perform this transition.
func (r *PaymentRepository) RetryWebhookInbox(ctx context.Context, id, leaseToken string, nextAttempt time.Time, errorCode string, maxAttempts int) error {
	if nextAttempt.IsZero() || maxAttempts <= 0 || !validInboxErrorCode(errorCode) {
		return app.ErrWebhookInboxInvalidTransition
	}
	tag, err := r.pool.Exec(ctx, `
		UPDATE payment_webhook_inbox
		SET status=CASE WHEN attempts >= $5 THEN 'dead_letter' ELSE 'retryable' END,
		    available_at=CASE WHEN attempts >= $5 THEN available_at ELSE $3 END,
		    lease_token=NULL, lease_expires_at=NULL, last_error_code=$4,
		    completed_at=CASE WHEN attempts >= $5 THEN clock_timestamp() ELSE NULL END,
		    updated_at=clock_timestamp()
		WHERE id=$1 AND status='processing' AND lease_token=$2::uuid
		  AND lease_expires_at > clock_timestamp()`, id, leaseToken, nextAttempt, errorCode, maxAttempts)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return app.ErrWebhookInboxLeaseLost
	}
	return nil
}

func (r *PaymentRepository) DeadLetterWebhookInbox(ctx context.Context, id, leaseToken, errorCode string) error {
	if !validInboxErrorCode(errorCode) {
		return app.ErrWebhookInboxInvalidTransition
	}
	tag, err := r.pool.Exec(ctx, `
		UPDATE payment_webhook_inbox
		SET status='dead_letter', lease_token=NULL, lease_expires_at=NULL,
		    last_error_code=$3, completed_at=clock_timestamp(), updated_at=clock_timestamp()
		WHERE id=$1 AND status='processing' AND lease_token=$2::uuid
		  AND lease_expires_at > clock_timestamp()`, id, leaseToken, errorCode)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return app.ErrWebhookInboxLeaseLost
	}
	return nil
}

func (r *PaymentRepository) MarkWebhookFailed(ctx context.Context, eventID, message string) error {
	_, e := r.pool.Exec(ctx, `UPDATE payment_webhook_events SET processing_status='failed',processing_error=$2,processed_at=now() WHERE provider='mercado_pago' AND external_event_id=$1 AND processing_status='pending'`, eventID, message)
	return e
}

func (r *PaymentRepository) Reconcile(ctx context.Context, w domain.Webhook, p domain.ProviderPayment) error {
	tx, e := r.pool.Begin(ctx)
	if e != nil {
		return e
	}
	defer tx.Rollback(ctx)
	_, e = r.reconcilePaymentTx(ctx, tx, w, p, nil)
	if e != nil {
		return e
	}
	return tx.Commit(ctx)
}

func (r *PaymentRepository) ReconcileWebhookInbox(ctx context.Context, item domain.ClaimedWebhook, p domain.ProviderPayment) (app.WebhookInboxDisposition, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer tx.Rollback(ctx)
	var provider, resourceID string
	err = tx.QueryRow(ctx, `SELECT provider,external_resource_id FROM payment_webhook_inbox WHERE id=$1 AND status='processing' AND lease_token=$2::uuid AND lease_expires_at>clock_timestamp() FOR UPDATE`, item.ID, item.LeaseToken).Scan(&provider, &resourceID)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", app.ErrWebhookInboxLeaseLost
	}
	if err != nil {
		return "", err
	}
	if provider != "mercado_pago" || resourceID != item.ExternalResourceID || p.ID != resourceID {
		return "", app.ErrInvalidWebhook
	}
	w := domain.Webhook{ExternalPaymentID: resourceID}
	disposition, err := r.reconcilePaymentTx(ctx, tx, w, p, &item)
	if err != nil {
		return "", err
	}
	if err = tx.Commit(ctx); err != nil {
		return "", err
	}
	return disposition, nil
}

func (r *PaymentRepository) reconcilePaymentTx(ctx context.Context, tx pgx.Tx, w domain.Webhook, p domain.ProviderPayment, inbox *domain.ClaimedWebhook) (app.WebhookInboxDisposition, error) {
	// PostgreSQL timestamps have microsecond precision. Compare and persist the
	// same precision so identical provider snapshots do not appear newer solely
	// because their wire representation carried extra fractional digits.
	if p.UpdatedAt != nil {
		normalized := p.UpdatedAt.UTC().Truncate(time.Microsecond)
		p.UpdatedAt = &normalized
	}
	var attemptID, paymentID, orderID, ref, currency, current, currentAttempt, orderStatus, recipient string
	var previousProviderStatus, previousProviderDetail, previousExternalID string
	var amount, previousRefunded int64
	var previousUpdated *time.Time
	var candidateByReference bool
	err := tx.QueryRow(ctx, `SELECT a.id,p.id,o.id FROM payment_attempts a JOIN payments p ON p.id=a.payment_id JOIN orders o ON o.id=p.order_id WHERE a.provider='mercado_pago' AND a.external_payment_id=$1`, p.ID).Scan(&attemptID, &paymentID, &orderID)
	if errors.Is(err, pgx.ErrNoRows) {
		candidateByReference = true
		err = tx.QueryRow(ctx, `SELECT a.id,p.id,o.id FROM orders o JOIN payments p ON p.order_id=o.id JOIN payment_attempts a ON a.payment_id=p.id WHERE o.order_number=$1 AND a.provider='mercado_pago' AND a.external_payment_id IS NULL ORDER BY a.created_at DESC LIMIT 1`, p.ExternalReference).Scan(&attemptID, &paymentID, &orderID)
	}
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return "", app.ErrNotFound
		}
		return "", err
	}
	// The candidate lookups above discover keys only. Acquire every financial
	// row lock explicitly in the global order instead of relying on join plans.
	var lockedID string
	if err = tx.QueryRow(ctx, `SELECT id FROM orders WHERE id=$1 FOR UPDATE`, orderID).Scan(&lockedID); err != nil {
		return "", err
	}
	if err = tx.QueryRow(ctx, `SELECT id FROM payments WHERE id=$1 AND order_id=$2 FOR UPDATE`, paymentID, orderID).Scan(&lockedID); err != nil {
		return "", err
	}
	if err = tx.QueryRow(ctx, `SELECT id FROM payment_attempts WHERE id=$1 AND payment_id=$2 FOR UPDATE`, attemptID, paymentID).Scan(&lockedID); err != nil {
		return "", err
	}
	err = tx.QueryRow(ctx, `SELECT a.id,p.id,o.id,o.order_number,p.currency,p.status,a.status,o.status,p.amount_cents,a.provider_updated_at,u.email,coalesce(a.provider_status,''),coalesce(a.provider_status_detail,''),p.refunded_amount_cents,coalesce(a.external_payment_id,'') FROM payment_attempts a JOIN payments p ON p.id=a.payment_id JOIN orders o ON o.id=p.order_id JOIN users u ON u.id=o.user_id WHERE a.id=$1 AND p.id=$2 AND o.id=$3`, attemptID, paymentID, orderID).Scan(&attemptID, &paymentID, &orderID, &ref, &currency, &current, &currentAttempt, &orderStatus, &amount, &previousUpdated, &recipient, &previousProviderStatus, &previousProviderDetail, &previousRefunded, &previousExternalID)
	if err != nil {
		return "", err
	}
	if (candidateByReference && previousExternalID != "" && previousExternalID != p.ID) || (!candidateByReference && previousExternalID != p.ID) {
		return "", app.ErrConflict
	}
	if candidateByReference && previousExternalID == "" {
		if _, err = tx.Exec(ctx, `UPDATE payment_attempts SET external_payment_id=$2 WHERE id=$1 AND external_payment_id IS NULL`, attemptID, p.ID); err != nil {
			return "", err
		}
		previousExternalID = p.ID
	}
	if currency != "BRL" || p.Currency != "BRL" || amount != p.AmountCents || ref != p.ExternalReference {
		return "", app.ErrValueMismatch
	}
	identicalSnapshot := p.Status == previousProviderStatus && p.StatusDetail == previousProviderDetail && p.Currency == currency && p.AmountCents == amount && p.RefundedCents == previousRefunded && p.ExternalReference == ref && (previousExternalID == "" || p.ID == previousExternalID)
	financialStateCoherent := current == internalStatus(p.Status, p.RefundedCents) && currentAttempt == attemptStatus(p.Status, p.StatusDetail, p.RefundedCents) && (internalStatus(p.Status, p.RefundedCents) != "paid" || orderStatus == "confirmed")
	finishIdentical := func() (app.WebhookInboxDisposition, error) {
		if internalStatus(p.Status, p.RefundedCents) == "paid" {
			if _, err := tx.Exec(ctx, `SELECT create_production_jobs_for_paid_order($1)`, orderID); err != nil {
				return "", err
			}
		}
		if err := r.finishReconciliationTx(ctx, tx, w, attemptID, inbox, app.WebhookInboxProcessed); err != nil {
			return "", err
		}
		return app.WebhookInboxProcessed, nil
	}
	if p.UpdatedAt == nil {
		if !identicalSnapshot {
			return "", app.ErrProviderSnapshotUnordered
		}
		if financialStateCoherent {
			return finishIdentical()
		}
		if previousUpdated != nil {
			return "", app.ErrProviderSnapshotUnordered
		}
	}
	if previousUpdated != nil {
		if p.UpdatedAt.Before(*previousUpdated) {
			if err = r.finishReconciliationTx(ctx, tx, w, attemptID, inbox, app.WebhookInboxIgnored); err != nil {
				return "", err
			}
			return app.WebhookInboxIgnored, nil
		}
		if p.UpdatedAt.Equal(*previousUpdated) {
			if !identicalSnapshot {
				return "", app.ErrProviderSnapshotConflict
			}
			if financialStateCoherent {
				return finishIdentical()
			}
		}
	}
	status := internalStatus(p.Status, p.RefundedCents)
	attemptState := attemptStatus(p.Status, p.StatusDetail, p.RefundedCents)
	paid := int64(0)
	var paidAt *time.Time
	if p.Status == "approved" || p.Status == "refunded" || p.Status == "charged_back" {
		paid = amount
		paidAt = p.ApprovedAt
		if paidAt == nil {
			n := time.Now()
			paidAt = &n
		}
	}
	_, err = tx.Exec(ctx, `UPDATE payment_attempts SET status=$2,provider_status=$3,provider_status_detail=nullif($4,''),provider_updated_at=CASE WHEN $5::timestamptz IS NULL THEN provider_updated_at ELSE $5 END,updated_at=now() WHERE id=$1`, attemptID, attemptState, p.Status, p.StatusDetail, p.UpdatedAt)
	if err != nil {
		return "", err
	}
	_, err = tx.Exec(ctx, `UPDATE payments SET status=$2,paid_amount_cents=$3,refunded_amount_cents=$4,paid_at=$5,updated_at=now() WHERE id=$1`, paymentID, status, paid, p.RefundedCents, paidAt)
	if err != nil {
		return "", err
	}
	if current != status {
		_, err = tx.Exec(ctx, `INSERT INTO payment_status_events(payment_id,payment_attempt_id,previous_status,new_status,source,metadata) VALUES($1,$2,$3,$4,'provider_webhook',jsonb_build_object('provider_status',$5::text,'provider_status_detail',$6::text))`, paymentID, attemptID, current, status, p.Status, p.StatusDetail)
		if err != nil {
			return "", err
		}
	}
	if status == "paid" && orderStatus == "pending_payment" {
		tag, updateErr := tx.Exec(ctx, `UPDATE orders SET status='confirmed',updated_at=now() WHERE id=$1 AND status='pending_payment' AND total_cents=$2 AND payment_readiness='ready'`, orderID, amount)
		if updateErr != nil {
			return "", updateErr
		}
		if tag.RowsAffected() != 1 {
			return "", app.ErrConflict
		}
		_, err = tx.Exec(ctx, `INSERT INTO order_status_events(order_id,status,description,metadata) VALUES($1,'confirmed','Pagamento confirmado pelo Mercado Pago',jsonb_build_object('external_payment_id',$2::text))`, orderID, p.ID)
		if err != nil {
			return "", err
		}
		if r.emailOutbox != nil {
			if err = r.emailOutbox.EnqueueTx(ctx, tx, recipient, "order_confirmed", mail.TemplateData{Reference: ref, Status: "confirmed"}); err != nil {
				return "", err
			}
		}
	} else if status == "paid" && orderStatus != "confirmed" {
		return "", app.ErrConflict
	}
	if status == "paid" {
		if _, err = tx.Exec(ctx, `SELECT create_production_jobs_for_paid_order($1)`, orderID); err != nil {
			return "", err
		}
	}
	if p.RefundedCents > 0 {
		_, err = tx.Exec(ctx, `INSERT INTO payment_refunds(payment_id,payment_attempt_id,provider,external_refund_id,idempotency_key,amount_cents,status,reason,processed_at) VALUES($1,$2,'mercado_pago',null,'reconcile-'||$3,$4,'succeeded','Sincronizado pelo status do provedor',now()) ON CONFLICT(idempotency_key) DO UPDATE SET amount_cents=excluded.amount_cents,status=excluded.status,processed_at=now()`, paymentID, attemptID, p.ID, p.RefundedCents)
		if err != nil {
			return "", err
		}
	}
	if err = r.finishReconciliationTx(ctx, tx, w, attemptID, inbox, app.WebhookInboxProcessed); err != nil {
		return "", err
	}
	return app.WebhookInboxProcessed, nil
}

func (r *PaymentRepository) finishReconciliationTx(ctx context.Context, tx pgx.Tx, w domain.Webhook, attemptID string, inbox *domain.ClaimedWebhook, disposition app.WebhookInboxDisposition) error {
	if inbox != nil {
		status := string(disposition)
		if status != "processed" && status != "ignored" {
			return app.ErrWebhookInboxInvalidTransition
		}
		tag, err := tx.Exec(ctx, `UPDATE payment_webhook_inbox SET status=$3,lease_token=NULL,lease_expires_at=NULL,completed_at=clock_timestamp(),updated_at=clock_timestamp() WHERE id=$1 AND status='processing' AND lease_token=$2::uuid AND lease_expires_at>clock_timestamp()`, inbox.ID, inbox.LeaseToken, status)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return app.ErrWebhookInboxLeaseLost
		}
		return nil
	}
	legacyStatus := "processed"
	if disposition == app.WebhookInboxIgnored {
		legacyStatus = "ignored"
	}
	_, err := tx.Exec(ctx, `UPDATE payment_webhook_events SET payment_attempt_id=$2,processing_status=$3,processed_at=now(),processing_error=null WHERE provider='mercado_pago' AND external_event_id=$1`, w.EventID, attemptID, legacyStatus)
	return err
}
