// Reader input and chrome. Commands target the supplied chapter window.
import { showToast } from './toast.js';
import * as readerPrefs from './readerPrefs.js';
import { renderToc } from './toc.js';
import { renderBookmarks } from './bookmarks.js';
import { renderAutoscroll } from './autoscroll.js';
import { renderSettings } from './reader-settings.js';
import { renderScrubber, progressToChapterIndex } from './readerScrubber.js';
import { renderPageTurn } from './pageTurn.js';

// Pure helper: click-region ratio for the content hotzone. Returns the
// fraction (0..1) of clientX across rect.width. Guarded against zero-width
// (jsdom returns all-zero rects with no layout). Exported for unit testing.
export function hotzoneRatio(clientX, rect) {
    const w = (rect && rect.width) || 0;
    if (w <= 0) return 0.5;
    const left = (rect && rect.left) || 0;
    return Math.min(1, Math.max(0, (clientX - left) / w));
}

function mountDrawer(els, path, signal, onNavigate) {
    const tocApi = renderToc({ drawerEl: els.drawer, onNavigate });
    const bookmarksPanel = document.createElement('div');
    bookmarksPanel.className = 'text-reader__tab-panel text-reader__tab-panel--hidden';
    els.drawer.appendChild(bookmarksPanel);
    const bookmarksApi = renderBookmarks({
        drawerEl: els.drawer,
        panelEl: bookmarksPanel,
        onNavigate,
    });
    const tocPanel = els.drawer.querySelector('.text-reader__tab-panel');
    const bookmarksTabBtn = els.drawer.querySelector('.text-reader__tab[data-tab="bookmarks"]');
    const tocTabBtn = els.drawer.querySelector('.text-reader__tab[data-tab="toc"]');
    bookmarksTabBtn?.addEventListener('click', () => {
        tocPanel?.classList.add('text-reader__tab-panel--hidden');
        bookmarksPanel.classList.remove('text-reader__tab-panel--hidden');
        bookmarksApi.refresh();
    }, { signal });
    tocTabBtn?.addEventListener('click', () => {
        bookmarksPanel.classList.add('text-reader__tab-panel--hidden');
        tocPanel?.classList.remove('text-reader__tab-panel--hidden');
    }, { signal });

    function syncBookmarkCount() {
        tocApi.setBookmarkCount?.(readerPrefs.getBookmarks(path).length);
    }
    const unsubBms = readerPrefs.subscribe((e) => {
        if (e.detail?.type !== 'bookmarks') return;
        syncBookmarkCount();
        const activeTab = els.drawer.querySelector('.text-reader__tab--active')?.dataset.tab;
        if (activeTab === 'bookmarks') bookmarksApi.refresh();
    });

    function addBookmark(e) {
        const btn = e.target && typeof e.target.closest === 'function'
            ? e.target.closest('.text-reader__para-bookmark')
            : null;
        if (!btn || !els.content.contains(btn)) return;
        e.stopPropagation();
        const p = btn.closest('p.text-reader__p');
        const sec = btn.closest('section.text-reader__chapter-section');
        if (!p || !sec) return;
        const chIdx = Number(sec.dataset.chapterIndex || 0);
        const idx = Number(p.dataset.paraIndex || 0);
        const rawText = (p.firstChild && p.firstChild.nodeType === 3) ? p.firstChild.nodeValue : p.textContent;
        const ok = readerPrefs.addBookmark({
            bookPath: path,
            chapterIndex: chIdx,
            paragraphIndex: idx,
            preview: (rawText || '').slice(0, 30),
            createdAt: Date.now(),
        });
        showToast(ok ? '已添加书签' : '已存在书签', ok ? 'success' : 'info');
        syncBookmarkCount();
    }
    syncBookmarkCount();
    els.toc.addEventListener('click', () => tocApi.toggleDrawer(), { signal });
    els.content.addEventListener('click', addBookmark, { signal });
    return {
        close: tocApi.closeDrawer,
        dispose() {
            unsubBms();
            tocApi.dispose();
            bookmarksApi.dispose();
        },
    };
}

function mountHeader(els, signal, settingsApi, autoscrollApi) {
    const settingsBtn = document.createElement('button');
    settingsBtn.className = 'text-reader__icon-btn';
    settingsBtn.type = 'button';
    settingsBtn.ariaLabel = '阅读设置';
    settingsBtn.textContent = 'Aa';
    settingsBtn.addEventListener('click', () => settingsApi.open(), { signal });
    const scrollBtn = document.createElement('button');
    scrollBtn.className = 'text-reader__icon-btn';
    scrollBtn.type = 'button';
    scrollBtn.ariaLabel = '自动滚动';
    // XSS-SAFE: pure-literal dual-span icon markup (hidden-toggle pattern)
    scrollBtn.innerHTML = '<span data-icon="play"><svg viewBox="0 0 24 24" width="14" height="14" fill="currentColor" stroke="none" aria-hidden="true"><path d="M8 5v14l11-7z"/></svg></span><span data-icon="pause" hidden><svg viewBox="0 0 24 24" width="14" height="14" fill="currentColor" stroke="none" aria-hidden="true"><rect x="6" y="5" width="4" height="14"/><rect x="14" y="5" width="4" height="14"/></svg></span>';
    scrollBtn.addEventListener('click', () => autoscrollApi.toggle(), { signal });
    const headerRight = document.createElement('div');
    headerRight.className = 'text-reader__header-actions';
    headerRight.appendChild(settingsBtn);
    headerRight.appendChild(scrollBtn);
    els.header.appendChild(headerRight);
}

