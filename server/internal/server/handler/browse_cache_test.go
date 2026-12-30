package handler

import (
	"fmt"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/localmediahub/server/internal/models"
	"github.com/localmediahub/server/internal/service"
)

func testDirModTime() time.Time {
	return time.Date(2026, 10, 30, 12, 0, 0, 0, time.UTC)
}

func TestBrowseCacheHitWithinTTL(t *testing.T) {
	c := newBrowseCache()
	dirKey := "c:\\media\\a"
	key := browseCacheKey(dirKey, "name", "asc")
	folders := []models.Folder{{Name: "sub"}}
	files := []models.MediaFile{{Name: "a.mp4"}}

	now := time.Now()
	c.put(0, key, dirKey, testDirModTime(), now, folders, files)

	got, ok := c.get(key, dirKey, testDirModTime(), now.Add(time.Second))
	require.True(t, ok)
	require.Len(t, got.folders, 1)
	require.Len(t, got.files, 1)
	require.Equal(t, "a.mp4", got.files[0].Name)
}

func TestBrowseCacheMissOnDirModTimeChange(t *testing.T) {
	c := newBrowseCache()
	dirKey := "c:\\media\\a"
	key := browseCacheKey(dirKey, "name", "asc")
	now := time.Now()
	c.put(0, key, dirKey, testDirModTime(), now, nil, []models.MediaFile{{Name: "a.mp4"}})

	_, ok := c.get(key, dirKey, testDirModTime().Add(time.Second), now)
	require.False(t, ok)
	require.Equal(t, 0, c.len())
}

func TestBrowseCacheExpiresAfterTTL(t *testing.T) {
	c := newBrowseCache()
	dirKey := "c:\\media\\a"
	key := browseCacheKey(dirKey, "name", "asc")
	now := time.Now()
	c.put(0, key, dirKey, testDirModTime(), now, nil, nil)

	_, ok := c.get(key, dirKey, testDirModTime(), now.Add(browseCacheTTL))
	require.False(t, ok)
	require.Equal(t, 0, c.len())
}

func TestBrowseCacheEvictsOldestDir(t *testing.T) {
	c := newBrowseCache()
	now := time.Now()
	for i := 0; i < browseCacheMaxDirs+1; i++ {
		dirKey := fmt.Sprintf("c:\\media\\dir%d", i)
		c.put(0, browseCacheKey(dirKey, "name", "asc"), dirKey, testDirModTime(), now, nil, nil)
	}

	require.Equal(t, browseCacheMaxDirs, c.len())
	_, ok := c.get(browseCacheKey("c:\\media\\dir0", "name", "asc"), "c:\\media\\dir0", testDirModTime(), now)
	require.False(t, ok, "oldest entry should have been evicted")
}

func TestBrowseCacheEvictsWhenFileBudgetExceeded(t *testing.T) {
	c := newBrowseCache()
	now := time.Now()
	bigFiles := make([]models.MediaFile, browseCacheMaxFiles)
	dirA := "c:\\media\\big"
	c.put(0, browseCacheKey(dirA, "name", "asc"), dirA, testDirModTime(), now, nil, bigFiles)

	smallFiles := make([]models.MediaFile, 10)
	dirB := "c:\\media\\small"
	c.put(0, browseCacheKey(dirB, "name", "asc"), dirB, testDirModTime(), now, nil, smallFiles)

	require.Equal(t, 1, c.len())
	_, ok := c.get(browseCacheKey(dirA, "name", "asc"), dirA, testDirModTime(), now)
	require.False(t, ok, "entry exceeding the file budget should be evicted first")
}

func TestBrowseCacheInvalidateDirRemovesAllSortVariants(t *testing.T) {
	c := newBrowseCache()
	base := t.TempDir()
	dir := filepath.Join(base, "media", "a")
	dirKey := service.PathKey(dir)
	now := time.Now()
	c.put(0, browseCacheKey(dirKey, "name", "asc"), dirKey, testDirModTime(), now, nil, nil)
	c.put(0, browseCacheKey(dirKey, "size", "desc"), dirKey, testDirModTime(), now, nil, nil)

	c.InvalidateDir(filepath.Join(base, "Media", "A"))
	if runtime.GOOS != "windows" {
		require.Equal(t, 2, c.len(), "distinct case must preserve both variants")
		c.InvalidateDir(dir)
	}
	require.Equal(t, 0, c.len())
}

