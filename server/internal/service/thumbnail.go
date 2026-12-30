package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"image"
	"image/jpeg"
	_ "image/png"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/disintegration/imaging"
	"github.com/hashicorp/golang-lru/v2"
	"github.com/hashicorp/golang-lru/v2/simplelru"
	"github.com/localmediahub/server/internal/models"
	"golang.org/x/sync/singleflight"
)

// thumbBufPool 复用 jpeg.Encode 的输出 buffer，减少 GC 压力。
// 预分配 64KB（300×300 Q85 JPEG 典型输出 ~30KB，留余量）。
// 注：jpeg.Encode 内部分配无法通过 pool 控制，pool 只覆盖输出 buffer。
// 实测 B/op 下降 ~0%（jpeg.Encode 内部分配占主导，pool 收益不可见）。
var thumbBufPool = sync.Pool{
	New: func() interface{} {
		b := make([]byte, 0, 64*1024)
		return &b
	},
}

// Phase 9 (M-3): 磁盘缓存总量上限。默认 512MB，LRU(mtime) 淘汰，清扫节流 30s。
// 常量而非 config 字段（YAGNI）：攻击者枚举文件名循环请求缩略图时，每次 miss
// 都会 fork ffmpeg/ffprobe + 落盘一个 .jpg，无上限时既打满 CPU 也撑爆磁盘；
// 限速（server.go 路由层）挡请求频率，本上限兜底磁盘总量。
const defaultDiskCacheCapBytes int64 = 512 << 20

const (
	maxMemoryThumbnails = 200
	maxMemoryJPEGBytes  = 20 << 20
)

type ThumbnailService struct {
	cacheDir   string
	maxSize    int
	format     string
	sem        chan struct{}
	ffmpegPath string
	// memCache stores JPEG bytes keyed by sha256(sourcePath + "|" + modTime).
	// Both GenerateThumbnailBytes and GenerateSystemThumbnailBytes share this
	// cache. The shared key is safe because the underlying
	// generateThumbnailFromFile pipeline uses the same maxSize/format/quality
	// for both call paths — the only difference is which disk subdirectory
	// (cacheDir/ vs cacheDir/system/) the bytes are persisted to. So a cache
	// hit from either path returns byte-identical output for the same source
	// file. If the two pipelines ever diverge (different maxSize per path),
	// the key MUST be namespaced (e.g. "regular:" / "system:" prefix).
	memCache           *lru.Cache[string, []byte]
	memWriteMu         sync.Mutex
	memLimit, memBytes int

	// sf 防止多客户端同时请求同一未缓存视频时重复 fork ffmpeg/ffprobe。
	// Do 的 key 用 thumbnailCacheKey(sourcePath, modTime)，含 modTime 所以
	// 文件被替换后会自然产生新 key，不会把新旧版本串到一起。
	sf singleflight.Group

	// hotTracker 跟踪最近 200 个被请求的 path（LRU）。
	// PreGenerateThumbnails 用它作为热点优先级来源。
	// 放在 generateBytesVia（仅交互请求路径）而非 GenerateThumbnail 中是有意设计：
	// PreGenerateThumbnails 调 GenerateThumbnail 不经过 generateBytesVia，
	// 因此 hotTracker 只追踪真实用户交互请求。
	//
	// 注意：hotTracker 与下面的 hotDirs 是两个不同维度的追踪器，不要合并：
	//   - hotTracker：per-file path LRU（200 entries），仅用于排序，已被
	//     Round 32 Task 6 的 hotDirs 取代为 PreGen 的主要优先级来源。
	//   - hotDirs：per-directory access-count 聚合（256 entries），持久化到
	//     hot_directories.json，驱动分层预热（Tier 1）。
	hotTracker *lru.Cache[string, struct{}]

	// hotDirs 跟踪 per-directory 访问计数（带 LRU 上限），用于冷启动分层
	// 预热：Tier 1（hotDirs 中的目录）优先排产，Tier 2（scanRoots 根目录下
	// 直接文件）次之，Tier 3（其他）跳过预热改为懒生成。5min + Shutdown
	// 同步落盘到 hot_directories.json。
	hotDirs *hotDirTracker

	// durations.json 持久化缓存：避免视频缩略图 miss 时每次都 fork ffprobe。
	// 也通过 VideoDuration 导出方法共享给 /api/v1/media/duration handler。
	durMu           sync.RWMutex
	durPersistMu    sync.Mutex
	durCache        *simplelru.LRU[string, durationEntry]
	durVersions     map[string]string // source path -> only resident version, protected by durMu
	durRetry        *simplelru.LRU[string, time.Time]
	durDirty        bool
	durTimerPending bool
	probeDuration   func(context.Context, string) (float64, error)

	ctx        context.Context
	cancel     context.CancelFunc
	workMu     sync.Mutex
	workWG     sync.WaitGroup
	videoSlots chan struct{}

	// Phase 9 (M-3): 磁盘缓存总量上限。scheduleDiskSweep 在每次成功落盘后
	// 异步触发（30s 节流），超限时按 mtime 升序删除最旧的 .jpg 直到总量 ≤ cap。
	// 只清理 cacheDir 与 cacheDir/system 下的 .jpg —— durations.json /
	// hot_directories.json 等非缩略图文件不在清扫范围。
	diskCacheCapBytes int64
	lastSweep         time.Time // protected by workMu
	sweeping          bool
	sweepInterval     time.Duration
}

