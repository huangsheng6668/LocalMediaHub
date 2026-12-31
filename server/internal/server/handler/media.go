package handler

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"

	"github.com/labstack/echo/v4"

	"github.com/localmediahub/server/internal/service"
)

// maxBatchThumbnails caps the number of paths per batch thumbnail request,
// bounding both the server-side generation work and the response size
// (thumbnails are returned as base64 JPEG).
const maxBatchThumbnails = 64

// maxBatchVideoConcurrency bounds how many video thumbnails one batch request
// generates at once. A video cache miss forks ffprobe + ffmpeg and decodes a
// full frame (tens to hundreds of ms), so generating 64 of them serially
// pushed the response into the tens of seconds. Kept small because the work is
// process bound: this avoids releasing 64 ffmpeg processes in one burst.
const maxBatchVideoConcurrency = 4

// maxBatchImageConcurrency applies to still images, which are pure Go
// CPU-bound decode+resize. A cold 30-image batch at the old shared limit of 4
// took ~340ms on a 24-core host; image work scales with cores, so the limit
// follows NumCPU up to this cap. ThumbnailService.sem (capacity NumCPU) stays
// the global backstop.
const maxBatchImageConcurrency = 16

func batchVideoConcurrency() int {
	n := min(maxBatchVideoConcurrency, runtime.NumCPU())
	if n < 1 {
		n = 1
	}
	return n
}

func batchImageConcurrency() int {
	n := min(maxBatchImageConcurrency, runtime.NumCPU())
	if n < 1 {
		n = 1
	}
	return n
}

// thumbnailAllowedExts returns the image+video allowlist for the thumbnail
// endpoints.
//
// It builds a fresh slice on every call rather than appending to
// h.cfg.Scan.ImageExtensions: that append writes through to the config's
// backing array whenever it has spare capacity, silently corrupting the
// configured extension list — and now that batch generation runs in parallel,
// concurrent requests would be writing to it simultaneously.
func (h *Handler) thumbnailAllowedExts() []string {
	out := make([]string, 0, len(h.cfg.Scan.ImageExtensions)+len(h.cfg.Scan.VideoExtensions))
	out = append(out, h.cfg.Scan.ImageExtensions...)
	out = append(out, h.cfg.Scan.VideoExtensions...)
	return out
}

// isVideoThumbnailPath routes a batch item to the video pool. Classification
// uses the scanner's extension maps (same source of truth as browse), falling
// back to config for handlers built without a scanner.
func (h *Handler) isVideoThumbnailPath(pathStr string) bool {
	ext := strings.ToLower(filepath.Ext(pathStr))
	if h.scanner != nil {
		return h.scanner.VideoExts()[ext]
	}
	for _, e := range h.cfg.Scan.VideoExtensions {
		if strings.EqualFold(ext, e) {
			return true
		}
	}
	return false
}

// ThumbnailsRequest is the JSON body for POST /api/v1/media/thumbnails.
type ThumbnailsRequest struct {
	Paths []string `json:"paths"`
}

// ThumbnailItem is one per-path result: either a base64 JPEG thumbnail or an
// error string (per-item failures do not fail the whole batch).
type ThumbnailItem struct {
	Path      string `json:"path"`
	Thumbnail string `json:"thumbnail,omitempty"`
	Error     string `json:"error,omitempty"`
}

