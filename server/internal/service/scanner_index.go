package service

import (
	"cmp"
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
		cacheByDir:   make(map[string][]models.MediaFile, len(dirs)),
		cacheDirs:    make([]string, 0, len(dirs)),
		cacheDirMap:  dirs,
		recentVideos: make([]models.MediaFile, 0, 3),
	}
	for dir := range dirs {
		idx.cacheDirs = append(idx.cacheDirs, dir)
	}
	sort.Strings(idx.cacheDirs)
	idx.indexDirectories(files)
	idx.indexTypes(files)
	return idx
}

// A directory usually occupies one contiguous run in the path-ordered
// index. Share that immutable range, clipping its capacity so a second
// run (e.g. a parent split by a nested directory) cannot overwrite files.
func (idx *scanIndex) indexDirectories(files []models.MediaFile) {
	for start := 0; start < len(files); {
		dir, _ := filepath.Split(files[start].Path)
		end := start + 1
		for end < len(files) {
			next, _ := filepath.Split(files[end].Path)
			if next != dir {
				break
			}
			end++
		}
		key := PathKey(dir)
		children := files[start:end:end]
		if previous, ok := idx.cacheByDir[key]; ok {
			children = append(previous, children...)
		}
		idx.cacheByDir[key] = children
		start = end
	}

	// Case-folded directories on Windows can merge separate runs. Sort
	// only a private copy, never the shared path-ordered backing array.
	for dir, children := range idx.cacheByDir {
		for i := 1; i < len(children); i++ {
			if children[i-1].Name > children[i].Name {
				ordered := slices.Clone(children)
				slices.SortFunc(ordered, func(a, b models.MediaFile) int { return cmp.Compare(a.Name, b.Name) })
				idx.cacheByDir[dir] = ordered
				break
			}
		}
	}
}

// Mixed libraries need separate path-ordered lists for pagination. Count
// before allocating them so each list grows exactly once. A single-type
// library can share the whole published list.
func (idx *scanIndex) indexTypes(files []models.MediaFile) {
	var videoCount, imageCount, textCount int
	for i := range files {
		switch files[i].MediaType {
		case "video":
			videoCount++
			idx.addRecentVideo(files[i])
		case "image":
			imageCount++
		case "text":
			textCount++
		}
	}
	idx.cache = map[string][]models.MediaFile{
		"all": files, "video": {}, "image": {}, "text": {},
	}
	switch {
	case len(files) == 0:
		return
	case videoCount == len(files):
		idx.cache["video"] = files
	case imageCount == len(files):
		idx.cache["image"] = files
	case textCount == len(files):
		idx.cache["text"] = files
	default:
		videos := make([]models.MediaFile, 0, videoCount)
		images := make([]models.MediaFile, 0, imageCount)
		texts := make([]models.MediaFile, 0, textCount)
		for i := range files {
			switch files[i].MediaType {
			case "video":
				videos = append(videos, files[i])
			case "image":
				images = append(images, files[i])
			case "text":
				texts = append(texts, files[i])
			}
		}
		idx.cache["video"], idx.cache["image"], idx.cache["text"] = videos, images, texts
	}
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
