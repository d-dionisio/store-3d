package main

import (
	"errors"
	"net"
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
	next, err := gateway.ParseUpstream(envLookup(getenv, "GATEWAY_NEXT_UPSTREAM", "http://127.0.0.1:3000"))
	if err != nil {
		return runtimeConfig{}, errors.New("invalid Next upstream")
	}
	api, err := gateway.ParseUpstream(envLookup(getenv, "GATEWAY_API_UPSTREAM", "http://127.0.0.1:8080"))
	if err != nil {
		return runtimeConfig{}, errors.New("invalid API upstream")
	}
	publicAddress, publicAddressErr := canonicalLoopbackAddress(envLookup(getenv, "PUBLIC_GATEWAY_ADDR", "127.0.0.1:8081"))
	adminAddress, adminAddressErr := canonicalLoopbackAddress(envLookup(getenv, "ADMIN_GATEWAY_ADDR", "127.0.0.1:8082"))
	if publicAddressErr != nil || adminAddressErr != nil || publicAddress == adminAddress {
		return runtimeConfig{}, errors.New("gateways must bind to distinct explicit loopback addresses")
	}

	appEnv := envLookup(getenv, "APP_ENV", "development")
	localToken := getenv("ZERO_TRUST_LOCAL_TOKEN")
	config := gateway.Config{
		NextUpstream: next, APIUpstream: api,
		PublicHost: getenv("PUBLIC_HOSTNAME"), AdminHost: getenv("ADMIN_HOSTNAME"),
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
	default:
		return runtimeConfig{}, errors.New("APP_ENV must be development, homologation or production")
	}
	return runtimeConfig{gateway: config, publicAddress: publicAddress, adminAddress: adminAddress}, nil
}

func canonicalLoopbackAddress(value string) (string, error) {
	host, rawPort, err := net.SplitHostPort(value)
	if err != nil || strings.TrimSpace(value) != value {
		return "", errors.New("invalid listener address")
	}
	ip := net.ParseIP(host)
	port, portErr := strconv.Atoi(rawPort)
	if ip == nil || !ip.IsLoopback() || portErr != nil || port < 1 || port > 65535 || strconv.Itoa(port) != rawPort {
		return "", errors.New("listener must use a loopback IP and valid port")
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
