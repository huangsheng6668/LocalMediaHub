package mdns

import "testing"

func TestLoopbackDoesNotAdvertise(t *testing.T) {
	for _, host := range []string{"127.0.0.1", "::1", "[::1]"} {
		s := Service{}
		if err := s.Start(host, 8000); err != nil || s.server != nil {
			t.Errorf("local-only host %q should not start mDNS: %v", host, err)
		}
	}
}
