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
    const batch = 120;
    const panel = list.parentElement;
    const title = index => chapters[index].title || '第 ' + (index + 1) + ' 章';
    let matches = null; // Null uses the original order without allocating an index array.
    const count = () => matches?.length ?? chapters.length;
    const original = pos => matches ? matches[pos] : pos;
    let start = 0;
    let end = 0;
    let titles;
    let active = null;
    let opener = null;
    let frame = null;
    let composing = false;

    function makeRows(from, to) {
        const fragment = document.createDocumentFragment();
        for (let pos = from; pos < to; pos++) {
            const index = original(pos);
            const row = document.createElement('button');
            row.className = 'text-reader__drawer-item';
            row.dataset.chapterIndex = index;
            row.dataset.ordinal = index + 1;
            row.textContent = title(index);
            fragment.append(row);
        }
        return fragment;
    }

    function edgeButton(text, direction) {
        const button = document.createElement('button');
        button.className = 'toc-expand';
        button.textContent = text;
        button.addEventListener('click', () => extend(direction, true));
        return button;
    }
    const previous = edgeButton('加载之前的章节', -1);
    const next = edgeButton('加载后续章节', 1);

    function mark() {
        active?.classList.remove('text-reader__drawer-item--active');
        active?.removeAttribute('aria-current');
        active = list.querySelector('[data-chapter-index="' + state.currentIdx + '"]');
        active?.classList.add('text-reader__drawer-item--active');
        active?.setAttribute('aria-current', 'true');
    }

    function slice(center) {
        start = Math.max(0, Math.min(center - batch / 2, count() - batch));
        end = Math.min(count(), start + batch);
        list.replaceChildren(makeRows(start, end));
        if (start > 0) list.prepend(previous);
        if (end < count()) list.append(next);
        mark();
    }

    // Grow only as readers scroll. Keep the same visible chapter when
    // prepending variable-height titles. Buttons also support keyboard use.
    function extend(direction, focus) {
        const above = direction < 0;
        if (above ? !start : end >= count()) return;
        const old = above ? previous.nextElementSibling : next.previousElementSibling;
        const top = above ? old.getBoundingClientRect().top : 0;
        if (above) {
            const from = Math.max(0, start - batch);
            previous.after(makeRows(from, start));
            start = from;
            if (!start) previous.remove();
            panel.scrollTop += old.getBoundingClientRect().top - top;
        } else {
            const to = Math.min(count(), end + batch);
            next.before(makeRows(end, to));
            end = to;
            if (end === count()) next.remove();
        }
        if (!active) mark();
        if (focus) (above ? old.previousElementSibling : old.nextElementSibling)?.focus();
    }

    function growAtEdge() {
        if (!panel.clientHeight || drawerEl.classList.contains('text-reader__drawer--hidden')) return;
        if (panel.scrollTop < 120) extend(-1, false);
        else if (panel.scrollTop + panel.clientHeight >= panel.scrollHeight - 120) extend(1, false);
    }
    panel.addEventListener('scroll', growAtEdge, { passive: true });

    function filter() {
        const query = input.value.trim().toLowerCase();
        if (!query) matches = null;
        else if (/^\d+$/.test(query)) {
            const index = Number(query) - 1;
            matches = index >= 0 && index < chapters.length ? [index] : [];
        } else {
            titles ??= chapters.map((_, index) => title(index).toLowerCase());
            matches = [];
            titles.forEach((text, index) => { if (text.includes(query)) matches.push(index); });
        }
        slice(query ? 0 : state.currentIdx);
        status.textContent = query
            ? (count() ? '找到 ' + count() + ' 章' : '没有匹配章节')
            : '共 ' + chapters.length + ' 章';
        if (query) panel.scrollTop = 0;
        else reveal();
    }

    function reveal() {
        if (drawerEl.classList.contains('text-reader__drawer--hidden')) return;
        if (!active && !matches && state.currentIdx < chapters.length) slice(state.currentIdx);
        active?.scrollIntoView({ block: 'center' });
    }

    function highlightCurrent() {
        mark();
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
            if (count()) {
                onNavigate(original(0));
                closeDrawer();
            }
        }
    });
    list.addEventListener('click', e => {
        const row = e.target.closest('[data-chapter-index]');
        if (!row) return;
        onNavigate(Number(row.dataset.chapterIndex));
        closeDrawer();
    });
    if (chapters.length <= batch) filter();
    else status.textContent = '共 ' + chapters.length + ' 章';
    const unsubscribe = on(EVT.CHAPTER_CHANGED, highlightCurrent);
    return {
        openDrawer, closeDrawer, toggleDrawer, highlightCurrent,
        setBookmarkCount(n) {
            tabs.querySelector('[data-bm-count]').textContent = String(n);
        },
        dispose() {
            panel.removeEventListener('scroll', growAtEdge);
            unsubscribe();
            detach();
        },
    };
}
