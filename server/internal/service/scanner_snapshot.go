package service

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/localmediahub/server/internal/models"
)

// Spec 2026-09-03-scan-snapshot-persistence: scan results are persisted to
// disk after each successful Scan and hydrated back into the in-memory
// cache at startup, so the first browse request after a restart no longer
// blocks on a full filesystem walk. Every failure mode here degrades to
// "snapshot not usable" and the scanner falls back to a normal sync scan.

// scanSnapshotVersion bumps when the on-disk format changes in a way old
// readers cannot honor; loaders reject unknown versions.
const scanSnapshotVersion = 1

// DefaultScanSnapshotPath is where server.New wires the scanner snapshot
// (same .data dir as the tags SQLite DB; relative to the server CWD).
const DefaultScanSnapshotPath = ".data/scan_snapshot.json"

// scanSnapshotFile is the persisted scan result. Files is the "all" cache
// list (already sorted by Path inside Scan); Dirs is cacheDirMap verbatim
// (directory mtimes cannot be derived from Files).
type scanSnapshotFile struct {
	Version   int                  `json:"version"`
	Roots     []string             `json:"roots"`
	VideoExts []string             `json:"video_exts"`
	ImageExts []string             `json:"image_exts"`
	TextExts  []string             `json:"text_exts"`
	SavedAt   time.Time            `json:"saved_at"`
	Files     []models.MediaFile   `json:"files"`
	Dirs      map[string]time.Time `json:"dirs"`
}

// scanIdentity is the set of configuration facts a snapshot must match to
// be usable: the scan roots and all three extension sets. Roots use the
// same platform-specific case rules as the directory index. Extensions
// are case-insensitive on every platform.
type scanIdentity struct {
	roots     []string
	videoExts []string
	imageExts []string
	textExts  []string
}

func buildScanIdentity(roots, videoExts, imageExts, textExts []string) scanIdentity {
	extensionKey := func(ext string) string { return strings.ToLower(filepath.Clean(ext)) }
	return scanIdentity{
		roots:     normalizeIdentityList(roots, PathKey),
		videoExts: normalizeIdentityList(videoExts, extensionKey),
		imageExts: normalizeIdentityList(imageExts, extensionKey),
		textExts:  normalizeIdentityList(textExts, extensionKey),
	}
}

func normalizeIdentityList(in []string, key func(string) string) []string {
	out := make([]string, 0, len(in))
	for _, v := range in {
		out = append(out, key(v))
	}
	sort.Strings(out)
	deduped := make([]string, 0, len(out))
	for i, v := range out {
		if i == 0 || v != out[i-1] {
			deduped = append(deduped, v)
		}
	}
	return deduped
}

func (id scanIdentity) sameAs(other scanIdentity) bool {
	return equalIdentityStrings(id.roots, other.roots) &&
		equalIdentityStrings(id.videoExts, other.videoExts) &&
		equalIdentityStrings(id.imageExts, other.imageExts) &&
		equalIdentityStrings(id.textExts, other.textExts)
}

func equalIdentityStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// identity returns the identity recorded inside a snapshot file.
func (snap *scanSnapshotFile) identity() scanIdentity {
	return buildScanIdentity(snap.Roots, snap.VideoExts, snap.ImageExts, snap.TextExts)
}

// saveScanSnapshot atomically writes the snapshot: marshal, temp file in
// the same dir, fsync, rename over the target. A crash mid-write cannot
// corrupt the previous snapshot (same pattern as config.Save; on Windows
// os.Rename uses MoveFileEx with REPLACE_EXISTING).
func saveScanSnapshot(path string, snap *scanSnapshotFile) error {
	data, err := json.Marshal(snap)
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".scan-snapshot-*.json.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName) // no-op once rename succeeds
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, path)
}

// loadScanSnapshot reads and validates a snapshot against the expected
// identity. Returns (snap, true, nil) when usable. ok=false with nil err
// means a benign skip (first boot: file absent; stale identity: roots or
// extensions changed). ok=false with err means corruption the caller may
// want to log. Callers fall back to a normal scan in every ok=false case.
func loadScanSnapshot(path string, want scanIdentity) (snap *scanSnapshotFile, ok bool, err error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, false, nil
		}
		return nil, false, err
	}
	if err := json.Unmarshal(data, &snap); err != nil {
		return nil, false, err
	}
	if snap.Version != scanSnapshotVersion {
		return nil, false, fmt.Errorf("scan snapshot version %d != supported %d", snap.Version, scanSnapshotVersion)
	}
	if !snap.identity().sameAs(want) {
		return nil, false, nil
	}
	return snap, true, nil
}

