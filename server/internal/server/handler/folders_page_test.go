package handler

import (
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/labstack/echo/v4"
	"github.com/stretchr/testify/require"

	"github.com/localmediahub/server/internal/config"
	"github.com/localmediahub/server/internal/models"
	"github.com/localmediahub/server/internal/service"
)

func cachedFolderRoute(t testing.TB, count int) (*echo.Echo, string) {
	t.Helper()
	root := t.TempDir()
	for i := 0; i < count; i++ {
		require.NoError(t, os.WriteFile(filepath.Join(root, strconv.Itoa(i)+".mp4"), nil, 0600))
	}
	cfg := &config.Config{Scan: config.ScanConfig{Roots: []string{root}, VideoExtensions: []string{".mp4"}}}
	scanner := service.NewScanner(cfg.Scan.VideoExtensions, nil, nil)
	t.Cleanup(scanner.Shutdown)
	_, err := scanner.Scan(t.Context(), cfg.Scan.GetRoots())
	require.NoError(t, err)
	h := New(cfg, scanner, nil, nil, nil, nil, nil, nil)
	e := echo.New()
	e.GET("/api/v1/folders/*", h.BrowseFolder)
	encodedPath := strings.ReplaceAll(url.PathEscape(filepath.ToSlash(root)), "%2F", "/")
	return e, "/api/v1/folders/" + encodedPath + "/files"
}

func TestCachedFolderPageBounds(t *testing.T) {
	e, path := cachedFolderRoute(t, 5)
	for _, tt := range []struct {
		query string
		want  []string
	}{
		{"?page_size=2&page=2", []string{"2.mp4", "3.mp4"}},
		{"?page_size=2&page=3", []string{"4.mp4"}},
		{"?page_size=2&page=" + strconv.Itoa(math.MaxInt), []string{}},
		{"?page_size=" + strconv.Itoa(math.MaxInt) + "&page=2", []string{}},
	} {
		t.Run(tt.query, func(t *testing.T) {
			rec := httptest.NewRecorder()
			e.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path+tt.query, nil))
			require.Equal(t, http.StatusOK, rec.Code)
			var files []models.MediaFile
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &files))
			require.NotNil(t, files)
			names := make([]string, len(files))
			for i, f := range files {
				names[i] = f.Name
			}
			require.Equal(t, tt.want, names)
		})
	}
}

// Includes routing, cached lookup and JSON encoding of a 50-file page.
// The initial 5,000-file scan is outside the measured loop.
func BenchmarkCachedFolderPage(b *testing.B) {
	e, path := cachedFolderRoute(b, 5_000)
	req := httptest.NewRequest(http.MethodGet, path+"?page_size=50&page=10", nil)
	b.ReportAllocs()
	for b.Loop() {
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			b.Fatal(rec.Code)
		}
	}
}
