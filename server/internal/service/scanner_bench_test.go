package service

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/localmediahub/server/internal/models"
)

// Both benchmarks use 100 directories with one video, two images and one
// text per four files. The disk walk includes metadata calls and indexing.
// The isolated index benchmark starts with a path-ordered list in memory.
func BenchmarkScanLibrary10000(b *testing.B) {
	root := b.TempDir()
	exts := [...]string{".mp4", ".jpg", ".jpg", ".txt"}
	for i := range 100 {
		dir := filepath.Join(root, fmt.Sprintf("dir%03d", i))
		if err := os.Mkdir(dir, 0755); err != nil {
			b.Fatal(err)
		}
		for j := range 100 {
			path := filepath.Join(dir, fmt.Sprintf("clip%04d%s", j, exts[j%4]))
			if err := os.WriteFile(path, nil, 0600); err != nil {
				b.Fatal(err)
			}
		}
	}
	s := NewScanner([]string{".mp4"}, []string{".jpg"}, []string{".txt"})
	defer s.Shutdown()
	roots := []string{root}
	b.ReportAllocs()
	for b.Loop() {
		files, err := s.Scan(b.Context(), roots)
		if err != nil || len(files) != 10_000 {
			b.Fatalf("got %d files, err=%v", len(files), err)
		}
	}
}

func BenchmarkBuildScanIndex100000(b *testing.B) {
	files := make([]models.MediaFile, 100_000)
	types := [...]string{"video", "image", "image", "text"}
	exts := [...]string{".mp4", ".jpg", ".jpg", ".txt"}
	dirs := make(map[string]time.Time, 100)
	for i := range 100 {
		dir := filepath.Join("library", fmt.Sprintf("dir%03d", i))
		dirs[dir] = time.Unix(int64(i), 0)
		for j := range 1_000 {
			name := fmt.Sprintf("clip%04d%s", j, exts[j%4])
			files[i*1000+j] = models.MediaFile{
				Name: name, Path: filepath.Join(dir, name), MediaType: types[j%4],
				Extension: exts[j%4], ModifiedTime: time.Unix(int64(i*1000+j), 0),
			}
		}
	}
	b.ReportAllocs()
	for b.Loop() {
		idx := buildScanIndex(files, dirs)
		if len(idx.cacheByDir) != 100 || len(idx.cache["image"]) != 50_000 ||
			len(idx.cache["text"]) != 25_000 || len(idx.cache["video"]) != 25_000 ||
			len(idx.recentVideos) != 3 {
			b.Fatal("incomplete index")
		}
	}
}
