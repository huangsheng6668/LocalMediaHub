package server

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/localmediahub/server/internal/config"
	"github.com/localmediahub/server/internal/server/handler"
	"github.com/localmediahub/server/internal/service"
)

func TestDashboardRoute(t *testing.T) {
	cfg := &config.Config{
		Server: config.ServerConfig{Token: "test-key"},
		Scan:   config.ScanConfig{Roots: []string{t.TempDir()}},
	}
	scanner := service.NewScanner(nil, nil, nil)
	defer scanner.Shutdown()
	s := &Server{Echo: newTestEcho(), Config: cfg}
	s.registerRoutes(handler.New(cfg, scanner, nil, nil, nil, nil, nil, nil))

	request := func(token string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/dashboard", nil)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		rec := httptest.NewRecorder()
		s.Echo.ServeHTTP(rec, req)
		return rec
	}
	require.Equal(t, http.StatusUnauthorized, request("").Code)
	require.Equal(t, http.StatusUnauthorized, request("invalid").Code)
	rec := request("test-key")
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "no-store", rec.Header().Get("Cache-Control"))
	require.JSONEq(t, `{"texts":0,"images":0,"videos":0,"recent_videos":[]}`, rec.Body.String())
}
