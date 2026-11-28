package privilegejourney

import (
	"context"
	"testing"
	"time"

	appayment "example.com/loja-3d/backend/internal/application/payment"
	"example.com/loja-3d/backend/internal/testsupport/paymentprovider"
	"example.com/loja-3d/backend/internal/testsupport/privilegetest"
)

func TestFinancialJourneyRequiresIdentityValidatedDistinctPools(t *testing.T) {
	provider, err := paymentprovider.New(paymentprovider.Approve, "privilege-test-webhook-secret")
	if err != nil {
		t.Fatal("create local provider")
	}
	run, err := privilegetest.NewRunForExecution("c92e759b-5f0e-4b27-892b-cc73a11a09a2")
	if err != nil {
		t.Fatal("create test run")
	}
	if _, err := NewFinancialJourney(run, &privilegetest.Connections{}, provider, time.Minute, appayment.WebhookInboxWorkerConfig{}); err == nil {
		t.Fatal("unvalidated or incomplete connections were accepted")
	}
	journey := &FinancialJourney{Provider: provider, paymentTTL: time.Minute}
	missingDSN := func(string) (string, bool) { return "", false }
	if _, _, err := journey.OpenIndependentWorker(context.Background(), missingDSN); err == nil {
		t.Fatal("missing explicit independent worker DSN was accepted")
	}
	if _, _, err := journey.OpenIndependentWebhookIngress(context.Background(), missingDSN); err == nil {
		t.Fatal("missing explicit independent ingress DSN was accepted")
	}
	if _, _, err := journey.OpenIndependentPaymentAPI(context.Background(), missingDSN); err == nil {
		t.Fatal("missing explicit independent payment API DSN was accepted")
	}
}
