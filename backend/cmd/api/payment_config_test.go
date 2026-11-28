package main

import (
	"testing"
	"time"

	mercadopago "example.com/loja-3d/backend/internal/infrastructure/payment/mercadopago"
)

func TestNewMercadoPagoProviderRequiresCompleteSecurityConfiguration(t *testing.T) {
	if provider, configured, err := newMercadoPagoProvider("", "", time.Second, ""); err != nil || configured {
		t.Fatalf("unconfigured provider = %T, configured=%v, err=%v", provider, configured, err)
	}
	for _, test := range []struct {
		name, token, secret, tolerance string
		timeout                        time.Duration
	}{
		{name: "missing token", secret: "secret", timeout: time.Second, tolerance: "1m"},
		{name: "missing secret", token: "token", timeout: time.Second, tolerance: "1m"},
		{name: "missing tolerance", token: "token", secret: "secret", timeout: time.Second},
		{name: "invalid tolerance", token: "token", secret: "secret", timeout: time.Second, tolerance: "not-duration"},
		{name: "missing timeout", token: "token", secret: "secret", tolerance: "1m"},
	} {
		t.Run(test.name, func(t *testing.T) {
			if _, _, err := newMercadoPagoProvider(test.token, test.secret, test.timeout, test.tolerance); err == nil {
				t.Fatal("incomplete or unsafe configuration accepted")
			}
		})
	}
}

func TestNewMercadoPagoProviderAcceptsExplicitTolerance(t *testing.T) {
	provider, configured, err := newMercadoPagoProvider("token", "secret", time.Second, "90s")
	if err != nil || !configured {
		t.Fatalf("provider configuration failed: configured=%v err=%v", configured, err)
	}
	if _, ok := provider.(*mercadopago.Client); !ok {
		t.Fatalf("provider has type %T", provider)
	}
}
