import { state } from './state.js';
import { showToast } from './toast.js';
import { elements } from './dom.js';
import { formatTime } from './utils.js';
import { deleteMediaFile } from './delete.js';
import { wheelToVolume } from './videoHelpers.js';
import { saveProgress, loadProgress, clearProgress, isCompleted } from './videoProgress.js';
import { openModalFocus, closeModalFocus } from './modalFocus.js';
import { createVideoSession } from './videoSession.js';

let session = null;
let videoDuration = 0;
let isDraggingProgress = false;
let controlsTimeout;
let lastProgressSaveMs = 0;
let keyboardSeekTimer = null;
let keyboardSeekTarget = null;

function showVideoStatus(text, manual = false) {
    if (!elements.videoStatusOverlay) return;
    elements.btnVideoRetry.hidden = !manual;
    elements.videoStatusOverlay.classList.toggle('needs-action', manual);
    elements.videoStatusLabel.textContent = text;
    elements.videoStatusOverlay.hidden = false;
}

function hideVideoStatus() {
    if (!elements.videoStatusOverlay) return;
    elements.videoStatusOverlay.hidden = true;
}

function updateSourceButtonState(useTranscode) {
    if (!elements.btnVideoSource) return;
    elements.btnVideoSource.textContent = useTranscode ? '转码' : '原画';
    elements.btnVideoSource.title = useTranscode
        ? '当前：服务端转码（兼容所有格式），点击切回原画直连'
        : '当前：原画直连（无转码），点击切换服务端转码';
}

function setSpeedMenu(open) {
    elements.videoSpeedMenu.hidden = !open;
    elements.btnVideoSpeed.setAttribute('aria-expanded', String(open));
    resetControlsTimer();
}

function updateSpeedMenuActive(rate) {
    elements.videoSpeedMenu.querySelectorAll('.video-speed-item').forEach(item => {
        item.classList.toggle('video-speed-item--active', parseFloat(item.dataset.speed) === rate);
    });
}

// Dual-span icon state toggle (mirrors updateThemeToggleIcon in app.js):
// control buttons carry two <span data-icon="..."> wrappers (one hidden),
// e.g. play/pause and volume-on/volume-off; show exactly one by name.
function setControlIcon(button, name) {
    button.querySelectorAll('[data-icon]').forEach(el => {
        el.hidden = el.dataset.icon !== name;
    });
}

// Custom controls: Play / Pause toggle
function togglePlayPause() {
    if (!session) return;
    setControlIcon(elements.btnVideoPlayPause, session.toggle() ? 'pause' : 'play');
}

function updateTime(position) {
    const label = formatTime(position);
    const duration = videoDuration;
    const progress = elements.videoProgress;
    progress.value = position;
    progress.setAttribute('aria-valuetext', label);
    progress.style.setProperty('--played', (duration > 0 ? Math.min(100, position * 100 / duration) : 0) + '%');
    elements.videoTimeDisplay.textContent = label + ' / ' + (duration > 0 ? formatTime(duration) : '加载中…');
}

function stepBy(delta) {
    if (!state.playingFile || videoDuration <= 0) return;
    const base = keyboardSeekTarget ?? session.position();
    seekTo(Math.max(0, Math.min(videoDuration, base + delta)));
}

function seekTo(targetTime) {
    keyboardSeekTarget = targetTime;
    elements.videoProgress.value = targetTime;
    elements.videoProgress.dispatchEvent(new window.Event('input'));
    clearTimeout(keyboardSeekTimer);
    keyboardSeekTimer = setTimeout(() => {
        keyboardSeekTimer = null;
        elements.videoProgress.dispatchEvent(new window.Event('change'));
        keyboardSeekTarget = null;
    }, 250);
}

// Auto-hide controls overlay on mouse inactivity
function resetControlsTimer() {
    elements.videoControlsOverlay.classList.add('active');
    clearTimeout(controlsTimeout);
    controlsTimeout = setTimeout(() => {
        if (!elements.videoPlayer.paused && elements.videoSpeedMenu.hidden && !isDraggingProgress) {
            elements.videoControlsOverlay.classList.remove('active');
        }
    }, 2000);
}

