package service

import (
	"context"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/localmediahub/server/internal/models"
)

// Every query uses one published index. A scan or invalidation replaces
// the whole index, never its underlying maps or slices. Filtering, sorting
// and copying therefore do not need to hold the scanner lock.
func (s *Scanner) cachedIndex() (scanIndex, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.scanIndex, time.Since(s.cacheTime) < s.cacheTTL
}

func (s *Scanner) readIndex(ctx context.Context, roots []string) (scanIndex, error) {
	index, fresh := s.cachedIndex()
	if index.cache != nil {
		if !fresh {
			s.refreshInBackground(roots)
		}
		return index, nil
	}
	result, err, _ := s.sf.Do("scan", func() (any, error) {
		if _, err := s.Scan(ctx, roots); err != nil {
			return nil, err
		}
		index, _ := s.cachedIndex()
		return index, nil
	})
	if err != nil {
		return scanIndex{}, err
	}
	return result.(scanIndex), nil
}

// GetCached and GetCachedByType expose read-only slices in path order.
func (s *Scanner) GetCached(ctx context.Context, roots []string) ([]models.MediaFile, error) {
	return s.GetCachedByType(ctx, roots, "all")
}

func (s *Scanner) GetCachedByType(ctx context.Context, roots []string, mediaType string) ([]models.MediaFile, error) {
	index, err := s.readIndex(ctx, roots)
	if err != nil {
		return nil, err
	}
	if files, ok := index.cache[mediaType]; ok {
		return files, nil
	}
	return []models.MediaFile{}, nil
}

// GetCachedByDir returns a private copy of the directory's direct children,
// ordered by name. An indexed but empty directory serializes as [].
func (s *Scanner) GetCachedByDir(ctx context.Context, roots []string, dir string) ([]models.MediaFile, error) {
	index, err := s.readIndex(ctx, roots)
	if err != nil {
		return nil, err
	}
	if files, ok := index.cacheByDir[PathKey(dir)]; ok {
		return slices.Clone(files), nil
	}
	return []models.MediaFile{}, nil
}

func (s *Scanner) GetDashboard(ctx context.Context, roots []string) (models.Dashboard, error) {
	index, err := s.readIndex(ctx, roots)
	if err != nil {
		return models.Dashboard{}, err
	}
	return models.Dashboard{
		Texts:        len(index.cache["text"]),
		Images:       len(index.cache["image"]),
		Videos:       len(index.cache["video"]),
		RecentVideos: slices.Clone(index.recentVideos),
	}, nil
}

func (s *Scanner) GetCachedDirs(ctx context.Context, roots []string, scope string) ([]string, map[string]time.Time, error) {
	index, err := s.readIndex(ctx, roots)
	if err != nil {
		return nil, nil, err
	}
	dirs := index.filterDirsByScope(scope)
	mtimes := make(map[string]time.Time, len(dirs))
	for _, d := range dirs {
		mtimes[d] = index.cacheDirMap[d]
	}
	return dirs, mtimes, nil
}

// filterDirsByScope 返回 scope 前缀下的目录。
// scope="" 返回全部。scope 不以 filepath.Separator 结尾时内部补齐。
// 为兼容 Windows 路径大小写不敏感特性，Windows 下用 strings.EqualFold 做前缀对比。
// 注意：dir == scope 自身（无尾部分隔符）也算命中，便于上层把 scope 当作可选根。
func (s scanIndex) filterDirsByScope(scope string) []string {
	if scope == "" {
		out := make([]string, len(s.cacheDirs))
		copy(out, s.cacheDirs)
		return out
	}
	prefix := scope
	if !strings.HasSuffix(prefix, string(filepath.Separator)) {
		prefix += string(filepath.Separator)
	}

	out := make([]string, 0)
	isWindows := runtime.GOOS == "windows"
	for _, dir := range s.cacheDirs {
		// 精确等于 scope 自身时直接命中（不要求尾部分隔符）
		if isWindows {
			if strings.EqualFold(dir, scope) {
				out = append(out, dir)
				continue
			}
			// Windows 下大小写折叠的无分配前缀匹配
			if len(dir) >= len(prefix) && strings.EqualFold(dir[:len(prefix)], prefix) {
				out = append(out, dir)
			}
		} else {
			if dir == scope {
				out = append(out, dir)
				continue
			}
			if strings.HasPrefix(dir, prefix) {
				out = append(out, dir)
			}
		}
	}
	return out
}
