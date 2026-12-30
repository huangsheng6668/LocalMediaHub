// 大目录增量渲染（spec 2026-10-30-web-large-dir-render）的 DOM 级验证：
// 首批同步注入、剩余分批 append、滚动锚点扩展首批、代际取消丢弃过期批次。
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { setupJsdom, teardownJsdom } from './_snapshot-helpers.mjs';
import { state } from './state.js';
import { setDecorationsForTest } from './library.js';
import { rememberScroll } from './scrollMemory.js';

const FIRST_CHUNK = 120;

function makeFiles(n, dir = '/m/big') {
    return Array.from({ length: n }, (_, i) => ({
        path: `${dir}/f${i + 1}.jpg`,
        name: `f${i + 1}.jpg`,
        media_type: 'image',
        extension: '.jpg',
        size: 1000,
    }));
}

const cardCount = (list) => list.querySelectorAll('.media-card').length;

// Bound the wait for a missing batch. Parsing 2,000 cards in jsdom can
// occupy the event loop for seconds on a busy machine.
async function waitForCards(list, expected) {
    let count = cardCount(list);
    let lastChange = Date.now();
    while (count < expected) {
        await new Promise(resolve => setTimeout(resolve, 20));
        const next = cardCount(list);
        if (next > count) lastChange = Date.now();
        assert.ok(Date.now() - lastChange < 5000, `stalled at ${next} of ${expected} cards`);
        count = next;
    }
}

async function setupBrowserList() {
    setupJsdom();
    document.body.innerHTML = '<div class="view-container"><div id="browser-list"></div></div>';
    const { elements } = await import('./dom.js');
    elements.browserList = document.getElementById('browser-list');
    const { renderBrowserList } = await import('./browserView.js');
    setDecorationsForTest({ states: {}, favorites: [] });
    state.currentPath = '/m/big';
    state.currentFolders = [];
    state.currentFiles = [];
    state.favoritesOnly = false;
    state.statusFilter = null;
    return { elements, renderBrowserList };
}

function teardownBrowserList(elements, renderBrowserList) {
    state.currentFiles = [];
    state.currentFolders = [];
    renderBrowserList();
    setDecorationsForTest(null);
    teardownJsdom();
}

test('renderBrowserList: first chunk is synchronous, the rest appends asynchronously', async () => {
    const { elements, renderBrowserList } = await setupBrowserList();
    try {
        state.currentFiles = makeFiles(2000);
        renderBrowserList();

        assert.equal(cardCount(elements.browserList), FIRST_CHUNK, 'only the first chunk is in the DOM after render');

        await waitForCards(elements.browserList, 2000);
        assert.equal(cardCount(elements.browserList), 2000);
        assert.ok(elements.browserList.querySelector('.media-card[data-path="/m/big/f2000.jpg"]'), 'last card eventually appended');
    } finally {
        teardownBrowserList(elements, renderBrowserList);
    }
});

test('renderBrowserList: scroll-memory anchor extends the synchronous batch to cover it', async () => {
    const { elements, renderBrowserList } = await setupBrowserList();
    try {
        state.currentPath = '/m/anchored';
        state.currentFiles = makeFiles(2000, '/m/anchored');
        // f1500 位于第 1500 张（索引 1499），远超首批 120。
        rememberScroll('/m/anchored', { anchorPath: '/m/anchored/f1500.jpg', offset: 0 });

        renderBrowserList();

        assert.equal(cardCount(elements.browserList), 1500, 'initial batch stretched to include the anchor card');
        assert.ok(elements.browserList.querySelector('.media-card[data-path="/m/anchored/f1500.jpg"]'));
    } finally {
        teardownBrowserList(elements, renderBrowserList);
    }
});

test('renderBrowserList: a newer render cancels the previous chunk chain', async () => {
    const { elements, renderBrowserList } = await setupBrowserList();
    try {
        state.currentFiles = makeFiles(2000);
        renderBrowserList();
        assert.equal(cardCount(elements.browserList), FIRST_CHUNK);

        state.currentFiles = makeFiles(5, '/m/small');
        renderBrowserList();

        await new Promise(r => setTimeout(r, 200));
        assert.equal(cardCount(elements.browserList), 5, 'stale chunks were dropped by the generation guard');
    } finally {
        teardownBrowserList(elements, renderBrowserList);
    }
});

test('large listings defer card construction, preserve file indexes and only decorate appended cards', async () => {
    const { elements, renderBrowserList } = await setupBrowserList();
    try {
        state.currentPath = '/m/partial';
        state.currentFolders = [{ path: '/m/partial/child', name: 'child' }];
        const files = makeFiles(FIRST_CHUNK, state.currentPath);
        const last = files.at(-1);
        let sizeReads = 0;
        Object.defineProperty(last, 'size', { get() { sizeReads++; return 123; } });
        state.currentFiles = files;
        setDecorationsForTest({ states: {}, favorites: [last.path] });
        renderBrowserList();
        assert.equal(sizeReads, 0, 'an offscreen item is not formatted up front');
        const first = elements.browserList.querySelector('.media-card');
        const original = first.querySelector.bind(first);
        let firstVisits = 0;
        first.querySelector = (...args) => { firstVisits++; return original(...args); };
        await waitForCards(elements.browserList, FIRST_CHUNK + 1);
        assert.equal(firstVisits, 0, 'the initial batch is not revisited');
        const appended = elements.browserList.lastElementChild;
        assert.equal(appended.dataset.index, String(FIRST_CHUNK - 1));
        assert.equal(appended.dataset.path, last.path);
        assert.ok(appended.querySelector('.fav-btn.active'));
        assert.ok(sizeReads > 0);
    } finally {
        teardownBrowserList(elements, renderBrowserList);
    }
});
