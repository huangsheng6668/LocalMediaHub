package service

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"sort"
	"time"

	"github.com/localmediahub/server/internal/models"
)

// A scan and a restored snapshot publish exactly the same set of indexes.
// The scanner replaces them together under its write lock.
type scanIndex struct {
	cache        map[string][]models.MediaFile // "all" and each media type, in path order
	cacheByDir   map[string][]models.MediaFile // direct children, keyed by PathKey
	cacheDirs    []string                      // sorted directories and their ancestors
	cacheDirMap  map[string]time.Time
	recentVideos []models.MediaFile
}

// files is already sorted by path, either by Scan or in the saved snapshot.
// Filtering this list preserves path order without sorting each type again.
func buildScanIndex(files []models.MediaFile, dirs map[string]time.Time) scanIndex {
	idx := scanIndex{
		cacheByDir:   make(map[string][]models.MediaFile),
		cacheDirs:    make([]string, 0, len(dirs)),
		cacheDirMap:  dirs,
		recentVideos: make([]models.MediaFile, 0, 3),
	}
	for dir := range dirs {
		idx.cacheDirs = append(idx.cacheDirs, dir)
	}
	sort.Strings(idx.cacheDirs)
	videos := make([]models.MediaFile, 0)
	images := make([]models.MediaFile, 0)
	texts := make([]models.MediaFile, 0)
	for _, file := range files {
		dir := PathKey(filepath.Dir(file.Path))
		idx.cacheByDir[dir] = append(idx.cacheByDir[dir], file)
		switch file.MediaType {
		case "video":
			videos = append(videos, file)
			idx.addRecentVideo(file)
		case "image":
			images = append(images, file)
		case "text":
			texts = append(texts, file)
		}
	}
	idx.cache = map[string][]models.MediaFile{
		"all": files, "video": videos, "image": images, "text": texts,
	}
	return idx
}

// Maintain a fixed-size descending list while indexing. Equal mtimes retain
// their original ascending path order, including at the three-video cutoff.
func (idx *scanIndex) addRecentVideo(file models.MediaFile) {
	recent := idx.recentVideos
	i := len(recent)
	for i > 0 && file.ModifiedTime.After(recent[i-1].ModifiedTime) {
		i--
	}
	if i == cap(recent) {
		return
	}
	if len(recent) < cap(recent) {
		recent = recent[:len(recent)+1]
	}
	copy(recent[i+1:], recent[i:])
	recent[i] = file
	idx.recentVideos = recent
}

// GetDashboard reuses the existing cold-scan singleflight and stale refresh.
// Take the counts and recent rows from one generation even during a rescan.
func (s *Scanner) GetDashboard(ctx context.Context, roots []string) (models.Dashboard, error) {
	if _, err := s.GetCached(ctx, roots); err != nil {
		return models.Dashboard{}, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.cache == nil {
		return models.Dashboard{}, fmt.Errorf("scan index invalidated during dashboard request")
	}
	return models.Dashboard{
		Texts:        len(s.cache["text"]),
		Images:       len(s.cache["image"]),
		Videos:       len(s.cache["video"]),
		RecentVideos: slices.Clone(s.recentVideos),
	}, nil
}
