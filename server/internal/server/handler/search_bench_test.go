package handler

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/labstack/echo/v4"

	"github.com/localmediahub/server/internal/config"
	"github.com/localmediahub/server/internal/models"
	"github.com/localmediahub/server/internal/service"
)

// Use the scanner's persisted format so the very same handler benchmark can
// run before and after changes to the in-memory index. Only the scoped path
// needs to exist on disk for ResolveBrowsePath and Stat.
func searchLibrary(b *testing.B) (*echo.Echo, string) {
	root := b.TempDir()
	cfg := &config.Config{Scan: config.ScanConfig{Roots: []string{root}, VideoExtensions: []string{".mp4"}}}
	dirs := make(map[string]time.Time, 10_000)
	files := make([]models.MediaFile, 0, 100_000)
	var dir string
	for i := range 10_000 {
		dir = filepath.Join(root, fmt.Sprintf("Series-%05d", i))
		dirs[dir] = time.Unix(int64(i), 0)
		for j := range 10 {
			name := fmt.Sprintf("Series-%05d-Episode-%02d.mp4", i, j)
			files = append(files, models.MediaFile{
				Path: filepath.Join(dir, name), Name: name, ModifiedTime: dirs[dir],
				MediaType: "video", Extension: ".mp4",
			})
		}
	}
	if err := os.Mkdir(dir, 0700); err != nil {
		b.Fatal(err)
	}
	data, err := json.Marshal(map[string]any{
		"version": 1, "saved_at": time.Now(), "roots": cfg.Scan.Roots,
		"video_exts": cfg.Scan.VideoExtensions, "files": files, "dirs": dirs,
	})
	if err != nil {
		b.Fatal(err)
	}
	snapshot := filepath.Join(b.TempDir(), "snapshot.json")
	if err := os.WriteFile(snapshot, data, 0600); err != nil {
		b.Fatal(err)
	}
	scanner := service.NewScannerWithSnapshot(cfg.Scan.VideoExtensions, nil, nil, snapshot)
	b.Cleanup(scanner.Shutdown)
	if err := scanner.StartWatching(cfg.Scan.GetRoots()); err != nil {
		b.Fatal(err)
	}
	got, err := scanner.GetCached(b.Context(), cfg.Scan.GetRoots())
	if err != nil || len(got) != len(files) {
		b.Fatalf("hydrated %d files, err=%v", len(got), err)
	}
	h := New(cfg, scanner, nil, nil, nil, nil, nil, nil)
	e := echo.New()
	e.GET("/api/v1/search", h.Search)
	return e, dir
}

// Run with -cpu=1,4 for one and four workers. Includes routing, the real
// search handler and serialization. Snapshot setup and verification are untimed.
func BenchmarkSearch100000(b *testing.B) {
	e, dir := searchLibrary(b)
	for _, tc := range []struct {
		name, query string
		dirs, files int
	}{
		{"Early", "q=series", 50, 50},
		{"Miss", "q=unmatched", 0, 0},
		{"Scoped", "q=series&path=" + url.QueryEscape(dir), 0, 10},
	} {
		b.Run(tc.name, func(b *testing.B) {
			path := "/api/v1/search?" + tc.query
			rec := httptest.NewRecorder()
			e.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
			var got models.SearchResult
			if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || rec.Code != http.StatusOK ||
				len(got.Folders) != tc.dirs || len(got.Files) != tc.files {
				b.Fatalf("status %d, %d folders, %d files, err=%v", rec.Code, len(got.Folders), len(got.Files), err)
			}
			b.ReportAllocs()
			b.ResetTimer()
			b.RunParallel(func(pb *testing.PB) {
				req := httptest.NewRequest(http.MethodGet, path, nil)
				for pb.Next() {
					rec := httptest.NewRecorder()
					e.ServeHTTP(rec, req)
					if rec.Code != http.StatusOK {
						b.Errorf("search status %d", rec.Code)
						return
					}
				}
			})
		})
	}
}