func TestBrowseCacheInvalidateTreeRemovesDescendantsOnly(t *testing.T) {
	c := newBrowseCache()
	now := time.Now()
	base := t.TempDir()
	root := filepath.Join(base, "media")
	siblings := []string{filepath.Join(base, "mediab"), filepath.Join(base, "other")}
	for _, dir := range []string{
		root,
		filepath.Join(root, "a"),
		filepath.Join(root, "a", "deep"),
		siblings[0],
		siblings[1],
	} {
		dirKey := service.PathKey(dir)
		c.put(0, browseCacheKey(dirKey, "name", "asc"), dirKey, testDirModTime(), now, nil, nil)
	}

	c.InvalidateTree(root)

	require.Equal(t, 2, c.len())
	for _, dir := range siblings {
		dirKey := service.PathKey(dir)
		_, ok := c.get(browseCacheKey(dirKey, "name", "asc"), dirKey, testDirModTime(), now)
		require.True(t, ok, "sibling %q must survive InvalidateTree", dir)
	}
}

func TestBrowseCacheNilReceiverIsSafe(t *testing.T) {
	var c *browseCache
	_, ok := c.get("k", "d", testDirModTime(), time.Now())
	require.False(t, ok)
	c.put(0, "k", "d", testDirModTime(), time.Now(), nil, nil)
	c.InvalidateDir("d")
	c.InvalidateTree("d")
	require.Equal(t, 0, c.len())
	listing, err := c.load("k", "d", testDirModTime(), func() (browseListing, error) {
		return browseListing{files: []models.MediaFile{{Name: "x"}}}, nil
	})
	require.NoError(t, err)
	require.Len(t, listing.files, 1)
}

func TestBrowseCacheCoalescesConcurrentMisses(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cache := newBrowseCache()
		release := make(chan struct{})
		results := make(chan browseListing, 32)
		var reads atomic.Int32
		for range cap(results) {
			go func() {
				listing, _ := cache.load("key", "dir", testDirModTime(), func() (browseListing, error) {
					reads.Add(1)
					<-release
					return browseListing{files: []models.MediaFile{{Name: "one"}}}, nil
				})
				results <- listing
			}()
		}
		synctest.Wait()
		close(release)
		for range cap(results) {
			require.Equal(t, "one", (<-results).files[0].Name)
		}
		require.EqualValues(t, 1, reads.Load())
	})
}

func TestBrowseCacheInvalidationSeparatesInFlightReads(t *testing.T) {
	for _, change := range []string{"mtime", "delete", "recursive-delete"} {
		t.Run(change, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				cache := newBrowseCache()
				mtime := testDirModTime()
				dir := filepath.Join("root", "child")
				release := make(chan struct{})
				oldDone := make(chan struct{})
				go func(stamp time.Time) {
					defer close(oldDone)
					_, _ = cache.load("key", dir, stamp, func() (browseListing, error) {
						<-release
						return browseListing{files: []models.MediaFile{{Name: "old"}}}, nil
					})
				}(mtime)
				synctest.Wait()
				time.Sleep(time.Millisecond)
				switch change {
				case "mtime":
					mtime = mtime.Add(time.Second)
				case "delete":
					cache.InvalidateDir(dir)
				case "recursive-delete":
					cache.InvalidateTree("root")
				}
				current := make(chan browseListing, 1)
				go func() {
					listing, _ := cache.load("key", dir, mtime, func() (browseListing, error) {
						return browseListing{files: []models.MediaFile{{Name: "new"}}}, nil
					})
					current <- listing
				}()
				synctest.Wait()
				independent := len(current) == 1
				close(release)
				<-oldDone
				require.True(t, independent, "new readers should not wait for an invalidated listing")
				require.Equal(t, "new", (<-current).files[0].Name)
				cached, ok := cache.get("key", dir, mtime, time.Now())
				require.True(t, ok)
				require.Equal(t, "new", cached.files[0].Name)
			})
		})
	}
}

func TestBrowseCacheOversizedFolderSetDoesNotEvictOtherEntries(t *testing.T) {
	cache := newBrowseCache()
	now := time.Now()
	cache.put(0, "small", "a", testDirModTime(), now, nil, []models.MediaFile{{Name: "one"}})
	cache.put(0, "large", "b", testDirModTime(), now, make([]models.Folder, browseCacheMaxFiles), []models.MediaFile{{Name: "two"}})
	require.Equal(t, 1, cache.len())
	_, ok := cache.get("small", "a", testDirModTime(), now)
	require.True(t, ok)
}
