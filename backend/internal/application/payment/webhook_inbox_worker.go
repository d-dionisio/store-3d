package payment

import (
	"context"
	"errors"
	"math"
	"math/rand"
	"regexp"
	"strings"
	"sync"
	"time"

	domain "example.com/loja-3d/backend/internal/domain/payment"
)

var (
	ErrWebhookInboxProcessorUnavailable = errors.New("webhook inbox processor unavailable")
	ErrWebhookInboxLeaseLost            = errors.New("webhook inbox lease lost")
	ErrWebhookInboxInvalidTransition    = errors.New("invalid webhook inbox transition")
)

type WebhookInboxWorkerRepository interface {
	ClaimWebhookInbox(context.Context, int, time.Duration, int) ([]domain.ClaimedWebhook, error)
	CompleteWebhookInbox(context.Context, string, string, string) error
	RetryWebhookInbox(context.Context, string, string, time.Time, string, int) error
	DeadLetterWebhookInbox(context.Context, string, string, string) error
}

type WebhookInboxDisposition string

const (
	WebhookInboxProcessed  WebhookInboxDisposition = "processed"
	WebhookInboxIgnored    WebhookInboxDisposition = "ignored"
	WebhookInboxRetryable  WebhookInboxDisposition = "retryable"
	WebhookInboxDeadLetter WebhookInboxDisposition = "dead_letter"
)

type WebhookInboxProcessResult struct {
	Disposition       WebhookInboxDisposition
	ErrorCode         string // Sanitized machine code only; never put raw error text here.
	CompletionHandled bool   // True only when financial changes and Inbox completion committed atomically.
}

// WebhookInboxProcessor is intentionally an application port. Financial
// reconciliation must be explicitly supplied by a later, separately reviewed
// integration; this worker does not provide a no-op processor.
type WebhookInboxProcessor interface {
	ProcessWebhookInbox(context.Context, domain.ClaimedWebhook) (WebhookInboxProcessResult, error)
}

type WebhookInboxWorkerConfig struct {
	BatchSize      int
	Concurrency    int
	PollInterval   time.Duration
	LeaseDuration  time.Duration
	ProcessTimeout time.Duration
	MaxAttempts    int
	BackoffBase    time.Duration
	BackoffMax     time.Duration
	Jitter         func() float64
	Now            func() time.Time
}

type WebhookInboxWorker struct {
	repo      WebhookInboxWorkerRepository
	processor WebhookInboxProcessor
	config    WebhookInboxWorkerConfig
}

func NewWebhookInboxWorker(repo WebhookInboxWorkerRepository, processor WebhookInboxProcessor, config WebhookInboxWorkerConfig) *WebhookInboxWorker {
	if config.BatchSize <= 0 {
		config.BatchSize = 10
	}
	if config.Concurrency <= 0 {
		config.Concurrency = 1
	}
	if config.PollInterval <= 0 {
		config.PollInterval = time.Second
	}
	if config.LeaseDuration <= 0 {
		config.LeaseDuration = 30 * time.Second
	}
	if config.ProcessTimeout <= 0 {
		config.ProcessTimeout = 20 * time.Second
	}
	if config.MaxAttempts <= 0 {
		config.MaxAttempts = 8
	}
	if config.BackoffBase <= 0 {
		config.BackoffBase = time.Second
	}
	if config.BackoffMax <= 0 {
		config.BackoffMax = 5 * time.Minute
	}
	if config.Now == nil {
		config.Now = time.Now
	}
	if config.Jitter == nil {
		config.Jitter = rand.Float64
	}
	return &WebhookInboxWorker{repo: repo, processor: processor, config: config}
}

