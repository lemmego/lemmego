package app

import "testing"

func TestListenAddressUsesConfiguredHost(t *testing.T) {
	tests := []struct {
		name string
		host string
		port int
		want string
	}{
		{name: "all interfaces by default", port: 1490, want: ":1490"},
		{name: "host name", host: "localhost", port: 3000, want: "localhost:3000"},
		{name: "IPv4 address", host: "192.0.2.10", port: 8080, want: "192.0.2.10:8080"},
		{name: "IPv6 address", host: "::1", port: 9090, want: "[::1]:9090"},
		{name: "bracketed IPv6 address", host: "[::1]", port: 9090, want: "[::1]:9090"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := listenAddress(tt.host, tt.port); got != tt.want {
				t.Fatalf("listenAddress(%q, %d) = %q, want %q", tt.host, tt.port, got, tt.want)
			}
		})
	}
}
