// A transport owns exactly one attachment to the supplied HTMLMediaElement.
// It knows nothing about the modal, file list, seek policy or retry budget.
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

export function attachVideo(video, { url, strategy, start, resume, onFailure }) {
    video.defaultPlaybackRate = video.playbackRate;
    if (strategy !== 'hlsjs') {
        const seek = () => { video.currentTime = start; };
        if (start > 0) video.addEventListener('loadedmetadata', seek, { once: true });
        video.src = withMediaAuthToken(url);
        video.load();
        resume();
        return () => video.removeEventListener('loadedmetadata', seek);
    }

    let active = true;
    let recovered = false;
    const Hls = window.Hls;
    const hls = new Hls({
        startPosition: start,
        maxBufferLength: 60,
        maxMaxBufferLength: 120,
        backBufferLength: 30,
        maxBufferSize: 96 * 1024 * 1024,
        lowLatencyMode: false,
        xhrSetup(xhr, requestUrl) {
            const token = active && getAuthToken(requestUrl);
            if (token) xhr.setRequestHeader('Authorization', 'Bearer ' + token);
        },
    });
    hls.on(Hls.Events.MANIFEST_PARSED, () => {
        if (!active) return;
        video.currentTime = start;
        resume();
    });
    hls.on(Hls.Events.ERROR, (_, error) => {
        if (!active || !error?.fatal) return;
        if (error.type === Hls.ErrorTypes.NETWORK_ERROR) {
            hls.stopLoad();
            onFailure({
                status: error.response?.code ?? 0,
                details: error.details,
                retryAfter: error.networkDetails?.getResponseHeader?.('Retry-After'),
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
    return () => {
        active = false;
        hls.destroy();
    };
}
