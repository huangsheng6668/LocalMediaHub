package handler

import (
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/labstack/echo/v4"

	"github.com/localmediahub/server/internal/models"
	"github.com/localmediahub/server/internal/service"
)

type listingScope string

const (
	libraryListing listingScope = "library"
	systemListing  listingScope = "system"
)

// Both routes resolve access against their own allowed roots and stat the
// directory before reaching this point, including on a cache hit. Keep the
// namespaces separate because Windows folder relative paths differ.
func (h *Handler) serveDirectoryPage(c echo.Context, dir string, mtime time.Time, scope listingScope) error {
	field := strings.ToLower(c.QueryParam("sort"))
	switch field {
	case "size", "time", "numeric":
	default:
		field = "name"
	}
	order := "asc"
	if strings.EqualFold(c.QueryParam("order"), "desc") {
		order = "desc"
	}
	dirKey := service.PathKey(dir)
	key := string(scope) + "|" + browseCacheKey(dirKey, field, order)
	listing, err := h.browseCache.load(key, dirKey, mtime, func() (browseListing, error) {
		return h.readDirListing(dir, scope, field, order)
	})
	if err != nil {
		return respondInternalError(c, err)
	}
	page, _ := strconv.Atoi(c.QueryParam("page"))
	pageSize, _ := strconv.Atoi(c.QueryParam("page_size"))
	start, end := service.PageBounds(len(listing.files), page, pageSize)
	if scope == libraryListing {
		setJsonCacheBrief(c)
	}
	return c.JSON(http.StatusOK, models.BrowseResult{
		CurrentPath: dir,
		Folders:     listing.folders,
		Files:       listing.files[start:end],
		HasMore:     end < len(listing.files),
	})
}

func (h *Handler) readDirListing(dir string, scope listingScope, field, order string) (browseListing, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return browseListing{}, err
	}

	// Filter before entry.Info (a stat on Unix). Reuse ReadDir's backing
	// array so the cached slices can be sized to accepted entries only.
	eligible := entries[:0]
	folderCount := 0
	for _, entry := range entries {
		if service.IsLinkEntry(entry.Type()) {
			continue
		}
		if entry.IsDir() {
			folderCount++
		} else if h.classifyMediaType(filepath.Ext(entry.Name())) == "" {
			continue
		}
		eligible = append(eligible, entry)
	}
	listing := browseListing{
		folders: make([]models.Folder, 0, folderCount),
		files:   make([]models.MediaFile, 0, len(eligible)-folderCount),
	}
	for _, entry := range eligible {
		info, err := entry.Info()
		// System listings traditionally retain unavailable metadata as
		// zeros. Library listings skip a vanished entry.
		if err != nil && scope == libraryListing {
			continue
		}
		var size int64
		var modified time.Time
		if info != nil {
			if service.IsLinkEntry(info.Mode()) {
				continue
			}
			size, modified = info.Size(), info.ModTime()
		}
		path := filepath.Join(dir, entry.Name())
		if entry.IsDir() {
			relative := path
			if scope == systemListing {
				relative = strings.TrimPrefix(path, filepath.VolumeName(path))
			}
			listing.folders = append(listing.folders, models.Folder{
				Name: entry.Name(), Path: path, RelativePath: relative, ModifiedTime: modified,
			})
			continue
		}
		ext := strings.ToLower(filepath.Ext(entry.Name()))
		listing.files = append(listing.files, models.MediaFile{
			Name: entry.Name(), Path: path, RelativePath: path, Size: size, ModifiedTime: modified,
			MediaType: h.classifyMediaType(ext), Extension: ext,
		})
	}
	service.SortMediaFiles(listing.files, field, order)
	return listing, nil
}
