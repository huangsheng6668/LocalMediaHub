import { after, test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { setImmediate as flush } from 'node:timers/promises';
import { setupJsdom, teardownJsdom } from './_snapshot-helpers.mjs';
import { createRecovery, retryDelay } from './playbackRecovery.js';

test('retry policy accepts transient faults, respects Retry-After and rejects permanent errors', () => {
    for (const status of [401, 403, 404, 410, 422]) assert.equal(retryDelay(status, 0), null);
    assert.equal(retryDelay(0, 0), 1000);
    assert.equal(retryDelay(408, 1), 2500);
    assert.equal(retryDelay(503, 0, '5'), 5000);
    assert.equal(retryDelay(503, 0, 'none'), 1000);
    assert.equal(retryDelay(429, 0, new Date(9000).toUTCString(), 1000), 8000);
    assert.equal(retryDelay(503, 0, '300'), null);
    assert.equal(retryDelay(502, 3), null);
});

test('a flapping connection cannot stack retries or renew its budget until stable', () => {
    let timer;
    let retries = 0;
    const statuses = [];
    const recovery = createRecovery((label, manual) => statuses.push(manual), {
        setTimeout(fn) { assert.equal(timer, undefined); timer = fn; return 1; },
        clearTimeout() { timer = undefined; },
    });
    const fail = () => recovery.failed(0, null, () => retries++);
    for (let i = 0; i < 3; i++) {
        fail();
        fail();
        const call = timer;
        timer = undefined;
        call();
        recovery.playing(i * 1000);
    }
    fail();
    assert.equal(retries, 3);
    assert.equal(timer, undefined);
    assert.equal(statuses.at(-1), true);
    recovery.retryNow();
    assert.equal(retries, 4);
    fail();
    recovery.reset();
    assert.equal(timer, undefined);
    assert.equal(recovery.pending, false);
    fail();
    recovery.playing(0);
    recovery.playing(15000);
    assert.equal(timer, undefined);
    assert.equal(recovery.pending, false);
});

const { window } = setupJsdom();
global.HTMLElement = window.HTMLElement;
// XSS-SAFE: local fixture only.
document.documentElement.innerHTML = readFileSync(new URL('./index.html', import.meta.url), 'utf8');
const { elements } = await import('./dom.js');
const { state } = await import('./state.js');
const { setupVideoPlayerListeners, openVideoPlayer } = await import('./videoPlayer.js');
const video = elements.videoPlayer;
video.load = () => {};
video.pause = () => {};
video.play = async () => {};
setupVideoPlayerListeners(elements);
after(() => { delete global.HTMLElement; teardownJsdom(); });

test('a scrub preview survives timeupdate and keyboard controls leave range inputs alone', async t => {
    t.mock.method(global, 'fetch', async () => Response.json({ duration: 100 }));
    await openVideoPlayer({ name: 'a.mp4', path: '/a.mp4', relative_path: 'a.mp4' });
    await flush();
    try {
        video.currentTime = 4;
        elements.videoProgress.value = 60;
        elements.videoProgress.dispatchEvent(new window.Event('input'));
        video.dispatchEvent(new window.Event('timeupdate'));
        assert.match(elements.videoTimeDisplay.textContent, /01:00/);
        assert.equal(elements.videoSeekPreview.hidden, false);
        elements.videoProgress.dispatchEvent(new window.Event('change'));
        assert.equal(video.currentTime, 60);
        assert.equal(elements.videoSeekPreview.hidden, true);
        const key = new window.KeyboardEvent('keydown', { key: 'ArrowRight', bubbles: true, cancelable: true });
        elements.videoVolume.dispatchEvent(key);
        assert.equal(key.defaultPrevented, false);
    } finally { elements.btnCloseVideoModal.click(); }
});

test('HLS credentials errors stop, explicit retry resumes the same source, closed sessions stay closed', async t => {
    t.mock.method(global, 'fetch', async () => Response.json({ duration: 100 }));
    let instance;
    const starts = [];
    class Hls {
        static Events = { ERROR: 'error', MANIFEST_PARSED: 'manifest' };
        static ErrorTypes = { NETWORK_ERROR: 'network' };
        static isSupported() { return true; }
        constructor() { instance = this; }
        on(name, fn) { this[name] = fn; }
        loadSource() {}
        attachMedia() {}
        stopLoad() {}
        startLoad(pos) { starts.push(pos); }
        destroy() { this.destroyed = true; }
    }
    window.Hls = Hls;
    try {
        await openVideoPlayer({ name: 'b.mkv', path: '/b.mkv', relative_path: 'b.mkv' });
        video.currentTime = 12;
        const fatal = code => instance.error('error', { fatal: true, type: 'network', details: 'fragLoadError', response: { code } });
        fatal(401);
        assert.equal(elements.btnVideoRetry.hidden, false);
        assert.match(elements.videoStatusLabel.textContent, /令牌/);
        assert.deepEqual(starts, []);
        elements.btnVideoRetry.click();
        assert.deepEqual(starts, [12]);
        fatal(503);
        assert.equal(elements.btnVideoRetry.hidden, true);
        assert.match(elements.videoStatusLabel.textContent, /服务繁忙/);
        elements.btnCloseVideoModal.click();
        assert.equal(state.playingFile, null);
        assert.equal(instance.destroyed, true);
        fatal(401);
        assert.equal(elements.videoStatusOverlay.hidden, true);
    } finally { delete window.Hls; }
});

test('offline parks one transport retry without renewing a spent budget or overriding the server', t => {
    t.mock.timers.enable({ apis: ['setTimeout'] });
    const recovery = createRecovery(() => {});
    let retries = 0;
    const count = () => retries++;
    for (let i = 1; i <= 3; i++) {
        recovery.failed(0, null, count);
        recovery.setOnline(false);
        t.mock.timers.tick(30000);
        assert.equal(retries, i - 1);
        recovery.setOnline(true);
        recovery.setOnline(true);
        assert.equal(retries, i);
    }
    recovery.failed(0, null, count);
    recovery.setOnline(false);
    recovery.setOnline(true);
    assert.equal(retries, 3);
    for (const status of [401, 403, 429, 503]) {
        recovery.reset();
        recovery.setOnline(false);
        recovery.failed(status, '5', count);
        recovery.setOnline(true);
        t.mock.timers.tick(4999);
        assert.equal(retries, 3);
    }
    t.mock.timers.tick(1);
    assert.equal(retries, 4);
});
