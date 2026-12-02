package main

import (
	"errors"
	"net"
	"net/url"
	"strconv"
	"strings"

	"example.com/loja-3d/backend/internal/http/gateway"
)

type runtimeConfig struct {
	gateway                     gateway.Config
	publicAddress, adminAddress string
}

func loadRuntimeConfig(getenv func(string) string) (runtimeConfig, error) {
	if getenv == nil {
		return runtimeConfig{}, errors.New("gateway environment lookup is unavailable")
	}
	appEnv := envLookup(getenv, "APP_ENV", "development")
	if appEnv != "development" && appEnv != "homologation" && appEnv != "production" {
		return runtimeConfig{}, errors.New("APP_ENV must be development, homologation or production")
	}

	nextRaw := envLookup(getenv, "GATEWAY_NEXT_UPSTREAM", "http://127.0.0.1:3000")
	apiRaw := envLookup(getenv, "GATEWAY_API_UPSTREAM", "http://127.0.0.1:8080")
	var next, api *url.URL
	var err error
	if appEnv == "production" {
		nextRaw = envLookup(getenv, "GATEWAY_NEXT_UPSTREAM", "http://frontend:3000")
		apiRaw = envLookup(getenv, "GATEWAY_API_UPSTREAM", "http://api:8080")
		next, err = gateway.ParseInternalUpstream(nextRaw, "frontend", "3000")
	} else {
		next, err = gateway.ParseUpstream(nextRaw)
	}
	if err != nil {
		return runtimeConfig{}, errors.New("invalid Next upstream")
	}
	if appEnv == "production" {
		api, err = gateway.ParseInternalUpstream(apiRaw, "api", "8080")
	} else {
		api, err = gateway.ParseUpstream(apiRaw)
	}
	if err != nil {
		return runtimeConfig{}, errors.New("invalid API upstream")
	}
	publicAddress, publicAddressErr := canonicalGatewayAddress(envLookup(getenv, "PUBLIC_GATEWAY_ADDR", "127.0.0.1:8081"), appEnv)
	adminAddress, adminAddressErr := canonicalGatewayAddress(envLookup(getenv, "ADMIN_GATEWAY_ADDR", "127.0.0.1:8082"), appEnv)
	if publicAddressErr != nil || adminAddressErr != nil || publicAddress == adminAddress {
		return runtimeConfig{}, errors.New("gateways must bind to distinct authorized addresses")
	}
	_, publicPort, _ := net.SplitHostPort(publicAddress)
	_, adminPort, _ := net.SplitHostPort(adminAddress)

	localToken := getenv("ZERO_TRUST_LOCAL_TOKEN")
	externalScheme := ""
	if appEnv == "production" {
		externalScheme = "https"
	}
	config := gateway.Config{
		NextUpstream: next, APIUpstream: api,
		PublicHost: getenv("PUBLIC_HOSTNAME"), AdminHost: getenv("ADMIN_HOSTNAME"),
		PublicPort: publicPort, AdminPort: adminPort, ExternalScheme: externalScheme,
	}
	switch appEnv {
	case "development", "homologation":
		if len(localToken) < 24 {
			return runtimeConfig{}, errors.New("ZERO_TRUST_LOCAL_TOKEN must contain at least 24 characters outside production")
		}
		config.LocalAccessToken = localToken
	case "production":
		if localToken != "" {
			return runtimeConfig{}, errors.New("local access token is forbidden in production")
		}
		publicHost, adminHost := config.PublicHost, config.AdminHost
		if !validHostname(publicHost) || !validHostname(adminHost) || strings.EqualFold(publicHost, adminHost) {
			return runtimeConfig{}, errors.New("distinct public and administrative hostnames are required in production")
		}
		verifier, verifyErr := gateway.NewCloudflareAccessVerifier(getenv("CLOUDFLARE_ACCESS_TEAM"), getenv("CLOUDFLARE_ACCESS_AUD"), nil)
		if verifyErr != nil {
			return runtimeConfig{}, errors.New("Cloudflare Access verification configuration is required in production")
		}
		config.RequireAccess = true
		config.AccessVerifier = verifier
	}
	return runtimeConfig{gateway: config, publicAddress: publicAddress, adminAddress: adminAddress}, nil
}

func canonicalGatewayAddress(value, appEnv string) (string, error) {
	host, rawPort, err := net.SplitHostPort(value)
	if err != nil || strings.TrimSpace(value) != value {
		return "", errors.New("invalid listener address")
	}
	ip := net.ParseIP(host)
	port, portErr := strconv.Atoi(rawPort)
	if portErr != nil || port < 1 || port > 65535 || strconv.Itoa(port) != rawPort {
		return "", errors.New("listener must use an authorized IP and valid port")
	}
	containerBind := appEnv == "production" && host == "0.0.0.0"
	if ip == nil || (!ip.IsLoopback() && !containerBind) {
		return "", errors.New("listeners may bind container interfaces only in production")
	}
	return net.JoinHostPort(ip.String(), strconv.Itoa(port)), nil
}

func envLookup(getenv func(string) string, key, fallback string) string {
	if value := getenv(key); value != "" {
		return value
	}
	return fallback
}

func validHostname(host string) bool {
	if host == "" || strings.TrimSpace(host) != host || len(host) > 253 || strings.ContainsAny(host, ":/@\\\r\n\x00") {
		return false
	}
	if net.ParseIP(host) != nil || !strings.Contains(host, ".") {
		return false
	}
	for _, label := range strings.Split(host, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, char := range label {
			if !(char >= 'a' && char <= 'z' || char >= 'A' && char <= 'Z' || char >= '0' && char <= '9' || char == '-') {
				return false
			}
		}
	}
	return true
}
