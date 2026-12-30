package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/localmediahub/server/internal/service"
)

func TestDrainHTTPCancelsTranscodingOnTimeout(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	ts := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		close(entered)
		<-release
	}))
	defer ts.Close()
	defer close(release)
	s := &Server{httpServer: ts.Config, Streaming: service.NewStreamingService("", nil, 1)}
	defer s.Streaming.CloseHLS()
	go func() {
		resp, err := ts.Client().Get(ts.URL)
		if err == nil {
			resp.Body.Close()
		}
	}()
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("HTTP request did not reach the test server")
	}

	ctx, cancel := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	defer cancel()
	require.ErrorIs(t, s.drainHTTP(ctx), context.DeadlineExceeded)
	_, err := s.Streaming.GetOrCreateHlsSession("", time.Time{}, 0)
	require.ErrorIs(t, err, service.ErrTranscodeSlotUnavailable)
}
