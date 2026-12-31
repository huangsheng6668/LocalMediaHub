package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/labstack/echo/v4"
	"github.com/stretchr/testify/require"

	"github.com/localmediahub/server/internal/config"
	"github.com/localmediahub/server/internal/models"
	"github.com/localmediahub/server/internal/service"
)

func TestSearchScopesResultsToRequestedPathAndReturnsFolders(t *testing.T) {
	root := t.TempDir()
	catsDir := filepath.Join(root, "cats")
	catFavsDir := filepath.Join(catsDir, "cat-favs")
	dogsDir := filepath.Join(root, "dogs")

	for _, dir := range []string{catFavsDir, dogsDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("failed to create dir %q: %v", dir, err)
		}
	}

	catVideo := filepath.Join(catsDir, "cat-home.mp4")
	if err := os.WriteFile(catVideo, []byte("video"), 0o644); err != nil {
		t.Fatalf("failed to create cat video: %v", err)
	}
	// Search only knows directories that contain
	// media (Scanner caches dirs by media presence). Seed catFavsDir with a
	// non-query-matching media file so the folder appears in the cache without
	// inflating the file-match count (query is "cat").
	if err := os.WriteFile(filepath.Join(catFavsDir, "pet.mp4"), []byte("video"), 0o644); err != nil {
		t.Fatalf("failed to seed catFavsDir media: %v", err)
	}
	dogVideo := filepath.Join(dogsDir, "cat-hidden.mp4")
	if err := os.WriteFile(dogVideo, []byte("video"), 0o644); err != nil {
		t.Fatalf("failed to create dog video: %v", err)
	}

	result := searchRequest(t, searchHandler(t, root), "q=cat&path="+url.QueryEscape(catsDir), http.StatusOK)
	require.Len(t, result.Folders, 1)
	require.Equal(t, catFavsDir, result.Folders[0].Path)
	require.Len(t, result.Files, 1)
	require.Equal(t, catVideo, result.Files[0].Path)
	require.Equal(t, catVideo, result.Files[0].RelativePath)
}

func searchHandler(t *testing.T, root string) *Handler {
	t.Helper()
	cfg := &config.Config{Scan: config.ScanConfig{
		Roots: []string{root}, VideoExtensions: []string{".mp4"}, ImageExtensions: []string{".jpg"},
	}}
	scanner := service.NewScanner(cfg.Scan.VideoExtensions, cfg.Scan.ImageExtensions, nil)
	t.Cleanup(scanner.Shutdown)
	_, err := scanner.Scan(t.Context(), cfg.Scan.GetRoots())
	require.NoError(t, err)
	return New(cfg, scanner, nil, nil, nil, nil, nil, nil)
}

func searchRequest(t *testing.T, h *Handler, query string, status int) models.SearchResult {
	t.Helper()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/search?"+query, nil)
	require.NoError(t, h.Search(echo.New().NewContext(req, rec)))
	require.Equal(t, status, rec.Code)
	var result models.SearchResult
	if status == http.StatusOK {
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &result))
		require.NotNil(t, result.Files)
		require.NotNil(t, result.Folders)
	}
	return result
}

func TestSearchCachedFoldersAndFilesHaveIndependentLimits(t *testing.T) {
	root := t.TempDir()
	for i := range 60 {
		dir := filepath.Join(root, fmt.Sprintf("Match_%02d", i))
		require.NoError(t, os.Mkdir(dir, 0755))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "Match.jpg"), nil, 0600))
	}
	h := searchHandler(t, root)
	for _, tc := range []struct {
		limit string
		want  int
	}{
		{"3", 3}, {"", 50}, {"0", 50}, {"-1", 50}, {strconv.Itoa(math.MaxInt), 60},
	} {
		got := searchRequest(t, h, "query=+maTcH+&limit="+tc.limit, http.StatusOK)
		require.Equal(t, "maTcH", got.Query)
		require.Len(t, got.Files, tc.want)
		require.Len(t, got.Folders, tc.want)
		for i, folder := range got.Folders {
			require.Equal(t, fmt.Sprintf("Match_%02d", i), folder.Name)
			require.Equal(t, folder.Path, folder.RelativePath)
			require.Equal(t, filepath.Join(folder.Path, "Match.jpg"), got.Files[i].Path)
		}
	}
	missing := searchRequest(t, h, "q=missing", http.StatusOK)
	require.Empty(t, missing.Folders)
	require.Empty(t, missing.Files)
}

func TestSearchScopedBoundaries(t *testing.T) {
	root := t.TempDir()
	scope := filepath.Join(root, "Match")
	for _, dir := range []string{scope, scope + "-1", scope + "ing", filepath.Join(scope, "MatchNested")} {
		require.NoError(t, os.Mkdir(dir, 0755))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "Match.mp4"), nil, 0600))
	}
	h := searchHandler(t, root)
	got := searchRequest(t, h, "q=match&path="+url.QueryEscape(scope), http.StatusOK)
	require.Len(t, got.Folders, 1)
	require.Equal(t, "MatchNested", got.Folders[0].Name)
	require.Len(t, got.Files, 2)
	require.Equal(t, filepath.Join(scope, "Match.mp4"), got.Files[0].Path)
	require.Equal(t, filepath.Join(scope, "MatchNested", "Match.mp4"), got.Files[1].Path)
	searchRequest(t, h, "q=x&path="+url.QueryEscape(t.TempDir()), http.StatusForbidden)
	searchRequest(t, h, "q=x&path="+url.QueryEscape(filepath.Join(scope, "Match.mp4")), http.StatusBadRequest)
	searchRequest(t, h, "q=+", http.StatusBadRequest)
}

func TestSearchCanceledRequestWritesNothing(t *testing.T) {
	h := searchHandler(t, t.TempDir())
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/api/v1/search?q=movie", nil)
	c := echo.New().NewContext(req, rec)
	require.NoError(t, h.Search(c))
	require.False(t, c.Response().Committed)
}