// MediaThumbnails serves thumbnails for up to maxBatchThumbnails media paths
// in a single round-trip, collapsing the N+1 request pattern of grid UIs
// (each card previously fetched its own /media/thumbnail). Thumbnails are
// returned as base64-encoded JPEG so the response stays a single JSON body.
// Per-path validation mirrors MediaThumbnail (ValidateAccessibleMediaPath).
//
// Generation runs in two parallel pools: images are CPU-bound decode+resize
// (bounded by batchImageConcurrency) while videos fork ffprobe + ffmpeg and
// stay at the lower batchVideoConcurrency. Items are written by index, so the
// response order always matches the request order, and a per-item failure is
// reported inside its own item — it never aborts the batch.
func (h *Handler) MediaThumbnails(c echo.Context) error {
	var req ThumbnailsRequest
	if err := c.Bind(&req); err != nil {
		return respondError(c, http.StatusBadRequest, "invalid request body", err)
	}
	if len(req.Paths) == 0 {
		return respondError(c, http.StatusBadRequest, "paths required")
	}
	if len(req.Paths) > maxBatchThumbnails {
		return respondError(c, http.StatusBadRequest,
			fmt.Sprintf("at most %d paths per request", maxBatchThumbnails))
	}

	allowedExts := h.thumbnailAllowedExts()
	ctx := c.Request().Context()
	items := h.runThumbnailBatch(ctx, req.Paths, func(path string) ThumbnailItem {
		return h.buildThumbnailItem(path, allowedExts)
	})
	if ctx.Err() != nil {
		return nil
	}
	return c.JSON(http.StatusOK, map[string]interface{}{"items": items})
}

// Queue indices before starting workers so a full video pool cannot block
// image dispatch (or vice versa). The request has at most 64 entries.
func (h *Handler) runThumbnailBatch(ctx context.Context, paths []string, build func(string) ThumbnailItem) []ThumbnailItem {
	images := make(chan int, len(paths))
	videos := make(chan int, len(paths))
	for i, path := range paths {
		if ctx.Err() != nil {
			return nil
		}
		if h.isVideoThumbnailPath(path) {
			videos <- i
		} else {
			images <- i
		}
	}
	close(images)
	close(videos)

	items := make([]ThumbnailItem, len(paths))
	var workers sync.WaitGroup
	start := func(jobs <-chan int, limit int) {
		for range min(len(jobs), limit) {
			workers.Go(func() {
				for i := range jobs {
					// Only skip queued work. Other requests may share an
					// in-flight render through the service's singleflight.
					if ctx.Err() != nil {
						return
					}
					items[i] = build(paths[i])
				}
			})
		}
	}
	start(images, batchImageConcurrency())
	start(videos, batchVideoConcurrency())
	workers.Wait()
	return items
}

// buildThumbnailItem resolves and generates one batch entry. All failures are
// encoded in the returned item rather than returned as an error, so one bad
// path cannot fail the whole batch.
func (h *Handler) buildThumbnailItem(pathStr string, allowedExts []string) ThumbnailItem {
	resolved, err := service.ValidateAccessibleMediaPath(
		pathStr, h.cfg.Scan.GetRoots(), h.cfg.GetSystemAllowedRoots(), allowedExts)
	if err != nil {
		return ThumbnailItem{Path: pathStr, Error: "access denied"}
	}

	thumbBytes, err := h.thumbnail.GenerateThumbnailBytes(resolved)
	if err != nil {
		if os.IsNotExist(err) {
			return ThumbnailItem{Path: pathStr, Error: "file not found"}
		}
		return ThumbnailItem{Path: pathStr, Error: "thumbnail failed"}
	}

	return ThumbnailItem{
		Path:      pathStr,
		Thumbnail: base64.StdEncoding.EncodeToString(thumbBytes),
	}
}

func (h *Handler) MediaThumbnail(c echo.Context) error {
	pathStr := c.QueryParam("path")
	if pathStr == "" {
		return respondError(c, http.StatusBadRequest, "path required")
	}

	allowedExts := h.thumbnailAllowedExts()
	resolved, err := service.ValidateAccessibleMediaPath(pathStr, h.cfg.Scan.GetRoots(), h.cfg.GetSystemAllowedRoots(), allowedExts)
	if err != nil {
		return respondError(c, http.StatusForbidden, "access denied")
	}

	thumbBytes, err := h.thumbnail.GenerateThumbnailBytes(resolved)
	if err != nil {
		if os.IsNotExist(err) {
			return respondNotFound(c, "file not found")
		}
		return respondInternalError(c, err)
	}

	return serveThumbnailBytes(c, resolved, thumbBytes)
}

