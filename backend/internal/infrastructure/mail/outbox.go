package mail

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	mathrand "math/rand/v2"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Payload struct {
	To, Kind string
	Data     TemplateData
}
type OutboxCipher struct {
	keys    map[int16][]byte
	Version int16
}

func NewOutboxCipher(encoded string, version int16) (*OutboxCipher, error) {
	return NewOutboxKeyring(version, map[int16]string{version: encoded})
}

// ParseOutboxKeyring applies identical parsing rules in the API and worker.
// An empty active version retains the legacy version-1 default.
func ParseOutboxKeyring(activeVersion, activeKey, historical string) (*OutboxCipher, error) {
	version := int64(1)
	var err error
	if strings.TrimSpace(activeVersion) != "" {
		version, err = strconv.ParseInt(strings.TrimSpace(activeVersion), 10, 16)
		if err != nil || version < 1 {
			return nil, errors.New("invalid email outbox key version")
		}
	}
	keys := map[int16]string{int16(version): activeKey}
	if strings.TrimSpace(historical) != "" {
		for _, entry := range strings.Split(historical, ",") {
			parts := strings.SplitN(strings.TrimSpace(entry), ":", 2)
			if len(parts) != 2 {
				return nil, errors.New("invalid historical email outbox key entry")
			}
			oldVersion, parseErr := strconv.ParseInt(strings.TrimSpace(parts[0]), 10, 16)
			if parseErr != nil || oldVersion < 1 || strings.TrimSpace(parts[1]) == "" {
				return nil, errors.New("invalid historical email outbox key entry")
			}
			if _, exists := keys[int16(oldVersion)]; exists {
				return nil, errors.New("duplicate email outbox key version")
			}
			keys[int16(oldVersion)] = strings.TrimSpace(parts[1])
		}
	}
	return NewOutboxKeyring(int16(version), keys)
}
func NewOutboxKeyring(active int16, encoded map[int16]string) (*OutboxCipher, error) {
	if active < 1 || len(encoded) == 0 {
		return nil, errors.New("email outbox key must contain 32 base64 bytes")
	}
	keys := make(map[int16][]byte, len(encoded))
	for version, value := range encoded {
		key, e := base64.StdEncoding.DecodeString(value)
		if e != nil || len(key) != 32 || version < 1 {
			return nil, errors.New("email outbox key must contain 32 base64 bytes")
		}
		keys[version] = key
	}
	if _, ok := keys[active]; !ok {
		return nil, errors.New("active email outbox key is unavailable")
	}
	return &OutboxCipher{keys: keys, Version: active}, nil
}
func (c *OutboxCipher) encrypt(value []byte) ([]byte, error) {
	return c.Encrypt(value)
}
func (c *OutboxCipher) Encrypt(value []byte) ([]byte, error) {
	block, e := aes.NewCipher(c.keys[c.Version])
	if e != nil {
		return nil, e
	}
	gcm, e := cipher.NewGCM(block)
	if e != nil {
		return nil, e
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, e = rand.Read(nonce); e != nil {
		return nil, e
	}
	return gcm.Seal(nonce, nonce, value, []byte(fmt.Sprintf("loja3d:email:v%d", c.Version))), nil
}
func (c *OutboxCipher) decrypt(value []byte, version int16) ([]byte, error) {
	return c.Decrypt(value, version)
}
func (c *OutboxCipher) Decrypt(value []byte, version int16) ([]byte, error) {
	key, ok := c.keys[version]
	if !ok {
		return nil, errors.New("email outbox key version unavailable")
	}
	block, e := aes.NewCipher(key)
	if e != nil {
		return nil, e
	}
	gcm, e := cipher.NewGCM(block)
	if e != nil || len(value) < gcm.NonceSize() {
		return nil, errors.New("invalid email ciphertext")
	}
	return gcm.Open(nil, value[:gcm.NonceSize()], value[gcm.NonceSize():], []byte(fmt.Sprintf("loja3d:email:v%d", version)))
}

type Outbox struct {
	pool   *pgxpool.Pool
	cipher *OutboxCipher
}

func NewOutbox(pool *pgxpool.Pool, cipher *OutboxCipher) *Outbox { return &Outbox{pool, cipher} }
func hash(value string) string {
	s := sha256.Sum256([]byte(strings.ToLower(strings.TrimSpace(value))))
	return hex.EncodeToString(s[:])
}
func (o *Outbox) enqueue(ctx context.Context, to, kind string, data TemplateData) error {
	return o.EnqueueTx(ctx, nil, to, kind, data)
}
func (o *Outbox) EnqueueTx(ctx context.Context, tx pgx.Tx, to, kind string, data TemplateData) error {
	if ValidateAddress(to) != nil {
		return errors.New("invalid recipient")
	}
	payload, _ := json.Marshal(Payload{to, kind, data})
	encrypted, e := o.cipher.encrypt(payload)
	for i := range payload {
		payload[i] = 0
	}
	if e != nil {
		return e
	}
	idempotency := kind + "/" + hash(to+"|"+data.Link+"|"+data.Reference+"|"+data.Status+"|"+data.Decision)
	query := `INSERT INTO email_outbox(message_type,recipient_hash,payload_ciphertext,key_version,idempotency_key,expires_at) VALUES($1,$2,$3,$4,$5,now()+make_interval(secs=>$6)) ON CONFLICT(idempotency_key) DO NOTHING`
	if tx != nil {
		_, e = tx.Exec(ctx, query, kind, hash(to), encrypted, o.cipher.Version, idempotency, int64(LinkExpiry(kind).Seconds()))
	} else {
		_, e = o.pool.Exec(ctx, query, kind, hash(to), encrypted, o.cipher.Version, idempotency, int64(LinkExpiry(kind).Seconds()))
	}
	return e
}

var fixtureUUIDPattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

const runOwnedClaimQuery = `WITH quota_lock AS (SELECT pg_advisory_xact_lock(1280269391)), candidates AS (
	SELECT e.id FROM email_outbox e CROSS JOIN quota_lock
	WHERE e.id=ANY($1::uuid[]) AND e.idempotency_key LIKE $2 || '%'
	AND e.expires_at>now()
	AND ((e.status IN('pending','retry') AND e.next_attempt_at<=now() AND e.attempts<8)
	 OR (e.status='processing' AND (e.locked_at IS NULL OR e.locked_at<now()-interval '5 minutes') AND e.attempts<8))
	AND NOT EXISTS(SELECT 1 FROM email_suppressions s WHERE s.recipient_hash=e.recipient_hash)
	AND (SELECT count(*) FROM email_outbox WHERE (provider_message_id IS NOT NULL AND processed_at>=date_trunc('day',now())) OR (status='processing' AND locked_at>=date_trunc('day',now())))<100
	ORDER BY e.created_at FOR UPDATE OF e SKIP LOCKED
) UPDATE email_outbox e SET status='processing',locked_at=now(),attempts=attempts+1 FROM candidates c WHERE e.id=c.id
RETURNING e.id,e.message_type,e.idempotency_key,e.payload_ciphertext,e.key_version,e.attempts,e.expires_at`

// EnqueueRunOwned creates a synthetic message in an execution-specific
// idempotency namespace and returns its row ID. Production enqueue paths do
// not use this method; it is intended for disposable privilege-test journeys.
func (o *Outbox) EnqueueRunOwned(ctx context.Context, runID, to, kind string, data TemplateData) (string, error) {
	if o == nil || o.pool == nil || o.cipher == nil || !fixtureUUIDPattern.MatchString(runID) || ValidateAddress(to) != nil || kind == "" || len(kind) > 80 {
		return "", errors.New("run-owned outbox fixture request is invalid")
	}
	payload, err := json.Marshal(Payload{to, kind, data})
	if err != nil {
		return "", errors.New("run-owned outbox fixture payload is invalid")
	}
	encrypted, err := o.cipher.encrypt(payload)
	for i := range payload {
		payload[i] = 0
	}
	if err != nil {
		return "", errors.New("run-owned outbox fixture encryption failed")
	}
	key := runOwnedIdempotencyKey(runID, to, kind, data)
	tx, err := o.pool.Begin(ctx)
	if err != nil {
		return "", errors.New("run-owned outbox fixture transaction failed")
	}
	defer tx.Rollback(ctx)
	var id string
	err = tx.QueryRow(ctx, `INSERT INTO email_outbox(message_type,recipient_hash,payload_ciphertext,key_version,idempotency_key,expires_at) VALUES($1,$2,$3,$4,$5,now()+make_interval(secs=>$6)) ON CONFLICT(idempotency_key) DO NOTHING RETURNING id::text`, kind, hash(to), encrypted, o.cipher.Version, key, int64(LinkExpiry(kind).Seconds())).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		err = tx.QueryRow(ctx, `SELECT id::text FROM email_outbox WHERE idempotency_key=$1 AND message_type=$2 AND recipient_hash=$3`, key, kind, hash(to)).Scan(&id)
	}
	if err != nil {
		return "", errors.New("run-owned outbox fixture could not be persisted")
	}
	if err = tx.Commit(ctx); err != nil {
		return "", errors.New("run-owned outbox fixture commit failed")
	}
	return id, nil
}