// snapshotWriteMinInterval throttles snapshot rewrites. fsnotify debounce can
// trigger rescans every ~2s while media files are being copied; a full
// snapshot rewrite per rescan would translate into continuous multi-MB disk
// writes. Changes within the skipped window are picked up by the next
// unthrottled scan.
const snapshotWriteMinInterval = 30 * time.Second

// maybeWriteSnapshot persists the scan result after a successful Scan.
// Write failures only WARN — persistence must never fail a scan. The
// throttle timestamp is set before the write so a failing write does not
// retry every 2s during copy storms either.
func (s *Scanner) maybeWriteSnapshot(roots []string, allFiles []models.MediaFile, cacheDirMap map[string]time.Time) {
	if s.snapshotPath == "" {
		return
	}
	s.mu.Lock()
	if time.Since(s.lastSnapWrite) < snapshotWriteMinInterval {
		s.mu.Unlock()
		return
	}
	s.lastSnapWrite = time.Now()
	s.mu.Unlock()

	dirs := make(map[string]time.Time, len(cacheDirMap))
	for d, mtime := range cacheDirMap {
		dirs[d] = mtime
	}
	snap := &scanSnapshotFile{
		Version:   scanSnapshotVersion,
		Roots:     roots,
		VideoExts: sortedExts(s.videoExts),
		ImageExts: sortedExts(s.imageExts),
		TextExts:  sortedExts(s.textExts),
		SavedAt:   time.Now(),
		Files:     allFiles,
		Dirs:      dirs,
	}

	// 落盘包含 json.Marshal（大库可达数 MB）+ tmp.Sync()（fsync），是整个 Scan
	// 里最慢的一段。而 Scan 在缓存 miss 时由 GetCached 在**请求线程**同步调用，
	// 所以这里必须异步 —— 否则首个请求要多等一次 fsync。
	//
	// 节流判定已在上面同步完成：放进 goroutine 会让并发调用同时通过检查，
	// 节流彻底失效。
	//
	// 退出时不会丢：Shutdown 通过 snapshotWG 等待在途写入落盘。
	path := s.snapshotPath
	s.snapshotWG.Add(1)
	go func() {
		defer s.snapshotWG.Done()
		if err := saveScanSnapshot(path, snap); err != nil {
			slog.Warn("scan snapshot write failed", "path", path, "error", err)
		} else {
			slog.Info("scan snapshot saved", "path", path, "files", len(snap.Files))
		}
	}()
}

func sortedExts(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for e := range m {
		out = append(out, e)
	}
	sort.Strings(out)
	return out
}

// hydrateFromSnapshotLocked rebuilds every in-memory cache structure from a
// persisted snapshot. Caller must hold s.mu (StartWatching locks via defer).
// cacheTime is set to SavedAt — a fresh snapshot needs no rescan at all, a
// stale one is served immediately and the first request triggers the
// existing stale-while-revalidate background refresh. OnScanComplete is
// intentionally NOT fired: thumbnail disk cache persists across restarts,
// and the stale path fires the callback naturally once a rescan runs.
func (s *Scanner) hydrateFromSnapshotLocked(roots []string) {
	if s.snapshotPath == "" {
		return
	}
	identity := buildScanIdentity(roots, sortedExts(s.videoExts), sortedExts(s.imageExts), sortedExts(s.textExts))
	snap, ok, err := loadScanSnapshot(s.snapshotPath, identity)
	if err != nil {
		slog.Warn("scan snapshot unreadable, falling back to full scan", "path", s.snapshotPath, "error", err)
		return
	}
	if !ok {
		slog.Info("scan snapshot not usable (absent or identity mismatch), starting cold", "path", s.snapshotPath)
		return
	}

	s.scanIndex = buildScanIndex(snap.Files, snap.Dirs)
	s.cacheTime = snap.SavedAt
	slog.Info("scan cache hydrated from snapshot", "files", len(snap.Files), "dirs", len(snap.Dirs), "savedAt", snap.SavedAt.Format(time.RFC3339))
}