func (h *Handler) MediaOriginal(c echo.Context) error {
	pathStr := c.QueryParam("path")
	if pathStr == "" {
		return respondError(c, http.StatusBadRequest, "path required")
	}

	// Text extensions added in Task 8 so /api/v1/media/original can serve raw
	// .txt / .epub bytes for client-side download (the /api/v1/books chapter
	// endpoint is for rendering, this one is for "save as" / share flows).
	allowedExts := make([]string, 0, len(h.cfg.Scan.ImageExtensions)+len(h.cfg.Scan.TextExtensions))
	allowedExts = append(allowedExts, h.cfg.Scan.ImageExtensions...)
	allowedExts = append(allowedExts, h.cfg.Scan.TextExtensions...)
	resolved, err := service.ValidateAccessibleMediaPath(pathStr, h.cfg.Scan.GetRoots(), h.cfg.GetSystemAllowedRoots(), allowedExts)
	if err != nil {
		return respondError(c, http.StatusForbidden, "access denied")
	}

	setMediaCacheHeaders(c)
	return c.File(resolved)
}

func (h *Handler) MediaStream(c echo.Context) error {
	pathStr := c.QueryParam("path")
	if pathStr == "" {
		return respondError(c, http.StatusBadRequest, "path required")
	}

	resolved, err := service.ValidateAccessibleMediaPath(pathStr, h.cfg.Scan.GetRoots(), h.cfg.GetSystemAllowedRoots(), h.cfg.Scan.VideoExtensions)
	if err != nil {
		return respondError(c, http.StatusForbidden, "access denied")
	}

	return h.serveStream(c, resolved)
}

// All three routes validate their own root and extension policies before
// entering this common response path.
func (h *Handler) serveStream(c echo.Context, resolved string) error {
	if err := h.streaming.ServeFile(c.Response().Writer, c.Request(), resolved); err != nil {
		if errors.Is(err, service.ErrTranscodeSlotUnavailable) {
			c.Response().Header().Set("Retry-After", "5")
			return respondError(c, http.StatusServiceUnavailable, "transcode capacity unavailable")
		}
		if os.IsNotExist(err) {
			return respondNotFound(c, "file not found")
		}
		return respondInternalError(c, err)
	}
	return nil
}

