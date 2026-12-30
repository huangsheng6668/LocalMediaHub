import { test } from 'node:test';
import assert from 'node:assert/strict';
import { setupJsdom, teardownJsdom, mockBook } from './_snapshot-helpers.mjs';
import { createChapterWindow } from './reader-chapters.js';

const tick = () => new Promise(resolve => setImmediate(resolve));

function fixture(t) {
    const { window, document } = setupJsdom();
    const container = document.querySelector('#view-reader');
    const fetch = global.fetch;
    const customEvent = global.CustomEvent;
    global.CustomEvent = window.CustomEvent;
    window.matchMedia = () => ({ matches: false, addEventListener() {}, removeEventListener() {} });
    t.after(() => {
        container._cleanupReader?.();
        global.fetch = fetch;
        global.CustomEvent = customEvent;
        teardownJsdom();
    });
    return { window, document, container };
}

const chapter = i => ({ title: 'Chapter ' + i, blocks: [{ type: 'text', value: 'Body ' + i }] });

test('buffer reads are shared with direct jumps and superseded reads cannot rewrite the window', async t => {
    const { container } = fixture(t);
    const pending = [];
    const activated = [];
    const errors = [];
    const chapters = createChapterWindow({
        content: container,
        count: 5,
        readChapter(index, signal) {
            return new Promise(resolve => pending.push({ index, signal, finish: () => resolve(chapter(index)) }));
        },
        getCurrentIndex: () => activated.at(-1),
        getSettings: () => ({ readingMode: 'scroll' }),
        onActivate: index => activated.push(index),
        onError: msg => errors.push(msg),
    });
    t.after(() => chapters.dispose());
    const first = chapters.navigate(0);
    pending[0].finish();
    await first;
    const buffering = chapters.bufferOnScroll();
    const jump = chapters.navigate(1);
    assert.equal(pending.length, 2);
    pending[1].finish();
    await Promise.all([buffering, jump]);
    assert.equal(container.children.length, 1);
    assert.equal(container.firstChild.dataset.chapterIndex, '1');

    const older = chapters.navigate(2);
    const newer = chapters.navigate(3);
    assert.equal(pending[2].signal.aborted, true);
    pending[3].finish();
    pending[2].finish();
    await Promise.all([older, newer]);
    assert.equal(container.firstChild.dataset.chapterIndex, '3');
    assert.deepEqual(activated, [0, 1, 3]);
    assert.deepEqual(errors, []);
});

test('closing while book metadata is pending cancels the immersive timer and removes the reader theme', async t => {
    const { container, document } = fixture(t);
    const { renderTextReader } = await import('./textReader.js');
    localStorage.setItem('reader_settings', JSON.stringify({ immersiveMode: true }));
    let requestSignal, release;
    global.fetch = (url, { signal }) => new Promise(resolve => {
        requestSignal = signal;
        release = () => resolve(Response.json(mockBook));
    });
    t.mock.timers.enable({ apis: ['setTimeout'] });
    const opening = renderTextReader(container, '/slow-info.txt');
    assert.ok(document.body.dataset.readerTheme);
    container._cleanupReader();
    assert.equal(requestSignal.aborted, true);
    release();
    await opening;
    t.mock.timers.tick(1600);
    assert.equal(document.body.dataset.readerTheme, undefined);
    assert.equal(document.body.dataset.readerImmersive, undefined);
    assert.equal(JSON.parse(localStorage.getItem('reader_settings')).immersiveMode, true);
});

test('closing a reader aborts both progress and chapter requests and ignores their late responses', async t => {
    const { container } = fixture(t);
    const { renderTextReader } = await import('./textReader.js');
    const path = '/pending-resume.txt';
    const pending = [];
    global.fetch = (url, { signal }) => {
        if (url.includes('/books/info')) return Response.json(mockBook);
        return new Promise(resolve => pending.push({
            url, signal, finish: () => resolve(Response.json(url.includes('/states')
                ? { state: { chapter_index: 2, para_index: 1, last_read_at: Date.now() } }
                : chapter(0))),
        }));
    };
    const opening = renderTextReader(container, path);
    await tick();
    assert.equal(pending.length, 2);
    container._cleanupReader();
    for (const request of pending) {
        assert.equal(request.signal.aborted, true, request.url);
        request.finish();
    }
    await opening;
    await tick();
    assert.equal(container.querySelector('.text-reader__chapter-section'), null);
    assert.equal(localStorage.getItem('book_progress:' + path), null);
});

test('a delayed remote resume cannot overwrite an explicit chapter selection', async t => {
    const { container } = fixture(t);
    const { renderTextReader } = await import('./textReader.js');
    const path = '/late-remote.txt';
    let release;
    global.fetch = url => {
        if (url.includes('/books/info')) return Response.json(mockBook);
        if (url.includes('/states')) return new Promise(resolve => {
            release = () => resolve(Response.json({
                state: { chapter_index: 2, para_index: 1, last_read_at: Date.now() + 1000 },
            }));
        });
        return Response.json(chapter(Number(new URL(url, 'http://localhost').searchParams.get('index'))));
    };
    await renderTextReader(container, path);
    container.querySelector('.text-reader__drawer-item[data-chapter-index="1"]').click();
    await tick();
    release();
    await tick();
    assert.equal(container.querySelector('section').dataset.chapterIndex, '1');
    assert.equal(JSON.parse(localStorage.getItem('book_progress:' + path)).chapterIndex, 1);
});

test('mode transitions use the last applied setting and detached autoscroll controls cannot restart', async t => {
    const { window, container } = fixture(t);
    const { renderTextReader } = await import('./textReader.js');
    global.fetch = url => Response.json(url.includes('/books/info') ? mockBook : chapter(0));
    await renderTextReader(container, '/mode-switch.txt', 0);
    for (const mode of ['scroll', 'chapter']) {
        const radio = container.querySelector('input[name=readingMode][value=' + mode + ']');
        radio.checked = true;
        radio.dispatchEvent(new window.Event('change', { bubbles: true }));
        await tick();
        assert.equal(container.querySelector('.text-reader__next').style.display, mode === 'scroll' ? 'none' : '');
    }
    const play = container.querySelector('#autoscroll-panel-play');
    const panel = container.querySelector('#autoscroll-panel');
    play.click();
    assert.equal(panel.classList.contains('text-reader__autoscroll-panel--hidden'), false);
    container._cleanupReader();
    play.click();
    assert.equal(panel.classList.contains('text-reader__autoscroll-panel--hidden'), true);
});
