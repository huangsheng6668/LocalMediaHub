package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"

	"github.com/labstack/echo/v4"
	"github.com/stretchr/testify/require"
	"golang.org/x/sync/errgroup"

	"github.com/localmediahub/server/internal/config"
	"github.com/localmediahub/server/internal/service"
)

func newMediaThumbnailsHandler(t *testing.T, root string) *Handler {
	t.Helper()
	cfg := &config.Config{}
	cfg.Scan.ImageExtensions = []string{".png", ".jpg"}
	cfg.Scan.VideoExtensions = []string{".mp4"}
	cfg.Scan.Roots = []string{root}
	thumbnail, err := service.NewThumbnailService(t.TempDir(), 64, "jpeg", "")
	require.NoError(t, err)
	return New(cfg, service.NewScanner(cfg.Scan.VideoExtensions, cfg.Scan.ImageExtensions, cfg.Scan.TextExtensions), nil, nil, thumbnail, nil, nil, nil)
}

// writeValidPNG writes a real decodable PNG (the shared png1x1 fixture is an
// intentionally broken CRC — book tests treat it as opaque bytes, but the
// thumbnail pipeline actually decodes images).
func writeValidPNG(t *testing.T, path string) {
	t.Helper()
	f, err := os.Create(path)
	require.NoError(t, err)
	defer f.Close()
	require.NoError(t, png.Encode(f, image.NewRGBA(image.Rect(0, 0, 4, 4))))
}

func postThumbnails(t *testing.T, h *Handler, body string) *httptest.ResponseRecorder {
	e := echo.New()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/media/thumbnails",
		strings.NewReader(body))
	req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	rec := httptest.NewRecorder()
	require.NoError(t, h.MediaThumbnails(e.NewContext(req, rec)))
	return rec
}

// thumbnailsBody marshals a paths request via encoding/json so Windows
// backslashes in temp paths are escaped correctly (hand-built JSON strings
// with raw backslashes produce invalid escape sequences).
func thumbnailsBody(t *testing.T, paths []string) string {
	t.Helper()
	b, err := json.Marshal(map[string][]string{"paths": paths})
	require.NoError(t, err)
	return string(b)
}

func TestMediaThumbnailsReturnsBase64AndPerItemErrors(t *testing.T) {
	root := t.TempDir()
	img := filepath.Join(root, "photo.png")
	writeValidPNG(t, img)

	h := newMediaThumbnailsHandler(t, root)

	rec := postThumbnails(t, h, thumbnailsBody(t, []string{img, filepath.Join(root, "missing.png")}))
	require.Equal(t, http.StatusOK, rec.Code)

	var resp struct {
		Items []ThumbnailItem `json:"items"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.Len(t, resp.Items, 2)

	require.Equal(t, img, resp.Items[0].Path)
	require.NotEmpty(t, resp.Items[0].Thumbnail)
	require.Empty(t, resp.Items[0].Error)

	// Missing files fail path validation, which the endpoint collapses to
	// the generic access-denied error (matching MediaThumbnail's behavior).
	require.Equal(t, "access denied", resp.Items[1].Error)
	require.Empty(t, resp.Items[1].Thumbnail)
}

func TestMediaThumbnailsRejectsOutsideRoots(t *testing.T) {
	root := t.TempDir()
	h := newMediaThumbnailsHandler(t, root)

	rec := postThumbnails(t, h, thumbnailsBody(t, []string{filepath.Join(t.TempDir(), "elsewhere.png")}))
	require.Equal(t, http.StatusOK, rec.Code)

	var resp struct {
		Items []ThumbnailItem `json:"items"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.Len(t, resp.Items, 1)
	require.Equal(t, "access denied", resp.Items[0].Error)
}

func TestMediaThumbnailsRejectsEmptyAndOversizedBatches(t *testing.T) {
	root := t.TempDir()
	h := newMediaThumbnailsHandler(t, root)

	rec := postThumbnails(t, h, `{"paths":[]}`)
	require.Equal(t, http.StatusBadRequest, rec.Code)

	paths := make([]string, 0, 65)
	for i := 0; i < 65; i++ {
		paths = append(paths, filepath.Join(root, "x.png"))
	}
	rec = postThumbnails(t, h, thumbnailsBody(t, paths))
	require.Equal(t, http.StatusBadRequest, rec.Code)
}

func TestIsVideoThumbnailPathClassifiesByExtension(t *testing.T) {
	h := newMediaThumbnailsHandler(t, t.TempDir())
	require.True(t, h.isVideoThumbnailPath(`C:\media\a.MP4`))
	require.False(t, h.isVideoThumbnailPath(`C:\media\a.jpg`))
	require.False(t, h.isVideoThumbnailPath(`C:\media\noextension`))
}

func TestBatchThumbnailConcurrencyLimits(t *testing.T) {
	image := batchImageConcurrency()
	video := batchVideoConcurrency()

	require.GreaterOrEqual(t, image, 1)
	require.LessOrEqual(t, image, maxBatchImageConcurrency)
	require.GreaterOrEqual(t, video, 1)
	require.LessOrEqual(t, video, maxBatchVideoConcurrency)
	require.GreaterOrEqual(t, image, video, "image decode is CPU-bound and may run wider than the ffmpeg pool")
}

func TestMediaThumbnailsCanceledBeforeDispatch(t *testing.T) {
	root := t.TempDir()
	h := newMediaThumbnailsHandler(t, root)
	defer h.thumbnail.Shutdown()
	defer h.scanner.Shutdown()
	path := filepath.Join(root, "photo.png")
	writeValidPNG(t, path)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/api/v1/media/thumbnails",
		strings.NewReader(thumbnailsBody(t, []string{path})))
	req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	rec := httptest.NewRecorder()
	require.NoError(t, h.MediaThumbnails(echo.New().NewContext(req, rec)))
	require.Empty(t, rec.Body.String())
	require.Zero(t, h.thumbnail.HotTracker().Len(), "no thumbnail requested from the service")
}

