import { after, beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { setImmediate as flush } from 'node:timers/promises';
import { setupJsdom, teardownJsdom } from './_snapshot-helpers.mjs';

setupJsdom();
const page = readFileSync(new URL('./index.html', import.meta.url), 'utf8');
document.documentElement.innerHTML = page; // XSS-SAFE: local HTML fixture
const { elements } = await import('./dom.js');
const { state } = await import('./state.js');
const { renderDashboard, setupDashboardListeners } = await import('./dashboard.js');
setupDashboardListeners(elements);
const recent = elements.dashboardRecent;
const button = elements.btnRefreshDashboard;
const summary = { texts: 12, images: 456, videos: 0, recent_videos: [] };
const status = { active: 2, max_sessions: 5, probe: { auto: 'h264_qsv' } };
beforeEach(() => {
    state.configLoaded = true;
    localStorage.clear();
});
after(teardownJsdom);

function pendingResponse() {
    let resolve;
    const promise = new Promise(done => { resolve = done; });
    return { promise, resolve };
}

test('overview requests two panels and renders video buttons before transcode status resolves', async t => {
    const slow = pendingResponse();
    const name = '<strong>视频</strong> "season".mp4';
    const file = { name, path: '/videos/test.mp4', size: 512, modified_time: '2026-11-01T00:00:00Z' };
    const calls = t.mock.method(global, 'fetch', async url => {
        if (url.endsWith('/admin/transcode/status')) return slow.promise;
        assert.equal(url, '/api/v1/admin/dashboard');
        return Response.json({ ...summary, videos: 1, recent_videos: [file] });
    });
    const rendering = renderDashboard();
    await flush();
    assert.equal(calls.mock.callCount(), 2);
    assert.equal(button.disabled, true);
    assert.equal(elements.statVideos.textContent, '1');
    assert.equal(recent.querySelector('button .recent-item__name').textContent, name);
    assert.equal(recent.querySelector('strong'), null);
    recent.querySelector('img').dispatchEvent(new window.Event('error'));
    assert.equal(recent.querySelector('img'), null);
    slow.resolve(Response.json(status));
    await rendering;
    assert.equal(elements.infoTranscodeSessions.textContent, '2 / 5');
    assert.equal(elements.dashboardStatus.dataset.state, 'ready');
    assert.equal(button.disabled, false);
});

test('unavailable counts differ from a successful empty result and retry refreshes both panels', async t => {
    let failed = true;
    t.mock.method(global, 'fetch', async url => {
        if (url.endsWith('/status')) return Response.json(status);
        return failed ? Response.json({}, { status: 503 }) : Response.json(summary);
    });
    await renderDashboard();
    assert.equal(elements.statVideos.textContent, '—');
    assert.equal(elements.infoTranscodeSessions.textContent, '2 / 5');
    assert.match(elements.dashboardStatus.textContent, /部分/);
    assert.match(button.textContent, /重试/);
    assert.deepEqual(state.dashboardRecentFiles, []);
    failed = false;
    button.click();
    await flush();
    assert.equal(elements.statVideos.textContent, '0');
    assert.equal(recent.querySelector('a').hash, '#/settings');
    assert.equal(elements.dashboardStatus.dataset.state, 'ready');
});

test('a late response cannot replace a newer dashboard', async t => {
    const first = pendingResponse();
    let firstSignal;
    t.mock.method(global, 'fetch', async (url, opts) => {
        if (url.endsWith('/status')) return Response.json(status);
        if (!firstSignal) {
            firstSignal = opts.signal;
            return first.promise;
        }
        return Response.json(summary);
    });
    const initial = renderDashboard();
    await renderDashboard();
    assert.equal(firstSignal.aborted, true);
    first.resolve(Response.json({ ...summary, texts: 987 }));
    await initial;
    assert.equal(elements.statTexts.textContent, '12');
});

test('offline dashboard still lists local books without sending protected requests', async t => {
    state.configLoaded = false;
    localStorage.setItem('book_progress:/Books/小城.txt', JSON.stringify({ lastReadAt: Date.now() }));
    const calls = t.mock.method(global, 'fetch', async () => Response.json({}));
    await renderDashboard();
    assert.match(elements.dashboardBookshelf.textContent, /小城/);
    assert.equal(calls.mock.callCount(), 0);
    assert.equal(elements.statTexts.textContent, '—');
    assert.equal(button.disabled, true);
});
