package webhookobserver

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const testSecret = "sandbox-only-test-secret-not-production"
const testControlToken = "0123456789abcdef0123456789abcdef"

func newTestObserver(t *testing.T) *Observer {
	t.Helper()
	observer, err := New(Config{SandboxSecret: testSecret, ControlToken: testControlToken, MaxRecords: 10})
	if err != nil {
		t.Fatal(err)
	}
	return observer
}

func TestWebhookHandlerExtractsAndFingerprintsOnlySanitizedMetadata(t *testing.T) {
	observer := newTestObserver(t)
	server := httptest.NewServer(observer.WebhookHandler())
	defer server.Close()

	firstBody := `{"id":"notification-secret-a","type":"order","data":{"id":"ORD-PRIVATE-A"}}`
	secondBody := `{"id":"notification-secret-b","type":"order","data":{"id":"ORD-PRIVATE-B"}}`
	first := postSigned(t, server.URL, "ORDER-PRIVATE-A", "request-private-a", "1700000000001", firstBody, "0")
	second := postSigned(t, server.URL, "ORDER-PRIVATE-B", "request-private-b", "1700000000002", secondBody, "1")
	if first.StatusCode != http.StatusCreated || second.StatusCode != http.StatusCreated {
		t.Fatalf("response statuses first=%d second=%d", first.StatusCode, second.StatusCode)
	}

	report := observer.Report()
	if report.Count != 2 || len(report.Records) != 2 {
		t.Fatalf("report count=%d records=%d", report.Count, len(report.Records))
	}
	a, b := report.Records[0], report.Records[1]
	if a.LocalID == "" || a.LocalID == b.LocalID || a.OffsetMilliseconds < 0 {
		t.Fatal("local IDs or relative times are invalid")
	}
	if a.RequestIDComparison != "baseline" || b.RequestIDComparison != "different" || b.TimestampComparison != "different" || b.ResourceComparison != "different" {
		t.Fatalf("authenticated metadata comparison unexpected: %+v", b)
	}
	if !a.NotificationIDPresent || b.NotificationComparison != "different" || b.PayloadComparison != "different" {
		t.Fatalf("notification/payload comparison unexpected: %+v", b)
	}
	if a.ResponseStatus != http.StatusCreated || b.ResponseStatus != http.StatusCreated || a.RetryHeader != "0" || b.RetryHeader != "1" {
		t.Fatalf("response/retry metadata unexpected: %+v %+v", a, b)
	}
	encoded, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	for _, sensitive := range []string{testSecret, testControlToken, "request-private-a", "notification-secret-a", "ORD-PRIVATE-A", firstBody, "1700000000001", "v1="} {
		if bytes.Contains(encoded, []byte(sensitive)) {
			t.Fatalf("sanitized report leaked sensitive input %q", sensitive)
		}
	}
	if len(a.PayloadFingerprint) != sha256.Size*2 || a.PayloadFingerprint == hex.EncodeToString(sha256.New().Sum(nil)) {
		t.Fatal("payload fingerprint is missing or is not a keyed digest")
	}
}

func TestWebhookHandlerComparesRepeatedDeliveryMetadata(t *testing.T) {
	observer := newTestObserver(t)
	server := httptest.NewServer(observer.WebhookHandler())
	defer server.Close()
	body := `{"id":"notification-private","data":{"id":"ORDER-PRIVATE"}}`
	first := postSigned(t, server.URL, "ORDER-PRIVATE", "request-private", "1700000000001", body, "0")
	second := postSigned(t, server.URL, "ORDER-PRIVATE", "request-private", "1700000000001", body, "1")
	first.Body.Close()
	second.Body.Close()
	if first.StatusCode != http.StatusCreated || second.StatusCode != http.StatusCreated {
		t.Fatalf("response statuses first=%d second=%d", first.StatusCode, second.StatusCode)
	}
	report := observer.Report()
	if report.Count != 2 {
		t.Fatalf("report count=%d", report.Count)
	}
	secondRecord := report.Records[1]
	if secondRecord.RequestIDComparison != "same" || secondRecord.TimestampComparison != "same" ||
		secondRecord.ResourceComparison != "same" || secondRecord.NotificationComparison != "same" ||
		secondRecord.PayloadComparison != "same" {
		t.Fatalf("identical delivery metadata was not classified as same: %+v", secondRecord)
	}
}

