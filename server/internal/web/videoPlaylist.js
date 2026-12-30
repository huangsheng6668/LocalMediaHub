import { apiRequest } from './api.js';
import { state } from './state.js';

// Overlap a first playlist with loading the HLS bundle, or keep the old
// video frame while a new anchor is prepared. Never store a token or place
// responses in a global cache. Each attachment consumes at most one copy.
export async function preparePlaylist(url, signal) {
    const revision = state.authRevision;
    const start = performance.now();
    const body = await apiRequest(url, {
        playlist: true, timeoutMs: 35000, signal, cache: 'no-store', redirect: 'error',
    });
    if (signal.aborted || !body || revision !== state.authRevision) return null;
    return { ...body, revision, start, end: performance.now(), url: new URL(url, document.baseURI).href };
}

export function playlistLoader(Base, snapshot) {
    return class extends Base {
        load(context, config, callbacks) {
            const ready = snapshot;
            snapshot = null;
            if (!ready || context.type !== 'manifest' || context.url !== ready.url ||
                ready.revision !== state.authRevision || performance.now() - ready.end > 4000) {
                return super.load(context, config, callbacks);
            }
            this.context = context;
            this.callbacks = callbacks;
            const stats = this.stats;
            stats.loading.start = ready.start;
            stats.loading.first = stats.loading.end = ready.end;
            stats.loaded = stats.total = ready.bytes;
            stats.chunkCount = 1;
            // Match XHR's asynchronous completion so destroy/abort can win.
            queueMicrotask(() => {
                if (this.context !== context || stats.aborted) return;
                if (ready.revision !== state.authRevision) {
                    stats.loading.start = 0;
                    return super.load(context, config, callbacks);
                }
                callbacks.onSuccess({ url: ready.url, data: ready.text, code: 200 }, stats, context, null);
            });
        }
        abort() {
            this.stats.aborted = true;
            super.abort();
        }
    };
}
