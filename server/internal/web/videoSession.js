import { apiRequest, getAuthToken } from './api.js';
import { attachVideo, loadHls } from './videoTransport.js';
import { createRecovery } from './playbackRecovery.js';
import {
    buildDirectStreamUrl, buildTranscodeStreamUrl, buildHlsPlaylistUrl,
    shouldTryDirectPlay, isUnsupportedMediaError, resolveHlsStrategy,
    needsHlsRestart, shouldReanchorOnHlsError,
} from './hlsCompat.js';

// Keep a bounded history of files the browser has already failed to decode.
const incompatible = new Set();

// All positions at this boundary are absolute seconds. The video element's
// clock instead starts at zero for each transcoded stream.
export function createVideoSession(video, { file, apiBase, onStatus, onSource, onDuration, onNotice }) {
    const recovery = createRecovery(onStatus);
    const lifetime = new AbortController();
    const listeners = [];
    let generation = 0;
    let strategy = null;
    let offset = 0;
    let directStart = 0;
    let wantPlay = true;
    let detach = null;
    let warmup = null;
    let buffering = null;
    let lastAnchor = 0;

    function listen(type, listener) {
        video.addEventListener(type, listener);
        listeners.push(() => video.removeEventListener(type, listener));
    }

    function resume() {
        if (wantPlay && !lifetime.signal.aborted) video.play().catch(() => {});
    }

    function position() {
        return offset + (video.currentTime || (!video.readyState ? directStart : 0));
    }

    function clearStatus() {
        clearTimeout(buffering);
        if (!warmup && !recovery.pending) onStatus('');
    }

    function cancelPending() {
        generation++;
        warmup?.abort();
        warmup = null;
        recovery.reset();
        clearStatus();
    }

    function failed({ status, details, retryAfter, retry }) {
        if (lifetime.signal.aborted || warmup || recovery.pending) return;
        clearTimeout(buffering);
        if (shouldReanchorOnHlsError(details, status, Date.now(), lastAnchor)) {
            lastAnchor = Date.now();
            reanchor(position());
            return;
        }
        recovery.failed(status, retryAfter, retry ?? (() => select(strategy !== 'direct', position())));
    }

    function attach(kind, start) {
        detach?.();
        strategy = kind;
        const direct = kind === 'direct';
        directStart = direct ? start : 0;
        offset = direct ? 0 : start;
        onSource(!direct);
        const url = direct ? buildDirectStreamUrl(apiBase, file.path)
            : kind === 'none' ? buildTranscodeStreamUrl(apiBase, file.path, start)
                : buildHlsPlaylistUrl(apiBase, file.path, start);
        detach = attachVideo(video, { url, strategy, start: directStart, resume, onFailure: failed });
    }

    async function select(transcode, start) {
        const id = ++generation;
        if (!transcode) return attach('direct', start);
        await loadHls();
        if (id !== generation || lifetime.signal.aborted) return;
        attach(resolveHlsStrategy(video), start);
    }

    async function reanchor(target) {
        const start = Math.max(0, Math.floor(target));
        const id = ++generation;
        warmup?.abort();
        const controller = new AbortController();
        warmup = controller;
        clearTimeout(buffering);
        video.pause();
        onStatus('定位中…');
        if (strategy === 'hlsjs') {
            const url = buildHlsPlaylistUrl(apiBase, file.path, start);
            const token = getAuthToken(url);
            const timer = setTimeout(() => controller.abort(), 10000);
            try {
                const res = await fetch(url, {
                    signal: controller.signal, cache: 'no-store', mode: 'same-origin',
                    headers: token ? { Authorization: 'Bearer ' + token } : {},
                });
                await res.text();
            } catch { /* The transport handles any errors after the swap. */ }
            finally { clearTimeout(timer); }
        }
        if (id !== generation) return;
        warmup = null;
        onStatus('缓冲中…');
        attach(strategy, start);
    }

    function fallback(message) {
        if (strategy !== 'direct' || !video.currentSrc) return;
        if (incompatible.size >= 128) incompatible.delete(incompatible.values().next().value);
        incompatible.add(file.path);
        onNotice(message);
        strategy = null;
        select(true, Math.floor(position()));
    }

    listen('error', () => {
        if (!strategy || strategy === 'hlsjs' || warmup || !video.currentSrc || recovery.pending) return;
        const code = video.error?.code;
        if (code === 2) failed({ status: 0 });
        else if (isUnsupportedMediaError(code)) {
            if (strategy === 'direct') fallback('浏览器无法直连该视频，已自动切换转码');
            else failed({ status: 422 });
        }
    });
    listen('loadedmetadata', () => {
        if (!video.videoWidth) fallback('浏览器无法解码该视频画面，已自动切换转码');
    });
    listen('durationchange', () => {
        if (strategy === 'direct' && Number.isFinite(video.duration) && video.duration > 0) {
            onDuration(video.duration);
        }
    });
    listen('waiting', () => {
        recovery.interrupted();
        clearTimeout(buffering);
        buffering = setTimeout(() => {
            if (!warmup && !recovery.pending && video.readyState < 3) onStatus('缓冲中…');
        }, 300);
    });
    listen('playing', () => {
        if (warmup) return;
        recovery.playing(Date.now());
        clearStatus();
    });
    listen('timeupdate', () => {
        if (!video.paused && video.readyState >= 3 && !recovery.pending) recovery.playing(Date.now());
    });
    listen('canplay', clearStatus);
    listen('seeked', clearStatus);
    listen('pause', () => {
        recovery.interrupted();
        clearStatus();
    });

    return {
        position,
        async start(start) {
            await select(!shouldTryDirectPlay(file.name) || incompatible.has(file.path), start);
            const { signal } = lifetime;
            if (signal.aborted) return;
            apiRequest(apiBase + '/api/v1/media/duration?path=' + encodeURIComponent(file.path), { signal })
                .then(data => { if (!signal.aborted && data.duration > 0) onDuration(data.duration); })
                .catch(() => { if (!signal.aborted) console.warn('无法获取视频时长'); });
        },
        toggle() {
            wantPlay = video.paused;
            if (wantPlay) resume();
            else video.pause();
            return wantPlay;
        },
        switchSource() {
            cancelPending();
            return select(strategy === 'direct', Math.floor(position()));
        },
        seek(target) {
            const range = video.seekable;
            const end = range.length ? range.end(range.length - 1) : null;
            const superseded = !!warmup;
            cancelPending();
            if (strategy !== 'direct' && (superseded || needsHlsRestart(target, offset, end))) {
                return reanchor(target);
            }
            video.currentTime = Math.max(0, target - offset);
        },
        retry: recovery.retryNow,
        dispose() {
            if (lifetime.signal.aborted) return;
            lifetime.abort();
            wantPlay = false;
            cancelPending();
            listeners.forEach(remove => remove());
            detach?.();
            detach = null;
            video.pause();
            video.removeAttribute('src');
            video.load();
        },
    };
}