func TestWebhookHandlerRejectsInvalidOrArbitraryRequests(t *testing.T) {
	observer := newTestObserver(t)
	server := httptest.NewServer(observer.WebhookHandler())
	defer server.Close()

	request, _ := http.NewRequest(http.MethodPost, server.URL+webhookPath+"?data.id=ORDER-A", strings.NewReader(`{"id":"n"}`))
	request.Header.Set("X-Request-Id", "request-a")
	request.Header.Set("X-Signature", "ts=1700000000001,v1="+strings.Repeat("0", 64))
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusUnauthorized || observer.Report().Count != 0 {
		t.Fatalf("invalid HMAC status=%d records=%d", response.StatusCode, observer.Report().Count)
	}

	wrongPath := httptest.NewRequest(http.MethodPost, "/other", nil)
	wrongPathResponse := httptest.NewRecorder()
	observer.WebhookHandler().ServeHTTP(wrongPathResponse, wrongPath)
	if wrongPathResponse.Code != http.StatusNotFound {
		t.Fatalf("wrong path status=%d", wrongPathResponse.Code)
	}
	wrongMethod := httptest.NewRequest(http.MethodGet, webhookPath, nil)
	wrongMethodResponse := httptest.NewRecorder()
	observer.WebhookHandler().ServeHTTP(wrongMethodResponse, wrongMethod)
	if wrongMethodResponse.Code != http.StatusMethodNotAllowed {
		t.Fatalf("wrong method status=%d", wrongMethodResponse.Code)
	}
}

func TestWebhookHandlerRejectsOversizedBodyWithoutRecording(t *testing.T) {
	observer, err := New(Config{
		SandboxSecret: testSecret,
		ControlToken:  testControlToken,
		MaxBodyBytes:  8,
	})
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(observer.WebhookHandler())
	defer server.Close()
	response := postSigned(t, server.URL, "ORDER-A", "request-a", "1700000000001", `{"payload":"too-large"}`, "")
	response.Body.Close()
	if response.StatusCode != http.StatusBadRequest || observer.Report().Count != 0 {
		t.Fatalf("oversized body status=%d records=%d", response.StatusCode, observer.Report().Count)
	}
}

func TestControlHandlerRequiresOperationalTokenAndConfiguresResponses(t *testing.T) {
	observer := newTestObserver(t)
	control := observer.ControlHandler()
	unauthorized := httptest.NewRequest(http.MethodGet, "/control/report", nil)
	unauthorizedResponse := httptest.NewRecorder()
	control.ServeHTTP(unauthorizedResponse, unauthorized)
	if unauthorizedResponse.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated control status=%d", unauthorizedResponse.Code)
	}
	wrongToken := httptest.NewRequest(http.MethodGet, "/control/report", nil)
	wrongToken.Header.Set("Authorization", "Bearer wrong-token")
	wrongTokenResponse := httptest.NewRecorder()
	control.ServeHTTP(wrongTokenResponse, wrongToken)
	if wrongTokenResponse.Code != http.StatusUnauthorized {
		t.Fatalf("invalid control token status=%d", wrongTokenResponse.Code)
	}

	plan := `{"fail_count":1,"failure_status":503,"success_status":200}`
	planRequest := httptest.NewRequest(http.MethodPost, "/control/response-plan", strings.NewReader(plan))
	planRequest.Header.Set("Authorization", "Bearer "+testControlToken)
	planResponse := httptest.NewRecorder()
	control.ServeHTTP(planResponse, planRequest)
	if planResponse.Code != http.StatusNoContent {
		t.Fatalf("configure response plan status=%d", planResponse.Code)
	}

	server := httptest.NewServer(observer.WebhookHandler())
	defer server.Close()
	first := postSigned(t, server.URL, "ORDER-A", "request-a", "1700000000001", `{"data":{"id":"ORDER-A"}}`, "")
	second := postSigned(t, server.URL, "ORDER-A", "request-b", "1700000000002", `{"data":{"id":"ORDER-A"}}`, "")
	if first.StatusCode != http.StatusServiceUnavailable || second.StatusCode != http.StatusOK {
		t.Fatalf("configured statuses first=%d second=%d", first.StatusCode, second.StatusCode)
	}
	if report := observer.Report(); report.Records[0].ResponseStatus != 503 || report.Records[1].ResponseStatus != 200 {
		t.Fatalf("response statuses not recorded: %+v", report.Records)
	}
}

