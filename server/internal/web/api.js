import { state, setAuthToken } from './state.js';

export { setAuthToken };

// Event dispatched on 401 to trigger the token-input modal in app.js.
export const AUTH_REQUIRED_EVENT = 'lmh:auth-required';

// Upper bound on a single API call. Without it a stalled server (or a dropped
// Wi-Fi link) leaves the UI waiting forever with no way to recover — the fetch
// promise simply never settles.
export const DEFAULT_TIMEOUT_MS = 30000;

// Use the same URL resolution as fetch, images and the media player. String
// prefix checks alone miss scheme-relative URLs and normalize paths too late.
function localAPI(url) {
    if (!url || typeof url !== 'string') return null;
    try {
        const target = new URL(url, document.baseURI);
        if (target.origin === window.location.origin &&
            (target.protocol === 'http:' || target.protocol === 'https:') &&
            !target.username && !target.password && target.pathname.startsWith('/api/v1/')) {
            return target;
        }
    } catch { /* malformed URL */ }
    return null;
}

export async function apiRequest(url, options = {}) {
    if (!localAPI(url)) throw new Error('仅允许请求当前服务的 API');
    const { timeoutMs = DEFAULT_TIMEOUT_MS, signal: caller, statusOnly = false, playlist = false, ...request } = options;
    const token = state.authToken;
    if (token) request.headers = { ...request.headers, Authorization: `Bearer ${token}` };

    // Forward cancellation without aborting the caller's controller. Keep the
    // timer alive until JSON parsing settles, including on error responses.
    const controller = new AbortController();
    const signal = controller.signal;
    const cancel = () => controller.abort(caller.reason);
    if (caller?.aborted) cancel();
    else caller?.addEventListener('abort', cancel, { once: true });
    let timedOut = false;
    const timer = timeoutMs > 0 ? setTimeout(() => {
        if (signal.aborted) return;
        timedOut = true;
        controller.abort();
    }, timeoutMs) : null;

    try {
        if (signal.aborted) throw signal.reason;
        const res = await fetch(url, { ...request, mode: 'same-origin', signal });
        if (signal.aborted) throw signal.reason;
        // The HLS playlist endpoint sends headers only once the first segment
        // is ready. Do not buffer or parse its body just to check readiness.
        if (statusOnly || (playlist && !res.ok) || res.status === 401) res.body?.cancel().catch(() => {});
        if (res.status === 401) {
            // Ignore late failures for an old token after a successful retry.
            if (token === state.authToken) {
                window.dispatchEvent(new window.CustomEvent(AUTH_REQUIRED_EVENT));
            }
            throw Object.assign(new Error('Authentication required'), { status: 401 });
        }

        if (playlist && res.ok) return await readPlaylist(res, signal);
        if (statusOnly || playlist) {
            if (res.ok) return null;
            throw Object.assign(new Error('HTTP ' + res.status), {
                status: res.status, retryAfter: res.headers.get('Retry-After'),
            });
        }
        if (!res.ok) {
            let message = `HTTP Error ${res.status}`;
            try {
                const body = await res.json();
                if (body?.error) message = body.error;
            } catch (err) {
                if (signal.aborted) throw err;
            }
            throw Object.assign(new Error(message), { status: res.status });
        }
        if (res.status === 204 || res.status === 205) return null;
        return await res.json();
    } catch (err) {
        if (timedOut) throw new Error(`请求超时（${timeoutMs / 1000}s）`);
        throw err;
    } finally {
        if (timer !== null) clearTimeout(timer);
        caller?.removeEventListener('abort', cancel);
    }
}

// Only hand a bounded, complete response to hls.js. Very large playlists
// still work via its normal loader. The caller owns the one-shot result.
async function readPlaylist(response, signal) {
    const limit = 4 * 1024 * 1024;
    if (!response.body) return null;
    const reader = response.body.getReader();
    const decoder = new TextDecoder();
    let text = '';
    let bytes = 0;
    try {
        for (;;) {
            const { value, done } = await reader.read();
            if (signal.aborted) throw signal.reason;
            if (done) break;
            bytes += value.byteLength;
            if (bytes > limit) {
                reader.cancel().catch(() => {});
                return null;
            }
            text += decoder.decode(value, { stream: true });
        }
        text += decoder.decode();
        return text.startsWith('#EXTM3U') ? { text, bytes } : null;
    } finally {
        reader.releaseLock();
    }
}

