package main

import (
	"errors"
	"net/http"
	"time"

	paymentapp "example.com/loja-3d/backend/internal/application/payment"
	mercadopago "example.com/loja-3d/backend/internal/infrastructure/payment/mercadopago"
)

func newMercadoPagoProvider(token, secret string, timeout time.Duration, toleranceValue string) (paymentapp.Provider, bool, error) {
	if token == "" && secret == "" {
		return mercadopago.Unavailable{}, false, nil
	}
	if token == "" || secret == "" || timeout <= 0 {
		return nil, false, errors.New("Mercado Pago credentials and positive timeout are required")
	}
	tolerance, err := mercadopago.ParseWebhookTolerance(toleranceValue)
	if err != nil {
		return nil, false, err
	}
	client, err := mercadopago.New(
		"https://api.mercadopago.com",
		token,
		secret,
		&http.Client{Timeout: timeout},
		tolerance,
	)
	if err != nil {
		return nil, false, errors.New("invalid Mercado Pago client configuration")
	}
	return client, true, nil
}
