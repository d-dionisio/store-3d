package main

import "testing"

func TestLoadRuntimeConfigRequiresLocalGateOutsideProduction(t *testing.T) {
	values := map[string]string{"APP_ENV": "homologation", "ZERO_TRUST_LOCAL_TOKEN": "012345678901234567890123"}
	config, err := loadRuntimeConfig(func(key string) string { return values[key] })
	if err != nil {
		t.Fatalf("valid local gateway configuration rejected: %v", err)
	}
	if config.gateway.RequireAccess || config.gateway.LocalAccessToken == "" {
		t.Fatal("homologation must use the existing local access token gate")
	}
	delete(values, "ZERO_TRUST_LOCAL_TOKEN")
	if _, err := loadRuntimeConfig(func(key string) string { return values[key] }); err == nil {
		t.Fatal("missing local access token was accepted")
	}
}

func TestLoadRuntimeConfigRequiresCloudflareJWTVerificationInProduction(t *testing.T) {
	values := map[string]string{
		"APP_ENV": "production", "PUBLIC_HOSTNAME": "shop.example.test", "ADMIN_HOSTNAME": "admin.example.test",
		"CLOUDFLARE_ACCESS_TEAM": "formo-team", "CLOUDFLARE_ACCESS_AUD": "synthetic-audience",
	}
	config, err := loadRuntimeConfig(func(key string) string { return values[key] })
	if err != nil {
		t.Fatalf("valid production gateway configuration rejected: %v", err)
	}
	if !config.gateway.RequireAccess || config.gateway.AccessVerifier == nil || config.gateway.LocalAccessToken != "" {
		t.Fatal("production gateway must require Cloudflare JWT verification and reject local-token mode")
	}

	for name, change := range map[string]func(map[string]string){
		"missing team":       func(v map[string]string) { delete(v, "CLOUDFLARE_ACCESS_TEAM") },
		"missing audience":   func(v map[string]string) { delete(v, "CLOUDFLARE_ACCESS_AUD") },
		"same hostnames":     func(v map[string]string) { v["ADMIN_HOSTNAME"] = v["PUBLIC_HOSTNAME"] },
		"missing admin host": func(v map[string]string) { delete(v, "ADMIN_HOSTNAME") },
		"local token":        func(v map[string]string) { v["ZERO_TRUST_LOCAL_TOKEN"] = "not-allowed" },
	} {
		t.Run(name, func(t *testing.T) {
			copy := map[string]string{}
			for key, value := range values {
				copy[key] = value
			}
			change(copy)
			if _, err := loadRuntimeConfig(func(key string) string { return copy[key] }); err == nil {
				t.Fatal("unsafe production gateway configuration accepted")
			}
		})
	}
}

func TestGatewayListenersAndUpstreamsRemainLoopbackOnly(t *testing.T) {
	values := map[string]string{
		"APP_ENV": "development", "ZERO_TRUST_LOCAL_TOKEN": "012345678901234567890123",
	}
	for key, value := range map[string]string{
		"PUBLIC_GATEWAY_ADDR": "0.0.0.0:8081",
		"ADMIN_GATEWAY_ADDR":  "192.0.2.10:8082",
	} {
		values[key] = value
		if _, err := loadRuntimeConfig(func(name string) string { return values[name] }); err == nil {
			t.Fatalf("non-loopback listener accepted for %s", key)
		}
		delete(values, key)
	}
}
