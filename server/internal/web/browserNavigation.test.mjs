import { after, afterEach, beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';
import { setImmediate as flush } from 'node:timers/promises';
import { setupJsdom, teardownJsdom } from './_snapshot-helpers.mjs';

setupJsdom();
// XSS-SAFE: static test fixture
document.body.innerHTML = `
    <div id="info-scan-roots"></div>
    <div id="settings-video-exts"></div><div id="settings-image-exts"></div>
    <div id="settings-text-exts"></div><div id="settings-allowed-roots"></div>
    <div id="settings-enable-delete"></div><div id="settings-thumb-max"></div>
    <textarea id="settings-roots"></textarea>
    <button id="btn-trigger-scan"></button><button id="btn-save-settings"></button>
    <div id="browser-breadcrumbs"></div><div id="browser-list"></div>
    <input id="browser-search-input"><button id="btn-browser-search"></button>
    <button id="btn-browser-sort-order"><span id="sort-order-icon"></span></button>
`;
const { elements } = await import('./dom.js');
const { state } = await import('./state.js');
const { loadConfig, renderSettings, setupSettingsListeners } = await import('./settings.js');
const { loadRoots, loadSystemDrives, browsePath, cancelBrowserNavigation, refreshAfterDelete, setupBrowserListeners } = await import('./browserView.js');
setupSettingsListeners(elements);
setupBrowserListeners(elements);
beforeEach(() => {
    state.currentPath = '';
    state.isSystemBrowse = false;
    state.favoritesOnly = false;
    state.configLoaded = true;
});
afterEach(cancelBrowserNavigation);
after(teardownJsdom);

const config = roots => ({ scan: { roots }, system: { enable_delete: true } });
const listing = path => ({ folders: [], files: [{ path, name: path, media_type: 'text', size: 1 }] });
const grid = elements.browserList;

test('offline scan roots survive browsing and PUT uses the returned normalized configuration', async t => {
    const calls = [];
    t.mock.method(global, 'fetch', async (url, options) => {
        calls.push([url, options]);
        if (url.endsWith('/folders')) return Response.json([{ name: 'Online', path: '/media' }]);
        if (options.method === 'PUT') return Response.json(config(['/media', '/offline', '/new']));
        return Response.json(config(['/media', '/offline']));
    });
    assert.equal(await loadConfig(), true);
    await loadRoots();
    elements.btnBrowserSortOrder.click();
    assert.match(grid.textContent, /Online/);
    assert.doesNotMatch(grid.textContent, /offline/);
    renderSettings();
    assert.equal(elements.settingsRoots.value, '/media\n/offline');
    elements.settingsRoots.value += '\n/new/';
    elements.btnSaveSettings.click();
    elements.btnSaveSettings.click();
    await flush();
    assert.equal(calls.length, 3);
    assert.deepEqual(JSON.parse(calls[2][1].body).roots, ['/media', '/offline', '/new/']);
    assert.equal(elements.settingsRoots.value, '/media\n/offline\n/new');
    assert.equal(elements.btnSaveSettings.disabled, false);
});

test('failed configuration disables deletion and prevents saving empty defaults', async t => {
    state.enableDelete = true;
    const fetch = t.mock.method(global, 'fetch', async () => Response.json({}, { status: 500 }));
    assert.equal(await loadConfig(), false);
    renderSettings();
    assert.equal(state.enableDelete, false);
    assert.equal(state.configLoaded, false);
    assert.equal(elements.settingsRoots.disabled, true);
    assert.equal(elements.btnSaveSettings.disabled, true);
    assert.match(elements.infoScanRoots.textContent, /不可用/);
    elements.btnSaveSettings.dispatchEvent(new window.Event('click'));
    elements.btnTriggerScan.click();
    assert.equal(fetch.mock.callCount(), 1);
});

test('failed roots have a retry action and a successful empty response has its own state', async t => {
    const fetch = t.mock.method(global, 'fetch', async () => Response.json([]));
    fetch.mock.mockImplementationOnce(async () => { throw new Error('offline'); });
    await loadRoots();
    assert.match(grid.textContent, /无法读取/);
    assert.doesNotMatch(grid.textContent, /暂无/);
    grid.querySelector('button').click();
    await flush();
    assert.match(grid.textContent, /暂无可用/);
});

test('late success and failure cannot replace a newer listing or its breadcrumbs', async t => {
    const pending = [];
    t.mock.method(global, 'fetch', async (url, { signal }) => {
        if (url.endsWith('/decorations')) return Response.json({});
        return new Promise((resolve, reject) => pending.push({ signal, resolve, reject }));
    });
    const roots = loadRoots();
    const old = browsePath('/old');
    const current = browsePath('/new');
    assert.equal(pending[0].signal.aborted, true);
    assert.equal(pending[1].signal.aborted, true);
    pending[2].resolve(Response.json(listing('new.txt')));
    await current;
    pending[1].reject(new Error('late error'));
    pending[0].resolve(Response.json([]));
    await Promise.all([roots, old]);
    assert.equal(state.currentPath, '/new');
    assert.match(elements.browserBreadcrumbs.textContent, /new/);
    assert.match(grid.textContent, /new.txt/);
    assert.equal(pending.length, 3);

    const drives = loadSystemDrives();
    cancelBrowserNavigation();
    assert.equal(pending[3].signal.aborted, true);
    pending[3].resolve(Response.json(['D:/']));
    await drives;
    assert.doesNotMatch(grid.textContent, /D:\//);
});

test('superseded searches and decoration batches never replace the latest filtered results', async t => {
    const requests = [];
    t.mock.method(global, 'fetch', (url, { signal }) =>
        new Promise(resolve => requests.push({ url, signal, respond: data => resolve(Response.json(data)) })));
    state.favoritesOnly = true;
    function search(query) {
        elements.browserSearchInput.value = query;
        elements.btnBrowserSearch.click();
    }
    search('first');
    search('second');
    assert.equal(requests[0].signal.aborted, true);
    requests[1].respond(listing('second.txt'));
    await flush();
    assert.match(requests[2].url, /decorations/);
    search('third');
    assert.equal(requests[2].signal.aborted, true);
    requests[3].respond(listing('third.txt'));
    await flush();
    requests[4].respond({ favorites: ['third.txt'] });
    requests[2].respond({ favorites: ['second.txt'] });
    requests[0].respond(listing('first.txt'));
    await flush();
    assert.match(grid.textContent, /third.txt/);
    assert.match(elements.browserBreadcrumbs.textContent, /third/);
    assert.equal(requests.length, 5);
});

test('a failed directory retains its exact parent breadcrumb and retries the same path', async t => {
    const calls = [];
    t.mock.method(global, 'fetch', async url => {
        calls.push(url);
        if (calls.length === 1) throw new Error('offline');
        return Response.json({ folders: [], files: [] });
    });
    await browsePath('/media/offline');
    assert.match(grid.textContent, /无法读取/);
    assert.equal(elements.browserBreadcrumbs.querySelector('[data-path]').dataset.path, '/media');
    grid.querySelector('button').click();
    await flush();
    assert.match(grid.textContent, /当前目录为空/);
    assert.equal(calls[1].split('?')[0], calls[0]);

    await browsePath('D:/media/movies');
    const parts = [...elements.browserBreadcrumbs.querySelectorAll('[data-path]')];
    assert.deepEqual(parts.map(part => part.dataset.path), ['D:/', 'D:/media']);
});

test('late deletes preserve an in-flight search and never erase a new query', async t => {
    let search;
    t.mock.method(global, 'fetch', (url, { signal }) => {
        if (url.includes('decorations')) return Promise.resolve(Response.json({}));
        return new Promise(resolve => { search = { signal, resolve }; });
    });
    elements.browserSearchInput.value = 'book';
    elements.btnBrowserSearch.click();
    refreshAfterDelete('/old', true);
    assert.equal(search.signal.aborted, false);
    search.resolve(Response.json({
        folders: [],
        files: ['/old/book.txt', '/older/book.txt', '/book.txt'].map(path => listing(path).files[0]),
    }));
    await flush();
    assert.deepEqual(state.currentFiles.map(f => f.path), ['/older/book.txt', '/book.txt']);
    elements.browserSearchInput.value = 'next query';
    refreshAfterDelete('/book.txt', false);
    assert.equal(elements.browserSearchInput.value, 'next query');
    assert.match(elements.browserBreadcrumbs.textContent, /book/);
    assert.deepEqual(state.currentFiles.map(f => f.path), ['/older/book.txt']);
});

test('a deleted item refreshes the same active directory bypassing its old HTTP entry', async t => {
    const calls = [];
    t.mock.method(global, 'fetch', async url => {
        if (url.includes('decorations')) return Response.json({});
        calls.push(url);
        return Response.json(calls.length === 1 ? listing('/old.txt') : { files: [], folders: [] });
    });
    await browsePath('/media');
    refreshAfterDelete('/unrelated.txt', false);
    assert.equal(calls.length, 1);
    await refreshAfterDelete('/old.txt', false);
    assert.match(calls[1], /browse\?_t=/);
    assert.deepEqual(state.currentFiles, []);
});
