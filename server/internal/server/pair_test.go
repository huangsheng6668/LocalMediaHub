package server

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestPairRequiresPrivatePeerAndOptIn(t *testing.T) {
	s := newAuthTestServer(t, "pairing-secret")
	pair := func(peer string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/pair", nil)
		req.RemoteAddr = peer
		req.Header.Set("X-Forwarded-For", "192.168.0.1")
		req.Header.Set("X-Real-IP", "127.0.0.1")
		rec := httptest.NewRecorder()
		s.Echo.ServeHTTP(rec, req)
		return rec
	}

	disabled := pair("127.0.0.1:5555")
	require.Equal(t, http.StatusForbidden, disabled.Code)
	require.NotContains(t, disabled.Body.String(), "pairing-secret")

	s.Config.Server.LanPairing = true
	// The source-address check runs before the per-IP request quota.
	for range 6 {
		rec := pair("203.0.113.2:5555")
		require.Equal(t, http.StatusForbidden, rec.Code)
		require.NotContains(t, rec.Body.String(), "pairing-secret")
	}
	for _, peer := range []string{"192.168.1.2:5555", "127.0.0.1:5555", "[::1]:5555"} {
		rec := pair(peer)
		require.Equal(t, http.StatusOK, rec.Code, peer)
		require.Equal(t, "no-store", rec.Header().Get("Cache-Control"))
		require.JSONEq(t, `{"token":"pairing-secret"}`, rec.Body.String())
	}
}
