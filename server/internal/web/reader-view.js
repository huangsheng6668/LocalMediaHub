// Reader DOM construction. Text and titles from the library are always plain text.
export function mountReaderView(container, signal) {
    // XSS-SAFE: pure-literal skeleton; book content rendered via textContent / DOM API
    container.innerHTML = `
        <div class="text-reader">
            <div class="text-reader__progress-track"><div class="text-reader__progress-bar"></div></div>
            <header class="text-reader__header">
                <button class="text-reader__back" type="button" aria-label="返回">←</button>
                <span class="text-reader__title">加载中...</span>
            </header>
            <div class="text-reader__content" tabindex="0">正在加载书籍信息...</div>
            <footer class="text-reader__footer">
                <button class="text-reader__prev" type="button">上一章</button>
                <span class="text-reader__progress">-</span>
                <button class="text-reader__next text-reader__next--primary" type="button">下一章</button>
                <button class="text-reader__toc" type="button">目录</button>
            </footer>
        </div>
        <div class="text-reader__drawer text-reader__drawer--hidden" aria-hidden="true"></div>
        <div class="text-reader__autoscroll-panel text-reader__autoscroll-panel--hidden" id="autoscroll-panel">
            <button class="autoscroll-panel-btn" id="autoscroll-panel-play" aria-label="播放/暂停" title="播放/暂停"><span data-icon="pause"><svg viewBox="0 0 24 24" width="14" height="14" fill="currentColor" stroke="none" aria-hidden="true"><rect x="6" y="5" width="4" height="14"/><rect x="14" y="5" width="4" height="14"/></svg></span><span data-icon="play" hidden><svg viewBox="0 0 24 24" width="14" height="14" fill="currentColor" stroke="none" aria-hidden="true"><path d="M8 5v14l11-7z"/></svg></span></button>
            <button class="autoscroll-panel-btn" id="autoscroll-panel-minus" title="减速" aria-label="减速">-</button>
            <span class="autoscroll-panel-text">速度: <span id="autoscroll-val-speed">5</span></span>
            <button class="autoscroll-panel-btn" id="autoscroll-panel-plus" title="加速" aria-label="加速">+</button>
        </div>
    `;

    const els = bindEls(container);
    els.back.addEventListener('click', () => {
        if (window.history.length > 1) window.history.back();
        else window.location.hash = '#/dashboard';
    }, { signal });
    return els;
}

function bindEls(root) {
    return {
        back: root.querySelector('.text-reader__back'),
        header: root.querySelector('.text-reader__header'),
        title: root.querySelector('.text-reader__title'),
        content: root.querySelector('.text-reader__content'),
        prev: root.querySelector('.text-reader__prev'),
        next: root.querySelector('.text-reader__next'),
        toc: root.querySelector('.text-reader__toc'),
        progress: root.querySelector('.text-reader__progress'),
        progressBar: root.querySelector('.text-reader__progress-bar'),
        drawer: root.querySelector('.text-reader__drawer'),
        autoscrollPanel: root.querySelector('#autoscroll-panel'),
        autoscrollPlay: root.querySelector('#autoscroll-panel-play'),
        autoscrollMinus: root.querySelector('#autoscroll-panel-minus'),
        autoscrollPlus: root.querySelector('#autoscroll-panel-plus'),
        autoscrollSpeedVal: root.querySelector('#autoscroll-val-speed'),
    };
}

export function showRetry(content, message, retry) {
    const notice = document.createElement('div');
    notice.className = 'reader-load-error';
    notice.setAttribute('role', 'status');
    notice.textContent = message;
    const button = document.createElement('button');
    button.type = 'button';
    button.className = 'btn btn-primary';
    button.textContent = '重试';
    button.addEventListener('click', () => {
        button.disabled = true;
        retry();
    });
    notice.append(button);
    content.replaceChildren(notice);
}

// Pure helper: format reader header title, deduplicating when chapter title matches book title.
export function formatHeaderTitle(chapterTitle, bookTitle) {
    const chTitle = (chapterTitle || '').trim();
    const bkTitle = (bookTitle || '').trim();
    if (!chTitle || chTitle === bkTitle) {
        return bkTitle || chTitle;
    } else if (!bkTitle) {
        return chTitle;
    } else {
        return `${chTitle} — ${bkTitle}`;
    }
}

// Converts an old-style chapter.content string into the block array shape.
function blocksFromLegacyContent(content) {
    return (content || '').split('\n\n').filter(p => p.trim()).map(p => ({ type: 'text', value: p }));
}

// Paragraph indexes stay aligned with the book's blocks, including EPUB images.
export function renderChapterSection(chapter, chIdx, prefs) {
    const chapterTitle = chapter.title;
    const indent = prefs.firstLineIndent ? 'indent-on' : 'indent-off';
    const gap = prefs.paragraphSpacing ? 'gap-on' : 'gap-off';
    const section = document.createElement('section');
    section.className = 'text-reader__chapter-section';
    section.dataset.chapterIndex = String(chIdx);
    if (chIdx > 0 && prefs.readingMode === 'scroll') {
        const hr = document.createElement('hr');
        hr.className = 'text-reader__chapter-divider';
        section.appendChild(hr);
    }
    if (chapterTitle) {
        const h = document.createElement('h2');
        h.className = 'text-reader__chapter-title';
        h.textContent = chapterTitle;
        section.appendChild(h);
    }
    const list = chapter.blocks || blocksFromLegacyContent(chapter.content);
    // 排除以标点/空白开头的段落：破折号、引号（中英文）、书名号等。
    // 否则 ::first-letter 会把引号/书名号放大，造成首字下沉错位。
    // 同时排除元数据行（作者/书名/来源等）及短行（< 25 字符）。
    const dropCapIdx = list.findIndex(b => b && b.type === 'text' &&
        typeof b.value === 'string' && b.value.trim().length >= 25 &&
        !/^[—…\-\s"“”‘’《〈（(【]/.test(b.value.trim()) &&
        !/^(作\s*者|书\s*名|来\s*源|字\s*数|简\s*介|编\s*辑|翻\s*译|出\s*版|内\s*容\s*简\s*介)[：:]/.test(b.value.trim()));
    list.forEach((block, idx) => {
        if (block && block.type === 'image') {
            const img = document.createElement('img');
            img.className = 'text-reader__image';
            img.loading = 'lazy';
            if (block.src) img.src = block.src;
            else img.alt = '[本图片无法显示]';
            section.appendChild(img);
            return;
        }
        const text = (block && typeof block.value === 'string') ? block.value : '';
        // TXT chapters can include the heading again as block zero.
        // Keep the other paragraph indexes unchanged for saved bookmarks.
        if (idx === 0 && chapterTitle && text.trim() === chapterTitle.trim() && list.length > 1) return;
        const p = document.createElement('p');
        p.textContent = text;
        p.dataset.blockIndex = String(idx);
        p.dataset.paraIndex = String(idx);
        const dropcap = (idx === dropCapIdx) ? 'text-reader__p--dropcap' : '';
        p.className = `text-reader__p ${indent} ${gap} ${dropcap}`.trim();
        const btn = document.createElement('button');
        btn.className = 'text-reader__para-bookmark';
        btn.type = 'button';
        btn.textContent = '+';
        btn.title = '添加书签';
        p.appendChild(btn);
        section.appendChild(p);
    });
    const end = document.createElement('div');
    end.className = 'text-reader__chapter-end';
    end.textContent = '❖';
    end.title = '下一章';
    section.appendChild(end);
    return section;
}