func NewThumbnailService(cacheDir string, maxSize int, format string, ffmpegPath string) (*ThumbnailService, error) {
	// 自定义 ffmpeg 目录前插 PATH：exec 调用点统一使用字面量二进制名
	activateToolDir(ffmpegPath)
	if err := os.MkdirAll(cacheDir, 0755); err != nil {
		return nil, err
	}
	memCache, _ := lru.New[string, []byte](maxMemoryThumbnails)
	// hotTracker 容量与 memCache 对齐：200 个最近交互请求的 path。
	// golang-lru/v2 在 size>0 时不返回 error，显式丢弃是文档化的。
	hotTracker, _ := lru.New[string, struct{}](200)

	versions := make(map[string]string)
	durCache, _ := simplelru.NewLRU[string, durationEntry](maxDurationEntries, func(key string, _ durationEntry) {
		delete(versions, durationSource(key))
	})
	durRetry, _ := simplelru.NewLRU[string, time.Time](maxDurationRetries, nil)
	ctx, cancel := context.WithCancel(context.Background())
	s := &ThumbnailService{
		cacheDir:   cacheDir,
		maxSize:    maxSize,
		format:     format,
		sem:        make(chan struct{}, runtime.NumCPU()),
		ffmpegPath: ffmpegPath,
		memCache:   memCache,
		memLimit:   maxMemoryJPEGBytes,
		hotTracker: hotTracker,
		// hotDirs 在 NewThumbnailService 中先于 loadDurationCache 初始化：
		// 它会种子自 hot_directories.json，并启动 flushLoop。两者的 cacheDir
		// 相同但写入不同文件，互不干扰。
		hotDirs:       newHotDirTracker(cacheDir, 256),
		durCache:      durCache,
		durVersions:   versions,
		durRetry:      durRetry,
		probeDuration: probeVideoDuration,
		videoSlots:    make(chan struct{}, maxVideoJobs),
		ctx:           ctx,
		cancel:        cancel,
		// Phase 9 (M-3): 磁盘缓存总量上限 + 清扫节流。
		diskCacheCapBytes: defaultDiskCacheCapBytes,
		sweepInterval:     30 * time.Second,
	}
	s.loadDurationCache()
	return s, nil
}

func (s *ThumbnailService) getFFmpegCmd() string {
	return ffmpegBin
}

func (s *ThumbnailService) HasFFmpeg() bool {
	cmdName := s.getFFmpegCmd()
	_, err := exec.LookPath(cmdName)
	return err == nil
}

