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
