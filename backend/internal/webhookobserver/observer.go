// Package webhookobserver provides an isolated, in-memory receiver for
// observing Mercado Pago Sandbox webhook delivery metadata. It has no database
// or financial-processing dependencies.
package webhookobserver

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

const webhookPath = "/webhooks/mercado-pago"

var errInvalidSignature = errors.New("invalid webhook signature")

type Config struct {
	SandboxSecret string
	ControlToken  string
	MaxRecords    int
	MaxBodyBytes  int64
	Now           func() time.Time
}

type Observer struct {
	secret       []byte
	controlToken []byte
	fingerprint  [32]byte
	maxRecords   int
	maxBodyBytes int64
	now          func() time.Time

	mu            sync.Mutex
	received      []record
	failuresLeft  int
	failureStatus int
	successStatus int
}

type record struct {
	id                  string
	receivedAt          time.Time
	requestIDHash       string
	timestampHash       string
	resourceIDHash      string
	notificationIDHash  string
	notificationPresent bool
	payloadHash         string
	retryHeader         string
	responseStatus      int
}

type Report struct {
	Environment string         `json:"environment"`
	Count       int            `json:"count"`
	Records     []ReportRecord `json:"records"`
}

type ReportRecord struct {
	LocalID                 string `json:"local_id"`
	OffsetMilliseconds      int64  `json:"offset_ms"`
	RequestIDFingerprint    string `json:"request_id_fingerprint"`
	RequestIDComparison     string `json:"request_id_comparison"`
	TimestampFingerprint    string `json:"timestamp_fingerprint"`
	TimestampComparison     string `json:"timestamp_comparison"`
	ResourceFingerprint     string `json:"resource_fingerprint"`
	ResourceComparison      string `json:"resource_comparison"`
	NotificationIDPresent   bool   `json:"notification_id_present"`
	NotificationFingerprint string `json:"notification_id_fingerprint,omitempty"`
	NotificationComparison  string `json:"notification_id_comparison"`
	PayloadFingerprint      string `json:"payload_fingerprint"`
	PayloadComparison       string `json:"payload_comparison"`
	RetryHeader             string `json:"retry_header,omitempty"`
	ResponseStatus          int    `json:"response_status"`
}

type responsePlan struct {
	FailCount     int `json:"fail_count"`
	FailureStatus int `json:"failure_status"`
	SuccessStatus int `json:"success_status"`
}

func New(config Config) (*Observer, error) {
	if len(config.SandboxSecret) < 16 {
		return nil, errors.New("sandbox webhook secret is required")
	}
	if len(config.ControlToken) < 32 {
		return nil, errors.New("control token must contain at least 32 bytes")
	}
	if config.MaxRecords == 0 {
		config.MaxRecords = 100
	}
	if config.MaxRecords < 1 || config.MaxRecords > 1000 {
		return nil, errors.New("max records must be between 1 and 1000")
	}
	if config.MaxBodyBytes == 0 {
		config.MaxBodyBytes = 64 << 10
	}
	if config.MaxBodyBytes < 1 || config.MaxBodyBytes > 1<<20 {
		return nil, errors.New("max body bytes must be between 1 and 1048576")
	}
	if config.Now == nil {
		config.Now = time.Now
	}
	observer := &Observer{
		secret:        []byte(config.SandboxSecret),
		controlToken:  []byte(config.ControlToken),
		maxRecords:    config.MaxRecords,
		maxBodyBytes:  config.MaxBodyBytes,
		now:           config.Now,
		failureStatus: http.StatusServiceUnavailable,
		successStatus: http.StatusCreated,
	}
	if _, err := rand.Read(observer.fingerprint[:]); err != nil {
		return nil, errors.New("could not initialize ephemeral report fingerprints")
	}
	return observer, nil
}

