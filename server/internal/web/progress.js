// Reader geometry. Sections and paragraphs flow vertically in document order.
// Only DOM references are cached: font changes and late EPUB images move the
// boundaries without changing the nodes.
import { state } from './reader-state.js';

const paragraphLists = new WeakMap();
const clampRatio = value => Math.min(1, Math.max(0, value));

export function computePercent(value, max) {
    return max <= 0 ? 0 : Math.round(clampRatio(value / max) * 100);
}

// Return the last section whose top is within 120px of the reading line.
function activeChapter(sections, containerTop, readRect) {
    let lo = 0, hi = sections.length;
    let active = null;
    while (lo < hi) {
        const mid = (lo + hi) >>> 1;
        const section = sections[mid];
        const rect = readRect(section);
        if (rect.top <= containerTop + 120) {
            active = { index: Number(section.dataset.chapterIndex), rect };
            lo = mid + 1;
        } else {
            hi = mid;
        }
    }
    return active;
}

export function detectActiveChapterOnScroll(sections, containerTop, fallbackIdx) {
    const current = activeChapter(sections, containerTop, section => section);
    return Number.isInteger(current?.index) ? current.index : fallbackIdx;
}

// Measure the reading line once per frame for the title, progress bar and scrubber.
export function measureReadingPosition(content, currentIdx, chapterCount, scrolling, detectActive = false) {
    if (!scrolling) {
        const range = Math.max(1, content.scrollHeight - content.clientHeight);
        return { index: currentIdx, fraction: clampRatio(content.scrollTop / range) };
    }
    const top = content.getBoundingClientRect().top;
    const sections = Array.from(content.children).filter(node => node.hasAttribute('data-chapter-index'));
    const active = detectActive && activeChapter(sections, top, node => node.getBoundingClientRect());
    const index = active ? active.index : currentIdx;
    const rect = active ? active.rect :
        sections.find(node => Number(node.dataset.chapterIndex) === index)?.getBoundingClientRect();
    const intra = rect ? clampRatio((top - rect.top) / Math.max(1, rect.height)) : 0;
    return { index, fraction: clampRatio((index + intra) / Math.max(1, chapterCount)) };
}

export function updateProgressUI(fraction) {
    const { els, currentIdx, chapterCount, settings } = state;
    if (!els?.progressBar || !state.book?.chapters || !chapterCount) return;
    const ratio = fraction ?? measureReadingPosition(
        els.content, currentIdx, chapterCount, settings.readingMode === 'scroll',
    ).fraction;
    const width = Math.round(ratio * 100) + '%';
    if (els.progressBar.style.width !== width) els.progressBar.style.width = width;
}

// Binary lower bound for the first paragraph whose bottom is below the top
// edge. A hidden or zero-height paragraph has no usable place in the ordering.
// Skip such holes towards the left half without moving the reading line.
function firstCrossing(paragraphs, containerTop, bottomOf) {
    let lo = 0, hi = paragraphs.length;
    while (lo < hi) {
        const mid = (lo + hi) >>> 1;
        let at = mid;
        let bottom = bottomOf(paragraphs[at]);
        while (bottom == null && at > lo) bottom = bottomOf(paragraphs[--at]);
        if (bottom != null && bottom > containerTop) hi = at;
        else lo = mid + 1;
    }
    return paragraphs[lo] ?? null;
}

export function firstVisibleParagraph(paragraphs, containerTop) {
    return firstCrossing(paragraphs, containerTop, p => p.bottom) ?? paragraphs.at(-1) ?? null;
}

function paragraphBottom(p) {
    if (p.hidden) return null;
    const { top, bottom } = p.getBoundingClientRect();
    return bottom === top ? null : bottom;
}

// Select a chapter using only its last paragraph. Only the crossing chapter
// needs binary search. Keep original block indexes, including gaps for images
// or a duplicate heading. If the entire book is above the viewport, use its tail.
export function visibleProgress(content, currentIdx, scrolling) {
    const top = content.getBoundingClientRect().top;
    let selected = null;
    for (const section of content.children) {
        if (!section.hasAttribute('data-chapter-index')) continue;
        const chapterIndex = Number(section.dataset.chapterIndex);
        if (!scrolling && chapterIndex !== currentIdx) continue; // overlapping pages during a turn
        let paragraphs = paragraphLists.get(section);
        if (!paragraphs) {
            paragraphs = section.querySelectorAll('.text-reader__p');
            paragraphLists.set(section, paragraphs);
        }
        let i = paragraphs.length - 1;
        let bottom = null;
        while (i >= 0 && (bottom = paragraphBottom(paragraphs[i])) == null) i--;
        if (i < 0) continue;
        const last = paragraphs[i];
        const paragraph = bottom > top ? firstCrossing(paragraphs, top, paragraphBottom) : last;
        selected = {
            chapterIndex,
            paraIndex: Number(paragraph.dataset.paraIndex),
            chapterParaCount: paragraphs.length,
            atChapterEnd: paragraph === last && bottom <= top + content.clientHeight,
        };
        if (bottom > top) break;
    }
    if (selected && content.scrollHeight - content.scrollTop - content.clientHeight < 50) {
        selected.atChapterEnd = true;
    }
    return selected;
}