func runOwnedIdempotencyKey(runID, to, kind string, data TemplateData) string {
	content := hash(to + "|" + data.Link + "|" + data.Reference + "|" + data.Status + "|" + data.Decision)
	return "privilege-test/" + runID + "/" + kind + "/" + content
}
func (o *Outbox) CancelPendingTx(ctx context.Context, tx pgx.Tx, to, kind string) error {
	_, e := tx.Exec(ctx, `UPDATE email_outbox SET status='expired',processed_at=now(),locked_at=NULL,last_error_code='superseded' WHERE recipient_hash=$1 AND message_type=$2 AND status IN('pending','retry')`, hash(to), kind)
	return e
}
func (o *Outbox) SendVerification(ctx context.Context, to, link string) error {
	return o.enqueue(ctx, to, "verify_email", TemplateData{Link: link})
}
func (o *Outbox) SendPasswordReset(ctx context.Context, to, link string) error {
	return o.enqueue(ctx, to, "password_reset", TemplateData{Link: link})
}
func (o *Outbox) SendMagicLink(ctx context.Context, to, link string) error {
	return o.enqueue(ctx, to, "magic_link", TemplateData{Link: link})
}
func (o *Outbox) SendDecision(ctx context.Context, to, reference, decision string) error {
	return o.enqueue(ctx, to, "quote_decision", TemplateData{Reference: reference, Decision: decision})
}
func (o *Outbox) SendSecurityEvent(ctx context.Context, to, kind string) error {
	return o.enqueue(ctx, to, kind, TemplateData{})
}

