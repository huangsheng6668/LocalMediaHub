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
	"testing"
	"time"

	"github.com/labstack/echo/v4"
	"github.com/stretchr/testify/require"

	"github.com/localmediahub/server/internal/models"
)

func systemPage(t *testing.T, h *Handler, dir, params string, wantStatus int) models.BrowseResult {
	t.Helper()
	e := echo.New()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/system/browse?path="+url.QueryEscape(dir)+params, nil)
	rec := httptest.NewRecorder()
	require.NoError(t, h.SystemBrowse(e.NewContext(req, rec)))
	require.Equal(t, wantStatus, rec.Code)
	var got models.BrowseResult
	if wantStatus == http.StatusOK {
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	}
	return got
}

func TestSystemCachePreservesScopeAndRevalidatesAccess(t *testing.T) {
	root := t.TempDir()
	child := filepath.Join(root, "inside")
	require.NoError(t, os.Mkdir(child, 0755))
	require.NoError(t, os.WriteFile(filepath.Join(root, "a.mp4"), nil, 0600))
	h := newSystemBrowseHandler(t, root)
	defer h.scanner.Shutdown()
	require.NoError(t, h.cfg.Scan.SetRoots([]string{root}))
	first := systemPage(t, h, root, "&page_size=1", http.StatusOK)
	require.Len(t, first.Files, 1)
	require.Len(t, first.Folders, 1)
	volume := filepath.VolumeName(child)
	require.Equal(t, child[len(volume):], first.Folders[0].RelativePath)
	require.Equal(t, 1, h.browseCache.len())
	require.Equal(t, first, systemPage(t, h, root, "&sort=name&order=asc&page_size=1", http.StatusOK))
	require.Equal(t, 1, h.browseCache.len(), "default and explicit name ascending are equivalent")

	library := browseFolder(t, h, root)
	require.Len(t, library.Folders, 1)
	require.Equal(t, child, library.Folders[0].RelativePath)
	require.Equal(t, 2, h.browseCache.len(), "library and system listings have different path contracts")
	h.cfg.System.AllowedRoots = []string{t.TempDir()}
	systemPage(t, h, root, "", http.StatusForbidden)
	h.browseCache.InvalidateDir(root)
	require.Zero(t, h.browseCache.len(), "explicit delete invalidation must cover both scopes")
}

func TestSystemCacheIgnoresLinksAndRejectsReplacedDirectory(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "album")
	outside := t.TempDir()
	require.NoError(t, os.Mkdir(dir, 0755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "one.jpg"), nil, 0600))
	target := filepath.Join(outside, "two.jpg")
	require.NoError(t, os.WriteFile(target, nil, 0600))
	if err := os.Symlink(target, filepath.Join(dir, "link.jpg")); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	h := newSystemBrowseHandler(t, root)
	defer h.scanner.Shutdown()
	first := systemPage(t, h, dir, "", http.StatusOK)
	require.Len(t, first.Files, 1)
	require.Equal(t, "one.jpg", first.Files[0].Name)
	require.NoError(t, os.Rename(dir, filepath.Join(root, "saved")))
	require.NoError(t, os.Symlink(outside, dir))
	systemPage(t, h, dir, "", http.StatusForbidden)
}

func TestSystemCacheRefreshesOnMtimeAndKeepsPageBounds(t *testing.T) {
	root := t.TempDir()
	h := newSystemBrowseHandler(t, root)
	defer h.scanner.Shutdown()
	require.NoError(t, os.WriteFile(filepath.Join(root, "a.mp4"), nil, 0600))
	first := systemPage(t, h, root, "", http.StatusOK)
	require.Len(t, first.Files, 1)
	require.NoError(t, os.WriteFile(filepath.Join(root, "b.mp4"), nil, 0600))
	stamp := time.Now().Add(time.Second * 3)
	require.NoError(t, os.Chtimes(root, stamp, stamp))
	fresh := systemPage(t, h, root, "&page_size=1", http.StatusOK)
	require.True(t, fresh.HasMore)
	desc := systemPage(t, h, root, "&order=desc&page_size=1", http.StatusOK)
	require.Equal(t, "b.mp4", desc.Files[0].Name)
	last := systemPage(t, h, root, "&page_size=2&page="+strconv.Itoa(math.MaxInt), http.StatusOK)
	require.Equal(t, []models.MediaFile{}, last.Files)
	require.False(t, last.HasMore)
}