// WebhookHandler accepts only authenticated Sandbox-signed deliveries. It
// deliberately does not enforce timestamp freshness: this tool has no
// financial effects and is meant to observe old signed retries. Its output is
// bounded and held only in memory.
func (o *Observer) WebhookHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != webhookPath {
			http.NotFound(w, r)
			return
		}
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		ids, ok := r.URL.Query()["data.id"]
		if !ok || len(ids) != 1 || strings.TrimSpace(ids[0]) == "" || strings.TrimSpace(ids[0]) != ids[0] {
			http.Error(w, "invalid webhook", http.StatusUnauthorized)
			return
		}
		requestID := r.Header.Get("X-Request-Id")
		signature := r.Header.Get("X-Signature")
		timestamp, valid := verifySignature(signature, requestID, ids[0], o.secret)
		if !valid {
			http.Error(w, "invalid webhook", http.StatusUnauthorized)
			return
		}
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, o.maxBodyBytes))
		defer clear(body)
		if err != nil || !validJSONObject(body) {
			http.Error(w, "invalid webhook", http.StatusBadRequest)
			return
		}

		var envelope map[string]json.RawMessage
		_ = json.Unmarshal(body, &envelope)
		notificationRaw, notificationPresent := envelope["id"]
		if bytesEqualNull(notificationRaw) {
			notificationPresent = false
		}
		bodySum := sha256.Sum256(body)
		notificationHash := ""
		if notificationPresent {
			notificationHash = o.fingerprintValue("notification", notificationRaw)
		}
		retryHeader := sanitizedRetryHeader(r.Header.Get("X-Retry"))

		o.mu.Lock()
		if len(o.received) >= o.maxRecords {
			o.mu.Unlock()
			http.Error(w, "observer capacity reached", http.StatusServiceUnavailable)
			return
		}
		status := o.successStatus
		if o.failuresLeft > 0 {
			o.failuresLeft--
			status = o.failureStatus
		}
		receivedAt := o.now().UTC()
		localID, err := randomID()
		if err != nil {
			o.mu.Unlock()
			http.Error(w, "observer unavailable", http.StatusServiceUnavailable)
			return
		}
		entry := record{
			id:                  localID,
			receivedAt:          receivedAt,
			requestIDHash:       o.fingerprintValue("request-id", []byte(requestID)),
			timestampHash:       o.fingerprintValue("timestamp", []byte(timestamp)),
			resourceIDHash:      o.fingerprintValue("resource-id", []byte(strings.ToLower(ids[0]))),
			notificationIDHash:  notificationHash,
			notificationPresent: notificationPresent,
			payloadHash:         o.fingerprintValue("payload-sha256", bodySum[:]),
			retryHeader:         retryHeader,
			responseStatus:      status,
		}
		o.received = append(o.received, entry)
		o.mu.Unlock()
		w.WriteHeader(status)
	})
}

// ControlHandler is intended for a separate loopback-only listener. Never
// forward this listener through a public tunnel or reverse proxy.
func (o *Observer) ControlHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !o.authorized(r) {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		switch {
		case r.URL.Path == "/control/report" && r.Method == http.MethodGet:
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			_ = json.NewEncoder(w).Encode(o.Report())
		case r.URL.Path == "/control/response-plan" && r.Method == http.MethodPost:
			o.configureResponsePlan(w, r)
		case r.URL.Path == "/control/reset" && r.Method == http.MethodPost:
			o.mu.Lock()
			o.received = nil
			o.failuresLeft = 0
			o.failureStatus = http.StatusServiceUnavailable
			o.successStatus = http.StatusCreated
			o.mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	})
}

func (o *Observer) configureResponsePlan(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	var plan responsePlan
	if err := decoder.Decode(&plan); err != nil || plan.FailCount < 0 || plan.FailCount > 100 ||
		(plan.FailureStatus != http.StatusInternalServerError && plan.FailureStatus != http.StatusServiceUnavailable) ||
		(plan.SuccessStatus != http.StatusOK && plan.SuccessStatus != http.StatusCreated) {
		http.Error(w, "invalid response plan", http.StatusBadRequest)
		return
	}
	o.mu.Lock()
	o.failuresLeft = plan.FailCount
	o.failureStatus = plan.FailureStatus
	o.successStatus = plan.SuccessStatus
	o.mu.Unlock()
	w.WriteHeader(http.StatusNoContent)
}

