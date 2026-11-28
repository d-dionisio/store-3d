package http_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	adminapp "example.com/loja-3d/backend/internal/application/admin"
	apihttp "example.com/loja-3d/backend/internal/http"
	"example.com/loja-3d/backend/internal/http/handlers"
)

type readinessStub struct{ err error }

func (stub readinessStub) Check(context.Context) error { return stub.err }

type auditOnlyAdminRepository struct{ adminapp.Repository }

func (auditOnlyAdminRepository) Audit(context.Context, *string, *string, string, string, string, string, string) error {
	return nil
}

func TestHealthEndpoint(t *testing.T) {
	t.Parallel()

	request := httptest.NewRequest(http.MethodGet, "/api/v1/health", nil)
	request.Header.Set("Origin", "http://localhost:3000")
	response := httptest.NewRecorder()

	apihttp.NewHandler("http://localhost:3000", readinessStub{err: errors.New("database unavailable")}, nil).ServeHTTP(response, request)

	if response.Code != http.StatusOK {
		t.Fatalf("expected status %d, got %d", http.StatusOK, response.Code)
	}

	if contentType := response.Header().Get("Content-Type"); contentType != "application/json; charset=utf-8" {
		t.Errorf("expected JSON content type, got %q", contentType)
	}

	if origin := response.Header().Get("Access-Control-Allow-Origin"); origin != "http://localhost:3000" {
		t.Errorf("expected configured CORS origin, got %q", origin)
	}

	var body struct {
		Status  string `json:"status"`
		Service string `json:"service"`
	}
	if err := json.NewDecoder(response.Body).Decode(&body); err != nil {
		t.Fatalf("decode response: %v", err)
	}

	if body.Status != "ok" || body.Service != "loja-3d-api" {
		t.Errorf("unexpected response body: %+v", body)
	}
}

func TestNewRootHandlerUsesApplicationRouterAndDedicatedResendRoute(t *testing.T) {
	var resendCalls int
	resend := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		resendCalls++
		if r.Method != http.MethodPost || r.URL.Path != "/api/v1/webhooks/resend" {
			t.Errorf("unexpected Resend request %s %s", r.Method, r.URL.Path)
		}
		w.WriteHeader(http.StatusAccepted)
	})
	handler := apihttp.NewRootHandler("http://localhost:3000", readinessStub{}, nil, nil, nil, nil, nil, nil, nil, resend)

	request := httptest.NewRequest(http.MethodGet, "/api/v1/health", nil)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("application router status=%d", response.Code)
	}

	request = httptest.NewRequest(http.MethodPost, "/api/v1/webhooks/resend", nil)
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusAccepted || resendCalls != 1 {
		t.Fatalf("Resend route status=%d calls=%d", response.Code, resendCalls)
	}

	request = httptest.NewRequest(http.MethodGet, "/api/v1/webhooks/resend", nil)
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusNotFound || resendCalls != 1 {
		t.Fatalf("non-POST Resend route status=%d calls=%d", response.Code, resendCalls)
	}
}

func TestManufacturingCostRoutesAreRegisteredAndProtected(t *testing.T) {
	admin := adminapp.New(auditOnlyAdminRepository{})
	handler := apihttp.NewHandlerCompleteWithProduction("http://localhost:3000", readinessStub{}, nil, nil, nil, nil, nil, nil, handlers.NewProductionHandler(nil, admin))
	for _, route := range []struct{ method, path string }{
		{http.MethodGet, "/api/v1/admin/production/printers/not-a-uuid/cost-profile"},
		{http.MethodPost, "/api/v1/admin/production/runs/not-a-uuid/costs/actual"},
		{http.MethodGet, "/api/v1/admin/production/analytics/cost-profitability/printers"},
	} {
		request := httptest.NewRequest(route.method, route.path, nil)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != http.StatusUnauthorized {
			t.Errorf("%s %s status=%d body=%s", route.method, route.path, response.Code, response.Body.String())
		}
	}
}

func TestHealthEndpointRejectsUnknownMethod(t *testing.T) {
	t.Parallel()

	request := httptest.NewRequest(http.MethodPost, "/api/v1/health", nil)
	response := httptest.NewRecorder()

	apihttp.NewHandler("http://localhost:3000", readinessStub{}, nil).ServeHTTP(response, request)

	if response.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected status %d, got %d", http.StatusMethodNotAllowed, response.Code)
	}
}

func TestReadyEndpoint(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		checker    readinessStub
		wantStatus int
		wantBody   string
	}{
		{name: "database connected", checker: readinessStub{}, wantStatus: http.StatusOK, wantBody: `{"status":"ready","database":"connected"}`},
		{name: "database unavailable", checker: readinessStub{err: errors.New("connection failed")}, wantStatus: http.StatusServiceUnavailable, wantBody: `{"status":"unavailable","database":"disconnected"}`},
	}

	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			request := httptest.NewRequest(http.MethodGet, "/api/v1/ready", nil)
			response := httptest.NewRecorder()
			apihttp.NewHandler("http://localhost:3000", test.checker, nil).ServeHTTP(response, request)

			if response.Code != test.wantStatus {
				t.Fatalf("expected status %d, got %d", test.wantStatus, response.Code)
			}
			if body := string(response.Body.Bytes()); body != test.wantBody+"\n" {
				t.Fatalf("unexpected body: %s", body)
			}
		})
	}
}