type Item struct {
	ID, Kind, Idempotency string
	Ciphertext            []byte
	KeyVersion            int16
	Attempts              int
	ExpiresAt             time.Time
}

type RunOwnedState struct {
	Status, ProviderMessageID, LastErrorCode string
	Attempts                                 int
}

// RunOwnedMessageState returns only operational state for a message in the
// caller's explicit test-run namespace. It never returns encrypted payload.
func (o *Outbox) RunOwnedMessageState(ctx context.Context, runID, id string) (RunOwnedState, error) {
	if o == nil || o.pool == nil || !fixtureUUIDPattern.MatchString(runID) || !fixtureUUIDPattern.MatchString(id) {
		return RunOwnedState{}, errors.New("run-owned outbox state request is invalid")
	}
	var state RunOwnedState
	err := o.pool.QueryRow(ctx, `SELECT status,attempts,coalesce(provider_message_id,''),coalesce(last_error_code,'') FROM email_outbox WHERE id=$1::uuid AND idempotency_key LIKE $2 || '%'`, id, "privilege-test/"+runID+"/").Scan(&state.Status, &state.Attempts, &state.ProviderMessageID, &state.LastErrorCode)
	if err != nil {
		return RunOwnedState{}, errors.New("run-owned outbox state is unavailable")
	}
	return state, nil
}