// extractVideoFrameToImage 调用 ffmpeg 从 sourcePath 的 seek 秒位置抽取一帧，
// 通过 stdout pipe 直接返回 image.Image，避免临时文件 IO。
// 失败时返回 error，由 caller 决定 fallback 策略。
func (s *ThumbnailService) extractVideoFrameToImage(sourcePath, seek string) (image.Image, error) {
	// 进入子进程 argv 前净化路径与 seek 参数（CWE-78 边界）
	sourcePath, err := sanitizeMediaArg(sourcePath)
	if err != nil {
		return nil, err
	}
	seek, err = sanitizeSeekArg(seek)
	if err != nil {
		return nil, err
	}
	// 限制 ffmpeg 子进程执行时间，防止损坏视频导致永久挂起
	ctx, release, err := s.startVideoJob(15 * time.Second)
	if err != nil {
		return nil, err
	}
	defer release()

	cmd := exec.CommandContext(ctx, "ffmpeg",
		"-v", "error", "-y", "-ss", seek, "-i", sourcePath,
		"-vframes", "1",
		"-f", "image2pipe",
		"-vcodec", "mjpeg",
		"pipe:1",
	)

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	// 捕获 stderr 用于错误诊断
	var stderr bytes.Buffer
	cmd.Stderr = &stderr

	if err := cmd.Start(); err != nil {
		return nil, err
	}

	// Go 标准库 image.Decode 自动识别 mjpeg → jpeg decoding
	// （thumbnail.go 已 import _ "image/png" + image/jpeg 隐式注册）
	img, _, decodeErr := image.Decode(stdout)

	// 显式关闭 pipe 读端。若 Decode 提前退出/报错，向 ffmpeg 写端发送
	// SIGPIPE/EPIPE，避免 ffmpeg 因 pipe 缓冲区满而阻塞挂起。
	_ = stdout.Close()

	// 等待 ffmpeg 退出以释放子进程资源，避免 zombie 进程
	waitErr := cmd.Wait()

	if decodeErr != nil {
		return nil, fmt.Errorf("failed to decode ffmpeg pipe: %w (wait err: %v, stderr: %s)", decodeErr, waitErr, stderr.String())
	}
	// decodeErr == nil 说明图片已完整解析；Wait 的 EPIPE/exit 1 是 pipe 提前关闭的预期副作用
	return img, nil
}

// encodeThumbnailToCache 把 src 等比缩放到 max×max 框内并写入 cachePath。
// C2 优化：使用 Linear + Fit（300×300 缩略图场景下与 Lanczos 视觉等价，速度快 3-5 倍）。
// 用 os.CreateTemp + os.Rename 原子写入：进程崩溃/并发写不会留下半截损坏 jpg。
//
// B2 改造：用 sync.Pool 复用 jpeg.Encode 输出 buffer。
//
// Tradeoff（实事求是）：原实现直接 jpeg.Encode(tempFile, ...) 流式写磁盘，
// 峰值内存仅 jpeg 内部 buffer。B2 改为先编码到内存 pool buffer 再写磁盘，
// 峰值内存增加约 30-50KB/并发，但减少了 bytes.Buffer 底层 []byte 的重复分配。
// 实测 B/op 下降 ~0%（详见 BenchmarkEncodeThumbnailToCache + commit 8606fe2 message）。
func (s *ThumbnailService) encodeThumbnailToCache(src image.Image, cachePath string) (string, error) {
	thumb := imaging.Fit(src, s.maxSize, s.maxSize, imaging.Linear)

	bufPtr := thumbBufPool.Get().(*[]byte)
	buf := bytes.NewBuffer(*bufPtr)
	buf.Reset()

	if err := jpeg.Encode(buf, thumb, &jpeg.Options{Quality: 85}); err != nil {
		*bufPtr = buf.Bytes()
		thumbBufPool.Put(bufPtr)
		return "", err
	}

	// 原子写入磁盘
	tempFile, err := os.CreateTemp(filepath.Dir(cachePath), "thumb-tmp-*.jpg")
	if err != nil {
		*bufPtr = buf.Bytes()
		thumbBufPool.Put(bufPtr)
		return "", err
	}
	tempPath := tempFile.Name()
	defer os.Remove(tempPath) // 出错提前返回时自动清理

	if _, err := tempFile.Write(buf.Bytes()); err != nil {
		tempFile.Close()
		*bufPtr = buf.Bytes()
		thumbBufPool.Put(bufPtr)
		return "", err
	}
	if err := tempFile.Close(); err != nil {
		*bufPtr = buf.Bytes()
		thumbBufPool.Put(bufPtr)
		return "", err
	}

	*bufPtr = buf.Bytes()
	thumbBufPool.Put(bufPtr)

	if err := os.Rename(tempPath, cachePath); err != nil {
		return "", err
	}
	// Phase 9 (M-3): 落盘成功后异步清扫磁盘缓存总量（30s 节流），
	// 不阻塞缩略图生成路径。超限时按 mtime 淘汰最旧的 .jpg。
	s.scheduleDiskSweep()
	return cachePath, nil
}

