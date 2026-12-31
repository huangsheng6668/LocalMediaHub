package service

import (
	"bytes"
	"context"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/localmediahub/server/internal/models"
)

// Search reads both result lists from one immutable index. A non-empty scope
// must be a directory already checked by ResolveBrowsePath. Each list has its
// own limit, independent of the maximum initial allocation.
func (s *Scanner) Search(ctx context.Context, roots []string, scope, query string, limit int) (models.SearchResult, error) {
	idx, err := s.readIndex(ctx, roots)
	if err != nil {
		return models.SearchResult{}, err
	}
	if limit < 1 {
		limit = 50
	}
	dirs, files := idx.cacheDirs, idx.cache["all"]
	prefix := scope
	if scope != "" && !strings.HasSuffix(scope, string(filepath.Separator)) {
		prefix += string(filepath.Separator)
	}
	// The index is sorted by raw path. On Windows, equal-folded paths
	// need not be adjacent, so retain the full case-insensitive scan.
	if prefix != "" && runtime.GOOS != "windows" {
		dirs = dirs[sort.SearchStrings(dirs, prefix):]
		start := sort.Search(len(files), func(i int) bool { return files[i].Path >= scope })
		files = files[start:]
	}

	result := models.SearchResult{
		Query:   query,
		Folders: make([]models.Folder, 0),
		Files:   make([]models.MediaFile, 0),
	}
	matches := searchMatcher(query)

	for i, dir := range dirs {
		if i%128 == 0 && ctx.Err() != nil {
			return models.SearchResult{}, ctx.Err()
		}
		if prefix != "" && !searchPrefix(dir, prefix) {
			if runtime.GOOS != "windows" {
				break
			}
			continue
		}
		// A filesystem root already ends in the separator and matches its own prefix.
		if scope != "" && prefix == scope && sameSearchPath(dir, scope) {
			continue
		}
		name := filepath.Base(dir)
		if !matches(name) {
			continue
		}
		if len(result.Folders) == 0 {
			result.Folders = make([]models.Folder, 0, min(limit, len(dirs)-i, 50))
		}
		result.Folders = append(result.Folders, models.Folder{
			Name: name, Path: dir, RelativePath: dir, ModifiedTime: idx.cacheDirMap[dir],
		})
		if len(result.Folders) == limit {
			break
		}
	}
	for i := range files {
		if i%128 == 0 && ctx.Err() != nil {
			return models.SearchResult{}, ctx.Err()
		}
		file := &files[i]
		if prefix != "" && !searchPrefix(file.Path, prefix) && !sameSearchPath(file.Path, scope) {
			if runtime.GOOS != "windows" && file.Path > prefix {
				break
			}
			continue
		}
		if !matches(file.Name) {
			continue
		}
		if len(result.Files) == 0 {
			result.Files = make([]models.MediaFile, 0, min(limit, len(files)-i, 50))
		}
		match := *file
		match.RelativePath = file.Path
		result.Files = append(result.Files, match)
		if len(result.Files) == limit {
			break
		}
	}
	if err := ctx.Err(); err != nil {
		return models.SearchResult{}, err
	}
	return result, nil
}

func sameSearchPath(a, b string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

func searchPrefix(path, prefix string) bool {
	if runtime.GOOS == "windows" {
		return len(path) >= len(prefix) && strings.EqualFold(path[:len(prefix)], prefix)
	}
	return strings.HasPrefix(path, prefix)
}

func searchMatcher(query string) func(string) bool {
	needle := []byte(strings.ToLower(query))
	// Reuse one request-local buffer for strings.ToLower's Unicode mapping
	// instead of allocating a string per candidate or storing a second index.
	lower := make([]byte, 0, 64)
	return func(name string) bool {
		lower = lower[:0]
		for _, r := range name {
			if r < utf8.RuneSelf {
				if 'A' <= r && r <= 'Z' {
					r += 'a' - 'A'
				}
				lower = append(lower, byte(r))
			} else {
				lower = utf8.AppendRune(lower, unicode.ToLower(r))
			}
		}
		return bytes.Contains(lower, needle)
	}
}
