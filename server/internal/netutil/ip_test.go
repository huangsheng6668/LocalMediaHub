package netutil

import (
	"net"
	"testing"
)

func TestAdvertisedAddress(t *testing.T) {
	for _, tt := range []struct{ host, want string }{
		{"127.0.0.1", "127.0.0.1:8000"},
		{"192.168.30.40", "192.168.30.40:8000"},
		{"localhost", "localhost:8000"},
		{"::1", "[::1]:8000"},
		{"[fd00::5]", "[fd00::5]:8000"},
	} {
		if got := ServerAddr(AdvertisedHost(tt.host), 8000); got != tt.want {
			t.Errorf("%q: got %q, want %q", tt.host, got, tt.want)
		}
	}
	for _, host := range []string{"", "0.0.0.0", "::", "[::]"} {
		ip := net.ParseIP(AdvertisedHost(host))
		if ip == nil || ip.IsUnspecified() {
			t.Errorf("wildcard %q produced unusable client address %v", host, ip)
		}
	}
}

func TestListenerRetainsWildcard(t *testing.T) {
	if got := ServerAddr("0.0.0.0", 8000); got != "0.0.0.0:8000" {
		t.Fatal(got)
	}
	if got := ServerAddr("::", 8000); got != "[::]:8000" {
		t.Fatal(got)
	}
}