// Claim the sweep before starting a goroutine. Concurrent writes should
// never launch overlapping directory walks, even if a sweep runs long.
func (s *ThumbnailService) scheduleDiskSweep() bool {
	s.workMu.Lock()
	defer s.workMu.Unlock()
	if s.sweeping || s.ctx.Err() != nil || time.Since(s.lastSweep) < s.sweepInterval {
		return false
	}
	s.sweeping = true
	s.lastSweep = time.Now()
	s.workWG.Go(func() {
		s.sweepDiskCache()
		s.workMu.Lock()
		s.sweeping = false
		s.workMu.Unlock()
	})
	return true
}

func (s *ThumbnailService) sweepDiskCache() {
	type entry struct {
		path    string
		size    int64
		modTime time.Time
	}
	var total int64
	var entries []entry
	// One walk covers both regular and system thumbnails. Do not count
	// in-progress writes, links, or files in unrelated subdirectories.
	system := filepath.Join(s.cacheDir, "system")
	_ = filepath.WalkDir(s.cacheDir, func(path string, d os.DirEntry, err error) error {
		if s.ctx.Err() != nil {
			return filepath.SkipAll
		}
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if IsLinkEntry(d.Type()) || (path != s.cacheDir && path != system) {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() || filepath.Ext(path) != ".jpg" || strings.HasPrefix(d.Name(), "thumb-tmp-") {
			return nil
		}
		fi, err := d.Info()
		if err == nil {
			entries = append(entries, entry{path, fi.Size(), fi.ModTime()})
			total += fi.Size()
		}
		return nil
	})
	if total <= s.diskCacheCapBytes || s.ctx.Err() != nil {
		return
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].modTime.Before(entries[j].modTime) })
	for _, e := range entries {
		if total <= s.diskCacheCapBytes || s.ctx.Err() != nil {
			break
		}
		if os.Remove(e.path) == nil {
			total -= e.size
		}
	}
}

func isVideoFile(filePath string) bool {
	ext := strings.ToLower(filepath.Ext(filePath))
	switch ext {
	case ".mp4", ".mkv", ".avi", ".mov", ".wmv", ".flv", ".ts", ".webm", ".m4v", ".3gp":
		return true
	}
	return false
}

func (s *ThumbnailService) GetThumbnailPath(sourcePath string, modTime time.Time) string {
	return filepath.Join(s.cacheDir, s.thumbnailCacheKey(sourcePath, modTime)+".jpg")
}

func (s *ThumbnailService) thumbnailCacheKey(sourcePath string, modTime time.Time) string {
	key := sourcePath + "|" + modTime.Format(time.RFC3339Nano)
	return fmt.Sprintf("%x", sha256.Sum256([]byte(key)))
}

