import { test } from 'node:test';
import assert from 'node:assert/strict';
import { setupJsdom, teardownJsdom, mockBook } from './_snapshot-helpers.mjs';
import { state, setCurrentIdx, resetState } from './reader-state.js';
import { renderToc } from './toc.js';

function setupDrawer() {
    const drawer = document.createElement('div');
    drawer.className = 'text-reader__drawer text-reader__drawer--hidden';
    document.body.appendChild(drawer);
    return drawer;
}

test('renderToc builds one button per chapter with active on current', () => {
    setupJsdom();
    try {
        resetState();
        state.book = mockBook;
        state.currentIdx = 1;
        const drawer = setupDrawer();
        const toc = renderToc({ drawerEl: drawer, onNavigate: () => {} });
        const items = drawer.querySelectorAll('.text-reader__drawer-item');
        assert.equal(items.length, 3);
        assert.ok(items[1].classList.contains('text-reader__drawer-item--active'));
        toc.dispose();
    } finally {
        teardownJsdom();
    }
});

test('highlightCurrent moves active class on chapter change', () => {
    setupJsdom();
    try {
        resetState();
        state.book = mockBook;
        state.currentIdx = 0;
        const drawer = setupDrawer();
        const toc = renderToc({ drawerEl: drawer, onNavigate: () => {} });
        setCurrentIdx(2); // 触发 bus，toc 订阅应自更新
        const items = drawer.querySelectorAll('.text-reader__drawer-item');
        assert.ok(!items[0].classList.contains('text-reader__drawer-item--active'));
        assert.ok(items[2].classList.contains('text-reader__drawer-item--active'));
        toc.dispose();
    } finally {
        teardownJsdom();
    }
});

test('openDrawer unhides + registers outside click; closeDrawer cleans up', () => {
    setupJsdom();
    try {
        resetState();
        state.book = mockBook;
        const drawer = setupDrawer();
        const toc = renderToc({ drawerEl: drawer, onNavigate: () => {} });
        toc.openDrawer();
        assert.equal(drawer.classList.contains('text-reader__drawer--hidden'), false);
        toc.closeDrawer();
        assert.equal(drawer.classList.contains('text-reader__drawer--hidden'), true);
        toc.dispose();
    } finally {
        teardownJsdom();
    }
});

test('dispose unsubscribes from bus (no highlight update after dispose)', () => {
    setupJsdom();
    try {
        resetState();
        state.book = mockBook;
        state.currentIdx = 0;
        const drawer = setupDrawer();
        const toc = renderToc({ drawerEl: drawer, onNavigate: () => {} });
        toc.dispose();
        setCurrentIdx(2);
        const items = drawer.querySelectorAll('.text-reader__drawer-item');
        // dispose 后 toc 不再订阅，active 不应移动到 2
        assert.ok(!items[2].classList.contains('text-reader__drawer-item--active'));
    } finally {
        teardownJsdom();
    }
});

test('TOC search keeps original indexes, handles IME, empty results and locating the current chapter', () => {
    setupJsdom();
    resetState();
    state.currentIdx = 1;
    state.book = { chapters: [{ title: 'Alpha' }, { title: 'Beta' }, { title: '山水' }] };
    const drawer = setupDrawer();
    const visits = [];
    const toc = renderToc({ drawerEl: drawer, onNavigate: index => visits.push(index) });
    const input = drawer.querySelector('input');
    const search = q => { input.value = q; input.dispatchEvent(new window.Event('input')); };
    const enter = () => input.dispatchEvent(new window.KeyboardEvent('keydown', { key: 'Enter', bubbles: true }));
    try {
        toc.openDrawer();
        search('BETA');
        assert.equal(drawer.querySelector('.toc-list').childElementCount, 1);
        search('999');
        enter();
        assert.match(drawer.textContent, /没有匹配/);
        drawer.querySelector('.toc-search button').click();
        assert.equal(document.activeElement.dataset.chapterIndex, '1');
        assert.equal(input.value, '');
        input.dispatchEvent(new window.Event('compositionstart'));
        search('水');
        enter();
        assert.deepEqual(visits, []);
        input.dispatchEvent(new window.Event('compositionend'));
        enter();
        toc.openDrawer();
        search('1');
        enter();
        assert.deepEqual(visits, [2, 0]);
    } finally {
        toc.dispose();
        teardownJsdom();
    }
});
