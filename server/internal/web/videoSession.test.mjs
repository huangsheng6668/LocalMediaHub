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

test('direct metadata avoids a duration request even after switching to HLS', async t => {
    const fetch = t.mock.method(global, 'fetch', async () => Response.json({ duration: 90 }));
    const { video, session, durations } = fixture(t, 'direct.mp4');
    await session.start(0);
    Object.defineProperty(video, 'duration', { value: 94 });
    video.dispatchEvent(new window.Event('durationchange'));
    await session.switchSource();
    assert.deepEqual(durations, [94]);
    assert.equal(fetch.mock.callCount(), 0);
});

test('401/403 prewarm does not replace the source or send duplicate playlist requests', async t => {
    const { session, instances, statuses } = fixture(t);
    const requests = [];
    const replies = [403, 401, 200];
    state.authToken = 'session-token';
    t.mock.method(global, 'fetch', async (url, init) => {
        if (url.includes('/duration')) return Response.json({ duration: 90 });
        requests.push({ url, auth: init.headers.Authorization });
        return new Response('#EXTM3U', { status: replies.shift() });
    });
    await session.start(0);
    await session.seek(48);
    assert.equal(requests.length, 1);
    assert.equal(requests[0].auth, 'Bearer session-token');
    assert.ok(!requests[0].url.includes('session-token'));
    assert.equal(instances.length, 1);
    assert.equal(statuses.at(-1).manual, true);
    session.retry();
    await flush();
    assert.equal(requests.length, 2);
    assert.equal(statuses.at(-1).manual, true);
    session.retry();
    await flush();
    assert.equal(instances.length, 2);
    assert.equal(instances[0].destroyed, true);
    assert.match(instances[1].url, /start=48/);
});

test('a later scrub supersedes a pending anchor even when inside the old range', async t => {
    t.mock.timers.enable({ apis: ['setTimeout'] });
    const { session, instances, video } = fixture(t);
    const requests = [];
    Object.defineProperty(video, 'seekable', { value: { length: 1, end: () => 15 } });
    t.mock.method(global, 'fetch', async (url, init) => {
        if (url.includes('/duration')) return Response.json({ duration: 90 });
        return new Promise(resolve => requests.push({ resolve, signal: init.signal }));
    });
    await session.start(0);
    const first = session.seek(75);
    assert.equal(session.position(), 75);
    const skipped = session.seek(session.position() - 5);
    assert.equal(session.position(), 70);
    t.mock.timers.tick(50);
    const second = session.seek(8);
    assert.equal(session.position(), 8);
    await skipped;
    assert.equal(requests[0].signal.aborted, true);
    t.mock.timers.tick(79);
    await flush();
    assert.equal(requests.length, 1);
    t.mock.timers.tick(1);
    await flush();
    requests[1].resolve(new Response('#EXTM3U'));
    await second;
    requests[0].resolve(new Response('#EXTM3U'));
    await first;
    assert.equal(instances.length, 2);
    assert.match(instances[1].url, /start=8$/);
    const last = session.seek(60);
    const queued = session.seek(50);
    session.dispose();
    await queued;
    t.mock.timers.tick(100);
    assert.equal(requests.length, 3);
    assert.equal(requests[2].signal.aborted, true);
    requests[2].resolve(new Response('#EXTM3U'));
    await last;
    assert.equal(instances.length, 2);
});

test('a server busy response keeps its minimum wait and closing cancels the retry', async t => {
    const { session, statuses, instances } = fixture(t);
    let requests = 0;
    t.mock.method(global, 'fetch', async url => {
        if (url.includes('/duration')) return Response.json({ duration: 90 });
        requests++;
        return new Response('', { status: 503, headers: { 'Retry-After': '7' } });
    });
    t.mock.timers.enable({ apis: ['setTimeout'] });
    await session.start(0);
    await session.seek(42);
    assert.match(statuses.at(-1).text, /7 秒/);
    t.mock.timers.tick(6999);
    assert.equal(requests, 1);
    t.mock.timers.tick(1);
    await flush();
    assert.equal(requests, 2);
    assert.match(statuses.at(-1).text, /2\/3/);
    session.dispose();
    t.mock.timers.tick(30000);
    assert.equal(requests, 2);
    assert.equal(instances.length, 1);
});

test('playing buffered frames cannot cancel a fatal loader retry', async t => {
    t.mock.timers.enable({ apis: ['setTimeout'] });
    t.mock.method(global, 'fetch', async () => Response.json({ duration: 90 }));
    const { session, video, instances, statuses } = fixture(t);
    await session.start(0);
    Object.defineProperty(video, 'paused', { value: false });
    const starts = [];
    const hls = instances[0];
    hls.startLoad = at => starts.push(at);
    hls.error('error', { type: 'network', details: 'fragLoadError', response: { code: 503 }, fatal: true });
    video.currentTime = 6;
    video.dispatchEvent(new window.Event('playing'));
    assert.match(statuses.at(-1).text, /服务繁忙/);
    t.mock.timers.tick(1000);
    assert.deepEqual(starts, [6]);
});

test('the latest seek overrides saved progress during script and metadata loading', async t => {
    t.mock.method(global, 'fetch', async () => Response.json({ duration: 200 }));
    const { session, video, instances } = fixture(t);
    const opening = session.start(80);
    assert.equal(session.position(), 80);
    session.seek(120);
    assert.equal(session.position(), 120);
    await opening;
    assert.match(instances[0].url, /start=120$/);
    instances[0].manifest();
    await session.switchSource();
    session.seek(150);
    video.currentTime = 0;
    video.dispatchEvent(new window.Event('loadedmetadata'));
    assert.equal(video.currentTime, 150);
    assert.equal(session.position(), 150);
});

test('a direct video with no decodable frames falls back at the requested second', async t => {
    t.mock.method(global, 'fetch', async () => Response.json({ duration: 200 }));
    const { session, video, instances } = fixture(t, 'no-frames.mp4');
    await session.start(80);
    Object.defineProperties(video, { currentSrc: { value: video.src }, readyState: { value: 1 } });
    video.dispatchEvent(new window.Event('loadedmetadata'));
    await flush();
    assert.match(instances[0].url, /start=80$/);
    instances[0].manifest();
    assert.equal(session.position(), 80);
});

test('a late manifest cannot restart playback or reset the clock during a pending seek', async t => {
    let release;
    t.mock.method(global, 'fetch', async url => {
        if (url.includes('/duration')) return Response.json({ duration: 100 });
        return new Promise(resolve => { release = resolve; });
    });
    const { session, video, instances, plays } = fixture(t);
    await session.start(0);
    video.currentTime = 15;
    const seek = session.seek(75);
    instances[0].manifest();
    assert.equal(video.currentTime, 15);
    assert.equal(plays(), 0);
    release(new Response('#EXTM3U'));
    await seek;
    instances[1].manifest();
    assert.equal(session.position(), 75);
    assert.equal(plays(), 1);
});
