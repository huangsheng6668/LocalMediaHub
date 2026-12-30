import { apiRequest } from './api.js';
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
    let pendingDirectSeek = null;
    let wantPlay = true;
    let detach = null;
    let warmup = null;
    let buffering = null;
    let lastAnchor = 0;
    let selecting = null;
    let durationTimer = null;
    let durationRequest = null;
    let durationKnown = false;

    function cancelDuration() {
        clearTimeout(durationTimer);
        durationRequest?.abort();
        durationRequest = null;
    }

    function acceptDuration(seconds) {
        if (!Number.isFinite(seconds) || seconds <= 0) return;
        durationKnown = true;
        cancelDuration();
        onDuration(seconds);
    }

    async function probeDuration() {
        if (durationKnown || durationRequest || lifetime.signal.aborted) return;
        const controller = new AbortController();
        durationRequest = controller;
        try {
            const result = await apiRequest(apiBase + '/api/v1/media/duration?path=' + encodeURIComponent(file.path),
                { signal: controller.signal });
            if (!controller.signal.aborted) acceptDuration(result.duration);
        } catch {
            // A duration miss must not prevent playback. Native metadata can
            // still arrive later, or the next source change can probe again.
        } finally {
            if (durationRequest === controller) durationRequest = null;
        }
    }

    function listen(type, listener) {
        video.addEventListener(type, listener);
        listeners.push(() => video.removeEventListener(type, listener));
    }

    function canHandle() {
        return !lifetime.signal.aborted && !selecting && !warmup && !recovery.pending;
    }

    function resume() {
        if (wantPlay && canHandle()) video.play().catch(() => {});
    }

    function position() {
        // While loading, the media element may still show the previous clock.
        return selecting?.start ?? warmup?.start ?? pendingDirectSeek ?? (offset + (video.currentTime || 0));
    }

    function clearStatus() {
        clearTimeout(buffering);
        if (!warmup && !recovery.pending) onStatus('');
    }

    function cancelPending() {
        generation++;
        warmup?.controller.abort();
        warmup = null;
        selecting = null;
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
        selecting = null;
        detach?.();
        strategy = kind;
        const direct = kind === 'direct';
        pendingDirectSeek = direct && start > 0 ? start : null;
        offset = direct ? 0 : start;
        onSource(!direct);
        // Range playback normally supplies duration in the first metadata
        // event. Only fall back to a server probe if that event is missing.
        clearTimeout(durationTimer);
        if (!durationKnown) {
            if (direct) durationTimer = setTimeout(probeDuration, 2000);
            else probeDuration();
        }
        const url = direct ? buildDirectStreamUrl(apiBase, file.path)
            : kind === 'none' ? buildTranscodeStreamUrl(apiBase, file.path, start)
                : buildHlsPlaylistUrl(apiBase, file.path, start);
        detach = attachVideo(video, { url, strategy, canHandle, resume, onFailure: failed });
    }

    async function select(transcode, start) {
        const id = ++generation;
        if (!transcode) return attach('direct', start);
        selecting = { start };
        await loadHls();
        if (id !== generation || lifetime.signal.aborted) return;
        attach(resolveHlsStrategy(video), selecting.start);
    }

    async function reanchor(target, coalesce = false) {
        const start = Math.max(0, Math.floor(target));
        const id = ++generation;
        warmup?.controller.abort();
        const controller = new AbortController();
        warmup = { controller, start };
        clearTimeout(buffering);
        video.pause();
        onStatus('定位中…');
        if (strategy === 'hlsjs') {
            // Dispatch a single seek immediately. If the user keeps seeking
            // while FFmpeg is starting, abort the stale fetch now and wait
            // for a quiet period before asking for another session.
            if (coalesce) {
                await new Promise(resolve => {
                    const finish = () => {
                        clearTimeout(timer);
                        controller.signal.removeEventListener('abort', finish);
                        resolve();
                    };
                    const timer = setTimeout(finish, 80);
                    controller.signal.addEventListener('abort', finish, { once: true });
                });
                if (id !== generation || controller.signal.aborted) return;
            }
            const url = buildHlsPlaylistUrl(apiBase, file.path, start);
            try {
                await apiRequest(url, {
                    statusOnly: true, timeoutMs: 35000, signal: controller.signal,
                    cache: 'no-store', redirect: 'error',
                });
            } catch (error) {
                if (id !== generation) return;
                warmup = null;
                // Leave the previous frame on screen. Never attach an already
                // rejected playlist. Only a user action resets the retry budget.
                failed({
                    status: error.status ?? 0, retryAfter: error.retryAfter,
                    retry: () => reanchor(start),
                });
                return;
            }
        }
        if (id !== generation) return;
        warmup = null;
        onStatus('缓冲中…');
        attach(strategy, start);
    }

    function fallback(message) {
        if (strategy !== 'direct' || selecting || !video.currentSrc) return;
        if (incompatible.size >= 128) incompatible.delete(incompatible.values().next().value);
        incompatible.add(file.path);
        onNotice(message);
        strategy = null;
        select(true, Math.floor(position()));
    }

    listen('error', () => {
        if (selecting || !strategy || strategy === 'hlsjs' || warmup || !video.currentSrc || recovery.pending) return;
        const code = video.error?.code;
        if (code === 2) failed({ status: 0 });
        else if (isUnsupportedMediaError(code)) {
            if (strategy === 'direct') fallback('浏览器无法直连该视频，已自动切换转码');
            else failed({ status: 422 });
        }
    });
    listen('loadedmetadata', () => {
        if (strategy !== 'direct' || selecting) return;
        if (!video.videoWidth && video.currentSrc) {
            fallback('浏览器无法解码该视频画面，已自动切换转码');
        } else if (pendingDirectSeek !== null) {
            video.currentTime = pendingDirectSeek;
            pendingDirectSeek = null;
        }
    });
    listen('durationchange', () => {
        if (strategy === 'direct') acceptDuration(video.duration);
    });
    listen('waiting', () => {
        recovery.interrupted();
        clearTimeout(buffering);
        buffering = setTimeout(() => {
            if (!warmup && !recovery.pending && video.readyState < 3) onStatus('缓冲中…');
        }, 300);
    });
    listen('playing', () => {
        // Buffered frames can play after stopLoad. Only a successful retry
        // can restore the loader, so a stray playing event must not cancel it.
        if (!canHandle() || video.paused) return;
        recovery.playing(Date.now());
        clearStatus();
    });
    listen('timeupdate', () => {
        if (canHandle() && !video.paused && video.readyState >= 3) recovery.playing(Date.now());
    });
    listen('canplay', clearStatus);
    listen('seeked', clearStatus);
    listen('pause', () => {
        recovery.interrupted();
        clearStatus();
    });

    return {
        position,
        start(start) {
            return select(!shouldTryDirectPlay(file.name) || incompatible.has(file.path), start);
        },
        toggle() {
            wantPlay = canHandle() ? video.paused : !wantPlay;
            if (wantPlay) resume();
            else video.pause();
            return wantPlay;
        },
        switchSource() {
            const transcode = !selecting && strategy === 'direct';
            const start = Math.floor(position());
            cancelPending();
            return select(transcode, start);
        },
        seek(target) {
            if (selecting) {
                selecting.start = Math.floor(target);
                return;
            }
            const range = video.seekable;
            const end = range.length ? range.end(range.length - 1) : null;
            const replacingWarmup = !!warmup;
            const superseded = replacingWarmup || recovery.pending;
            cancelPending();
            if (strategy === 'direct') {
                if (superseded) return select(false, target);
                pendingDirectSeek = video.readyState ? null : target;
            } else if (superseded || needsHlsRestart(target, offset, end)) {
                return reanchor(target, replacingWarmup);
            }
            video.currentTime = Math.max(0, target - offset);
        },
        retry: recovery.retryNow,
        dispose() {
            if (lifetime.signal.aborted) return;
            lifetime.abort();
            cancelDuration();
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