func (o *Observer) Report() Report {
	o.mu.Lock()
	entries := append([]record(nil), o.received...)
	o.mu.Unlock()
	report := Report{Environment: "sandbox_observation_only", Count: len(entries), Records: make([]ReportRecord, 0, len(entries))}
	if len(entries) == 0 {
		return report
	}
	first := entries[0].receivedAt
	var previous *record
	for i := range entries {
		entry := entries[i]
		r := ReportRecord{
			LocalID:                entry.id,
			OffsetMilliseconds:     entry.receivedAt.Sub(first).Milliseconds(),
			RequestIDFingerprint:   entry.requestIDHash,
			RequestIDComparison:    compareWithPrevious(previous, func(p *record) string { return p.requestIDHash }, entry.requestIDHash),
			TimestampFingerprint:   entry.timestampHash,
			TimestampComparison:    compareWithPrevious(previous, func(p *record) string { return p.timestampHash }, entry.timestampHash),
			ResourceFingerprint:    entry.resourceIDHash,
			ResourceComparison:     compareWithPrevious(previous, func(p *record) string { return p.resourceIDHash }, entry.resourceIDHash),
			NotificationIDPresent:  entry.notificationPresent,
			NotificationComparison: compareWithPrevious(previous, func(p *record) string { return p.notificationIDHash }, entry.notificationIDHash),
			PayloadFingerprint:     entry.payloadHash,
			PayloadComparison:      compareWithPrevious(previous, func(p *record) string { return p.payloadHash }, entry.payloadHash),
			RetryHeader:            entry.retryHeader,
			ResponseStatus:         entry.responseStatus,
		}
		if entry.notificationPresent {
			r.NotificationFingerprint = entry.notificationIDHash
		}
		report.Records = append(report.Records, r)
		previous = &entries[i]
	}
	return report
}

func (o *Observer) authorized(r *http.Request) bool {
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		return false
	}
	const prefix = "Bearer "
	value := r.Header.Get("Authorization")
	if !strings.HasPrefix(value, prefix) {
		return false
	}
	return hmac.Equal([]byte(strings.TrimPrefix(value, prefix)), o.controlToken)
}

func (o *Observer) fingerprintValue(context string, value []byte) string {
	mac := hmac.New(sha256.New, o.fingerprint[:])
	_, _ = mac.Write([]byte(context))
	_, _ = mac.Write([]byte{0})
	_, _ = mac.Write(value)
	return hex.EncodeToString(mac.Sum(nil))
}

func verifySignature(signature, requestID, dataID string, secret []byte) (string, bool) {
	if requestID == "" || dataID == "" || len(secret) == 0 || len(signature) > 1024 {
		return "", false
	}
	var timestamp, hash string
	seenTimestamp, seenHash := false, false
	for _, part := range strings.Split(signature, ",") {
		pair := strings.SplitN(strings.TrimSpace(part), "=", 2)
		if len(pair) != 2 || pair[0] == "" || pair[1] == "" {
			return "", false
		}
		switch pair[0] {
		case "ts":
			if seenTimestamp || len(pair[1]) != 13 || !asciiDigits(pair[1]) {
				return "", false
			}
			seenTimestamp = true
			timestamp = pair[1]
		case "v1":
			if seenHash || len(pair[1]) != sha256.Size*2 {
				return "", false
			}
			if _, err := hex.DecodeString(pair[1]); err != nil {
				return "", false
			}
			seenHash = true
			hash = strings.ToLower(pair[1])
		}
	}
	if !seenTimestamp || !seenHash {
		return "", false
	}
	manifest := "id:" + strings.ToLower(dataID) + ";request-id:" + requestID + ";ts:" + timestamp + ";"
	mac := hmac.New(sha256.New, secret)
	_, _ = mac.Write([]byte(manifest))
	expected := hex.EncodeToString(mac.Sum(nil))
	return timestamp, hmac.Equal([]byte(expected), []byte(hash))
}

func validJSONObject(body []byte) bool {
	var value map[string]json.RawMessage
	return json.Valid(body) && json.Unmarshal(body, &value) == nil && value != nil
}

func bytesEqualNull(value []byte) bool { return len(value) == 0 || string(value) == "null" }

func asciiDigits(value string) bool {
	for _, r := range value {
		if r < '0' || r > '9' {
			return false
		}
	}
	return value != ""
}

func sanitizedRetryHeader(value string) string {
	if value == "" {
		return ""
	}
	count, err := strconv.Atoi(value)
	if err != nil || count < 0 || count > 1000 {
		return "present_unparseable"
	}
	return strconv.Itoa(count)
}

func compareWithPrevious(previous *record, selectValue func(*record) string, current string) string {
	if current == "" {
		return "not_present"
	}
	if previous == nil {
		return "baseline"
	}
	if selectValue(previous) == current {
		return "same"
	}
	return "different"
}

func randomID() (string, error) {
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return "", fmt.Errorf("generate local observer ID: %w", err)
	}
	id[6] = (id[6] & 0x0f) | 0x40
	id[8] = (id[8] & 0x3f) | 0x80
	encoded := hex.EncodeToString(id[:])
	return encoded[:8] + "-" + encoded[8:12] + "-" + encoded[12:16] + "-" + encoded[16:20] + "-" + encoded[20:], nil
}
