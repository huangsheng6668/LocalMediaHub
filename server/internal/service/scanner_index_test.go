package service

import (
	"fmt"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/localmediahub/server/internal/models"
)

func TestScanIndexSplitDirectoryCannotOverwriteNestedFiles(t *testing.T) {
	root := filepath.Join("library", "books")
	child := filepath.Join(root, "middle")
	paths := []string{
		filepath.Join(root, "a.jpg"),
		filepath.Join(child, "b.jpg"),
		filepath.Join(child, "q.jpg"),
		filepath.Join(root, "z.jpg"),
	}
	files := make([]models.MediaFile, 0, 32)
	for _, path := range paths {
		files = append(files, models.MediaFile{Path: path, Name: filepath.Base(path), MediaType: "image"})
	}
	want := slices.Clone(files)
	idx := buildScanIndex(files, map[string]time.Time{root: {}, child: {}})
	require.Equal(t, want, idx.cache["all"])
	require.Equal(t, want, idx.cache["image"])
	require.Equal(t, []models.MediaFile{want[0], want[3]}, idx.cacheByDir[PathKey(root)])
	require.Equal(t, want[1:3], idx.cacheByDir[PathKey(child)])
	require.Equal(t, []models.MediaFile{}, idx.cache["text"])
}

func TestScanIndexDirectorySortDoesNotMutateGlobalOrder(t *testing.T) {
	files := []models.MediaFile{
		{Path: "z.jpg", Name: "z.jpg", MediaType: "image"},
		{Path: "a.jpg", Name: "a.jpg", MediaType: "image"},
	}
	want := slices.Clone(files)
	idx := buildScanIndex(files, nil)
	require.Equal(t, want, files)
	require.Equal(t, want, idx.cache["image"])
	require.Equal(t, []models.MediaFile{want[1], want[0]}, idx.cacheByDir[PathKey(".")])
}

func TestRootScanBatchesPreserveFiles(t *testing.T) {
	var root rootScan
	for i := range 2049 {
		root.addFile(models.MediaFile{Name: fmt.Sprint(i)})
	}
	require.Equal(t, 2049, root.count)
	var n int
	for _, batch := range root.batches {
		for _, f := range batch {
			require.Equal(t, fmt.Sprint(n), f.Name)
			n++
		}
	}
	require.Equal(t, root.count, n)
}
