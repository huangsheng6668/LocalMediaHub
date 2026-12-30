import { after, test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { setImmediate as flush } from 'node:timers/promises';
import { setupJsdom, teardownJsdom } from './_snapshot-helpers.mjs';

const { window } = setupJsdom();
global.HTMLElement = window.HTMLElement;
global.HTMLImageElement = window.HTMLImageElement;
// XSS-SAFE: static application template.
document.documentElement.innerHTML = readFileSync(new URL('./index.html', import.meta.url), 'utf8');
const { elements } = await import('./dom.js');
const { state } = await import('./state.js');
const { setupBrowserListeners, browsePath } = await import('./browserView.js');
const { setupLightboxListeners, openMedia } = await import('./lightbox.js');
const files = ['c', 'a', 'b'].map(name => ({ name: name + '.jpg', path: '/m/' + name + '.jpg', media_type: 'image', extension: '.jpg', size: 1 }));
state.configLoaded = true;
state.sortOrder = 'desc';
setupBrowserListeners(elements);
setupLightboxListeners(elements);
const $ = selector => document.querySelector(selector);
after(() => {
    delete global.HTMLElement;
    delete global.HTMLImageElement;
    teardownJsdom();
});

test('layout switch keeps the DOM, browsing a filtered selection follows its displayed order', async t => {
    t.mock.method(global, 'fetch', async url => Response.json(url.includes('decorations')
        ? { favorites: ['/m/a.jpg', '/m/c.jpg'], states: {} } : { files, folders: [] }));
    await browsePath('/m');
    await flush();
    const first = $('.media-card');
    $('[data-layout=list]').click();
    assert.equal($('.media-card'), first);
    assert.equal(localStorage.getItem('lmh_browser_layout'), 'list');
    assert.equal($('#browser-count').textContent, '3 个文件');
    $('#chip-favorites').click();
    assert.equal($('#browser-count').textContent, '2 个文件');
    $('.media-card').focus();
    $('.media-card').click();
    assert.equal(elements.lightboxCaption.textContent, 'c.jpg');
    elements.btnImageNext.click();
    assert.equal(elements.lightboxCaption.textContent, 'a.jpg');
    assert.equal(elements.lightboxPosition.textContent, '2 / 2');
    elements.btnCloseImageModal.click();
    assert.equal(document.activeElement, $('.media-card'));
    assert.equal(elements.lightboxImg.hasAttribute('src'), false);
    $('[data-status=reading]').click();
    assert.equal($('#browser-count').textContent, '0 项');
    $('#btn-clear-filters').click();
    assert.equal($('#browser-count').textContent, '3 个文件');
    assert.equal($('#chip-favorites').getAttribute('aria-pressed'), 'false');
});

test('image errors can be retried, zoom resets on navigation and singletons cannot page', () => {
    openMedia(files[0], files);
    const img = elements.lightboxImg;
    img.dispatchEvent(new window.Event('error'));
    assert.equal(elements.btnImageRetry.hidden, false);
    elements.btnImageRetry.click();
    img.dispatchEvent(new window.Event('load'));
    assert.equal(elements.btnImageRetry.hidden, true);
    $('[data-zoom=in]').click();
    assert.match(img.style.transform, /scale\(1.5\)/);
    elements.btnImageNext.click();
    assert.match(img.style.transform, /scale\(1\)/);
    elements.btnCloseImageModal.click();
    openMedia(files[2], []);
    assert.equal(elements.btnImageNext.disabled, true);
    elements.btnCloseImageModal.click();
});

test('stitch view attaches sources only near viewport and ignores callbacks after close', () => {
    let observer;
    global.IntersectionObserver = class {
        constructor(callback) { this.notify = entries => callback(entries, this); observer = this; }
        observe() {}
        disconnect() { this.closed = true; }
    };
    try {
        openMedia(files[0], files);
        elements.btnImageModeToggle.click();
        const page = elements.lightboxStitchView.firstElementChild;
        assert.equal(page.childElementCount, 0);
        observer.notify([{ target: page, isIntersecting: true }]);
        const first = page.firstChild;
        const lateError = first.onerror;
        const lateLoad = first.onload;
        assert.match(first.src, /c.jpg/);
        observer.notify([{ target: page, isIntersecting: false }]);
        assert.equal(first.hasAttribute('src'), false);
        assert.equal(first.onerror, null);
        observer.notify([{ target: page, isIntersecting: true }]);
        const second = page.firstChild;
        assert.notEqual(first, second);
        lateError();
        lateLoad();
        assert.equal(page.firstChild, second);
        assert.equal(page.style.aspectRatio, '');
        elements.btnCloseImageModal.click();
        assert.equal(second.hasAttribute('src'), false);
        assert.equal(observer.closed, true);
        observer.notify([{ target: page, isIntersecting: true }]);
        assert.equal(page.childElementCount, 0);
    } finally { delete global.IntersectionObserver; }
});

test('held arrows defer intermediate originals, flush on release and cancel on close', t => {
    t.mock.timers.enable({ apis: ['setTimeout'] });
    state.lightboxStitchMode = false;
    const img = elements.lightboxImg;
    const key = (type, repeat) => document.dispatchEvent(new window.KeyboardEvent(type, { key: 'ArrowRight', repeat }));
    openMedia(files[0], files);
    key('keydown', false);
    assert.equal(img.alt, files[1].name);
    key('keydown', true);
    assert.equal(elements.lightboxCaption.textContent, files[2].name);
    assert.equal(img.hasAttribute('src'), false);
    key('keyup', false);
    assert.equal(img.alt, files[2].name);
    assert.ok(img.src.includes('b.jpg'));
    key('keydown', true);
    t.mock.timers.tick(120);
    assert.equal(img.alt, files[0].name);
    key('keydown', true);
    elements.btnCloseImageModal.click();
    t.mock.timers.tick(200);
    key('keyup', false);
    assert.equal(img.hasAttribute('src'), false);
});