// Reproduce the c4681da dispatcher with the same gated work as the new pools.
// A blocked Group.Go used to hold up later paths of either type.
func (h *Handler) previousThumbnailBatch(_ context.Context, paths []string, build func(string) ThumbnailItem) []ThumbnailItem {
	items := make([]ThumbnailItem, len(paths))
	var images, videos errgroup.Group
	images.SetLimit(batchImageConcurrency())
	videos.SetLimit(batchVideoConcurrency())
	for i, path := range paths {
		group := &images
		if h.isVideoThumbnailPath(path) {
			group = &videos
		}
		group.Go(func() error {
			items[i] = build(path)
			return nil
		})
	}
	_ = images.Wait()
	_ = videos.Wait()
	return items
}

func TestThumbnailBatchScheduling(t *testing.T) {
	h := &Handler{cfg: &config.Config{}}
	h.cfg.Scan.VideoExtensions = []string{".mp4"}
	for _, before := range []bool{true, false} {
		name, dispatch := "after", h.runThumbnailBatch
		if before {
			name, dispatch = "before", h.previousThumbnailBatch
		}
		for _, tc := range []struct {
			name, first, second     string
			firstLimit, secondLimit int
		}{
			{"video-first", ".mp4", ".jpg", batchVideoConcurrency(), batchImageConcurrency()},
			{"image-first", ".jpg", ".mp4", batchImageConcurrency(), batchVideoConcurrency()},
		} {
			t.Run(name+"/"+tc.name, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					paths := make([]string, 64)
					for i := range 32 {
						paths[i] = fmt.Sprintf("%d%s", i, tc.first)
						paths[i+32] = fmt.Sprintf("%d%s", i, tc.second)
					}
					firstGate, secondGate := make(chan struct{}), make(chan struct{})
					var first, second atomic.Int32
					done := make(chan []ThumbnailItem, 1)
					go func() {
						done <- dispatch(t.Context(), paths, func(path string) ThumbnailItem {
							if filepath.Ext(path) == tc.first {
								first.Add(1)
								<-firstGate
							} else {
								second.Add(1)
								<-secondGate
							}
							return ThumbnailItem{Path: path}
						})
					}()
					synctest.Wait()
					firstActive, secondActive := first.Load(), second.Load()
					close(secondGate)
					synctest.Wait()
					// All runnable workers have drained the second queue.
					completed := second.Load()
					close(firstGate)
					items := <-done
					t.Logf("first_active=%d second_active=%d second_completed_before_first_release=%d/32",
						firstActive, secondActive, completed)
					require.EqualValues(t, tc.firstLimit, firstActive)
					if before {
						require.Zero(t, secondActive)
						require.Zero(t, completed)
					} else {
						require.EqualValues(t, tc.secondLimit, secondActive)
						require.EqualValues(t, 32, completed)
					}
					require.EqualValues(t, 32, first.Load())
					require.EqualValues(t, 32, second.Load())
					require.Len(t, items, len(paths))
					for i, path := range paths {
						require.Equal(t, path, items[i].Path)
					}
				})
			})
		}
		t.Run(name+"/cancel", func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				paths := make([]string, 64)
				for i := range paths {
					paths[i] = fmt.Sprintf("%d.mp4", i)
				}
				ctx, cancel := context.WithCancel(t.Context())
				gate := make(chan struct{})
				var started atomic.Int32
				done := make(chan []ThumbnailItem, 1)
				go func() {
					done <- dispatch(ctx, paths, func(path string) ThumbnailItem {
						started.Add(1)
						<-gate
						return ThumbnailItem{Path: path}
					})
				}()
				synctest.Wait()
				active := started.Load()
				cancel()
				close(gate)
				items := <-done
				t.Logf("active_at_cancel=%d new_after_cancel=%d", active, started.Load()-active)
				require.EqualValues(t, batchVideoConcurrency(), active)
				if before {
					require.EqualValues(t, len(paths), started.Load())
				} else {
					require.Equal(t, active, started.Load())
				}
				for i := range int(active) {
					require.Equal(t, paths[i], items[i].Path, "in-flight items must finish")
				}
			})
		})
	}
}