export function mountReaderControls({
    container, els, path, signal, chapterCount, chapters, getCurrentIndex, getSettings, getProgress,
}) {
    const isScroll = () => getSettings().readingMode === 'scroll';
    const drawer = mountDrawer(els, path, signal, onNavigate);
    const settingsApi = renderSettings(container);
    const autoscrollApi = renderAutoscroll({
        panelEl: els.autoscrollPanel,
        playBtn: els.autoscrollPlay,
        minusBtn: els.autoscrollMinus,
        plusBtn: els.autoscrollPlus,
        speedValEl: els.autoscrollSpeedVal,
    });

    mountHeader(els, signal, settingsApi, autoscrollApi);
    const scrubberApi = renderScrubber({
        containerEl: els.progress,
        getProgress,
        onSeekStart: () => { if (autoscrollApi) autoscrollApi.stop(); },
        onSeek: (p) => {
            // 分章模式:拖动实时滚动本章内容
            if (!isScroll()) {
                const maxScroll = Math.max(0, els.content.scrollHeight - els.content.clientHeight);
                els.content.scrollTop = p * maxScroll;
            }
            // 滚动模式:纯本地预览,renderScrubber 内部已更新 thumb/label
        },
        onSeekEnd: (p) => {
            // 分章模式已在 onSeek 实时滚动,无需跳章;滚动模式松手跳章
            if (!isScroll()) return;
            const targetIdx = progressToChapterIndex(p, chapterCount || 1);
            onNavigate(targetIdx);
        },
        formatLabel: (p, dragging) => {
            const cc = chapterCount || 1;

            const pct = Math.round(p * 100);
            if (isScroll()) {
                const targetIdx = progressToChapterIndex(p, cc);
                if (dragging) return `将跳到第 ${targetIdx + 1} 章`;
                return `第 ${getCurrentIndex() + 1} / ${cc} 章 (${pct}%)`;
            }
            // 分章模式:章内百分比
            return `第 ${getCurrentIndex() + 1} / ${cc} 章 · 本章 ${pct}%`;
        },
    });

    const pageTurn = renderPageTurn({
        contentEl: els.content,
        getStyle: () => isScroll() ? 'NONE' : getSettings().pageTurnStyle,
        loadChapterSection: chapters.prepareTurn,
        onCommit: chapters.commitTurn,
        onCancel: chapters.cancelTurn,
        getCurrentIdx: getCurrentIndex,
        getChapterCount: () => chapterCount,
    });

    async function onNavigate(index, paragraph) {
        if (await chapters.navigate(index, paragraph) && !signal.aborted) drawer.close();
    }

    function turn(direction, from = getCurrentIndex()) {
        if (signal.aborted) return;
        const target = from + (direction === 'next' ? 1 : -1);
        if (target < 0 || target >= chapterCount) {
            showToast(direction === 'next' ? '已经是最后一章了' : '已经是第一章了', 'info');
        } else if (isScroll()) {
            onNavigate(target);
        } else {
            pageTurn.turnTo(direction);
        }
    }

    const excluded = 'button, img, a, dialog, .text-reader__drawer';
    function hotzone(event) {
        if (isScroll() || event.target.closest(excluded)) return null;
        const ratio = hotzoneRatio(event.clientX, els.content.getBoundingClientRect());
        if (ratio < 0.20) return 'prev';
        if (ratio > 0.80) return 'next';
        return null;
    }

    let cursorFrame = null;
    els.content.addEventListener('mousemove', event => {
        if (cursorFrame !== null) return;
        cursorFrame = requestAnimationFrame(() => {
            cursorFrame = null;
            els.content.style.cursor = hotzone(event) ? 'pointer' : 'default';
        });
    }, { signal });
    els.content.addEventListener('click', event => {
        const end = event.target.closest('.text-reader__chapter-end');
        if (end) {
            turn('next', Number(end.closest('section').dataset.chapterIndex));
            return;
        }
        if (window.getSelection()?.toString().trim()) return;
        const direction = hotzone(event);
        if (direction) turn(direction);
    }, { signal });
    els.prev.addEventListener('click', () => turn('prev'), { signal });
    els.next.addEventListener('click', () => turn('next'), { signal });
    document.addEventListener('visibilitychange', () => {
        if (document.hidden) autoscrollApi.stop();
    }, { signal });

    return {
        update: scrubberApi.update,
        dispose() {
            if (cursorFrame !== null) cancelAnimationFrame(cursorFrame);
            drawer.dispose();
            autoscrollApi.dispose();
            settingsApi.dispose();
            scrubberApi.dispose();
            pageTurn.dispose();
        },
    };
}
