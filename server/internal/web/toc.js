// The directory owns the search and chapter list. Bookmarks use a separate
// panel in textReader.js and keep their original chapter and paragraph IDs.
import { state } from './reader-state.js';
import { on, EVT } from './bus.js';

export function renderToc({ drawerEl, onNavigate }) {
    // XSS-SAFE: fixed controls. All chapter titles are assigned via textContent.
    drawerEl.innerHTML = `
        <div class="text-reader__tabs">
            <button class="text-reader__tab text-reader__tab--active" data-tab="toc" aria-pressed="true">目录</button>
            <button class="text-reader__tab" data-tab="bookmarks" aria-pressed="false">书签 (<span data-bm-count>0</span>)</button>
            <button class="text-reader__drawer-close" aria-label="关闭目录">✕</button>
        </div>
        <div class="text-reader__tab-panel">
            <div class="toc-search">
                <input type="search" aria-label="搜索章节" placeholder="搜索章名或输入章号" enterkeyhint="go">
                <div><span role="status"></span><button type="button">定位当前章</button></div>
            </div>
            <div class="toc-list"></div>
        </div>`;
    const list = drawerEl.querySelector('.toc-list');
    const input = drawerEl.querySelector('input');
    const status = drawerEl.querySelector('[role=status]');
    const tabs = drawerEl.querySelector('.text-reader__tabs');
    const chapters = state.book?.chapters || [];
    const rows = chapters.map((chapter, index) => {
        const row = document.createElement('button');
        row.className = 'text-reader__drawer-item';
        row.dataset.chapterIndex = String(index);
        row.textContent = chapter.title || '第 ' + (index + 1) + ' 章';
        row.dataset.ordinal = index + 1;
        return row;
    });
    const titles = rows.map(row => row.textContent.toLowerCase());
    let active = null;
    let first = null;
    let opener = null;
    let frame = null;
    let composing = false;

    // Only attach matching rows. The original index never depends on the
    // filtered list, even for duplicate titles and numbered prefaces.
    function filter() {
        const query = input.value.trim().toLowerCase();
        const numeric = /^\d+$/.test(query);
        const matches = query ? rows.filter((row, i) => numeric
            ? i + 1 === Number(query) : titles[i].includes(query)) : rows;
        first = matches[0];
        const fragment = document.createDocumentFragment();
        for (const row of matches) fragment.append(row);
        list.replaceChildren(fragment);
        status.textContent = query
            ? (matches.length ? '找到 ' + matches.length + ' 章' : '没有匹配章节')
            : '共 ' + rows.length + ' 章';
    }

    function reveal() {
        if (!active || !list.contains(active) || drawerEl.classList.contains('text-reader__drawer--hidden')) return;
        active.scrollIntoView({ block: 'center' });
    }

    function highlightCurrent() {
        active?.classList.remove('text-reader__drawer-item--active');
        active?.removeAttribute('aria-current');
        active = rows[state.currentIdx];
        active?.classList.add('text-reader__drawer-item--active');
        active?.setAttribute('aria-current', 'true');
        reveal();
    }

    function openDrawer() {
        if (!drawerEl.classList.contains('text-reader__drawer--hidden')) return;
        opener = document.activeElement;
        drawerEl.classList.remove('text-reader__drawer--hidden');
        drawerEl.setAttribute('aria-hidden', 'false');
        tabs.querySelector('.text-reader__tab--active')?.focus({ preventScroll: true });
        reveal();
        frame = requestAnimationFrame(() => {
            frame = null;
            document.addEventListener('click', outside, true);
        });
    }

    function detach() {
        if (frame !== null) cancelAnimationFrame(frame);
        frame = null;
        document.removeEventListener('click', outside, true);
    }

    function closeDrawer() {
        if (drawerEl.contains(document.activeElement)) opener?.focus({ preventScroll: true });
        drawerEl.classList.add('text-reader__drawer--hidden');
        drawerEl.setAttribute('aria-hidden', 'true');
        detach();
    }

    function outside(e) {
        if (!drawerEl.contains(e.target) && !e.target.closest?.('.text-reader__toc')) closeDrawer();
    }

    function toggleDrawer() {
        if (drawerEl.classList.contains('text-reader__drawer--hidden')) openDrawer();
        else closeDrawer();
    }

    tabs.addEventListener('click', e => {
        const tab = e.target.closest('[data-tab]');
        if (!tab) return;
        for (const item of tabs.querySelectorAll('[data-tab]')) {
            item.classList.toggle('text-reader__tab--active', item === tab);
            item.setAttribute('aria-pressed', String(item === tab));
        }
        if (tab.dataset.tab === 'toc') reveal();
    });
    drawerEl.querySelector('.text-reader__drawer-close').addEventListener('click', closeDrawer);
    input.addEventListener('compositionstart', () => { composing = true; });
    input.addEventListener('compositionend', () => { composing = false; filter(); });
    input.addEventListener('input', () => { if (!composing) filter(); });
    drawerEl.querySelector('.toc-search button').addEventListener('click', () => {
        if (input.value) { input.value = ''; filter(); }
        reveal();
        active?.focus({ preventScroll: true });
    });
    drawerEl.addEventListener('keydown', e => {
        if (e.isComposing || composing) return;
        if (e.key === 'Escape') {
            e.preventDefault();
            e.stopPropagation();
            if (e.target === input && input.value) { input.value = ''; filter(); }
            else closeDrawer();
        } else if (e.target === input && e.key === 'Enter' && input.value.trim()) {
            e.preventDefault();
            first?.click();
        }
    });
    list.addEventListener('click', e => {
        const row = e.target.closest('[data-chapter-index]');
        if (!row) return;
        onNavigate(Number(row.dataset.chapterIndex));
        closeDrawer();
    });
    filter();
    highlightCurrent();
    const unsubscribe = on(EVT.CHAPTER_CHANGED, highlightCurrent);
    return {
        openDrawer, closeDrawer, toggleDrawer, highlightCurrent,
        setBookmarkCount(n) {
            tabs.querySelector('[data-bm-count]').textContent = String(n);
        },
        dispose() {
            unsubscribe();
            detach();
        },
    };
}