function savePosition() {
    const file = state.playingFile;
    if (!file || !session || videoDuration <= 0 || elements.videoPlayer.ended) return;
    saveProgress(file.relative_path || file.path, {
        positionMs: session.position() * 1000,
        durationMs: videoDuration * 1000,
    });
    lastProgressSaveMs = Date.now();
}

function closeVideo() {
    if (!session) return;
    savePosition();
    clearTimeout(keyboardSeekTimer);
    clearTimeout(controlsTimeout);
    keyboardSeekTimer = keyboardSeekTarget = null;
    state.playingFile = null;
    session.dispose();
    session = null;
    closeModalFocus(elements.modalVideoPlayer);
    videoDuration = 0;
    isDraggingProgress = false;
    lastProgressSaveMs = 0;
}

// Video player setup & popup
export async function openVideoPlayer(file) {
    if (!file) return;
    const rawExt = (file.extension || (file.path ? file.path.slice(file.path.lastIndexOf('.')) : '')).toLowerCase();
    const ext = rawExt.startsWith('.') ? rawExt : (rawExt ? '.' + rawExt : '');
    const isText = file.media_type === 'text' || ['.txt', '.epub', '.mobi', '.azw3'].includes(ext);
    if (isText) {
        if (['.txt', '.epub'].includes(ext)) {
            window.location.hash = `#/read?path=${encodeURIComponent(file.path)}`;
        } else {
            showToast('暂不支持该格式（仅支持 .txt / .epub）', 'info');
        }
        return;
    }

    closeVideo();
    state.playingFile = file;
    hideVideoStatus();

    // Initialize custom controls
    elements.videoVolume.value = elements.videoPlayer.volume;
    elements.videoProgress.value = 0;
    elements.videoProgress.max = 100;
    updateTime(0);
    elements.videoSeekPreview.hidden = true;
    resetControlsTimer();

    elements.videoModalTitle.textContent = file.name;
    elements.btnVideoDelete.style.display = state.enableDelete ? 'block' : 'none';

    // 续播：读取上次进度，决定起点（优先使用本地记录中的 duration 快速展示）。
    // 直连与 HLS 共用同一个绝对时间轴；起点如何应用由 startDirectPlayback /
    // startHlsPlayback 分别处理（原生 seek vs 转码锚点）。
    const saved = loadProgress(file.relative_path || file.path);
    let startSec = 0;
    if (saved && !isCompleted(saved.positionMs, saved.durationMs)) {
        startSec = Math.floor(saved.positionMs / 1000);
        if (saved.durationMs > 0) {
            videoDuration = saved.durationMs / 1000;
            elements.videoProgress.max = videoDuration;
            elements.videoTimeDisplay.textContent = `${formatTime(startSec)} / ${formatTime(videoDuration)}`;
        }
        showToast(`已从 ${formatTime(startSec)} 继续`, 'info');
    } else if (saved && isCompleted(saved.positionMs, saved.durationMs)) {
        // 上次看完了：清除记录，这次从头播
        clearProgress(file.relative_path || file.path);
    }

    // 重置倍速到 1x + 关闭菜单 + 高亮 1x（每次打开新视频）
    elements.videoPlayer.playbackRate = 1;
    elements.btnVideoSpeed.textContent = '1x';
    setSpeedMenu(false);
    updateSpeedMenuActive(1);

    // 显示模态框 + 焦点移入 + 冻结背景（详见 modalFocus.js）。初始焦点给
    // 播放/暂停按钮；Space 的默认激活会被下方 document keydown 的
    // preventDefault 拦住，所以不会与全局播放/暂停快捷键重复触发。
    updateTime(startSec);
    openModalFocus(elements.modalVideoPlayer, '#btn-video-play-pause');

    session = createVideoSession(elements.videoPlayer, {
        file,
        apiBase: state.apiBase,
        onSource: updateSourceButtonState,
        onStatus: (text, manual) => text ? showVideoStatus(text, manual) : hideVideoStatus(),
        onNotice: text => showToast(text, 'info'),
        onDuration(seconds) {
            videoDuration = seconds;
            elements.videoProgress.max = seconds;
            if (!isDraggingProgress) updateTime(session.position());
        },
    });
    await session.start(startSec);
}

