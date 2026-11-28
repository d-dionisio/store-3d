package mercadopago

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestGetPaymentClassifiesProviderHTTPFailuresWithoutLeakingBody(t *testing.T) {
	for _, tc := range []struct {
		status    int
		retryable bool
	}{{http.StatusTooManyRequests, true}, {http.StatusServiceUnavailable, true}, {http.StatusBadRequest, false}, {http.StatusNotFound, false}} {
		server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(tc.status)
			_, _ = w.Write([]byte(`{"secret":"must-not-escape"}`))
		}))
		client, err := New(server.URL, "test-token", "test-secret", server.Client(), time.Minute)
		if err != nil {
			server.Close()
			t.Fatal("configure local Mercado Pago mock")
		}
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		_, err = client.GetPayment(ctx, "ORD123456")
		cancel()
		server.Close()
		var statusErr ProviderStatusError
		if !errors.As(err, &statusErr) || statusErr.StatusCode != tc.status || statusErr.Retryable() != tc.retryable {
			t.Fatalf("status=%d error=%v retryable=%v", tc.status, err, statusErr.Retryable())
		}
		if strings.Contains(err.Error(), "must-not-escape") {
			t.Fatal("provider error leaked response body")
		}
	}
}
