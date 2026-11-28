package payment

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	domain "example.com/loja-3d/backend/internal/domain/payment"
)

func TestWebhookInboxBackoffCappedExponentialFullJitter(t *testing.T) {
	for _, tc := range []struct {
		attempt int
		want    time.Duration
	}{
		{1, 500 * time.Millisecond}, {2, time.Second}, {3, 2 * time.Second}, {8, 2 * time.Second},
	} {
		got, err := WebhookInboxBackoff(tc.attempt, time.Second, 4*time.Second, .5)
		if err != nil || got != tc.want {
			t.Fatalf("attempt %d delay=%s err=%v want %s", tc.attempt, got, err, tc.want)
		}
	}
	if _, err := WebhookInboxBackoff(0, time.Second, time.Minute, .5); err == nil {
		t.Fatal("zero attempt accepted")
	}
	if _, err := WebhookInboxBackoff(1, time.Second, time.Minute, 1); err == nil {
		t.Fatal("out-of-range jitter accepted")
	}
}

type workerRepositoryFake struct {
	claims                   int
	completed, retried, dead int
	claim                    []domain.ClaimedWebhook
	err                      error
}

func (f *workerRepositoryFake) ClaimWebhookInbox(context.Context, int, time.Duration, int) ([]domain.ClaimedWebhook, error) {
	f.claims++
	return f.claim, f.err
}
func (f *workerRepositoryFake) CompleteWebhookInbox(context.Context, string, string, string) error {
	f.completed++
	return f.err
}
func (f *workerRepositoryFake) RetryWebhookInbox(context.Context, string, string, time.Time, string, int) error {
	f.retried++
	return f.err
}
func (f *workerRepositoryFake) DeadLetterWebhookInbox(context.Context, string, string, string) error {
	f.dead++
	return f.err
}

type workerProcessorFake struct {
	result WebhookInboxProcessResult
	err    error
	cancel bool
}

func (f workerProcessorFake) ProcessWebhookInbox(ctx context.Context, _ domain.ClaimedWebhook) (WebhookInboxProcessResult, error) {
	if f.cancel {
		return WebhookInboxProcessResult{}, ctx.Err()
	}
	return f.result, f.err
}

func TestWebhookInboxWorkerFailsClosedWithoutProcessor(t *testing.T) {
	repo := &workerRepositoryFake{}
	worker := NewWebhookInboxWorker(repo, nil, WebhookInboxWorkerConfig{})
	if _, err := worker.ProcessBatch(context.Background()); !errors.Is(err, ErrWebhookInboxProcessorUnavailable) {
		t.Fatalf("error=%v", err)
	}
	if repo.claims != 0 {
		t.Fatalf("claimed %d events without processor", repo.claims)
	}
}

func TestWebhookInboxWorkerTransitionsAndSanitizesProcessorErrors(t *testing.T) {
	item := domain.ClaimedWebhook{ID: "id", LeaseToken: "lease", Attempts: 1}
	tests := []struct {
		name                              string
		processor                         workerProcessorFake
		wantComplete, wantRetry, wantDead int
	}{
		{"processed", workerProcessorFake{result: WebhookInboxProcessResult{Disposition: WebhookInboxProcessed}}, 1, 0, 0},
		{"ignored", workerProcessorFake{result: WebhookInboxProcessResult{Disposition: WebhookInboxIgnored}}, 1, 0, 0},
		{"retry", workerProcessorFake{result: WebhookInboxProcessResult{Disposition: WebhookInboxRetryable, ErrorCode: "safe_code"}}, 0, 1, 0},
		{"dead letter", workerProcessorFake{result: WebhookInboxProcessResult{Disposition: WebhookInboxDeadLetter, ErrorCode: "dead"}}, 0, 0, 1},
		{"processor error", workerProcessorFake{err: errors.New("secret token must not be persisted")}, 0, 1, 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			repo := &workerRepositoryFake{claim: []domain.ClaimedWebhook{item}}
			worker := NewWebhookInboxWorker(repo, tc.processor, WebhookInboxWorkerConfig{Jitter: func() float64 { return .5 }, Now: func() time.Time { return time.Unix(1, 0) }})
			if _, err := worker.ProcessBatch(context.Background()); err != nil {
				t.Fatal(err)
			}
			if repo.completed != tc.wantComplete || repo.retried != tc.wantRetry || repo.dead != tc.wantDead {
				t.Fatalf("transitions complete=%d retry=%d dead=%d", repo.completed, repo.retried, repo.dead)
			}
		})
	}
}

func TestWebhookInboxWorkerCancellationAndUnavailableProcessor(t *testing.T) {
	repo := &workerRepositoryFake{}
	worker := NewWebhookInboxWorker(repo, workerProcessorFake{}, WebhookInboxWorkerConfig{})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := worker.ProcessBatch(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel error=%v", err)
	}
	if repo.claims != 0 {
		t.Fatalf("canceled worker claimed %d events", repo.claims)
	}
	if err := NewWebhookInboxWorker(repo, nil, WebhookInboxWorkerConfig{}).Run(context.Background()); !errors.Is(err, ErrWebhookInboxProcessorUnavailable) {
		t.Fatalf("run without processor=%v", err)
	}
}

type blockingWorkerProcessor struct{}

func (blockingWorkerProcessor) ProcessWebhookInbox(ctx context.Context, _ domain.ClaimedWebhook) (WebhookInboxProcessResult, error) {
	<-ctx.Done()
	return WebhookInboxProcessResult{}, ctx.Err()
}