// parseHlsStartSec reads the optional ?start= seek anchor shared by the HLS
// playlist and segment endpoints. Bounds mirror the legacy transcode pipe's
// start parameter (0..86400, NaN/parse errors rejected); fractional values
// floor to whole seconds — ffmpeg -ss anchors are second-granular and the
// client-side absolute-timeline math rounds the same way.
func parseHlsStartSec(c echo.Context) (int64, error) {
	s := c.QueryParam("start")
	if s == "" {
		return 0, nil
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(f) || f < 0 || f > 86400 {
		return 0, fmt.Errorf("invalid start parameter")
	}
	return int64(f), nil
}

// MediaHlsPlaylist starts (or joins) the HLS transcode session for the
// given video and serves its playlist (spec 2026-09-03-hls-transcode).
// The playlist grows until the transcode completes, so it is served
// no-cache; players refetch it as playback progresses. ?start= anchors
// the session at that seek offset (spec 2026-09-06-hls-seek-restart).
func (h *Handler) MediaHlsPlaylist(c echo.Context) error {
	pathStr := c.QueryParam("path")
	if pathStr == "" {
		return respondError(c, http.StatusBadRequest, "path required")
	}
	startSec, err := parseHlsStartSec(c)
	if err != nil {
		return respondError(c, http.StatusBadRequest, "invalid start parameter")
	}
	resolved, err := service.ValidateAccessibleMediaPath(pathStr, h.cfg.Scan.GetRoots(), h.cfg.GetSystemAllowedRoots(), h.cfg.Scan.VideoExtensions)
	if err != nil {
		return respondError(c, http.StatusForbidden, "access denied")
	}
	fi, err := os.Stat(resolved)
	if err != nil {
		if os.IsNotExist(err) {
			return respondNotFound(c, "file not found")
		}
		return respondInternalError(c, err)
	}
	sess, err := h.streaming.GetOrCreateHlsSessionContext(c.Request().Context(), resolved, fi.ModTime(), startSec)
	if err != nil {
		if errors.Is(err, service.ErrTranscodeSlotUnavailable) {
			c.Response().Header().Set("Retry-After", "5")
			return respondError(c, http.StatusServiceUnavailable, "transcode capacity unavailable")
		}
		return respondError(c, http.StatusServiceUnavailable, "transcode session unavailable", err)
	}
	// Serve the client-facing playlist: bare ffmpeg segment names are
	// rewritten to absolute segment-endpoint URLs (see ClientPlaylist),
	// carrying the session's start anchor so segment fetches dedup here.
	body, err := sess.ClientPlaylist(resolved, startSec)
	if err != nil {
		if os.IsNotExist(err) {
			return respondNotFound(c, "playlist not found")
		}
		return respondInternalError(c, err)
	}
	c.Response().Header().Set("Cache-Control", "no-cache")
	return c.Blob(http.StatusOK, "application/vnd.apple.mpegurl", body)
}

// MediaHlsSegment serves one strictly-validated HLS segment from the
// session directory. The name whitelist (segNNNNN.ts) makes traversal
// out of the session dir impossible; segments are immutable once written
// and served with long-lived cache headers.
func (h *Handler) MediaHlsSegment(c echo.Context) error {
	pathStr := c.QueryParam("path")
	name := c.QueryParam("name")
	if pathStr == "" || name == "" {
		return respondError(c, http.StatusBadRequest, "path and name required")
	}
	startSec, err := parseHlsStartSec(c)
	if err != nil {
		return respondError(c, http.StatusBadRequest, "invalid start parameter")
	}
	resolved, err := service.ValidateAccessibleMediaPath(pathStr, h.cfg.Scan.GetRoots(), h.cfg.GetSystemAllowedRoots(), h.cfg.Scan.VideoExtensions)
	if err != nil {
		return respondError(c, http.StatusForbidden, "access denied")
	}
	fi, err := os.Stat(resolved)
	if err != nil {
		if os.IsNotExist(err) {
			return respondNotFound(c, "file not found")
		}
		return respondInternalError(c, err)
	}
	segPath, err := h.streaming.HlsSegmentPath(c.Request().Context(), resolved, fi.ModTime(), startSec, name)
	if err != nil {
		switch {
		case errors.Is(err, service.ErrInvalidHlsSegment):
			return respondError(c, http.StatusBadRequest, "invalid segment name")
		case os.IsNotExist(err):
			return respondNotFound(c, "segment not found")
		case errors.Is(err, service.ErrTranscodeSlotUnavailable):
			c.Response().Header().Set("Retry-After", "5")
			return respondError(c, http.StatusServiceUnavailable, "transcode capacity unavailable")
		default:
			return respondError(c, http.StatusServiceUnavailable, "transcode session unavailable", err)
		}
	}
	setMediaCacheHeaders(c)
	return c.File(segPath)
}

func (h *Handler) MediaDuration(c echo.Context) error {
	pathStr := c.QueryParam("path")
	if pathStr == "" {
		return respondError(c, http.StatusBadRequest, "path required")
	}

	resolved, err := service.ValidateAccessibleMediaPath(pathStr, h.cfg.Scan.GetRoots(), h.cfg.GetSystemAllowedRoots(), h.cfg.Scan.VideoExtensions)
	if err != nil {
		return respondError(c, http.StatusForbidden, "access denied")
	}

	ctx := c.Request().Context()
	duration, err := h.thumbnail.VideoDurationContext(ctx, resolved)
	if ctx.Err() != nil {
		return nil
	}
	if err != nil {
		return respondInternalError(c, err)
	}

	setJsonCacheStandard(c)
	return c.JSON(http.StatusOK, map[string]interface{}{
		"duration": duration,
	})
}
