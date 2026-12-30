import { preparePlaylist } from './videoPlaylist.js';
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
    let targetAnchor = null;
    let buffering = null;
    let lastAnchor = 0;
    let selecting = null;
    let directSilence = null;
    let silentRetry = false;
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
        return selecting?.start ?? targetAnchor ?? pendingDirectSeek ?? (offset + (video.currentTime || 0));
    }

    function clearStatus() {
        clearTimeout(buffering);
        if (!selecting && !warmup && !recovery.pending) onStatus('');
    }

    // A half-open Range connection can leave Chrome in waiting indefinitely
    // without MEDIA_ERR_NETWORK. Only act if neither bytes nor playback move.
    // Healthy transfers, intentional pauses and background tabs are left alone.
    function cancelSilence() {
        clearTimeout(directSilence);
        directSilence = null;
    }

    function watchDirect() {
        cancelSilence();
        if (strategy !== 'direct' || !wantPlay || !canHandle() || video.readyState >= 3 ||
            video.ended || document.hidden) return;
        const at = position();
        directSilence = setTimeout(() => {
            directSilence = null;
            if (strategy !== 'direct' || !wantPlay || !canHandle() || video.readyState >= 3 ||
                video.ended || document.hidden) return;
            if (position() !== at) return watchDirect();
            silentRetry = true;
            failed({ status: 0, retry: () => {
                silentRetry = false;
                select(false, position());
            } });
        }, 5000);
    }

    // A silent Range request can start delivering again during backoff.
    // A genuine media error or a stopped HLS loader still needs a retry.
    function cancelSilentRetry() {
        if (!silentRetry || video.error) return;
        silentRetry = false;
        recovery.cancelRetry();
        clearStatus();
    }

    function cancelPending() {
        silentRetry = false;
        cancelSilence();
        generation++;
        warmup?.controller.abort();
        warmup = null;
        selecting?.controller.abort();
        selecting = null;
        targetAnchor = null;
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

    function attach(kind, start, playlist) {
        selecting = null;
        targetAnchor = null;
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
        detach = attachVideo(video, { url, strategy, canHandle, resume, onFailure: failed, playlist });
        watchDirect();
    }

    async function select(transcode, start) {
        const id = ++generation;
        if (!transcode) return attach('direct', start);
        const controller = new AbortController();
        selecting = { start, controller };
        video.pause();
        onStatus('正在加载视频…');
        // Cold start only. Native HLS and direct play keep their ordinary URLs.
        const parallel = !window.Hls && (window.MediaSource || window.ManagedMediaSource);
        const request = parallel
            ? preparePlaylist(buildHlsPlaylistUrl(apiBase, file.path, start), controller.signal)
                .then(playlist => ({ playlist }), error => ({ error }))
            : null;
        await loadHls();
        if (id !== generation || lifetime.signal.aborted) return;
        const kind = resolveHlsStrategy(video);
        if (kind !== 'hlsjs' || !request) {
            controller.abort();
            return attach(kind, selecting.start);
        }
        const { playlist, error } = await request;
        if (id !== generation || lifetime.signal.aborted) return;
        if (controller.signal.aborted) return attach(kind, selecting.start);
        if (error) {
            selecting = null;
            strategy = kind;
            targetAnchor = start;
            onSource(true);
            failed({ status: error.status ?? 0, retryAfter: error.retryAfter,
                retry: () => reanchor(start) });
            return;
        }
        attach(kind, start, playlist);
    }

    async function reanchor(target, coalesce = false) {
        const start = Math.max(0, Math.floor(target));
        const id = ++generation;
        warmup?.controller.abort();
        const controller = new AbortController();
        warmup = { controller };
        targetAnchor = start;
        let playlist;
        detach?.stopLoading?.();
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
                playlist = await preparePlaylist(url, controller.signal);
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
        attach(strategy, start, playlist);
    }

    function fallback(message) {
        if (strategy !== 'direct' || selecting || !video.currentSrc) return;
        if (incompatible.size >= 128) incompatible.delete(incompatible.values().next().value);
        incompatible.add(file.path);
        onNotice(message);
        strategy = null;
        select(true, Math.floor(position()));
    }

    const connectivityChanged = () => recovery.setOnline(window.navigator?.onLine !== false);
    connectivityChanged();
    for (const event of ['online', 'offline']) {
        window.addEventListener(event, connectivityChanged);
        listeners.push(() => window.removeEventListener(event, connectivityChanged));
    }

    listen('error', () => {
        if (selecting || !strategy || strategy === 'hlsjs' || warmup || !video.currentSrc || recovery.pending) return;
        const code = video.error?.code;
        if (code === 2 || (code === 4 && window.navigator?.onLine === false)) failed({ status: 0 });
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
    listen('progress', cancelSilentRetry);
    for (const event of ['playing', 'timeupdate', 'canplay']) {
        listen(event, () => { if (video.readyState >= 3) cancelSilentRetry(); });
    }
    for (const event of ['progress', 'seeking', 'play']) listen(event, watchDirect);
    listen('stalled', () => { if (directSilence === null) watchDirect(); });
    document.addEventListener('visibilitychange', watchDirect);
    listeners.push(() => document.removeEventListener('visibilitychange', watchDirect));
    listen('waiting', () => {
        if (directSilence === null) watchDirect();
        recovery.interrupted();
        clearTimeout(buffering);
        buffering = setTimeout(() => {
            if (canHandle() && video.readyState < 3) onStatus('缓冲中…');
        }, 300);
    });
    listen('playing', () => {
        // Buffered frames can play after stopLoad. Only a successful retry
        // can restore the loader, so a stray playing event must not cancel it.
        if (!canHandle() || video.paused) return;
        cancelSilence();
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
            else {
                cancelSilence();
                cancelSilentRetry();
                video.pause();
            }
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
                selecting.controller.abort();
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
            if (strategy === 'direct') watchDirect();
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