func (s *ThumbnailService) generateThumbnailFromFile(sourcePath string, cachePath string) (string, error) {
	if isVideoFile(sourcePath) {
		if !s.HasFFmpeg() {
			return "", fmt.Errorf("ffmpeg not found, cannot generate video thumbnail")
		}

		seek := midpointSeek(s.VideoDuration(sourcePath))

		// 主路径：seek 到 midpoint 抽帧
		src, err := s.extractVideoFrameToImage(sourcePath, seek)
		if err != nil {
			// fallback：seek=0 重试（视频太短或 midpoint 越界）
			src, err = s.extractVideoFrameToImage(sourcePath, "0")
			if err != nil {
				return "", fmt.Errorf("failed to extract video frame: %w", err)
			}
		}

		// C1: 传递未缩放的 src，由 encodeThumbnailToCache 完成缩放和落盘
		return s.encodeThumbnailToCache(src, cachePath)
	}

	// 图片分支（C2 改造：复用 encodeThumbnailToCache，享受 Linear + 原子写入）
	src, err := imaging.Open(sourcePath)
	if err != nil {
		return "", err
	}
	return s.encodeThumbnailToCache(src, cachePath)
}

func (s *ThumbnailService) GenerateThumbnail(sourcePath string) (string, error) {
	return s.generateThumbnail(s.ctx, sourcePath, s.cacheDir)
}

func (s *ThumbnailService) GenerateSystemThumbnail(sourcePath string) (string, error) {
	dir := filepath.Join(s.cacheDir, "system")
	if err := os.MkdirAll(dir, 0755); err != nil {
		return "", err
	}
	return s.generateThumbnail(s.ctx, sourcePath, dir)
}

func (s *ThumbnailService) generateThumbnail(ctx context.Context, sourcePath, dir string) (string, error) {
	fi, err := os.Stat(sourcePath)
	if err != nil {
		return "", err
	}
	cachePath := filepath.Join(dir, s.thumbnailCacheKey(sourcePath, fi.ModTime())+".jpg")
	if _, err := os.Stat(cachePath); err == nil {
		return cachePath, nil
	}

	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case <-s.ctx.Done():
		return "", s.ctx.Err()
	case s.sem <- struct{}{}:
	}
	defer func() { <-s.sem }()
	if ctx.Err() != nil || s.ctx.Err() != nil {
		return "", context.Canceled
	}
	// Warmup and a simultaneous interactive request can share a render.
	// Do not attach the shared render to the warmup's cancellation scope.
	_, err, _ = s.sf.Do("disk:"+cachePath, func() (any, error) {
		if _, err := os.Stat(cachePath); err == nil {
			return cachePath, nil
		}
		return s.generateThumbnailFromFile(sourcePath, cachePath)
	})
	if err != nil {
		return "", err
	}
	return cachePath, nil
}

// PreGenerateThumbnails prioritizes hot directories, then direct children
// of scan roots. All other files stay lazy and need no filesystem calls.
func (s *ThumbnailService) PreGenerateThumbnails(
	files []models.MediaFile,
	ctx context.Context,
	hotDirs map[string]struct{},
	scanRoots []string,
) {
	paths := s.warmupPaths(ctx, files, hotDirs, scanRoots)
	workers := min(len(paths), max(1, runtime.NumCPU()/4))
	var next atomic.Uint64
	var wg sync.WaitGroup
	for range workers {
		wg.Go(func() {
			for count := 1; ctx.Err() == nil && s.ctx.Err() == nil; count++ {
				i := next.Add(1) - 1
				if i >= uint64(len(paths)) {
					return
				}
				// Yield to interactive work every five files.
				if count%5 == 0 {
					select {
					case <-ctx.Done():
						return
					case <-s.ctx.Done():
						return
					case <-time.After(100 * time.Millisecond):
					}
				}
				_, _ = s.generateThumbnail(ctx, paths[i], s.cacheDir)
			}
		})
	}
	wg.Wait()
}

