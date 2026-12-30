package service

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
)

func seedDiskJPEG(t *testing.T, dir string, id, bytes int) string {
	t.Helper()
	path := filepath.Join(dir, fmt.Sprintf("%064x.jpg", id))
	require.NoError(t, os.WriteFile(path, make([]byte, bytes), 0600))
	stamp := time.Unix(1_700_000_000+int64(id), 0)
	require.NoError(t, os.Chtimes(path, stamp, stamp))
	return path
}

func TestDiskSweepDrainsAfterLastWriteOrPressure(t *testing.T) {
	for _, early := range []bool{false, true} {
		t.Run(fmt.Sprintf("pressure=%v", early), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := newTestThumbnailService(t, "")
				defer s.Shutdown()
				s.diskCacheCapBytes = 4096
				first := seedDiskJPEG(t, s.cacheDir, 1, 4096)
				require.True(t, s.scheduleDiskSweep(4096))
				synctest.Wait()
				latest := seedDiskJPEG(t, s.cacheDir, 2, 512)
				require.True(t, s.scheduleDiskSweep(512))
				synctest.Wait()
				time.Sleep(5 * time.Second)
				require.FileExists(t, first)
				if early {
					seedDiskJPEG(t, s.cacheDir, 3, 512)
					require.False(t, s.scheduleDiskSweep(512), "one waiting worker should handle the burst")
				} else {
					time.Sleep(25 * time.Second)
				}
				synctest.Wait()
				require.NoFileExists(t, first)
				require.FileExists(t, latest)
				require.False(t, s.sweeping)
				s.scheduleDiskSweep(1)
				synctest.Wait()
				now := time.Now()
				s.Shutdown()
				require.Equal(t, now, time.Now(), "shutdown must cancel the pending cooldown")
			})
		})
	}
}

func TestDiskSweepDefersEvictionDuringRead(t *testing.T) {
	s := newTestThumbnailService(t, "")
	defer s.Shutdown()
	s.diskCacheCapBytes = 32
	source := writeTestJPEG(t, t.TempDir(), "source.jpg")
	path := s.GetThumbnailPath(source, mustModTime(t, source))
	require.NoError(t, os.WriteFile(path, make([]byte, 64), 0600))
	got, err := s.generateBytesVia(source, func(string) (string, error) {
		s.sweepDiskCache()
		return path, nil
	})
	require.NoError(t, err)
	require.Len(t, got, 64)
	s.workWG.Wait()
	require.NoFileExists(t, path)
}

func TestDiskSweepFileCountAndNamespace(t *testing.T) {
	s := newTestThumbnailService(t, "")
	defer s.Shutdown()
	s.diskCacheCapEntries = 3
	system := filepath.Join(s.cacheDir, "system")
	require.NoError(t, os.Mkdir(system, 0700))
	var cached []string
	for i := range 530 {
		dir := s.cacheDir
		if i%2 == 1 {
			dir = system
		}
		cached = append(cached, seedDiskJPEG(t, dir, i, 1))
	}
	unrelated := []string{
		filepath.Join(s.cacheDir, "photo.jpg"),
		filepath.Join(s.cacheDir, strings.Repeat("a", 63)+".jpg"),
		filepath.Join(s.cacheDir, strings.Repeat("0", 64)+".png"),
		filepath.Join(system, strings.Repeat("F", 64)+".jpg"),
		filepath.Join(system, "thumb-tmp-123.jpg"),
	}
	for _, path := range unrelated {
		require.NoError(t, os.WriteFile(path, []byte("preserve"), 0600))
	}
	s.sweepDiskCache()
	for _, path := range cached[:527] {
		require.NoFileExists(t, path)
	}
	for _, path := range append(unrelated, cached[527:]...) {
		require.FileExists(t, path)
	}
}

func TestDiskSweepDoesNotFollowLinks(t *testing.T) {
	s := newTestThumbnailService(t, "")
	defer s.Shutdown()
	s.diskCacheCapEntries = 0
	outside := t.TempDir()
	target := seedDiskJPEG(t, outside, 1, 1)
	link := filepath.Join(s.cacheDir, filepath.Base(target))
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	require.NoError(t, os.Symlink(outside, filepath.Join(s.cacheDir, "system")))
	owned := seedDiskJPEG(t, s.cacheDir, 2, 1)
	s.sweepDiskCache()
	require.NoFileExists(t, owned)
	require.FileExists(t, link)
	require.FileExists(t, target)
}

func TestDiskSweepKeepsReplacementWithSameTimeAndSize(t *testing.T) {
	s := newTestThumbnailService(t, "")
	defer s.Shutdown()
	name := filepath.Base(seedDiskJPEG(t, s.cacheDir, 1, 128))
	dir, err := os.OpenRoot(s.cacheDir)
	require.NoError(t, err)
	defer dir.Close()
	old, err := dir.Lstat(name)
	require.NoError(t, err)
	require.NoError(t, dir.Rename(name, "retired"))
	replacement := seedDiskJPEG(t, s.cacheDir, 1, 128)
	s.evictJPEG(diskJPEG{dir, old})
	require.FileExists(t, replacement)
}