func TestCapacityConfigAndReset(t *testing.T) {
	if _, err := New(Config{SandboxSecret: testSecret, ControlToken: testControlToken, MaxRecords: 0}); err != nil {
		t.Fatalf("zero max records should choose bounded default: %v", err)
	}
	if _, err := New(Config{SandboxSecret: testSecret, ControlToken: "short"}); err == nil {
		t.Fatal("short control token accepted")
	}
	observer := newTestObserver(t)
	server := httptest.NewServer(observer.WebhookHandler())
	defer server.Close()
	for i := 0; i < 10; i++ {
		id := fmt.Sprintf("request-%d", i)
		response := postSigned(t, server.URL, "ORDER", id, fmt.Sprintf("170000000%04d", i), `{"type":"order"}`, "")
		if response.StatusCode != http.StatusCreated {
			t.Fatalf("post %d status=%d", i, response.StatusCode)
		}
	}
	if response := postSigned(t, server.URL, "ORDER", "request-over-cap", "1700000009999", `{}`, ""); response.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("over-cap response=%d", response.StatusCode)
	}
	reset := httptest.NewRequest(http.MethodPost, "/control/reset", nil)
	reset.Header.Set("Authorization", "Bearer "+testControlToken)
	resetResponse := httptest.NewRecorder()
	observer.ControlHandler().ServeHTTP(resetResponse, reset)
	if resetResponse.Code != http.StatusNoContent || observer.Report().Count != 0 {
		t.Fatalf("reset status=%d count=%d", resetResponse.Code, observer.Report().Count)
	}
}

func postSigned(t *testing.T, baseURL, dataID, requestID, timestamp, body, retry string) *http.Response {
	t.Helper()
	manifest := "id:" + strings.ToLower(dataID) + ";request-id:" + requestID + ";ts:" + timestamp + ";"
	mac := hmac.New(sha256.New, []byte(testSecret))
	_, _ = mac.Write([]byte(manifest))
	signature := "ts=" + timestamp + ",v1=" + hex.EncodeToString(mac.Sum(nil))
	request, err := http.NewRequest(http.MethodPost, baseURL+webhookPath+"?data.id="+dataID, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("X-Request-Id", requestID)
	request.Header.Set("X-Signature", signature)
	if retry != "" {
		request.Header.Set("X-Retry", retry)
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	return response
}

func TestSignatureVerifierAcceptsAuthenticExpiredTimestampForObservationOnly(t *testing.T) {
	// The observer intentionally verifies HMAC but does not apply production
	// freshness policy, so long-spaced authenticated retries can be compared.
	const timestamp = "1700000000001"
	manifest := "id:order-a;request-id:request-a;ts:" + timestamp + ";"
	mac := hmac.New(sha256.New, []byte(testSecret))
	_, _ = mac.Write([]byte(manifest))
	signature := "ts=" + timestamp + ",v1=" + hex.EncodeToString(mac.Sum(nil))
	got, ok := verifySignature(signature, "request-a", "ORDER-A", []byte(testSecret))
	if !ok || got != timestamp {
		t.Fatal("expired-but-authentic signature not available to isolated observer")
	}
	if _, ok := verifySignature(signature, "request-a", "ORDER-B", []byte(testSecret)); ok {
		t.Fatal("signature authenticated a different resource")
	}
}
