package handler

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/labstack/echo/v4"

	"github.com/localmediahub/server/internal/config"
	"github.com/localmediahub/server/internal/models"
	"github.com/localmediahub/server/internal/service"
)

// Exercise validation, enumeration, natural sorting, pagination and JSON
// encoding through Echo. Cold means a missed application cache, not a
// flushed OS page cache. One burst operation includes all eight requests.
func BenchmarkSystemBrowse5000(b *testing.B) {
	root := b.TempDir()
	for i := 1; i <= 5000; i++ {
		if err := os.WriteFile(filepath.Join(root, fmt.Sprintf("Clip%d.mp4", i)), nil, 0600); err != nil {
			b.Fatal(err)
		}
	}
	cfg := &config.Config{
		System: config.SystemConfig{AllowedRoots: []string{root}},
		Scan:   config.ScanConfig{VideoExtensions: []string{".mp4"}},
	}
	s := service.NewScanner(cfg.Scan.VideoExtensions, nil, nil)
	defer s.Shutdown()
	h := New(cfg, s, nil, nil, nil, nil, nil, nil)
	e := echo.New()
	e.GET("/api/v1/system/browse", h.SystemBrowse)
	path := "/api/v1/system/browse?path=" + url.QueryEscape(root) + "&page_size=50&page="
	serve := func(page int) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, fmt.Sprintf("%s%d", path, page), nil))
		return rec
	}
	prime := serve(10)
	var result models.BrowseResult
	if err := json.Unmarshal(prime.Body.Bytes(), &result); err != nil || len(result.Files) != 50 ||
		result.Files[0].Name != "Clip451.mp4" || !result.HasMore {
		b.Fatalf("unexpected page, status %d, files %d, err=%v", prime.Code, len(result.Files), err)
	}
	for _, mode := range []string{"cold", "warm", "coldBurst8"} {
		b.Run(mode, func(b *testing.B) {
			serve(10)
			b.ReportAllocs()
			for b.Loop() {
				if mode != "warm" {
					h.browseCache.InvalidateDir(root)
				}
				if mode == "coldBurst8" {
					var wg sync.WaitGroup
					for i := range 8 {
						wg.Go(func() {
							if rec := serve(i + 1); rec.Code != http.StatusOK {
								b.Errorf("HTTP %d", rec.Code)
							}
						})
					}
					wg.Wait()
				} else if rec := serve(10); rec.Code != http.StatusOK {
					b.Fatalf("HTTP %d", rec.Code)
				}
			}
		})
	}
}
