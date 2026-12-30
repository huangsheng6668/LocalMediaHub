import assert from 'node:assert/strict';
import { test } from 'node:test';
import { JSDOM } from 'jsdom';
import { cardRange, patchCards } from './browserWindow.js';

test('window covers whole visible rows, reserving partial last row across breakpoints', () => {
    for (const columns of [1, 2, 5, 9]) {
        for (const row of [0, 1, 200, Math.floor(4000 / columns)]) {
            const { start, end } = cardRange(4001, columns, row, 6);
            assert.equal(start % columns, 0);
            assert.ok(start <= columns * row);
            assert.ok(end === 4001 || end % columns === 0);
            assert.ok(end >= Math.min(4001, (row + 6) * columns));
            assert.ok(end - start <= columns * 18);
        }
    }
});

test('forward, reverse, resize and disjoint jumps preserve overlapping controls', () => {
    const { document } = new JSDOM('').window;
    const list = document.createElement('div');
    const build = (from, to) => {
        const cards = document.createDocumentFragment();
        for (let i = from; i < to; i++) {
            const card = document.createElement('button');
            card.id = String(i);
            cards.append(card);
        }
        return cards;
    };
    let previous;
    for (const [start, end] of [[1, 7], [4, 10], [2, 8], [3, 6], [0, 10], [99, 103], [1, 5]]) {
        const next = { start, end };
        const old = [...list.children];
        patchCards(list, previous, next, build);
        assert.deepEqual([...list.children].map(node => Number(node.id)), Array.from({ length: end - start }, (_, i) => start + i));
        for (const node of old) {
            if (Number(node.id) >= start && Number(node.id) < end) assert.ok(node.parentNode === list);
        }
        previous = next;
    }
});
