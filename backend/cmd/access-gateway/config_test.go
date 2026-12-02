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

func TestProductionGatewayAllowsOnlyContainerBindsAndFixedServiceUpstreams(t *testing.T) {
	values := map[string]string{
		"APP_ENV": "production", "PUBLIC_HOSTNAME": "shop.example.test", "ADMIN_HOSTNAME": "admin.example.test",
		"CLOUDFLARE_ACCESS_TEAM": "formo-team", "CLOUDFLARE_ACCESS_AUD": "synthetic-audience",
		"PUBLIC_GATEWAY_ADDR": "0.0.0.0:8081", "ADMIN_GATEWAY_ADDR": "0.0.0.0:8082",
		"GATEWAY_NEXT_UPSTREAM": "http://frontend:3000", "GATEWAY_API_UPSTREAM": "http://api:8080",
	}
	config, err := loadRuntimeConfig(func(key string) string { return values[key] })
	if err != nil {
		t.Fatalf("valid production container configuration rejected: %v", err)
	}
	if config.publicAddress != "0.0.0.0:8081" || config.adminAddress != "0.0.0.0:8082" {
		t.Fatalf("unexpected production listeners: public=%s admin=%s", config.publicAddress, config.adminAddress)
	}
	if !config.gateway.RequireAccess || config.gateway.AccessVerifier == nil {
		t.Fatal("production configuration must retain Cloudflare Access JWT verification")
	}

	for name, change := range map[string]func(map[string]string){
		"external public bind": func(v map[string]string) { v["PUBLIC_GATEWAY_ADDR"] = "192.0.2.5:8081" },
		"external admin bind":  func(v map[string]string) { v["ADMIN_GATEWAY_ADDR"] = "192.0.2.5:8082" },
		"same listener":        func(v map[string]string) { v["ADMIN_GATEWAY_ADDR"] = v["PUBLIC_GATEWAY_ADDR"] },
		"unknown next service": func(v map[string]string) {
			v["GATEWAY_NEXT_UPSTREAM"] = "http://attacker:3000"
		},
		"wrong next port": func(v map[string]string) { v["GATEWAY_NEXT_UPSTREAM"] = "http://frontend:3001" },
		"next credentials": func(v map[string]string) {
			v["GATEWAY_NEXT_UPSTREAM"] = "http://user:pass@frontend:3000"
		},
		"next query": func(v map[string]string) { v["GATEWAY_NEXT_UPSTREAM"] = "http://frontend:3000?x=y" },
		"external API service": func(v map[string]string) {
			v["GATEWAY_API_UPSTREAM"] = "http://api.example.test:8080"
		},
	} {
		t.Run(name, func(t *testing.T) {
			copy := make(map[string]string, len(values))
			for key, value := range values {
				copy[key] = value
			}
			change(copy)
			if _, err := loadRuntimeConfig(func(key string) string { return copy[key] }); err == nil {
				t.Fatal("unsafe production configuration accepted")
			}
		})
	}
}

func TestContainerBindRejectedOutsideProduction(t *testing.T) {
	for _, appEnv := range []string{"development", "homologation"} {
		t.Run(appEnv, func(t *testing.T) {
			values := map[string]string{
				"APP_ENV": appEnv, "ZERO_TRUST_LOCAL_TOKEN": "012345678901234567890123",
				"PUBLIC_GATEWAY_ADDR": "0.0.0.0:8081",
			}
			if _, err := loadRuntimeConfig(func(key string) string { return values[key] }); err == nil {
				t.Fatal("wildcard listener accepted outside production")
			}
		})
	}
}
