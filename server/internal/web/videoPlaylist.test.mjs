import { after, test } from 'node:test';
import assert from 'node:assert/strict';
import { setupJsdom, teardownJsdom } from './_snapshot-helpers.mjs';
import { playlistLoader, preparePlaylist } from './videoPlaylist.js';
import { state } from './state.js';

setupJsdom();
after(teardownJsdom);
const url = new URL('/api/v1/media/hls/playlist?path=film', document.baseURI).href;
const body = '#EXTM3U\n#EXTINF:4,\n分片.ts';
class Base {
    stats = { loading: {} };
    load() { this.network = true; }
    abort() {}
}

test('preparation reads only a bounded complete playlist and cancels failed requests', async t => {
    const replies = [body, 'not a playlist', '#EXTM3U' + 'x'.repeat(4 * 1024 * 1024)];
    t.mock.method(global, 'fetch', async () => new Response(replies.shift()));
    const prepare = () => preparePlaylist(url, new AbortController().signal);
    const snapshot = await prepare();
    assert.equal(snapshot.text, body);
    assert.equal(snapshot.bytes, Buffer.byteLength(body));
    assert.equal(await prepare(), null);
    assert.equal(await prepare(), null);
    await assert.rejects(preparePlaylist(url, AbortSignal.abort()), { name: 'AbortError' });
});

test('prepared manifest is consumed once and cannot cross source changes, cancellation or token revision', async () => {
    const loaded = [];
    const callbacks = { onSuccess: response => loaded.push(response.data) };
    for (const action of ['reuse', 'abort', 'revision', 'wrong', 'stale']) {
        const Loader = playlistLoader(Base, { text: body, url, bytes: 42, revision: state.authRevision,
            start: 0, end: performance.now() - (action === 'stale' ? 5000 : 0) });
        const first = new Loader();
        first.load({ type: 'manifest', url: action === 'wrong' ? url + '2' : url }, {}, callbacks);
        if (action === 'abort') first.abort();
        if (action === 'revision') state.authRevision++;
        await Promise.resolve();
        assert.equal(!!first.network, ['revision', 'wrong', 'stale'].includes(action));
        const next = new Loader();
        next.load({ type: 'manifest', url }, {}, callbacks);
        assert.ok(next.network);
    }
    assert.deepEqual(loaded, [body]);
});
