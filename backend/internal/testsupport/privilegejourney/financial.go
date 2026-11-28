// Package privilegejourney composes real application services and PostgreSQL
// repositories for the disposable privilege-test environment. It is separate
// from the postgres package to avoid import cycles with its integration tests.
package privilegejourney

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	appayment "example.com/loja-3d/backend/internal/application/payment"
	domain "example.com/loja-3d/backend/internal/domain/payment"
	"example.com/loja-3d/backend/internal/infrastructure/postgres"
	"example.com/loja-3d/backend/internal/testsupport/paymentprovider"
	"example.com/loja-3d/backend/internal/testsupport/privilegetest"
	"github.com/jackc/pgx/v5/pgxpool"
)

// FinancialJourney is bound to pools opened and verified separately for each
// runtime identity. Construction does no I/O; journey calls do.
type FinancialJourney struct {
	RunID      string
	Run        *privilegetest.Run
	Payments   *appayment.Service
	Ingress    *appayment.WebhookInboxService
	Worker     *appayment.WebhookInboxWorker
	Provider   *paymentprovider.Provider
	API        postgres.DBTXPool
	Email      postgres.DBTXPool
	Readback   postgres.DBTXPool
	workerCfg  appayment.WebhookInboxWorkerConfig
	paymentTTL time.Duration
}

func NewFinancialJourney(run *privilegetest.Run, connections *privilegetest.Connections, provider *paymentprovider.Provider, paymentTTL time.Duration, workerConfig appayment.WebhookInboxWorkerConfig) (*FinancialJourney, error) {
	if run == nil || run.ID() == "" {
		return nil, errors.New("financial journey requires the active run UUID")
	}
	if !connections.IdentityValidated() || provider == nil || paymentTTL <= 0 ||
		connections.Runtime.API == nil || connections.Runtime.PaymentAPI == nil || connections.Runtime.WebhookIngress == nil ||
		connections.Runtime.PaymentWorker == nil || connections.Runtime.EmailWorker == nil || connections.Integration == nil {
		return nil, errors.New("financial journey requires identity-validated runtime connections and a local provider")
	}
	pools := []*pgxpool.Pool{connections.Runtime.API, connections.Runtime.PaymentAPI, connections.Runtime.WebhookIngress, connections.Runtime.PaymentWorker, connections.Runtime.EmailWorker, connections.Integration}
	for i := range pools {
		for j := i + 1; j < len(pools); j++ {
			if pools[i] == pools[j] {
				return nil, errors.New("financial journey refuses a pool shared across runtime identities")
			}
		}
	}
	commandRepository := postgres.NewPaymentCommandRepository(connections.Runtime.PaymentAPI)
	ingressRepository := postgres.NewPaymentWebhookIngressRepository(connections.Runtime.WebhookIngress)
	workerRepository := postgres.NewPaymentRepository(connections.Runtime.PaymentWorker)
	processor := appayment.NewMercadoPagoWebhookInboxProcessor(provider, workerRepository)
	worker := appayment.NewWebhookInboxWorker(workerRepository, processor, workerConfig)
	return &FinancialJourney{
		RunID:      run.ID(),
		Run:        run,
		Payments:   appayment.New(commandRepository, provider, paymentTTL),
		Ingress:    appayment.NewWebhookInboxService(provider, ingressRepository),
		Worker:     worker,
		Provider:   provider,
		API:        connections.Runtime.API,
		Email:      connections.Runtime.EmailWorker,
		Readback:   connections.Integration,
		workerCfg:  workerConfig,
		paymentTTL: paymentTTL,
	}, nil
}

// CreatePIX invokes the real PaymentService only for a customer/order pair
// registered by this run. The order remains in its fixture-created payable
// state; settlement is performed later only by Inbox reconciliation.
func (j *FinancialJourney) CreatePIX(ctx context.Context, customer, order privilegetest.OwnedFixture) (domain.PIX, error) {
	if j == nil || j.Payments == nil || j.Run == nil || customer.Kind != privilegetest.FixtureUser || !j.Run.OwnsFixture(customer) || !j.Run.OwnsFixture(order) {
		return domain.PIX{}, errors.New("PIX journey requires run-owned customer and order fixtures")
	}
	reference, err := j.Run.OrderNumber(order)
	if err != nil {
		return domain.PIX{}, err
	}
	return j.Payments.CreatePIX(ctx, customer.ID, reference)
}

func (j *FinancialJourney) CreateCard(ctx context.Context, customer, order privilegetest.OwnedFixture, input domain.CardInput) (domain.Card, error) {
	if j == nil || j.Payments == nil || j.Run == nil || customer.Kind != privilegetest.FixtureUser || !j.Run.OwnsFixture(customer) || !j.Run.OwnsFixture(order) {
		return domain.Card{}, errors.New("card journey requires run-owned customer and order fixtures")
	}
	reference, err := j.Run.OrderNumber(order)
	if err != nil {
		return domain.Card{}, err
	}
	return j.Payments.CreateCard(ctx, customer.ID, reference, input)
}

