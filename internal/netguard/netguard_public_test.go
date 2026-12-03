package netguard

import (
	"net"
	"testing"
)

func TestPublicIP(t *testing.T) {
	t.Parallel()

	tests := []struct {
		ip   string
		want bool
	}{
		{ip: "127.0.0.1", want: false},
		{ip: "10.1.2.3", want: false},
		{ip: "169.254.1.1", want: false},
		{ip: "100.64.0.1", want: false},
		{ip: "::1", want: false},
		{ip: "::ffff:127.0.0.1", want: false},
		{ip: "8.8.8.8", want: true},
		{ip: "2606:4700:4700::1111", want: true},
	}

	for _, test := range tests {
		t.Run(test.ip, func(t *testing.T) {
			t.Parallel()
			if got := PublicIP(net.ParseIP(test.ip)); got != test.want {
				t.Fatalf("PublicIP(%s) = %v, want %v", test.ip, got, test.want)
			}
		})
	}
}
