package service

import (
	"context"
	"math"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/localmediahub/server/internal/models"
)

func TestSearchMatcherUsesLowercaseSubstringSemantics(t *testing.T) {
	for _, term := range []string{"ovie", "影É", "k", "i", "σ", "ς", "ß", "�"} {
		matches := searchMatcher(term)
		for _, name := range []string{
			"MyMovies", "电影Épisode", "Kelvin", "İstanbul", "ΟΣ", "ος",
			strings.Repeat("Ä", 200) + "ẞ", "short", "bad\xffname",
		} {
			want := strings.Contains(strings.ToLower(name), strings.ToLower(term))
			require.Equal(t, want, matches(name), "name=%q, term=%q", name, term)
		}
	}
}

func TestScannerSearchScopeRootAndCase(t *testing.T) {
	root := string(filepath.Separator)
	if runtime.GOOS == "windows" {
		root = "D:\\"
	}
	dirs := map[string]time.Time{root: {}}
	var files []models.MediaFile
	for _, dir := range []string{"Case", "Other", "case"} {
		sub := filepath.Join(root, dir, "Match")
		dirs[sub] = time.Unix(123, 0)
		files = append(files, models.MediaFile{Name: "Match.jpg", Path: filepath.Join(sub, "Match.jpg")})
	}
	s := NewScanner(nil, nil, nil)
	defer s.Shutdown()
	s.scanIndex, s.cacheTime = buildScanIndex(files, dirs), time.Now()
	// A scope ending in a path separator must still exclude the root itself.
	all, err := s.Search(t.Context(), nil, root, "", 50)
	require.NoError(t, err)
	require.Len(t, all.Folders, 3)
	require.Len(t, all.Files, 3)
	scope := filepath.Join(root, "Case")
	got, err := s.Search(t.Context(), nil, scope, "match", 50)
	require.NoError(t, err)
	count := 1
	if runtime.GOOS == "windows" {
		count = 2 // Case and case are non-adjacent in raw path order.
	}
	require.Len(t, got.Folders, count)
	require.Len(t, got.Files, count)
	for i, folder := range got.Folders {
		require.True(t, strings.EqualFold(scope, filepath.Dir(folder.Path)))
		require.Equal(t, time.Unix(123, 0), folder.ModifiedTime)
		require.Equal(t, folder.Path, filepath.Dir(got.Files[i].Path))
	}
}

// Interleave publication or cancellation with a warm search at a context
// check, without depending on scheduling or sleeping in tests.
type searchContext struct {
	context.Context
	check func()
}

func (c searchContext) Err() error {
	c.check()
	return c.Context.Err()
}

func TestScannerSearchKeepsOneIndexAndPrivateResults(t *testing.T) {
	index := func(name string) scanIndex {
		dir := "Match" + name
		file := models.MediaFile{Name: dir + ".jpg", Path: filepath.Join(dir, dir+".jpg"), RelativePath: "original"}
		return buildScanIndex([]models.MediaFile{file}, map[string]time.Time{dir: {}})
	}
	first, next := index("Old"), index("New")
	s := NewScanner(nil, nil, nil)
	defer s.Shutdown()
	s.scanIndex, s.cacheTime = first, time.Now()
	checks := 0
	ctx := searchContext{t.Context(), func() {
		checks++
		if checks == 2 { // after readIndex, before the first directory
			s.mu.Lock()
			s.scanIndex = next
			s.mu.Unlock()
		}
	}}
	got, err := s.Search(ctx, nil, "", "match", 1)
	require.NoError(t, err)
	require.Equal(t, "MatchOld", got.Folders[0].Name)
	require.Equal(t, "MatchOld.jpg", got.Files[0].Name)
	got.Files[0].Name = "changed"
	require.Equal(t, "MatchOld.jpg", first.cache["all"][0].Name)
	require.Equal(t, "original", first.cache["all"][0].RelativePath)
	got, err = s.Search(t.Context(), nil, "", "match", 1)
	require.NoError(t, err)
	require.Equal(t, "MatchNew", got.Folders[0].Name)
	require.Equal(t, "MatchNew.jpg", got.Files[0].Name)
}

func TestScannerSearchStopsAtLimitOrCancellation(t *testing.T) {
	for _, kind := range []string{"dirs", "files"} {
		t.Run(kind, func(t *testing.T) {
			s := NewScanner(nil, nil, nil)
			defer s.Shutdown()
			s.cacheTime = time.Now()
			s.cache = map[string][]models.MediaFile{"all": {}}
			for range 1024 {
				if kind == "dirs" {
					s.cacheDirs = append(s.cacheDirs, "Match")
				} else {
					s.cache["all"] = append(s.cache["all"], models.MediaFile{Name: "Match.jpg"})
				}
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			checks := 0
			limited := searchContext{ctx, func() {
				checks++
				if checks == 4 {
					cancel()
				}
			}}
			got, err := s.Search(limited, nil, "", "match", 1)
			require.NoError(t, err)
			require.Equal(t, 1, len(got.Folders)+len(got.Files))
			checks = 0
			got, err = s.Search(limited, nil, "", "match", math.MaxInt)
			require.ErrorIs(t, err, context.Canceled)
			require.Empty(t, got)
		})
	}
}
