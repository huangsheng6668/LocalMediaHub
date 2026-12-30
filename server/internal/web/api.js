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
    const { timeoutMs = DEFAULT_TIMEOUT_MS, signal: caller, ...request } = options;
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
        if (res.status === 401) {
            // Ignore late failures for an old token after a successful retry.
            if (token === state.authToken) {
                window.dispatchEvent(new window.CustomEvent(AUTH_REQUIRED_EVENT));
            }
            throw Object.assign(new Error('Authentication required'), { status: 401 });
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

// Book / text-reader helpers (Task 15): thin wrappers over the books API so
// textReader.js does not hard-code URLs. They use the shared apiRequest helper
// which injects the Authorization header and surfaces 401 via AUTH_REQUIRED.
export async function getBookInfo(path) {
    return apiRequest(`/api/v1/books/info?path=${encodeURIComponent(path)}`);
}

const CHAPTER_CACHE_MAX = 100;
const chapterCache = new Map();

export function clearChapterCache() {
    chapterCache.clear();
}

export async function getBookChapter(path, index) {
    const key = `${path}::${index}`;
    if (chapterCache.has(key)) {
        return chapterCache.get(key);
    }
    const data = await apiRequest(
        `/api/v1/books/chapter?path=${encodeURIComponent(path)}&index=${encodeURIComponent(index)}`
    );
    if (chapterCache.size >= CHAPTER_CACHE_MAX) {
        const oldestKey = chapterCache.keys().next().value;
        chapterCache.delete(oldestKey);
    }
    chapterCache.set(key, data);
    return data;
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