// Book / text-reader helpers (Task 15): thin wrappers over the books API so
// textReader.js does not hard-code URLs. They use the shared apiRequest helper
// which injects the Authorization header and surfaces 401 via AUTH_REQUIRED.
export async function getBookInfo(path, signal) {
    return apiRequest(`/api/v1/books/info?path=${encodeURIComponent(path)}`, { signal, cache: 'no-cache' });
}

const CHAPTER_CACHE_MAX = 100;
const CHAPTER_CACHE_BYTES = 8 * 1024 * 1024;
const CHAPTER_TTL = 5 * 60 * 1000;
const chapterCache = new Map();
const pendingChapters = new Map();
let chapterBytes = 0;
let authRevision = state.authRevision;

export function clearChapterCache() {
    chapterCache.clear();
    pendingChapters.clear();
    chapterBytes = 0;
    authRevision = state.authRevision;
}

function evictChapter(key) {
    chapterBytes -= chapterCache.get(key).bytes;
    chapterCache.delete(key);
}

// Estimate UTF-16 payload and block overhead without making a second full
// serialized copy. A very large chapter can still be read without retaining it.
function cacheChapter(key, data) {
    let bytes = 2 * (key.length + (data.title?.length || 0) + (data.content?.length || 0));
    for (const block of data.blocks || []) {
        bytes += 96 + 2 * ((block?.value?.length || 0) + (block?.src?.length || 0));
    }
    if (bytes > CHAPTER_CACHE_BYTES) return;
    while (chapterCache.size >= CHAPTER_CACHE_MAX || chapterBytes + bytes > CHAPTER_CACHE_BYTES) {
        evictChapter(chapterCache.keys().next().value);
    }
    chapterCache.set(key, { data, bytes, expires: Date.now() + CHAPTER_TTL });
    chapterBytes += bytes;
}

export async function getBookChapter(path, index, revision = '', signal) {
    if (signal?.aborted) throw signal.reason;
    if (state.authRevision !== authRevision) clearChapterCache();
    const key = JSON.stringify([path, revision, index]);
    const cached = chapterCache.get(key);
    if (cached && cached.expires > Date.now()) {
        chapterCache.delete(key);
        chapterCache.set(key, cached);
        return cached.data;
    }
    if (cached) evictChapter(key);

    // Share reads only inside the same reader lifetime. A previous book's
    // canceled or late response cannot populate a new session's cache.
    const active = pendingChapters.get(key);
    if (active && active.signal === signal) return active.promise;
    const url = `/api/v1/books/chapter?path=${encodeURIComponent(path)}&index=${encodeURIComponent(index)}`
        + (revision ? '&v=' + encodeURIComponent(revision) : '');
    const pending = { signal, promise: apiRequest(url, { signal, cache: 'no-cache' }) };
    pendingChapters.set(key, pending);
    try {
        const data = await pending.promise;
        if (pendingChapters.get(key) === pending && authRevision === state.authRevision) cacheChapter(key, data);
        return data;
    } finally {
        if (pendingChapters.get(key) === pending) pendingChapters.delete(key);
    }
}

// hls.js resolves segment URLs independently of the original playlist.
export function getAuthToken(url) {
    return state.authToken && localAPI(url) ? state.authToken : '';
}

export function withMediaAuthToken(url) {
    const token = state.authToken;
    if (!token) return url;
    const target = localAPI(url);
    if (!target || target.searchParams.has('token') || target.searchParams.has('sig')) return url;

    // Preserve already-encoded paths and query values exactly.
    const hash = url.indexOf('#');
    const base = hash === -1 ? url : url.slice(0, hash);
    const fragment = hash === -1 ? '' : url.slice(hash);
    return base + (base.includes('?') ? '&' : '?') + 'token=' + encodeURIComponent(token) + fragment;
}
