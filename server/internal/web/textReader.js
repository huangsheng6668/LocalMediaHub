// Public reader entry. Each mount owns one session and disposes every child
// before another route or book can take over the shared reader state.
import { getBookInfo, getBookChapter } from './api.js';
import { showToast } from './toast.js';
import { state, setCurrentIdx, resetState } from './reader-state.js';
import { mountReaderView, showRetry, formatHeaderTitle } from './reader-view.js';
import { mountAppearance } from './reader-appearance.js';
import { createReadingSession } from './reader-session.js';
import { createChapterWindow } from './reader-chapters.js';
import { mountReaderControls } from './reader-controls.js';
import { measureReadingPosition, updateProgressUI } from './progress.js';

export { formatHeaderTitle };
export { hotzoneRatio } from './reader-controls.js';
export { resolveResume } from './reader-session.js';

export async function renderTextReader(container, path, chapterParam, paraParam) {
    container._cleanupReader?.();
    container._cleanupReader = null;
    resetState();
    if (!path) {
        container.innerHTML = '<div class="text-reader__error">缺少 path 参数</div>'; // XSS-SAFE: literal
        return;
    }

    const lifetime = new window.AbortController();
    const { signal } = lifetime;
    const els = mountReaderView(container, signal);
    const { content } = els;
    let chapters, session, controls;
    let scrollFrame = null;
    state.els = els;
    state.path = path;
    const appearance = mountAppearance(els, (settings, modeChanged) => {
        state.settings = settings;
        if (chapters && modeChanged) chapters.navigate(state.currentIdx, null, { reload: true });
    });

    // Register before the first await so a slow or failed metadata request
    // has the same teardown guarantees as a fully rendered chapter.
    container._cleanupReader = () => {
        if (signal.aborted) return;
        lifetime.abort();
        if (scrollFrame !== null) cancelAnimationFrame(scrollFrame);
        chapters?.dispose();
        session?.dispose();
        controls?.dispose();
        appearance.dispose();
        resetState();
    };

    let book;
    try {
        book = await getBookInfo(path, signal);
    } catch {
        if (signal.aborted) return;
        appearance.dispose();
        els.title.textContent = '加载失败';
        showRetry(content, '无法加载书籍信息', () => {
            if (!signal.aborted) renderTextReader(container, path, chapterParam, paraParam);
        });
        return;
    }
    if (signal.aborted) return;
    state.book = book;
    const chapterCount = state.chapterCount = book.chapters?.length ?? 0;
    const getCurrentIndex = () => state.currentIdx;
    const getSettings = () => state.settings;
    const isScroll = () => state.settings.readingMode === 'scroll';
    const measure = (detect = false) =>
        measureReadingPosition(content, state.currentIdx, chapterCount, isScroll(), detect);

    session = createReadingSession({
        path, chapterCount, chapterParam, paraParam, content, signal, getCurrentIndex, isScroll,
    });
    setCurrentIdx(session.startIdx);

    function refreshProgress(fraction) {
        updateProgressUI(fraction);
        controls.update(fraction);
    }

    function activate(index, title, initial = false) {
        setCurrentIdx(index);
        els.title.textContent = formatHeaderTitle(title, book.title);
        session.rememberChapter(index, initial);
    }

    chapters = createChapterWindow({
        content, count: chapterCount, getSettings, getCurrentIndex,
        readChapter: (index, requestSignal) => getBookChapter(path, index, book.mod_time, requestSignal),
        onActivate(index, title, initial) {
            activate(index, title, initial);
            refreshProgress(isScroll() ? measure().fraction : 0);
        },
        onError: message => showToast(message, 'error'),
    });
    controls = mountReaderControls({
        container, els, path, signal, chapterCount, chapters, getCurrentIndex, getSettings,
        getProgress: () => measure().fraction,
    });

    content.addEventListener('scroll', () => {
        if (scrollFrame !== null) return;
        scrollFrame = requestAnimationFrame(() => {
            scrollFrame = null;
            const { index, fraction } = measure(true);
            if (isScroll()) {
                if (index !== state.currentIdx) activate(index, book.chapters[index]?.title);
                chapters.bufferOnScroll();
            }
            refreshProgress(fraction);
            session.scheduleSave();
        });
    }, { signal });

    await chapters.navigate(session.startIdx, session.resumePara, { initial: true });
    if (!signal.aborted) session.restoreRemote(chapters.stillInitial, chapters.navigate);
}
