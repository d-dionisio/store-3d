package main

import "testing"

func TestAPIProcessesUseIndependentPoolRoleDefinitions(t *testing.T) {
	if apiDatabaseRole == paymentAPIDatabaseRole || apiDatabaseRole == webhookIngressRole || paymentAPIDatabaseRole == webhookIngressRole {
		t.Fatal("API responsibility pools must have distinct runtime roles")
	}
	if apiDatabaseEnv == paymentAPIDatabaseEnv || apiDatabaseEnv == webhookIngressDatabaseEnv || paymentAPIDatabaseEnv == webhookIngressDatabaseEnv {
		t.Fatal("API responsibility pools must have distinct DSN variables")
	}
}

func TestResolveHTTPListenHostPreservesLoopbackAndGatesContainerBind(t *testing.T) {
	tests := []struct {
		name, appEnv, configured, want string
		wantErr                        bool
	}{
		{name: "default development loopback", appEnv: "development", want: "127.0.0.1"},
		{name: "default production loopback", appEnv: "production", want: "127.0.0.1"},
		{name: "explicit loopback in homologation", appEnv: "homologation", configured: "127.0.0.1", want: "127.0.0.1"},
		{name: "container wildcard in production", appEnv: "production", configured: "0.0.0.0", want: "0.0.0.0"},
		{name: "wildcard rejected in development", appEnv: "development", configured: "0.0.0.0", wantErr: true},
		{name: "wildcard rejected in homologation", appEnv: "homologation", configured: "0.0.0.0", wantErr: true},
		{name: "external address rejected", appEnv: "production", configured: "192.0.2.20", wantErr: true},
		{name: "hostname other than localhost rejected", appEnv: "production", configured: "api", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := resolveHTTPListenHost(tt.appEnv, tt.configured)
			if (err != nil) != tt.wantErr {
				t.Fatalf("resolveHTTPListenHost() error = %v, wantErr %t", err, tt.wantErr)
			}
			if err == nil && got != tt.want {
				t.Fatalf("resolveHTTPListenHost() = %q, want %q", got, tt.want)
			}
		})
	}
}