func (o *Outbox) RunOwnedProviderMessageExists(ctx context.Context, runID, providerMessageID string) (bool, error) {
	if o == nil || o.pool == nil || !fixtureUUIDPattern.MatchString(runID) || providerMessageID == "" || len(providerMessageID) > 128 {
		return false, errors.New("run-owned provider message lookup is invalid")
	}
	var exists bool
	err := o.pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM email_outbox WHERE provider_message_id=$1 AND idempotency_key LIKE $2 || '%')`, providerMessageID, "privilege-test/"+runID+"/").Scan(&exists)
	if err != nil {
		return false, errors.New("run-owned provider message lookup failed")
	}
	return exists, nil
}

// ClaimRunOwned claims only the explicit row IDs created in a run's unique
// namespace. It preserves Claim's eligibility, suppression, daily quota,
// transaction and SKIP LOCKED semantics without touching unrelated rows.
func (o *Outbox) ClaimRunOwned(ctx context.Context, runID string, ids []string) ([]Item, error) {
	if o == nil || o.pool == nil || !fixtureUUIDPattern.MatchString(runID) || len(ids) == 0 || len(ids) > 100 {
		return nil, errors.New("run-owned outbox claim request is invalid")
	}
	seen := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		if !fixtureUUIDPattern.MatchString(id) {
			return nil, errors.New("run-owned outbox claim ID is invalid")
		}
		if _, exists := seen[id]; exists {
			return nil, errors.New("run-owned outbox claim contains duplicate IDs")
		}
		seen[id] = struct{}{}
	}
	tx, err := o.pool.Begin(ctx)
	if err != nil {
		return nil, errors.New("run-owned outbox claim transaction failed")
	}
	defer tx.Rollback(ctx)
	rows, err := tx.Query(ctx, runOwnedClaimQuery, ids, "privilege-test/"+runID+"/")
	if err != nil {
		return nil, errors.New("run-owned outbox claim failed")
	}
	items := make([]Item, 0, len(ids))
	for rows.Next() {
		var item Item
		if err = rows.Scan(&item.ID, &item.Kind, &item.Idempotency, &item.Ciphertext, &item.KeyVersion, &item.Attempts, &item.ExpiresAt); err != nil {
			rows.Close()
			return nil, errors.New("run-owned outbox claim result is invalid")
		}
		items = append(items, item)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, errors.New("run-owned outbox claim result is incomplete")
	}
	if err = tx.Commit(ctx); err != nil {
		return nil, errors.New("run-owned outbox claim commit failed")
	}
	return items, nil
}

func (o *Outbox) Claim(ctx context.Context, limit int) ([]Item, error) {
	if limit <= 0 {
		return nil, errors.New("email outbox claim limit must be positive")
	}
	tx, e := o.pool.Begin(ctx)
	if e != nil {
		return nil, e
	}
	defer tx.Rollback(ctx)
	// A worker may die on its last allowed attempt. Close exhausted stale
	// claims instead of leaving them stuck or violating attempts <= 8.
	_, e = tx.Exec(ctx, `UPDATE email_outbox SET status='failed',processed_at=now(),locked_at=NULL,last_error_code='attempts_exhausted' WHERE attempts>=8 AND (status IN('pending','retry') OR (status='processing' AND (locked_at IS NULL OR locked_at<now()-interval '5 minutes'))) `)
	if e != nil {
		return nil, e
	}
	rows, e := tx.Query(ctx, `WITH quota_lock AS (SELECT pg_advisory_xact_lock(1280269391)), candidates AS (SELECT e.id FROM email_outbox e CROSS JOIN quota_lock WHERE e.expires_at>now() AND ((e.status IN('pending','retry') AND e.next_attempt_at<=now() AND e.attempts<8) OR (e.status='processing' AND (e.locked_at IS NULL OR e.locked_at<now()-interval '5 minutes') AND e.attempts<8)) AND NOT EXISTS(SELECT 1 FROM email_suppressions s WHERE s.recipient_hash=e.recipient_hash) AND (SELECT count(*) FROM email_outbox WHERE (provider_message_id IS NOT NULL AND processed_at>=date_trunc('day',now())) OR (status='processing' AND locked_at>=date_trunc('day',now())))<100 ORDER BY e.created_at FOR UPDATE OF e SKIP LOCKED LIMIT $1) UPDATE email_outbox e SET status='processing',locked_at=now(),attempts=attempts+1 FROM candidates c WHERE e.id=c.id RETURNING e.id,e.message_type,e.idempotency_key,e.payload_ciphertext,e.key_version,e.attempts,e.expires_at`, limit)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	var result []Item
	for rows.Next() {
		var i Item
		if e = rows.Scan(&i.ID, &i.Kind, &i.Idempotency, &i.Ciphertext, &i.KeyVersion, &i.Attempts, &i.ExpiresAt); e != nil {
			return nil, e
		}
		result = append(result, i)
	}
	if e = rows.Err(); e != nil {
		return nil, e
	}
	rows.Close()
	if e = tx.Commit(ctx); e != nil {
		return nil, e
	}
	return result, nil
}
func (o *Outbox) ExpireDue(ctx context.Context) (int64, error) {
	tag, e := o.pool.Exec(ctx, `UPDATE email_outbox SET status='expired',processed_at=now(),locked_at=NULL,last_error_code='expired' WHERE expires_at<=now() AND status IN('pending','retry','processing')`)
	return tag.RowsAffected(), e
}
func (o *Outbox) SuppressPending(ctx context.Context) (int64, error) {
	tag, e := o.pool.Exec(ctx, `UPDATE email_outbox e SET status='failed',processed_at=now(),locked_at=NULL,last_error_code='recipient_suppressed' FROM email_suppressions s WHERE s.recipient_hash=e.recipient_hash AND e.status IN('pending','retry')`)
	return tag.RowsAffected(), e
}
func (o *Outbox) Cleanup(ctx context.Context, messageRetention, eventRetention time.Duration) (int64, int64, error) {
	if messageRetention <= 0 || eventRetention <= 0 {
		return 0, 0, errors.New("email retention must be positive")
	}
	tx, e := o.pool.Begin(ctx)
	if e != nil {
		return 0, 0, e
	}
	defer tx.Rollback(ctx)
	messages, e := tx.Exec(ctx, `DELETE FROM email_outbox WHERE status IN('sent','delivered','bounced','complained','failed','expired') AND coalesce(processed_at,created_at)<now()-make_interval(secs=>$1)`, int64(messageRetention.Seconds()))
	if e != nil {
		return 0, 0, e
	}
	events, e := tx.Exec(ctx, `DELETE FROM email_delivery_events WHERE created_at<now()-make_interval(secs=>$1)`, int64(eventRetention.Seconds()))
	if e != nil {
		return 0, 0, e
	}
	if e = tx.Commit(ctx); e != nil {
		return 0, 0, e
	}
	return messages.RowsAffected(), events.RowsAffected(), nil
}
func (o *Outbox) Message(item Item, from, reply string) (Message, error) {
	plain, e := o.cipher.decrypt(item.Ciphertext, item.KeyVersion)
	if e != nil {
		return Message{}, e
	}
	defer func() {
		for i := range plain {
			plain[i] = 0
		}
	}()
	var p Payload
	if e = json.Unmarshal(plain, &p); e != nil {
		return Message{}, e
	}
	rendered, e := Render(p.Kind, p.Data)
	if e != nil {
		return Message{}, e
	}
	return Message{From: from, ReplyTo: reply, To: p.To, Subject: rendered.Subject, HTML: rendered.HTML, Text: rendered.Text, IdempotencyKey: item.Idempotency}, nil
}
func (o *Outbox) Sent(ctx context.Context, id, provider string) error {
	_, e := o.pool.Exec(ctx, `UPDATE email_outbox SET status='sent',provider_message_id=$2,processed_at=now(),locked_at=NULL,last_error_code=NULL WHERE id=$1 AND status='processing'`, id, provider)
	return e
}
func (o *Outbox) Expired(ctx context.Context, id string) error {
	_, e := o.pool.Exec(ctx, `UPDATE email_outbox SET status='expired',processed_at=now(),locked_at=NULL,last_error_code='expired' WHERE id=$1`, id)
	return e
}
func (o *Outbox) Failed(ctx context.Context, item Item, code string, permanent bool) error {
	status := "retry"
	if permanent || item.Attempts >= 8 {
		status = "failed"
	}
	delay := time.Duration(math.Pow(2, float64(item.Attempts)))*time.Minute + time.Duration(mathrand.IntN(30))*time.Second
	_, e := o.pool.Exec(ctx, `UPDATE email_outbox SET status=$2,next_attempt_at=now()+make_interval(secs=>$3),locked_at=NULL,last_error_code=$4,processed_at=CASE WHEN $2='failed' THEN now() ELSE NULL END WHERE id=$1`, item.ID, status, int64(delay.Seconds()), code)
	return e
}
func (o *Outbox) Pending(ctx context.Context) (int64, error) {
	var n int64
	e := o.pool.QueryRow(ctx, `SELECT count(*) FROM email_outbox WHERE status IN('pending','retry','processing')`).Scan(&n)
	return n, e
}
func IsPermanent(err error) bool { var target PermanentError; return errors.As(err, &target) }

func errorClass(err error) string {
	var postgresErr *pgconn.PgError
	if errors.As(err, &postgresErr) {
		return "postgres_" + postgresErr.Code
	}
	var timeout interface{ Timeout() bool }
	if errors.As(err, &timeout) && timeout.Timeout() {
		return "network_timeout"
	}
	return fmt.Sprintf("%T", err)
}

type Worker struct {
	Outbox                           OutboxProcessor
	Sender                           EmailSender
	From, ReplyTo                    string
	Batch                            int
	Rate                             time.Duration
	MessageRetention, EventRetention time.Duration
	Logger                           *slog.Logger
}

type OutboxProcessor interface {
	Claim(context.Context, int) ([]Item, error)
	Cleanup(context.Context, time.Duration, time.Duration) (int64, int64, error)
	ExpireDue(context.Context) (int64, error)
	Expired(context.Context, string) error
	Failed(context.Context, Item, string, bool) error
	Message(Item, string, string) (Message, error)
	Sent(context.Context, string, string) error
	SuppressPending(context.Context) (int64, error)
}

func (w Worker) Run(ctx context.Context) error {
	if w.Outbox == nil || w.Sender == nil {
		return errors.New("email worker requires outbox and sender")
	}
	logger := w.Logger
	if logger == nil {
		logger = slog.Default()
	}
	if w.Batch <= 0 {
		w.Batch = 5
	}
	if w.Rate <= 0 {
		w.Rate = time.Second
	}
	if w.MessageRetention <= 0 {
		w.MessageRetention = 30 * 24 * time.Hour
	}
	if w.EventRetention <= 0 {
		w.EventRetention = 90 * 24 * time.Hour
	}
	ticker := time.NewTicker(w.Rate)
	cleanup := time.NewTicker(time.Hour)
	defer ticker.Stop()
	defer cleanup.Stop()
	logger.Info("transactional email worker started", "batch", w.Batch, "poll_interval", w.Rate)
	for {
		select {
		case <-ctx.Done():
			logger.Info("transactional email worker stopped", "reason", "context_cancelled")
			return nil
		case <-cleanup.C:
			messages, events, err := w.Outbox.Cleanup(ctx, w.MessageRetention, w.EventRetention)
			if err != nil {
				logger.Error("email outbox retention cleanup failed", "error_class", errorClass(err))
			} else if messages > 0 || events > 0 {
				logger.Info("email outbox retention cleanup completed", "messages_removed", messages, "events_removed", events)
			}
		case <-ticker.C:
			expired, err := w.Outbox.ExpireDue(ctx)
			if err != nil {
				logger.Error("email outbox expiration failed", "error_class", errorClass(err))
			} else if expired > 0 {
				logger.Info("expired email outbox messages", "count", expired)
			}
			suppressed, err := w.Outbox.SuppressPending(ctx)
			if err != nil {
				logger.Error("email suppression processing failed", "error_class", errorClass(err))
			} else if suppressed > 0 {
				logger.Info("suppressed email outbox messages", "count", suppressed)
			}
			items, e := w.Outbox.Claim(ctx, w.Batch)
			if e != nil {
				logger.Error("email outbox claim failed", "error_class", errorClass(e))
				continue
			}
			logger.Info("email outbox claim completed", "count", len(items))
			for _, item := range items {
				if !time.Now().Before(item.ExpiresAt) {
					if err := w.Outbox.Expired(ctx, item.ID); err != nil {
						logger.Error("expired email state update failed", "message_type", item.Kind, "error_class", errorClass(err))
					} else {
						logger.Info("email message expired before delivery", "message_type", item.Kind)
					}
					continue
				}
				message, e := w.Outbox.Message(item, w.From, w.ReplyTo)
				if e != nil {
					if updateErr := w.Outbox.Failed(ctx, item, "decrypt_or_render", true); updateErr != nil {
						logger.Error("email failure state update failed", "message_type", item.Kind, "reason", "decrypt_or_render", "error_class", errorClass(updateErr))
					} else {
						logger.Error("email decrypt or render failed", "message_type", item.Kind, "key_version", item.KeyVersion, "attempt", item.Attempts)
					}
					continue
				}
				// Recheck after rendering so an item that expired during that work
				// is not sent to the provider.
				if !time.Now().Before(item.ExpiresAt) {
					if err := w.Outbox.Expired(ctx, item.ID); err != nil {
						logger.Error("expired email state update failed", "message_type", item.Kind, "error_class", errorClass(err))
					}
					continue
				}
				sendCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
				provider, e := w.Sender.Send(sendCtx, message)
				cancel()
				if e != nil {
					permanent := IsPermanent(e)
					if updateErr := w.Outbox.Failed(ctx, item, "provider_error", permanent); updateErr != nil {
						logger.Error("email failure state update failed", "message_type", item.Kind, "reason", "provider_error", "permanent", permanent, "attempt", item.Attempts, "error_class", errorClass(updateErr))
					} else {
						logger.Error("email provider send failed", "message_type", item.Kind, "reason", "provider_error", "permanent", permanent, "attempt", item.Attempts)
					}
					continue
				}
				if e = w.Outbox.Sent(ctx, item.ID, provider); e != nil {
					logger.Error("email sent state update failed", "message_type", item.Kind, "attempt", item.Attempts, "error_class", errorClass(e))
					continue
				}
				logger.Info("email message sent", "message_type", item.Kind, "attempt", item.Attempts)
			}
		}
	}
}