// Run is opt-in and does not start itself from API initialization. It fails
// closed before claiming anything when no processor is explicitly configured.
func (w *WebhookInboxWorker) Run(ctx context.Context) error {
	if w == nil || w.repo == nil || w.processor == nil {
		return ErrWebhookInboxProcessorUnavailable
	}
	ticker := time.NewTicker(w.config.PollInterval)
	defer ticker.Stop()
	for {
		if err := ctx.Err(); err != nil {
			return nil
		}
		if _, err := w.ProcessBatch(ctx); err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

func (w *WebhookInboxWorker) ProcessBatch(ctx context.Context) (int, error) {
	if w == nil || w.repo == nil || w.processor == nil {
		return 0, ErrWebhookInboxProcessorUnavailable
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	claimLimit := min(w.config.BatchSize, w.config.Concurrency)
	claimed, err := w.repo.ClaimWebhookInbox(ctx, claimLimit, w.config.LeaseDuration, w.config.MaxAttempts)
	if err != nil {
		return 0, err
	}
	concurrency := min(w.config.Concurrency, len(claimed))
	if concurrency == 0 {
		return 0, nil
	}
	semaphore := make(chan struct{}, concurrency)
	results := make(chan error, len(claimed))
	var workers sync.WaitGroup
	for _, item := range claimed {
		select {
		case semaphore <- struct{}{}:
		case <-ctx.Done():
			workers.Wait()
			return len(claimed), ctx.Err()
		}
		workers.Add(1)
		go func(item domain.ClaimedWebhook) {
			defer workers.Done()
			defer func() { <-semaphore }()
			results <- w.processItem(ctx, item)
		}(item)
	}
	workers.Wait()
	close(results)
	for processErr := range results {
		if processErr != nil {
			return len(claimed), processErr
		}
	}
	return len(claimed), nil
}

func (w *WebhookInboxWorker) processItem(ctx context.Context, item domain.ClaimedWebhook) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	processCtx, cancel := context.WithTimeout(ctx, w.config.ProcessTimeout)
	result, processErr := w.processor.ProcessWebhookInbox(processCtx, item)
	cancel()
	if processErr != nil {
		return w.retry(ctx, item, "processor_error")
	}
	if result.CompletionHandled {
		if result.Disposition == WebhookInboxProcessed || result.Disposition == WebhookInboxIgnored {
			return nil
		}
		return w.retry(ctx, item, "invalid_processor_result")
	}
	switch result.Disposition {
	case WebhookInboxProcessed, WebhookInboxIgnored:
		return w.repo.CompleteWebhookInbox(ctx, item.ID, item.LeaseToken, string(result.Disposition))
	case WebhookInboxRetryable:
		return w.retry(ctx, item, sanitizeInboxErrorCode(result.ErrorCode))
	case WebhookInboxDeadLetter:
		return w.repo.DeadLetterWebhookInbox(ctx, item.ID, item.LeaseToken, sanitizeInboxErrorCode(result.ErrorCode))
	default:
		return w.retry(ctx, item, "invalid_processor_result")
	}
}

func (w *WebhookInboxWorker) retry(ctx context.Context, item domain.ClaimedWebhook, code string) error {
	delay, err := WebhookInboxBackoff(item.Attempts, w.config.BackoffBase, w.config.BackoffMax, w.config.Jitter())
	if err != nil {
		return err
	}
	return w.repo.RetryWebhookInbox(ctx, item.ID, item.LeaseToken, w.config.Now().Add(delay), code, w.config.MaxAttempts)
}

// WebhookInboxBackoff uses capped exponential full jitter. Attempt 1 starts at
// base; all durations remain bounded by maximum.
func WebhookInboxBackoff(attempt int, base, maximum time.Duration, random float64) (time.Duration, error) {
	if attempt < 1 || base <= 0 || maximum <= 0 || random < 0 || random >= 1 || math.IsNaN(random) {
		return 0, ErrWebhookInboxInvalidTransition
	}
	delay := base
	for i := 1; i < attempt && delay < maximum; i++ {
		if delay > maximum/2 {
			delay = maximum
			break
		}
		delay *= 2
	}
	if delay > maximum {
		delay = maximum
	}
	return time.Duration(float64(delay) * random), nil
}

var inboxErrorCodePattern = regexp.MustCompile(`^[a-z0-9_:-]{1,100}$`)

func sanitizeInboxErrorCode(code string) string {
	code = strings.ToLower(strings.TrimSpace(code))
	if !inboxErrorCodePattern.MatchString(code) {
		return "processor_error"
	}
	return code
}
