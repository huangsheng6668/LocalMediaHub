package handler

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"github.com/labstack/echo/v4"
	"github.com/stretchr/testify/require"
)

func TestMediaDurationChecksRootsAndCancellation(t *testing.T) {
	root := t.TempDir()
	h := newMediaThumbnailsHandler(t, root)
	defer h.thumbnail.Shutdown()
	defer h.scanner.Shutdown()

	read := func(ctx context.Context, dir string) *httptest.ResponseRecorder {
		path := filepath.Join(dir, "sample.mp4")
		require.NoError(t, os.WriteFile(path, nil, 0600))
		req := httptest.NewRequestWithContext(ctx, http.MethodGet,
			"/api/v1/media/duration?path="+url.QueryEscape(path), nil)
		rec := httptest.NewRecorder()
		require.NoError(t, h.MediaDuration(echo.New().NewContext(req, rec)))
		return rec
	}

	require.Equal(t, http.StatusForbidden, read(t.Context(), t.TempDir()).Code)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	rec := read(ctx, root)
	require.Empty(t, rec.Body.String(), "do not write an error to a disconnected client")
}
