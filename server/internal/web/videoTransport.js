// A transport owns exactly one attachment to the supplied HTMLMediaElement.
// It knows nothing about the modal, file list, seek policy or retry budget.
import { playlistLoader } from './videoPlaylist.js';
import { getAuthToken, withMediaAuthToken } from './api.js';

let loading;

// Delay the vendor bundle until transcoding. A stalled download must also
// release callers to try native HLS or the legacy stream.
export function loadHls() {
    if (window.Hls) return Promise.resolve();
    if (!loading) {
        loading = new Promise(resolve => {
            const script = document.createElement('script');
            const timer = setTimeout(finish, 10000);
            function finish() {
                clearTimeout(timer);
                script.onload = script.onerror = null;
                script.remove();
                resolve();
            }
            script.src = 'vendor/hls.min.js';
            script.onload = script.onerror = finish;
            document.head.appendChild(script);
        }).finally(() => { loading = null; });
    }
    return loading;
}

// Do not let the vendor retry a denied or throttled request ahead of
// the session policy, which understands the server's Retry-After header.
function sessionHandles(status) {
    return [401, 403, 429, 503].includes(status);
}

function loadPolicies(defaults) {
    const policies = {};
    for (const key of ['manifestLoadPolicy', 'playlistLoadPolicy', 'fragLoadPolicy']) {
        const policy = defaults?.[key]?.default;
        if (!policy) continue;
        const copy = { ...policy };
        if (policy.errorRetry) {
            copy.errorRetry = {
                ...policy.errorRetry,
                shouldRetry: (config, count, timeout, response, retry) =>
                    !sessionHandles(response?.code) && retry,
            };
        }
        // Only shorten time to FIRST byte of an advertised local fragment.
        // Keep the original body transfer budget and backoff on slow links.
        if (key === 'fragLoadPolicy') copy.maxTimeToFirstByteMs = Math.min(4000, policy.maxTimeToFirstByteMs);
        policies[key] = { default: copy };
    }
    return policies;
}

export function attachVideo(video, { url, strategy, canHandle, resume, onFailure, playlist }) {
    video.defaultPlaybackRate = video.playbackRate;
    if (strategy !== 'hlsjs') {
        video.src = withMediaAuthToken(url);
        video.load();
        resume();
        return null;
    }

    let active = true;
    let recovered = false;
    const Hls = window.Hls;
    const defaults = Hls.DefaultConfig;
    const hls = new Hls({
        ...(playlist && defaults?.loader ? { pLoader: playlistLoader(defaults.loader, playlist) } : {}),
        ...loadPolicies(defaults),
        startPosition: 0,
        maxBufferLength: 60,
        maxMaxBufferLength: 120,
        backBufferLength: 30,
        maxBufferSize: 96 * 1024 * 1024,
        lowLatencyMode: false,
        // Demux a slow fragment as bytes arrive. hls.js falls back to XHR
        // without streaming Fetch support. Both transports share the auth guard.
        progressive: true,
        fetchSetup(context, init) {
            const headers = new Headers(init.headers);
            const token = active && getAuthToken(context.url);
            if (token) headers.set('Authorization', 'Bearer ' + token);
            return new Request(context.url, { ...init, headers, mode: 'same-origin', redirect: 'error' });
        },
        xhrSetup(xhr, requestUrl) {
            const token = active && getAuthToken(requestUrl);
            if (token) xhr.setRequestHeader('Authorization', 'Bearer ' + token);
        },
    });
    hls.on(Hls.Events.MANIFEST_PARSED, () => {
        if (!active || !canHandle()) return;
        video.currentTime = 0;
        resume();
    });
    hls.on(Hls.Events.ERROR, (_, error) => {
        if (!active || !canHandle() || !error) return;
        const offline = window.navigator?.onLine === false &&
            error.type === Hls.ErrorTypes.NETWORK_ERROR && !error.response?.code;
        const handled = error.type === Hls.ErrorTypes.NETWORK_ERROR && sessionHandles(error.response?.code);
        if (!error.fatal && !offline && !handled) return;
        if (error.type === Hls.ErrorTypes.NETWORK_ERROR) {
            hls.stopLoad();
            onFailure({
                status: error.response?.code ?? 0,
                details: error.details,
                retryAfter: error.networkDetails?.getResponseHeader?.('Retry-After')
                    ?? error.networkDetails?.headers?.get('Retry-After'),
                retry() {
                    if (!active) return;
                    if (error.details?.startsWith('manifest')) hls.loadSource(url);
                    else hls.startLoad(video.currentTime || 0);
                    resume();
                },
            });
        } else if (error.type === Hls.ErrorTypes.MEDIA_ERROR && !recovered) {
            recovered = true;
            hls.recoverMediaError();
        } else {
            onFailure({ status: 422 });
        }
    });
    hls.loadSource(url);
    hls.attachMedia(video);
    const detach = () => {
        active = false;
        hls.destroy();
    };
    detach.stopLoading = () => hls.stopLoad?.();
    return detach;
}
