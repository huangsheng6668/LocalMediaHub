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

test('large book builds rows on demand and navigation always uses the original chapter', () => {
    setupJsdom();
    resetState();
    state.book = { chapters: Array.from({ length: 10000 }, (_, i) => ({ title: i % 2 ? '夏' : '冬' })) };
    state.currentIdx = 7500;
    const drawer = setupDrawer();
    const visits = [];
    const toc = renderToc({ drawerEl: drawer, onNavigate: idx => visits.push(idx) });
    const input = drawer.querySelector('input');
    const list = drawer.querySelector('.toc-list');
    const active = () => list.querySelector('[aria-current]')?.dataset.chapterIndex;
    try {
        assert.equal(list.childElementCount, 0);
        setCurrentIdx(7300);
        toc.openDrawer();
        assert.equal(active(), '7300');
        assert.equal(list.querySelectorAll('[data-chapter-index]').length, 120);
        list.firstElementChild.click();
        assert.equal(document.activeElement.dataset.chapterIndex, '7239');
        setCurrentIdx(9999);
        assert.equal(active(), '9999');
        input.value = '夏';
        input.dispatchEvent(new window.Event('input'));
        assert.equal(list.querySelectorAll('[data-chapter-index]').length, 120);
        list.lastElementChild.click();
        assert.equal(document.activeElement.dataset.chapterIndex, '241');
        document.activeElement.click();
        toc.openDrawer();
        input.value = '9357';
        input.dispatchEvent(new window.Event('input'));
        input.dispatchEvent(new window.KeyboardEvent('keydown', { key: 'Enter', bubbles: true }));
        assert.deepEqual(visits, [241, 9356]);
    } finally {
        toc.dispose();
        teardownJsdom();
    }
});
