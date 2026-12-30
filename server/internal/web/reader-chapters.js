// One contiguous chapter window per mounted reader. Explicit navigation has
// priority over speculative reads. The API and page-turn animation stay with
// the caller, so the window can be exercised without either global singleton.
import { renderChapterSection, showRetry } from './reader-view.js';

const KEEP_BEFORE = 3;

export function createChapterWindow({
    content, count, readChapter, getSettings, getCurrentIndex, onActivate, onError,
}) {
    let first = 0, last = 0;
    let generation = 0;
    let turnGeneration;
    let activeRead = null;
    let fillTimer, seekTimer;
    let disposed = false;

    const scrolling = () => getSettings().readingMode === 'scroll';
    const inRange = index => Number.isInteger(index) && index >= 0 && index < count;
    const current = version => !disposed && version === generation;
    const sectionAt = index => Array.from(content.children).find(
        node => Number(node.dataset.chapterIndex) === index,
    );

    function supersede(index) {
        clearTimeout(fillTimer);
        clearTimeout(seekTimer);
        if (activeRead && activeRead.index !== index) {
            activeRead.controller.abort();
            activeRead = null;
        }
        return ++generation;
    }

    // A jump to the chapter currently being buffered can reuse that response.
    // Only the latest caller is allowed to insert the section into the DOM.
    async function fetchSection(index, version) {
        if (!activeRead) {
            const controller = new AbortController();
            activeRead = { index, controller, promise: readChapter(index, controller.signal) };
        }
        const pending = activeRead;
        try {
            const chapter = await pending.promise;
            return current(version) ? renderChapterSection(chapter, index, getSettings()) : null;
        } finally {
            if (pending === activeRead) activeRead = null;
        }
    }

    // Re-measure against the content viewport rather than offsetTop. Earlier
    // sections and EPUB images can move the target after the initial layout.
    function seekParagraph(section, index, version) {
        let attempts = 0;
        function seek() {
            if (!current(version) || section.parentNode !== content) return;
            const target = section.querySelector(`p[data-para-index="${index}"]`) ||
                (index === 0 ? section.querySelector('h2') : null);
            if (!target) return;
            const y = Math.max(0, target.getBoundingClientRect().top -
                content.getBoundingClientRect().top + content.scrollTop - 16);
            content.scrollTop = y;
            if (Math.abs(content.scrollTop - y) > 5 && ++attempts < 15) {
                seekTimer = setTimeout(seek, 100);
            }
        }
        seekTimer = setTimeout(seek, 50);
    }

    function trim() {
        const keepFrom = Math.max(first, Math.min(last, getCurrentIndex()) - KEEP_BEFORE);
        if (keepFrom <= first || last - first + 1 <= KEEP_BEFORE + 2) return;
        const expired = Array.from(content.children).filter(sec => Number(sec.dataset.chapterIndex) < keepFrom);
        // Measure all removed heights before touching layout.
        const removed = expired.reduce((height, sec) => height + sec.offsetHeight, 0);
        const top = content.scrollTop;
        expired.forEach(sec => sec.remove());
        if (removed) content.scrollTop = Math.max(0, top - removed);
        first = keepFrom;
    }

    async function extend(forward, version) {
        const index = forward ? last + 1 : first - 1;
        if (!current(version) || !scrolling() || activeRead || !inRange(index)) return false;
        try {
            const section = await fetchSection(index, version);
            if (!section || !current(version)) return false;
            if (forward) {
                content.append(section);
                last = index;
            } else {
                const height = content.scrollHeight;
                const top = content.scrollTop;
                content.prepend(section);
                content.scrollTop = top + content.scrollHeight - height;
                first = index;
            }
            trim();
            return true;
        } catch {
            if (current(version)) onError(forward ? '加载下一章失败，请重试' : '加载上一章失败，请重试');
            return false;
        }
    }

    function scheduleFill(version, preloadPrevious = false) {
        if (!current(version) || !scrolling()) return;
        clearTimeout(fillTimer);
        fillTimer = setTimeout(async () => {
            if (!current(version) || activeRead) return;
            if (last < count - 1 && content.scrollHeight - content.clientHeight < 400) {
                if (await extend(true, version)) scheduleFill(version, preloadPrevious);
            } else if (preloadPrevious && first > 0) {
                await extend(false, version);
            }
        }, 50);
    }

    async function bufferOnScroll() {
        if (disposed || activeRead || !scrolling()) return;
        const version = generation;
        if (content.scrollTop + content.clientHeight >= content.scrollHeight - 300 && last < count - 1) {
            if (await extend(true, version)) scheduleFill(version);
        } else if (content.scrollTop <= 300 && first > 0) {
            await extend(false, version);
        }
    }

    async function navigate(index, paragraph, { initial = false, reload = false } = {}) {
        if (disposed || !inRange(index)) return false;
        const version = supersede(index);
        let section = !reload && sectionAt(index);
        if (!section) {
            try {
                section = await fetchSection(index, version);
                if (!section || !current(version)) return false;
            } catch {
                if (!current(version)) return false;
                if (content.querySelector('.text-reader__chapter-section')) {
                    onError('加载章节失败，已保留原章节');
                } else {
                    showRetry(content, '加载章节失败', () => navigate(index, paragraph, { initial, reload }));
                }
                return false;
            }
            content.replaceChildren(section);
            content.scrollTop = 0;
            first = last = index;
            content.classList.remove('text-reader__content--entering');
            void content.offsetWidth;
            content.classList.add('text-reader__content--entering');
            onActivate(index, section.querySelector('h2')?.textContent, initial);
            scheduleFill(version, true);
        } else if (paragraph == null && scrolling()) {
            section.scrollIntoView({ behavior: 'smooth' });
        }
        if (Number.isInteger(paragraph) && paragraph >= 0) seekParagraph(section, paragraph, version);
        return true;
    }

    async function prepareTurn(index) {
        if (disposed || scrolling() || !inRange(index)) return null;
        const version = supersede(index);
        turnGeneration = version;
        try {
            return await fetchSection(index, version);
        } catch {
            if (current(version)) onError('加载章节失败，请重试');
            return null;
        }
    }

    function cancelTurn() {
        if (current(turnGeneration)) supersede();
    }

    function commitTurn(section) {
        if (!current(turnGeneration)) return false;
        first = last = Number(section.dataset.chapterIndex);
        onActivate(first, section.querySelector('h2')?.textContent);
    }

    function dispose() {
        disposed = true;
        supersede();
    }

    return { navigate, bufferOnScroll, prepareTurn, commitTurn, cancelTurn, stillInitial: () => current(1), dispose };
}