type signalingWorkerRepository struct{ claimed chan struct{} }

func (r signalingWorkerRepository) ClaimWebhookInbox(context.Context, int, time.Duration, int) ([]domain.ClaimedWebhook, error) {
	select {
	case r.claimed <- struct{}{}:
	default:
	}
	return []domain.ClaimedWebhook{{ID: "id", LeaseToken: "lease", Attempts: 1}}, nil
}
func (signalingWorkerRepository) CompleteWebhookInbox(context.Context, string, string, string) error {
	return nil
}
func (signalingWorkerRepository) RetryWebhookInbox(context.Context, string, string, time.Time, string, int) error {
	return nil
}
func (signalingWorkerRepository) DeadLetterWebhookInbox(context.Context, string, string, string) error {
	return nil
}

func TestWebhookInboxWorkerRunTreatsCancellationDuringProcessingAsGraceful(t *testing.T) {
	repo := signalingWorkerRepository{claimed: make(chan struct{}, 1)}
	worker := NewWebhookInboxWorker(repo, blockingWorkerProcessor{}, WebhookInboxWorkerConfig{ProcessTimeout: time.Minute})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- worker.Run(ctx) }()
	select {
	case <-repo.claimed:
	case <-time.After(time.Second):
		cancel()
		t.Fatal("worker did not claim a test item")
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("cancellation should be graceful, got %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("worker did not stop after cancellation")
	}
}

func TestWebhookInboxWorkerDoesNotDoubleCompleteAtomicProcessorResult(t *testing.T) {
	repo := &workerRepositoryFake{claim: []domain.ClaimedWebhook{{ID: "id", LeaseToken: "lease", Attempts: 1}}}
	processor := workerProcessorFake{result: WebhookInboxProcessResult{Disposition: WebhookInboxProcessed, CompletionHandled: true}}
	worker := NewWebhookInboxWorker(repo, processor, WebhookInboxWorkerConfig{})
	if _, err := worker.ProcessBatch(context.Background()); err != nil {
		t.Fatal(err)
	}
	if repo.completed != 0 {
		t.Fatalf("worker attempted a second completion after atomic processor commit: %d", repo.completed)
	}
}

type concurrentBatchRepository struct {
	mu        sync.Mutex
	items     []domain.ClaimedWebhook
	completed int
}

func (r *concurrentBatchRepository) ClaimWebhookInbox(_ context.Context, limit int, _ time.Duration, _ int) ([]domain.ClaimedWebhook, error) {
	if limit < len(r.items) {
		return r.items[:limit], nil
	}
	return r.items, nil
}
func (r *concurrentBatchRepository) CompleteWebhookInbox(context.Context, string, string, string) error {
	r.mu.Lock()
	r.completed++
	r.mu.Unlock()
	return nil
}
func (*concurrentBatchRepository) RetryWebhookInbox(context.Context, string, string, time.Time, string, int) error {
	return nil
}
func (*concurrentBatchRepository) DeadLetterWebhookInbox(context.Context, string, string, string) error {
	return nil
}

type concurrencyMeasuringProcessor struct {
	mu              sync.Mutex
	active, maximum int
}

func (p *concurrencyMeasuringProcessor) ProcessWebhookInbox(ctx context.Context, _ domain.ClaimedWebhook) (WebhookInboxProcessResult, error) {
	p.mu.Lock()
	p.active++
	if p.active > p.maximum {
		p.maximum = p.active
	}
	p.mu.Unlock()
	select {
	case <-ctx.Done():
	case <-time.After(20 * time.Millisecond):
	}
	p.mu.Lock()
	p.active--
	p.mu.Unlock()
	return WebhookInboxProcessResult{Disposition: WebhookInboxProcessed}, ctx.Err()
}

func TestWebhookInboxWorkerRespectsConfiguredConcurrencyLimit(t *testing.T) {
	repo := &concurrentBatchRepository{items: []domain.ClaimedWebhook{
		{ID: "a", LeaseToken: "la", Attempts: 1}, {ID: "b", LeaseToken: "lb", Attempts: 1},
		{ID: "c", LeaseToken: "lc", Attempts: 1}, {ID: "d", LeaseToken: "ld", Attempts: 1},
	}}
	processor := &concurrencyMeasuringProcessor{}
	worker := NewWebhookInboxWorker(repo, processor, WebhookInboxWorkerConfig{BatchSize: 4, Concurrency: 2})
	processed, err := worker.ProcessBatch(context.Background())
	if err != nil || processed != 2 {
		t.Fatalf("processed=%d err=%v", processed, err)
	}
	processor.mu.Lock()
	maximum := processor.maximum
	processor.mu.Unlock()
	repo.mu.Lock()
	completed := repo.completed
	repo.mu.Unlock()
	if maximum != 2 || completed != 2 {
		t.Fatalf("maximum concurrent=%d completed=%d want concurrency=2 completed=2", maximum, completed)
	}
}

func TestWebhookInboxErrorCodeSanitization(t *testing.T) {
	for input, want := range map[string]string{" SAFE_code:1 ": "safe_code:1", "token=secret": "processor_error", "": "processor_error"} {
		if got := sanitizeInboxErrorCode(input); got != want {
			t.Fatalf("sanitize(%q)=%q want %q", input, got, want)
		}
	}
}