func (s *ThumbnailService) warmupPaths(ctx context.Context, files []models.MediaFile, hotDirs map[string]struct{}, scanRoots []string) []string {
	if ctx.Err() != nil || s.ctx.Err() != nil {
		return nil
	}
	hot := make(map[string]struct{}, len(hotDirs))
	for dir := range hotDirs {
		hot[PathKey(dir)] = struct{}{}
	}
	roots := make(map[string]struct{}, len(scanRoots))
	for _, root := range scanRoots {
		if root != "" {
			roots[PathKey(root)] = struct{}{}
		}
	}
	hasFFmpeg := sync.OnceValue(s.HasFFmpeg)
	var priority, regular []string
	// Scans return paths in sorted order. Normalize once per directory
	// run, including case folding on Windows.
	var lastDir string
	var haveDir, isHot, isRoot bool
	for i := range files {
		if ctx.Err() != nil || s.ctx.Err() != nil {
			return nil
		}
		f := &files[i]
		if f.MediaType != "image" && f.MediaType != "video" {
			continue
		}
		dir, _ := filepath.Split(f.Path)
		if !haveDir || dir != lastDir {
			haveDir, lastDir = true, dir
			key := PathKey(dir)
			_, isHot = hot[key]
			_, isRoot = roots[key]
		}
		if !isHot && !isRoot {
			continue
		}
		if f.MediaType == "video" && !hasFFmpeg() {
			continue
		}
		fi, err := os.Stat(f.Path)
		if err != nil {
			continue
		}
		if _, err := os.Stat(s.GetThumbnailPath(f.Path, fi.ModTime())); err == nil {
			continue
		}
		if isHot {
			priority = append(priority, f.Path)
		} else {
			regular = append(regular, f.Path)
		}
	}
	if len(priority) == 0 {
		return regular
	}
	return append(priority, regular...)
}

// generateBytesVia returns the JPEG bytes for [sourcePath], serving from
// memCache on hit. On miss it calls [genFunc] to ensure the disk-cached
// file exists, then reads it into memCache. The genFunc indirection lets
// both GenerateThumbnailBytes and GenerateSystemThumbnailBytes share
// logic — only the disk path differs.
//
// singleflight 包裹 genFunc + ReadFile + memCache.Add：多客户端并发请求同一
// 未缓存视频时只 fork 一次 ffmpeg/ffprobe，follower 等待 leader 写入 memCache
// 后直接拿到字节返回。
func (s *ThumbnailService) generateBytesVia(
	sourcePath string,
	genFunc func(string) (string, error),
) ([]byte, error) {
	// B1.1: 记录交互请求 path 到 hotTracker，供 PreGenerateThumbnails 排序用。
	// 仅 generateBytesVia 调用此处 → PreGen 走 GenerateThumbnail 不经过这里，
	// 因此 pre-generation 不会污染 hot set。
	s.hotTracker.Add(sourcePath, struct{}{})
	// Round 32 Task 6: 同步记录所属目录到 hotDirs，驱动分层预热的 Tier 1。
	// 同样只在交互路径调用，PreGen 自身的 GenerateThumbnail 不经过此处，
	// 避免预生成把所有目录都标为 hot。
	s.hotDirs.Record(filepath.Dir(sourcePath))

	fi, err := os.Stat(sourcePath)
	if err != nil {
		return nil, err
	}
	cacheKey := s.thumbnailCacheKey(sourcePath, fi.ModTime())

	// 快速路径：memCache 命中直接返回，不进入 singleflight。
	if cached, ok := s.memCache.Get(cacheKey); ok {
		return cached, nil
	}

	// 慢路径：用 cacheKey（含 modTime）作为 singleflight key。文件被替换后
	// modTime 变化 → key 变化 → 新 leader 重新生成，不会串版本。
	val, err, _ := s.sf.Do(cacheKey, func() (interface{}, error) {
		if cached, ok := s.memCache.Get(cacheKey); ok {
			return cached, nil
		}
		cachePath, err := genFunc(sourcePath)
		if err != nil {
			return nil, err
		}
		bytes, err := os.ReadFile(cachePath)
		if err != nil {
			return nil, err
		}
		s.cacheJPEG(cacheKey, bytes)
		return bytes, nil
	})
	if err != nil {
		return nil, err
	}
	return val.([]byte), nil
}

