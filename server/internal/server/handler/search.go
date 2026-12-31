package handler

import (
	"net/http"
	"os"
	"strconv"
	"strings"

	"github.com/labstack/echo/v4"

	"github.com/localmediahub/server/internal/service"
)

func (h *Handler) Search(c echo.Context) error {
	ctx := c.Request().Context()
	if ctx.Err() != nil {
		return nil
	}
	query := strings.TrimSpace(c.QueryParam("q"))
	if query == "" {
		query = strings.TrimSpace(c.QueryParam("query"))
	}
	if query == "" {
		return respondError(c, http.StatusBadRequest, "query required")
	}

	limit, _ := strconv.Atoi(c.QueryParam("limit"))

	roots := h.cfg.Scan.GetRoots()
	searchPath := strings.TrimSpace(c.QueryParam("path"))
	if searchPath != "" {
		// ResolveBrowsePath enforces the within-roots boundary AND rejects
		// reparse points (junctions/symlinks) below the root — previously the
		// purely lexical IsPathWithinRoots let a junction inside the library
		// scope a search outside the configured roots.
		normalizedPath, err := service.ResolveBrowsePath(searchPath, roots)
		if err != nil {
			return respondError(c, http.StatusForbidden, "access denied")
		}

		info, err := os.Stat(normalizedPath)
		if err != nil {
			if os.IsNotExist(err) {
				return respondNotFound(c, "path not found")
			}
			// Do not echo the raw OS error: it embeds the absolute path.
			return respondError(c, http.StatusBadRequest, "path not accessible")
		}
		if !info.IsDir() {
			return respondError(c, http.StatusBadRequest, "path must be a directory")
		}

		searchPath = normalizedPath
	}

	result, err := h.scanner.Search(ctx, roots, searchPath, query, limit)
	if ctx.Err() != nil {
		return nil
	}
	if err != nil {
		return respondInternalError(c, err)
	}
	setJsonCacheBrief(c)
	return c.JSON(http.StatusOK, result)
}
