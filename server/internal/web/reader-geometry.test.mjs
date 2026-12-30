import { test } from 'node:test';
import assert from 'node:assert/strict';
import { visibleProgress, measureReadingPosition } from './progress.js';

function chapter(index, paragraphs = []) {
    return {
        dataset: { chapterIndex: String(index) },
        hasAttribute(name) { return name === 'data-chapter-index'; },
        querySelectorAll(selector) {
            assert.equal(selector, '.text-reader__p');
            return paragraphs;
        },
    };
}

function viewport(...sections) {
    return {
        children: sections,
        getBoundingClientRect: () => ({ top: 100 }),
        clientHeight: 480, scrollTop: 1000, scrollHeight: 25000,
    };
}

test('4096 paragraphs need at most 15 layout reads per save, even after an image changes the layout', () => {
    let reads = 0, imageHeight = 0;
    const paragraphs = Array.from({ length: 4096 }, (_, index) => ({
        dataset: { paraIndex: String(index + 2) }, // skipped title and image
        getBoundingClientRect() {
            reads++;
            const top = 100 + (index - 3072) * 25 + imageHeight;
            return { top, bottom: top + 25 };
        },
    }));
    const content = viewport(chapter(9, paragraphs));
    assert.deepEqual(visibleProgress(content, 9, true), {
        chapterIndex: 9, paraIndex: 3074, chapterParaCount: 4096, atChapterEnd: false,
    });
    assert.ok(reads <= 15, reads);
    reads = 0;
    imageHeight = 250;
    assert.equal(visibleProgress(content, 9, true).paraIndex, 3064);
    assert.ok(reads <= 15, reads);
});

test('hidden holes, empty sections, overlapping page turns and the tail keep original block indexes', () => {
    const para = (index, bottom) => ({
        dataset: { paraIndex: String(index) },
        getBoundingClientRect: () => bottom === null ? { top: 0, bottom: 0 } : { top: bottom - 20, bottom },
    });
    const a = chapter(1, [para(10, 100), para(11, null)]);
    const b = chapter(3, [para(1, 101), para(2, null), para(3, 130), para(4, null)]);
    const content = viewport(a, chapter(2), b);
    assert.equal(visibleProgress(content, 1, true).paraIndex, 1);
    assert.equal(visibleProgress(content, 1, false).paraIndex, 10);
    content.getBoundingClientRect = () => ({ top: 200 });
    assert.deepEqual(visibleProgress(content, 3, true), {
        chapterIndex: 3, paraIndex: 3, chapterParaCount: 4, atChapterEnd: true,
    });
    assert.equal(visibleProgress(viewport(chapter(1, [para(1, null)])), 1, true), null);
});

test('one active-chapter lookup supplies the index and fraction with logarithmic layout reads', () => {
    let reads = 0;
    const sections = Array.from({ length: 64 }, (_, index) => ({
        ...chapter(index),
        getBoundingClientRect() {
            reads++;
            return { top: 100 + (index - 32) * 540 - 90, height: 540 };
        },
    }));
    const position = measureReadingPosition(viewport(...sections), 0, 64, true, true);
    assert.equal(position.index, 32);
    assert.equal(position.fraction, (32 + 90 / 540) / 64);
    assert.ok(reads <= 7, reads);
});
