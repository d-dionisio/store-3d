package main

import "testing"

func TestIsLoopbackAddress(t *testing.T) {
	tests := []struct {
		name    string
		address string
		want    bool
	}{
		{name: "IPv4 loopback", address: "127.0.0.1:8090", want: true},
		{name: "IPv6 loopback", address: "[::1]:8090", want: true},
		{name: "wildcard IPv4", address: "0.0.0.0:8090"},
		{name: "external IPv4", address: "192.0.2.10:8090"},
		{name: "hostname", address: "localhost:8090"},
		{name: "missing port", address: "127.0.0.1"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := isLoopbackAddress(test.address); got != test.want {
				t.Fatalf("isLoopbackAddress(%q)=%t, want %t", test.address, got, test.want)
			}
		})
	}
}
