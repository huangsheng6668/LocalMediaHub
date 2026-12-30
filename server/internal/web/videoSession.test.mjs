import { after, test } from 'node:test';
import assert from 'node:assert/strict';
import { setImmediate as flush } from 'node:timers/promises';
import { setupJsdom, teardownJsdom } from './_snapshot-helpers.mjs';
import { createVideoSession } from './videoSession.js';
import { state } from './state.js';

const { window } = setupJsdom();
after(teardownJsdom);

function fixture(t, name = 'movie.mkv') {
    const video = document.createElement('video');
    const instances = [];
    const statuses = [];
    const durations = [];
    const sources = [];
    let plays = 0;
    video.load = video.pause = () => {};
    video.play = async () => { plays++; };
    window.Hls = class {
        static Events = { ERROR: 'error', MANIFEST_PARSED: 'manifest' };
        static ErrorTypes = { NETWORK_ERROR: 'network', MEDIA_ERROR: 'media' };
        static isSupported() { return true; }
        constructor(config) { this.config = config; instances.push(this); }
        on(type, callback) { this[type] = callback; }
        loadSource(url) { this.url = url; }
        attachMedia() {}
        destroy() { this.destroyed = true; }
        stopLoad() {}
    };
    const session = createVideoSession(video, {
        file: { name, path: '/' + name }, apiBase: '',
        onDuration: value => durations.push(value),
        onSource: value => sources.push(value),
        onStatus: (text, manual) => statuses.push({ text, manual }),
        onNotice: () => {},
    });
    t.after(() => {
        session.dispose();
        delete window.Hls;
        state.authToken = '';
    });
    return { session, video, instances, statuses, sources, durations, plays: () => plays };
}

test('only the current HLS attachment may use credentials or resume playback', async t => {
    t.mock.method(global, 'fetch', async () => Response.json({ duration: 90 }));
    const { session, video, instances, plays, sources } = fixture(t);
    state.authToken = 'local-test';
    await session.start(12);
    const first = instances[0];
    const sent = [];
    const xhr = { setRequestHeader: (...args) => sent.push(args) };
    first.config.xhrSetup(xhr, 'https://other.invalid/api/v1/media/hls/segment');
    first.config.xhrSetup(xhr, '/api/v1/media/hls/segment');
    first.manifest();
    video.currentTime = 4;
    await session.switchSource();
    video.dispatchEvent(new window.Event('loadedmetadata'));
    assert.equal(video.currentTime, 16);
    const count = plays();
    first.config.xhrSetup(xhr, '/api/v1/media/hls/segment');
    first.manifest();
    assert.deepEqual(sent, [['Authorization', 'Bearer local-test']]);
    assert.equal(plays(), count);
    assert.equal(video.currentTime, 16);
    assert.deepEqual(sources, [true, false]);
});

test('closing during library loading prevents a late attachment or duration fetch', async t => {
    const fetch = t.mock.method(global, 'fetch', async () => Response.json({ duration: 90 }));
    const { session, instances, sources } = fixture(t);
    const Hls = window.Hls;
    delete window.Hls;
    const opening = session.start(0);
    const script = document.querySelector('script[src="vendor/hls.min.js"]');
    session.dispose();
    window.Hls = Hls;
    script.onload();
    await opening;
    await flush();
    assert.deepEqual(instances, []);
    assert.deepEqual(sources, []);
    assert.equal(fetch.mock.callCount(), 0);
});