// OpenIndependentWorker opens a second pool using only the dedicated Payment
// Worker DSN and validates current_user/session_user before returning it.
// Caller owns and must close the returned pool.
func (j *FinancialJourney) OpenIndependentWorker(ctx context.Context, lookup privilegetest.LookupEnv) (*appayment.WebhookInboxWorker, *pgxpool.Pool, error) {
	if j == nil || j.Provider == nil || lookup == nil {
		return nil, nil, errors.New("independent financial worker requires an explicit worker DSN")
	}
	dsn, ok := lookup("PRIVILEGE_TEST_PAYMENT_WORKER_DATABASE_URL")
	if !ok || dsn == "" {
		return nil, nil, errors.New("dedicated payment worker DSN is required")
	}
	pool, err := privilegetest.OpenRuntimePool(ctx, dsn, privilegetest.PaymentWorker)
	if err != nil {
		return nil, nil, errors.New("could not open an independent payment worker pool")
	}
	repository := postgres.NewPaymentRepository(pool)
	processor := appayment.NewMercadoPagoWebhookInboxProcessor(j.Provider, repository)
	return appayment.NewWebhookInboxWorker(repository, processor, j.workerCfg), pool, nil
}

// OpenIndependentWebhookIngress opens a second ingress connection for duplicate
// delivery races. The caller owns and must close the returned pool.
func (j *FinancialJourney) OpenIndependentWebhookIngress(ctx context.Context, lookup privilegetest.LookupEnv) (*appayment.WebhookInboxService, *pgxpool.Pool, error) {
	if j == nil || j.Provider == nil || lookup == nil {
		return nil, nil, errors.New("independent webhook ingress requires an explicit ingress DSN")
	}
	dsn, ok := lookup("PRIVILEGE_TEST_WEBHOOK_INGRESS_DATABASE_URL")
	if !ok || dsn == "" {
		return nil, nil, errors.New("dedicated webhook ingress DSN is required")
	}
	pool, err := privilegetest.OpenRuntimePool(ctx, dsn, privilegetest.WebhookIngress)
	if err != nil {
		return nil, nil, errors.New("could not open an independent webhook ingress pool")
	}
	repository := postgres.NewPaymentWebhookIngressRepository(pool)
	return appayment.NewWebhookInboxService(j.Provider, repository), pool, nil
}

// OpenIndependentPaymentAPI opens another Payment API pool for reservation
// race tests. The caller owns and must close the returned pool.
func (j *FinancialJourney) OpenIndependentPaymentAPI(ctx context.Context, lookup privilegetest.LookupEnv) (*appayment.Service, *pgxpool.Pool, error) {
	if j == nil || j.Provider == nil || lookup == nil {
		return nil, nil, errors.New("independent payment API requires an explicit payment API DSN")
	}
	dsn, ok := lookup("PRIVILEGE_TEST_PAYMENT_API_DATABASE_URL")
	if !ok || dsn == "" {
		return nil, nil, errors.New("dedicated payment API DSN is required")
	}
	pool, err := privilegetest.OpenRuntimePool(ctx, dsn, privilegetest.PaymentAPI)
	if err != nil {
		return nil, nil, errors.New("could not open an independent payment API pool")
	}
	repository := postgres.NewPaymentCommandRepository(pool)
	return appayment.New(repository, j.Provider, j.paymentTTL), pool, nil
}

// ReceiveSyntheticDelivery exercises the real Inbox application service and
// PostgreSQL ingress repository with the local provider's test-only signature.
func (j *FinancialJourney) ReceiveSyntheticDelivery(ctx context.Context, resourceID, requestID, eventID, eventType string) (bool, error) {
	if j == nil || j.Ingress == nil || j.Provider == nil || resourceID == "" || requestID == "" {
		return false, errors.New("synthetic financial delivery is incomplete")
	}
	now := time.Now().UTC()
	payload, err := json.Marshal(map[string]any{"id": resourceID, "type": eventType})
	if err != nil {
		return false, errors.New("synthetic delivery payload could not be encoded")
	}
	requestID = j.RunID + "/" + requestID
	eventID = j.RunID + "/" + eventID
	delivery := domain.Webhook{EventID: eventID, EventType: eventType, ExternalPaymentID: resourceID, RequestID: requestID, Signature: j.Provider.SignWebhook(resourceID, requestID, now), Payload: payload}
	return j.Ingress.Receive(ctx, delivery)
}

func (j *FinancialJourney) ProcessBatch(ctx context.Context) (int, error) {
	if j == nil || j.Worker == nil {
		return 0, errors.New("financial journey worker is unavailable")
	}
	return j.Worker.ProcessBatch(ctx)
}

func (j *FinancialJourney) SetRefund(resourceID string, amountCents int64) error {
	if j == nil || j.Provider == nil {
		return errors.New("financial journey provider is unavailable")
	}
	return j.Provider.SetRefund(resourceID, amountCents)
}
