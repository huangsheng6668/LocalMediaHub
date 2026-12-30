package service

import (
	"container/heap"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Targets after a successful sweep. A burst can temporarily exceed either
// limit. Also cap file count to bound metadata for directories of tiny JPEGs.
const (
	defaultDiskCacheCapBytes   int64 = 512 << 20
	defaultDiskCacheCapEntries       = 65_536
)

// A write during the cooldown must still cause one trailing sweep, even if
// the user goes idle. Under sustained pressure wake that worker early. A
// zero-byte request is an explicit check and respects the normal cooldown.
func (s *ThumbnailService) scheduleDiskSweep(written int64) bool {
	s.workMu.Lock()
	defer s.workMu.Unlock()
	if s.ctx.Err() != nil {
		return false
	}
	s.unsweptBytes += written
	if s.sweeping {
		if s.unsweptBytes >= s.diskCacheCapBytes/4 {
			select {
			case s.sweepWake <- struct{}{}:
			default:
			}
		}
		return false
	}
	if written == 0 && time.Since(s.lastSweep) < s.sweepInterval {
		return false
	}
	s.sweeping = true
	s.workWG.Go(s.runDiskSweeps)
	return true
}

func (s *ThumbnailService) runDiskSweeps() {
	s.workMu.Lock()
	defer func() { s.sweeping = false; s.workMu.Unlock() }()
	for s.ctx.Err() == nil {
		delay := time.Until(s.lastSweep.Add(s.sweepInterval))
		if delay > 0 && s.unsweptBytes < s.diskCacheCapBytes/4 {
			s.workMu.Unlock()
			select {
			case <-time.After(delay):
			case <-s.ctx.Done():
			case <-s.sweepWake:
			}
			s.workMu.Lock()
			continue
		}
		s.lastSweep = time.Now()
		s.unsweptBytes = 0
		s.workMu.Unlock()
		s.sweepDiskCache()
		s.workMu.Lock()
		if s.unsweptBytes == 0 {
			return
		}
	}
}

func (s *ThumbnailService) pinDiskJPEG(name string) func() {
	s.diskMu.Lock()
	s.diskReaders[name] = false
	s.diskMu.Unlock()
	return func() {
		s.diskMu.Lock()
		retry := s.diskReaders[name]
		delete(s.diskReaders, name)
		s.diskMu.Unlock()
		if retry {
			s.scheduleDiskSweep(1)
		}
	}
}

// Both disk namespaces use exactly a lowercase SHA-256 digest and ".jpg".
// Exclude originals, temporary files, metadata, and unknown legacy layouts.
func isCachedJPEG(name string) bool {
	if len(name) != 68 || !strings.HasSuffix(name, ".jpg") {
		return false
	}
	for _, c := range name[:64] {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

type diskJPEG struct {
	dir  *os.Root
	info os.FileInfo
}

// Hold only the newest files under both budgets, evicting older items as
// they arrive. No all-directory ReadDir or unbounded list of candidates.
type oldestFirst []diskJPEG

func (h oldestFirst) Len() int { return len(h) }
func (h oldestFirst) Less(i, j int) bool {
	a, b := h[i].info, h[j].info
	if a.ModTime().Equal(b.ModTime()) {
		return a.Name() < b.Name()
	}
	return a.ModTime().Before(b.ModTime())
}
func (h oldestFirst) Swap(i, j int) { h[i], h[j] = h[j], h[i] }
func (h *oldestFirst) Push(x any)   { *h = append(*h, x.(diskJPEG)) }
func (h *oldestFirst) Pop() any {
	i := len(*h) - 1
	x := (*h)[i]
	(*h)[i] = diskJPEG{}
	*h = (*h)[:i]
	return x
}

func (s *ThumbnailService) evictJPEG(file diskJPEG) {
	name := file.info.Name()
	s.diskMu.Lock()
	defer s.diskMu.Unlock()
	if _, reading := s.diskReaders[name]; reading {
		s.diskReaders[name] = true
		return
	}
	// A concurrent generator or an external replacement can change the
	// file between enumeration and eviction. Never remove its successor.
	fi, err := file.dir.Lstat(name)
	if err == nil && fi.Mode().IsRegular() && os.SameFile(file.info, fi) &&
		fi.ModTime().Equal(file.info.ModTime()) && fi.Size() == file.info.Size() {
		_ = file.dir.Remove(name)
	}
}

func (s *ThumbnailService) sweepDiskCache() {
	// Pin each allowed directory to its original handle. A renamed or
	// substituted system/ directory must not redirect deletions elsewhere.
	path := filepath.Clean(s.cacheDir)
	info, err := os.Lstat(path)
	if err != nil || !info.IsDir() || IsLinkEntry(info.Mode()) {
		return
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		return
	}
	defer root.Close()
	if actual, err := root.Stat("."); err != nil || !os.SameFile(info, actual) {
		return
	}
	var files oldestFirst
	var total int64
	visit := func(dir *os.Root) {
		d, err := dir.Open(".")
		if err != nil {
			return
		}
		defer d.Close()
		for {
			batch, readErr := d.ReadDir(256)
			for _, entry := range batch {
				if s.ctx.Err() != nil {
					return
				}
				if !entry.Type().IsRegular() || !isCachedJPEG(entry.Name()) {
					continue
				}
				fi, err := dir.Lstat(entry.Name())
				if err != nil || !fi.Mode().IsRegular() {
					continue
				}
				total += fi.Size()
				heap.Push(&files, diskJPEG{dir, fi})
				for total > s.diskCacheCapBytes || len(files) > s.diskCacheCapEntries {
					if s.ctx.Err() != nil {
						return
					}
					file := heap.Pop(&files).(diskJPEG)
					total -= file.info.Size()
					s.evictJPEG(file)
				}
			}
			if readErr != nil {
				return
			}
		}
	}
	visit(root)
	info, err = root.Lstat("system")
	if err != nil || !info.IsDir() || IsLinkEntry(info.Mode()) || s.ctx.Err() != nil {
		return
	}
	system, err := root.OpenRoot("system")
	if err != nil {
		return
	}
	defer system.Close()
	if actual, err := system.Stat("."); err == nil && os.SameFile(info, actual) {
		visit(system)
	}
}