export function setupVideoPlayerListeners(elements, onDeleted) {
    elements.btnVideoRetry.addEventListener('click', () => session?.retry());
    elements.btnCloseVideoModal.addEventListener('click', closeVideo);

    // Delete Video inside Video Modal
    elements.btnVideoDelete.addEventListener('click', () => {
        if (state.playingFile) {
            deleteMediaFile(state.playingFile, onDeleted);
        }
    });

    // Custom controls: Play / Pause toggle
    elements.btnVideoPlayPause.addEventListener('click', togglePlayPause);
    elements.btnVideoBack.addEventListener('click', () => stepBy(-10));
    elements.btnVideoForward.addEventListener('click', () => stepBy(10));
    elements.videoPlayer.addEventListener('click', () => {
        const hidden = !elements.videoControlsOverlay.classList.contains('active');
        resetControlsTimer();
        if (!hidden || elements.videoPlayer.paused) togglePlayPause();
    });

    // Sync play/pause state to button icon
    elements.videoPlayer.addEventListener('play', () => {
        setControlIcon(elements.btnVideoPlayPause, 'pause');
    });
    elements.videoPlayer.addEventListener('pause', () => {
        setControlIcon(elements.btnVideoPlayPause, 'play');
        savePosition();
    });

    elements.videoPlayer.addEventListener('ended', () => {
        if (state.playingFile) {
            clearProgress(state.playingFile.relative_path || state.playingFile.path);
        }
    });

    // 原画 / 转码切换（spec 2026-10-30）：保持绝对播放位置，源切换后继续播放。
    elements.btnVideoSource.addEventListener('click', () => {
        session?.switchSource().catch(() => showToast('切换播放源失败，请稍后重试', 'error'));
    });

    // Custom controls: Progress Bar Seek (Update timeline text while dragging)
    elements.videoProgress.addEventListener('input', (e) => {
        isDraggingProgress = true;
        resetControlsTimer();
        const targetTime = parseFloat(e.target.value);
        updateTime(targetTime);
        const preview = elements.videoSeekPreview;
        preview.textContent = formatTime(targetTime);
        preview.style.left = 'clamp(48px, ' + (100 * targetTime / e.target.max) + '%, 100% - 48px)';
        preview.hidden = false;
    });

    // Custom controls: Progress Bar Seek Release (Perform seek on release)
    elements.videoProgress.addEventListener('change', (e) => {
        const targetTime = parseFloat(e.target.value);
        isDraggingProgress = false;
        elements.videoSeekPreview.hidden = true;
        clearTimeout(keyboardSeekTimer);
        keyboardSeekTarget = null;
        if (!state.playingFile) return;
        resetControlsTimer();
        session?.seek(targetTime);
    });

    elements.videoPlayer.addEventListener('timeupdate', () => {
        if (!session) return;
        if (!isDraggingProgress) updateTime(session.position());
        if (Date.now() - lastProgressSaveMs >= 5000) savePosition();
    });

    // Custom controls: Volume Bar
    elements.videoVolume.addEventListener('input', (e) => {
        const vol = parseFloat(e.target.value);
        elements.videoPlayer.volume = vol;
        elements.videoPlayer.muted = (vol === 0);
        setControlIcon(elements.btnVideoMute, vol === 0 ? 'volume-off' : 'volume-on');
    });

    // Custom controls: Mute Button
    elements.btnVideoMute.addEventListener('click', () => {
        elements.videoPlayer.muted = !elements.videoPlayer.muted;
        if (elements.videoPlayer.muted) {
            setControlIcon(elements.btnVideoMute, 'volume-off');
            elements.videoVolume.value = 0;
        } else {
            setControlIcon(elements.btnVideoMute, 'volume-on');
            elements.videoVolume.value = elements.videoPlayer.volume;
        }
    });

    // Custom controls: Fullscreen Button
    elements.btnVideoFullscreen.addEventListener('click', () => {
        const container = elements.videoPlayer.parentElement; // .video-player-wrapper
        if (!document.fullscreenElement && !container.requestFullscreen) {
            if (elements.videoPlayer.webkitEnterFullscreen) elements.videoPlayer.webkitEnterFullscreen();
            else showToast('当前浏览器不支持全屏', 'info');
        } else if (!document.fullscreenElement) {
            container.requestFullscreen().catch(err => {
                showToast('无法进入全屏模式', 'error');
            });
        } else {
            document.exitFullscreen();
        }
    });

    // 倍速按钮：toggle 菜单（stopPropagation 防冒泡到 document 立即关闭）
    elements.btnVideoSpeed.addEventListener('click', (e) => {
        e.stopPropagation();
        setSpeedMenu(elements.videoSpeedMenu.hidden);
    });
    // 菜单项 click 委托：设速 + 高亮 + 关闭
    elements.videoSpeedMenu.addEventListener('click', (e) => {
        const item = e.target.closest('.video-speed-item');
        if (!item) return;
        e.stopPropagation();
        const rate = parseFloat(item.dataset.speed);
        elements.videoPlayer.playbackRate = rate;
        elements.btnVideoSpeed.textContent = item.textContent;
        updateSpeedMenuActive(rate);
        setSpeedMenu(false);
        elements.btnVideoSpeed.focus();
    });
    // 点菜单外部关闭
    document.addEventListener('click', (e) => {
        if (!elements.videoSpeedMenu.hidden && !e.target.closest('.video-speed-wrap')) {
            setSpeedMenu(false);
        }
    });

    // Keyboard controls for video playback
    document.addEventListener('keydown', (e) => {
        if (!elements.modalVideoPlayer.classList.contains('active')) return;

        if (e.key === 'Escape') {
            if (!elements.videoSpeedMenu.hidden) {
                setSpeedMenu(false);
                elements.btnVideoSpeed.focus();
            } else if (!document.fullscreenElement) elements.btnCloseVideoModal.click();
            return;
        }
        if (e.altKey || e.ctrlKey || e.metaKey || e.target.matches?.('input, select, textarea')) return;
        // Leave the native spacebar activation of focused buttons intact.
        if (e.key === ' ' && e.target.closest?.('button')) return;
        // Spacebar: Play/Pause
        if (e.key === ' ' || e.code === 'Space') {
            e.preventDefault();
            togglePlayPause();
        }
        // ArrowLeft: Quick seek backward (5 seconds)
        else if (e.key === 'ArrowLeft') {
            e.preventDefault();
            stepBy(-5);
        }
        // ArrowRight: Quick seek forward (5 seconds)
        else if (e.key === 'ArrowRight') {
            e.preventDefault();
            stepBy(5);
        }
        // ArrowUp: Volume up
        else if (e.key === 'ArrowUp') {
            e.preventDefault();
            const vol = Math.min(1, elements.videoPlayer.volume + 0.05);
            elements.videoPlayer.volume = vol;
            elements.videoVolume.value = vol;
            elements.videoPlayer.muted = false;
            setControlIcon(elements.btnVideoMute, 'volume-on');
        }
        // ArrowDown: Volume down
        else if (e.key === 'ArrowDown') {
            e.preventDefault();
            const vol = Math.max(0, elements.videoPlayer.volume - 0.05);
            elements.videoPlayer.volume = vol;
            elements.videoVolume.value = vol;
            if (vol === 0) {
                elements.videoPlayer.muted = true;
                setControlIcon(elements.btnVideoMute, 'volume-off');
            }
        }
    });

    // Auto-hide controls overlay on mouse inactivity
    const wrapper = elements.videoPlayer.parentElement; // .video-player-wrapper
    wrapper.addEventListener('mousemove', resetControlsTimer);
    wrapper.addEventListener('focusin', resetControlsTimer);
    elements.videoPlayer.addEventListener('pause', () => {
        if (state.playingFile) resetControlsTimer();
    });
    elements.videoPlayer.addEventListener('play', resetControlsTimer);

    // 鼠标滚轮调音量（仅在视频区域内；进度条上的滚轮交给浏览器默认）
    wrapper.addEventListener('wheel', (e) => {
        if (e.target.closest('#video-progress')) return;
        e.preventDefault();
        const vol = wheelToVolume(elements.videoPlayer.volume, e.deltaY, 0.05);
        elements.videoPlayer.volume = vol;
        elements.videoPlayer.muted = (vol === 0);
        elements.videoVolume.value = vol;
        setControlIcon(elements.btnVideoMute, vol === 0 ? 'volume-off' : 'volume-on');
    }, { passive: false });
}