// Charge the retained backing array, not just the visible JPEG bytes.
// Serialize writers only. LRU hits still take just the cache's own lock.
func (s *ThumbnailService) cacheJPEG(key string, data []byte) {
	if cap(data) > s.memLimit {
		return
	}
	s.memWriteMu.Lock()
	defer s.memWriteMu.Unlock()
	if old, ok := s.memCache.Peek(key); ok {
		s.memCache.Remove(key)
		s.memBytes -= cap(old)
	}
	for s.memCache.Len() >= maxMemoryThumbnails || s.memBytes+cap(data) > s.memLimit {
		_, oldest, _ := s.memCache.RemoveOldest()
		s.memBytes -= cap(oldest)
	}
	s.memBytes += cap(data)
	s.memCache.Add(key, data)
}

// GenerateThumbnailBytes is the bytes-equivalent of GenerateThumbnail.
// On memory-cache hit returns JPEG bytes without touching disk.
func (s *ThumbnailService) GenerateThumbnailBytes(sourcePath string) ([]byte, error) {
	return s.generateBytesVia(sourcePath, s.GenerateThumbnail)
}

// GenerateSystemThumbnailBytes is the bytes-equivalent of GenerateSystemThumbnail.
// System thumbnails live under cacheDir/system/ but share the same memory
// cache (keyed by sha256(path + modtime) which is unique per source file).
func (s *ThumbnailService) GenerateSystemThumbnailBytes(sourcePath string) ([]byte, error) {
	return s.generateBytesVia(sourcePath, s.GenerateSystemThumbnail)
}

// midpointSeek returns the seek offset (seconds, 2 decimals) at half the video
// duration for a representative frame; falls back to "5" when the duration is
// unknown (preserving the prior hardcoded -ss 5 behavior).
func midpointSeek(duration float64, ok bool) string {
	if !ok || duration <= 0 {
		return "5"
	}
	return strconv.FormatFloat(duration/2, 'f', 2, 64)
}

// Shutdown stops queued and active external tools, waits for them to exit,
// and persists the final cache contents after pending writes have drained.
func (s *ThumbnailService) Shutdown() {
	s.workMu.Lock()
	s.cancel()
	s.workMu.Unlock()
	s.workWG.Wait()
	s.hotDirs.Shutdown()
	s.persistDurationCache()
}

// HotTracker 导出 hotTracker 给 server.go::OnScanComplete 读取热点 key 列表，
// 供 PreGenerateThumbnails（B1.2）按热度排序后台预生成任务。
// 只读访问（Keys/Len/Contains）；不导出字段本身，避免外部包误操作 LRU 内部状态。
//
// 注：Round 32 Task 6 起，PreGen 的主要优先级来源已切换到 HotDirs()（per-directory
// 聚合）。HotTracker() 保留作为 per-file 维度的辅助查询，未被删除。
func (s *ThumbnailService) HotTracker() *lru.Cache[string, struct{}] {
	return s.hotTracker
}

// HotDirs 导出 hotDirs 的 Top-N 目录集合，供 server.go::OnScanComplete 作为
// PreGenerateThumbnails 的 Tier 1 优先级来源。返回的 map 是 Top(N) 的快照副本，
// caller 可安全持有或修改。
func (s *ThumbnailService) HotDirs(n int) map[string]struct{} {
	return s.hotDirs.Top(n)
}

// RecordHotAccess 是 hotDirs.Record 的导出包装，主要供测试在不依赖
// generateBytesVia 的情况下直接注入访问记录。生产路径通过
// GenerateThumbnailBytes / GenerateSystemThumbnailBytes 自动记录。
func (s *ThumbnailService) RecordHotAccess(dirPath string) {
	s.hotDirs.Record(dirPath)
}
