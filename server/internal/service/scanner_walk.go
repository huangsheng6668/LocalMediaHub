package service

import (
	"context"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"golang.org/x/sync/errgroup"

	"github.com/localmediahub/server/internal/models"
)

// A walk reads only the extension sets supplied at construction. It cannot
// publish a partial result, mutate a live index, or interact with a watcher.
type scanExtensions struct {
	videoExts, imageExts, textExts map[string]bool
}

func extensionSet(exts []string) map[string]bool {
	set := make(map[string]bool, len(exts))
	for _, ext := range exts {
		set[strings.ToLower(ext)] = true
	}
	return set
}

func (e scanExtensions) mediaType(ext string) string {
	switch {
	case e.videoExts[ext]:
		return "video"
	case e.imageExts[ext]:
		return "image"
	case e.textExts[ext]:
		return "text"
	default:
		return ""
	}
}

// Each worker owns its files and ancestor mtimes. Merge only after every
// successful walk so unrelated roots never contend for a directory lock.
type rootScan struct {
	batches [][]models.MediaFile
	count   int
	dirs    map[string]time.Time
}

func (e scanExtensions) walk(ctx context.Context, roots []string) (scanIndex, error) {
	g, walkCtx := errgroup.WithContext(ctx)
	g.SetLimit(min(len(roots), runtime.NumCPU()))
	results := make([]rootScan, len(roots))
	for i, root := range roots {
		g.Go(func() error {
			result, err := e.walkRoot(walkCtx, root)
			results[i] = result
			return err
		})
	}
	if err := g.Wait(); err != nil {
		return scanIndex{}, err
	}
	if err := ctx.Err(); err != nil {
		return scanIndex{}, err
	}

	total := 0
	for _, result := range results {
		total += result.count
	}
	files := make([]models.MediaFile, 0, total)
	dirs := make(map[string]time.Time)
	for _, result := range results {
		for _, batch := range result.batches {
			files = append(files, batch...)
		}
		maps.Copy(dirs, result.dirs)
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })
	return buildScanIndex(files, dirs), nil
}

func (e scanExtensions) walkRoot(ctx context.Context, root string) (rootScan, error) {
	result := rootScan{dirs: make(map[string]time.Time)}
	cleanRoot := filepath.Clean(root)
	var lastDir string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			return nil
		}
		if IsLinkEntry(d.Type()) && d.IsDir() {
			return filepath.SkipDir
		}
		if d.IsDir() || IsLinkEntry(d.Type()) {
			return nil
		}
		ext := strings.ToLower(filepath.Ext(path))
		kind := e.mediaType(ext)
		if kind == "" {
			return nil
		}
		info, err := d.Info()
		if err != nil || IsLinkEntry(info.Mode()) {
			return nil
		}
		relPath := path
		if rel, ok := strings.CutPrefix(path, root); ok {
			relPath = rel
			if !strings.HasPrefix(relPath, string(filepath.Separator)) {
				relPath = string(filepath.Separator) + relPath
			}
		}
		result.addFile(models.MediaFile{
			Name: d.Name(), Path: path, RelativePath: relPath, Size: info.Size(),
			ModifiedTime: info.ModTime(), MediaType: kind, Extension: ext,
		})

		dir, _ := filepath.Split(path)
		if dir != lastDir {
			lastDir = dir
			result.addAncestors(filepath.Clean(dir), cleanRoot)
		}
		return nil
	})
	return result, err
}

// A walk does not know its final file count. Keep short roots small and
// append larger ones in fixed batches, then copy each row just once into
// the combined, exactly sized list before sorting.
func (r *rootScan) addFile(file models.MediaFile) {
	last := len(r.batches) - 1
	if last < 0 || len(r.batches[last]) == cap(r.batches[last]) {
		size := 256
		if last < 0 {
			size = 32
		}
		r.batches = append(r.batches, make([]models.MediaFile, 0, size))
		last++
	}
	r.batches[last] = append(r.batches[last], file)
	r.count++
}

// Search directories include all ancestors of media files below the root,
// but exclude the configured root itself and empty directories.
func (r *rootScan) addAncestors(dir, root string) {
	for dir != "" && dir != root {
		if _, seen := r.dirs[dir]; seen {
			return
		}
		var mtime time.Time
		if info, err := os.Lstat(dir); err == nil {
			mtime = info.ModTime()
		}
		r.dirs[dir] = mtime
		parent := filepath.Dir(dir)
		if parent == dir {
			return
		}
		dir = parent
	}
}
