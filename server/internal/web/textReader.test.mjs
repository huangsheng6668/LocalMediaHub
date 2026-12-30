import { test } from 'node:test';
import assert from 'node:assert/strict';
import { setupJsdom, teardownJsdom, mockBook } from './_snapshot-helpers.mjs';
import { state } from './reader-state.js';

function installEnv({ book = mockBook, chapter = null } = {}) {
    global.sessionStorage = global.sessionStorage || {
        _s: {},
        getItem(k) { return k in this._s ? this._s[k] : null; },
        setItem(k, v) { this._s[k] = String(v); },
        removeItem(k) { delete this._s[k]; },
    };
    window.matchMedia = window.matchMedia || (() => ({
        matches: false,
        addEventListener() {},
        removeEventListener() {},
        addListener() {},
        removeListener() {},
    }));
    global.fetch = async (url) => {
        if (url.includes('/books/info')) {
            return { ok: true, status: 200, json: async () => book };
        }
        if (url.includes('/books/chapter')) {
            const ch = chapter || {
                title: '第一章 开端',
                blocks: [
                    { type: 'text', value: '这是一段超过二十五个字符的默认正文内容，用于测试阅读器正常渲染逻辑。' },
                ],
            };
            return { ok: true, status: 200, json: async () => ch };
        }
        return { ok: false, status: 404 };
    };
}

function viewContainer() {
    let el = document.getElementById('view-reader');
    if (!el) {
        el = document.createElement('div');
        el.id = 'view-reader';
        document.body.appendChild(el);
    }
    return el;
}

// ============================================================================
// 1. formatHeaderTitle pure helper tests
// ============================================================================

test('formatHeaderTitle: deduplicates when chapter.title === book.title', async () => {
    setupJsdom();
    try {
        installEnv();
        const { formatHeaderTitle } = await import('./textReader.js');
        assert.equal(formatHeaderTitle('斗破苍穹.txt', '斗破苍穹.txt'), '斗破苍穹.txt');
        assert.equal(formatHeaderTitle(' 凡人修仙传 ', '凡人修仙传'), '凡人修仙传');
    } finally {
        delete global.fetch;
        teardownJsdom();
    }
});

test('formatHeaderTitle: displays single title when chapter or book title is empty', async () => {
    setupJsdom();
    try {
        installEnv();
        const { formatHeaderTitle } = await import('./textReader.js');
        assert.equal(formatHeaderTitle('', '西游记'), '西游记');
        assert.equal(formatHeaderTitle('   ', '西游记'), '西游记');
        assert.equal(formatHeaderTitle('第一回', ''), '第一回');
        assert.equal(formatHeaderTitle('第一回', '   '), '第一回');
        assert.equal(formatHeaderTitle(null, '西游记'), '西游记');
        assert.equal(formatHeaderTitle('第一回', null), '第一回');
    } finally {
        delete global.fetch;
        teardownJsdom();
    }
});

test('formatHeaderTitle: combines titles when different', async () => {
    setupJsdom();
    try {
        installEnv();
        const { formatHeaderTitle } = await import('./textReader.js');
        assert.equal(formatHeaderTitle('第一回 灵根育孕源流出', '西游记'), '第一回 灵根育孕源流出 — 西游记');
        assert.equal(formatHeaderTitle('  第二回  ', '  西游记  '), '第二回 — 西游记');
    } finally {
        delete global.fetch;
        teardownJsdom();
    }
});

// ============================================================================
// 2. DOM integration tests: header title deduplication
// ============================================================================

test('renderTextReader: deduplicates header title in DOM when chapter.title === book.title', async () => {
    setupJsdom();
    try {
        const sameTitleBook = {
            title: '无分卷小说.txt',
            path: '/test/single.txt',
            format: 'txt',
            chapters: [{ title: '无分卷小说.txt', index: 0 }],
        };
        const sameTitleChapter = {
            title: '无分卷小说.txt',
            blocks: [
                { type: 'text', value: '这是一段超过二十五个字符的正常正文叙述段落，用于验证阅读器界面标题。' },
            ],
        };
        installEnv({ book: sameTitleBook, chapter: sameTitleChapter });
        const { renderTextReader } = await import('./textReader.js');
        await renderTextReader(viewContainer(), sameTitleBook.path, 0);
        await new Promise((r) => setTimeout(r, 50));

        const titleEl = document.querySelector('.text-reader__title');
        assert.ok(titleEl, 'Title element exists');
        assert.equal(titleEl.textContent, '无分卷小说.txt');
    } finally {
        delete global.fetch;
        teardownJsdom();
    }
});

test('renderTextReader: shows chapter — book title when chapter.title differs from book.title', async () => {
    setupJsdom();
    try {
        const book = {
            title: '三国演义',
            path: '/test/sanguo.txt',
            format: 'txt',
            chapters: [{ title: '第一回 宴桃园豪杰三结义', index: 0 }],
        };
        const chapter = {
            title: '第一回 宴桃园豪杰三结义',
            blocks: [
                { type: 'text', value: '滚滚长江东逝水，浪花淘尽英雄。是非成败转头空，青山依旧在，几度夕阳红。' },
            ],
        };
        installEnv({ book, chapter });
        const { renderTextReader } = await import('./textReader.js');
        await renderTextReader(viewContainer(), book.path, 0);
        await new Promise((r) => setTimeout(r, 50));

        const titleEl = document.querySelector('.text-reader__title');
        assert.ok(titleEl, 'Title element exists');
        assert.equal(titleEl.textContent, '第一回 宴桃园豪杰三结义 — 三国演义');
    } finally {
        delete global.fetch;
        teardownJsdom();
    }
});

// ============================================================================
// 3. DOM integration tests: dropcap metadata and short lines exclusion
// ============================================================================

test('renderTextReader: dropcap skips metadata paragraphs and short lines (< 25 chars)', async () => {
    setupJsdom();
    try {
        const book = {
            title: '测试名著',
            path: '/test/book.txt',
            format: 'txt',
            chapters: [{ title: '第一章 序幕', index: 0 }],
        };
        const chapter = {
            title: '第一章 序幕',
            blocks: [
                // 1. 元数据段落（均应被排除）
                { type: 'text', value: '作者：著名作家张三' },
                { type: 'text', value: '书名：测试名著大全' },
                { type: 'text', value: '来 源：某某网络文学平台发布' },
                { type: 'text', value: '字数：一百二十万字整' },
                { type: 'text', value: '简介：这是一个跌宕起伏波澜壮阔的传奇冒险故事。' },
                { type: 'text', value: '编辑：王五' },
                { type: 'text', value: '翻译：李四' },
                { type: 'text', value: '出版：人民文学出版社二零二六年版' },
                { type: 'text', value: '内容简介：关于一段波澜壮阔的史诗级幻想世界冒险传说。' },
                // 2. 短行段落（< 25 字符，应被排除）
                { type: 'text', value: '短行第一行。' },
                { type: 'text', value: '这是只有二十四个字的短段落，长度未达标不能下沉。' }, // 24 chars
                // 3. 标点/引号开头段落（哪怕 >= 25 字符，也应排除以防放大标点）
                { type: 'text', value: '“这是带有中文双引号开头的正文对话段落，长度明显超过了二十五个字符限制。”' },
                { type: 'text', value: '《这是一段以书名号开头的引用说明文字，长度同样超过了二十五个字符限制。》' },
                // 4. 首个符合条件的叙述正文段落（>= 25 字符，无标点/元数据前缀）
                { type: 'text', value: '那是很久以前的一个清晨，晨曦穿透了薄雾洒在古老的大地上，少年背着行囊踏上了漫长的征途。' },
                // 5. 后续正文段落（不应重复应用 dropcap）
                { type: 'text', value: '沿着蜿蜒曲折的山路一直往前走，前方就是传说中危机四伏但充满机缘的迷雾森林。' },
            ],
        };
        installEnv({ book, chapter });
        const { renderTextReader } = await import('./textReader.js');
        await renderTextReader(viewContainer(), book.path, 0);
        await new Promise((r) => setTimeout(r, 50));

        const paragraphs = document.querySelectorAll('.text-reader__p');
        assert.equal(paragraphs.length, 15, 'All 15 blocks rendered as paragraphs');

        // Verify metadata lines do NOT have dropcap
        for (let i = 0; i < 9; i++) {
            assert.ok(
                !paragraphs[i].classList.contains('text-reader__p--dropcap'),
                `Metadata paragraph ${i} (${chapter.blocks[i].value}) should NOT have dropcap`
            );
        }

        // Verify short lines do NOT have dropcap
        assert.ok(!paragraphs[9].classList.contains('text-reader__p--dropcap'), 'Short line 9 should NOT have dropcap');
        assert.ok(!paragraphs[10].classList.contains('text-reader__p--dropcap'), 'Short line 10 should NOT have dropcap');

        // Verify punctuation-prefixed lines do NOT have dropcap
        assert.ok(!paragraphs[11].classList.contains('text-reader__p--dropcap'), 'Quote-prefixed line 11 should NOT have dropcap');
        assert.ok(!paragraphs[12].classList.contains('text-reader__p--dropcap'), 'Booktitle-prefixed line 12 should NOT have dropcap');

        // Verify the first qualifying narrative paragraph DOES have dropcap
        assert.ok(
            paragraphs[13].classList.contains('text-reader__p--dropcap'),
            'First qualifying narrative paragraph (idx 13) MUST have text-reader__p--dropcap'
        );

        // Verify subsequent narrative paragraphs do NOT have dropcap
        assert.ok(
            !paragraphs[14].classList.contains('text-reader__p--dropcap'),
            'Subsequent narrative paragraph (idx 14) should NOT have dropcap'
        );
    } finally {
        delete global.fetch;
        teardownJsdom();
    }
});

// ============================================================================
// 4. resolveResume pure helper tests
// NOTE: textReader.js must be dynamically imported AFTER setupJsdom() — its
// import graph (api.js -> state.js) reads localStorage at module-eval time.
// ============================================================================

test('resolveResume: explicit chapter param wins over saved progress', async () => {
    setupJsdom();
    try {
        installEnv();
        const { resolveResume } = await import('./textReader.js');
        const r = resolveResume({
            chapterParam: '0',
            paraParam: null,
            saved: { chapterIndex: 2, paraIndex: 5 },
            chapterCount: 10,
        });
        assert.equal(r.startIdx, 0);
        assert.equal(r.resumePara, null); // URL 只指定章 → 章顶，不套用存档段落
    } finally {
        delete global.fetch;
        teardownJsdom();
    }
});

test('resolveResume: URL para param applies', async () => {
    setupJsdom();
    try {
        installEnv();
        const { resolveResume } = await import('./textReader.js');
        const r = resolveResume({
            chapterParam: '1',
            paraParam: '3',
            saved: null,
            chapterCount: 10,
        });
        assert.equal(r.startIdx, 1);
        assert.equal(r.resumePara, 3);
    } finally {
        delete global.fetch;
        teardownJsdom();
    }
});

test('resolveResume: saved progress restores chapter and paragraph', async () => {
    setupJsdom();
    try {
        installEnv();
        const { resolveResume } = await import('./textReader.js');
        const r = resolveResume({
            chapterParam: null,
            paraParam: null,
            saved: { chapterIndex: 4, paraIndex: 7 },
            chapterCount: 10,
        });
        assert.equal(r.startIdx, 4);
        assert.equal(r.resumePara, 7);
    } finally {
        delete global.fetch;
        teardownJsdom();
    }
});

test('resolveResume: legacy payload without paraIndex → chapter only', async () => {
    setupJsdom();
    try {
        installEnv();
        const { resolveResume } = await import('./textReader.js');
        const r = resolveResume({
            chapterParam: null,
            paraParam: null,
            saved: { chapterIndex: 4 },
            chapterCount: 10,
        });
        assert.equal(r.startIdx, 4);
        assert.equal(r.resumePara, null);
    } finally {
        delete global.fetch;
        teardownJsdom();
    }
});

test('resolveResume: clamps out-of-range chapter', async () => {
    setupJsdom();
    try {
        installEnv();
        const { resolveResume } = await import('./textReader.js');
        const r = resolveResume({ chapterParam: null, paraParam: null, saved: { chapterIndex: 99 }, chapterCount: 3 });
        assert.equal(r.startIdx, 2);
    } finally {
        delete global.fetch;
        teardownJsdom();
    }
});

// ============================================================================
// 5. integration: saved progress restores chapter via render
// ============================================================================

test('renderTextReader: reopens at saved chapter when no chapter param', async () => {
    setupJsdom();
    try {
        installEnv();
        localStorage.setItem('book_progress:/test/book.txt', JSON.stringify({ chapterIndex: 2, paraIndex: 0 }));
        const { renderTextReader } = await import('./textReader.js');
        const container = viewContainer();
        await renderTextReader(container, '/test/book.txt', null, null);
        assert.equal(state.currentIdx, 2);
        assert.ok(localStorage.getItem('book_progress:/test/book.txt').includes('"paraIndex"'));
        container._cleanupReader?.();
    } finally {
        delete global.fetch;
        teardownJsdom();
    }
});

// ============================================================================
// 6. Library progress reporting and server state merge
// ============================================================================

test('persistVisibleProgress reports percent and finished to server', async () => {
    const { window } = setupJsdom();
    try {
        const posted = [];
        const multiParaChapter = {
            title: '第二章 发展',
            blocks: [
                { type: 'text', value: '这是第一段超过二十五个字符的默认正文内容，用于测试阅读器段落定位。' },
                { type: 'text', value: '这是第二段超过二十五个字符的默认正文内容，用于测试阅读器段落定位。' },
                { type: 'text', value: '这是第三段超过二十五个字符的默认正文内容，用于测试阅读器段落定位。' },
            ],
        };
        installEnv({ chapter: multiParaChapter });
        const origFetch = global.fetch;
        global.fetch = async (url, opts) => {
            const sUrl = String(url);
            if (sUrl.includes('/api/v1/library/states') && opts && opts.method === 'POST') {
                posted.push(JSON.parse(opts.body));
                return { ok: true, status: 200, json: async () => ({}) };
            }
            if (sUrl.includes('/api/v1/library/states')) {
                return { ok: true, status: 200, json: async () => ({ state: null }) };
            }
            return origFetch(url, opts);
        };

        Object.defineProperty(window.HTMLElement.prototype, 'offsetParent', {
            configurable: true,
            get() { return this.parentNode; },
        });

        const { renderTextReader } = await import('./textReader.js');
        const container = viewContainer();
        await renderTextReader(container, '/test/book.txt', 1, null);

        const content = container.querySelector('.text-reader__content');
        assert.ok(content, 'content element exists');

        Object.defineProperty(content, 'clientHeight', { value: 600, configurable: true });
        Object.defineProperty(content, 'scrollHeight', { value: 2000, configurable: true });
        Object.defineProperty(content, 'scrollTop', { value: 500, configurable: true });
        content.getBoundingClientRect = () => ({ top: 0, bottom: 600, height: 600, width: 400, left: 0, right: 400 });

        const sec = content.querySelector('.text-reader__chapter-section[data-chapter-index="1"]');
        assert.ok(sec, 'chapter section 1 exists');
        const paras = sec.querySelectorAll('.text-reader__p');
        assert.equal(paras.length, 3, '3 paragraphs exist');

        paras[0].getBoundingClientRect = () => ({ top: -100, bottom: -10, height: 90, width: 400, left: 0, right: 400 });
        paras[1].getBoundingClientRect = () => ({ top: -10, bottom: 100, height: 110, width: 400, left: 0, right: 400 });
        paras[2].getBoundingClientRect = () => ({ top: 100, bottom: 300, height: 200, width: 400, left: 0, right: 400 });

        // Trigger pagehide to immediately persist visible progress
        window.dispatchEvent(new window.Event('pagehide'));

        assert.ok(posted.length > 0, 'progress should have been reported');
        const last = posted.at(-1);
        assert.equal(last.chapter_index, 1);
        assert.ok(last.percent > 0 && last.percent < 100, `percent should be between 0 and 100, got ${last.percent}`);
        assert.equal(typeof last.finished, 'boolean');
        assert.equal(last.finished, false);

        container._cleanupReader?.();
    } finally {
        delete window.HTMLElement.prototype.offsetParent;
        delete global.fetch;
        teardownJsdom();
    }
});

test('renderTextReader merges newer server progress into local storage on open', async () => {
    setupJsdom();
    try {
        const multiParaChapter = {
            title: '第一章 开端',
            blocks: [
                { type: 'text', value: '这是第一段超过二十五个字符的默认正文内容，用于测试阅读器段落定位。' },
                { type: 'text', value: '这是第二段超过二十五个字符的默认正文内容，用于测试阅读器段落定位。' },
                { type: 'text', value: '这是第三段超过二十五个字符的默认正文内容，用于测试阅读器段落定位。' },
            ],
        };
        installEnv({ chapter: multiParaChapter });
        const origFetch = global.fetch;
        global.fetch = async (url, opts) => {
            const sUrl = String(url);
            if (sUrl.includes('/api/v1/library/states')) {
                return {
                    ok: true,
                    status: 200,
                    json: async () => ({
                        state: {
                            path: '/test/book.txt',
                            chapter_index: 0,
                            para_index: 2,
                            last_read_at: 2000,
                        },
                    }),
                };
            }
            return origFetch(url, opts);
        };

        // Local progress has older timestamp 1000
        localStorage.setItem('book_progress:/test/book.txt', JSON.stringify({
            chapterIndex: 0,
            paraIndex: 0,
            lastReadAt: 1000,
        }));

        const { renderTextReader } = await import('./textReader.js');
        const container = viewContainer();
        await renderTextReader(container, '/test/book.txt', null, null);

        // Wait a tick for fetchState promise to resolve and execute .then()
        await new Promise((r) => setTimeout(r, 50));

        const saved = JSON.parse(localStorage.getItem('book_progress:/test/book.txt') || 'null');
        assert.ok(saved, 'saved progress exists in localStorage');
        assert.equal(saved.paraIndex, 2, 'paraIndex merged from server');
        assert.equal(saved.lastReadAt, 2000, 'lastReadAt updated from server');

        container._cleanupReader?.();
    } finally {
        delete global.fetch;
        teardownJsdom();
    }
});

test('renderTextReader merges newer server progress ACROSS chapters by loading the chapter', async () => {
    setupJsdom();
    try {
        const multiParaChapter = {
            title: '第一章 开端',
            blocks: [
                { type: 'text', value: '这是第一段超过二十五个字符的默认正文内容，用于测试阅读器段落定位。' },
                { type: 'text', value: '这是第二段超过二十五个字符的默认正文内容，用于测试阅读器段落定位。' },
                { type: 'text', value: '这是第三段超过二十五个字符的默认正文内容，用于测试阅读器段落定位。' },
            ],
        };
        installEnv({ chapter: multiParaChapter });
        const origFetch = global.fetch;
        global.fetch = async (url, opts) => {
            const sUrl = String(url);
            if (sUrl.includes('/api/v1/library/states')) {
                return {
                    ok: true,
                    status: 200,
                    json: async () => ({
                        state: {
                            path: '/test/book.txt',
                            chapter_index: 2, // 跨章：本地停在第 0 章
                            para_index: 1,
                            last_read_at: 2000,
                        },
                    }),
                };
            }
            return origFetch(url, opts);
        };

        localStorage.setItem('book_progress:/test/book.txt', JSON.stringify({
            chapterIndex: 0,
            paraIndex: 0,
            lastReadAt: 1000,
        }));

        const { renderTextReader } = await import('./textReader.js');
        const container = viewContainer();
        await renderTextReader(container, '/test/book.txt', null, null);

        // Wait for fetchState + gated navigation to complete
        await new Promise((r) => setTimeout(r, 150));

        const saved = JSON.parse(localStorage.getItem('book_progress:/test/book.txt') || 'null');
        assert.ok(saved, 'saved progress exists');
        assert.equal(saved.chapterIndex, 2, 'chapterIndex merged from server');
        // 跨章合并必须真实切章（loadChapter），而不是 scrollToParagraph 落到
        // 当前章同号段落（jsdom 无布局时 fallback 会命中错误段落）。
        const sec2 = container.querySelector('.text-reader__chapter-section[data-chapter-index="2"]');
        assert.ok(sec2, 'server chapter 2 section should be loaded into DOM');

        container._cleanupReader?.();
    } finally {
        delete global.fetch;
        teardownJsdom();
    }
});

test('renderTextReader does NOT merge server progress if URL specifies chapter or para', async () => {
    setupJsdom();
    try {
        installEnv();
        const origFetch = global.fetch;
        let serverStateFetched = false;
        global.fetch = async (url, opts) => {
            const sUrl = String(url);
            if (sUrl.includes('/api/v1/library/states')) {
                serverStateFetched = true;
                return {
                    ok: true,
                    status: 200,
                    json: async () => ({
                        state: {
                            path: '/test/book.txt',
                            chapter_index: 2,
                            para_index: 0,
                            last_read_at: 999999,
                        },
                    }),
                };
            }
            return origFetch(url, opts);
        };

        localStorage.setItem('book_progress:/test/book.txt', JSON.stringify({
            chapterIndex: 0,
            paraIndex: 0,
            lastReadAt: 1000,
        }));

        const { renderTextReader } = await import('./textReader.js');
        const container = viewContainer();
        // Deep link to chapter 1
        await renderTextReader(container, '/test/book.txt', 1, null);

        await new Promise((r) => setTimeout(r, 50));

        assert.equal(serverStateFetched, false, 'fetchState should not be called when chapterParam is present');

        container._cleanupReader?.();
    } finally {
        delete global.fetch;
        teardownJsdom();
    }
});

// ============================================================================
// 7. Accessibility: autoscroll panel buttons (Task 4)
// ============================================================================

test('autoscroll buttons have aria-labels', async () => {
    setupJsdom();
    try {
        installEnv();
        const { renderTextReader } = await import('./textReader.js');
        const container = viewContainer();
        await renderTextReader(container, '/test/book.txt', 0, null);
        await new Promise((r) => setTimeout(r, 50));
        assert.equal(document.getElementById('autoscroll-panel-minus')?.getAttribute('aria-label'), '减速');
        assert.equal(document.getElementById('autoscroll-panel-plus')?.getAttribute('aria-label'), '加速');
        container._cleanupReader?.();
    } finally {
        delete global.fetch;
        teardownJsdom();
    }
});

test('renderTextReader does NOT merge server progress if server last_read_at <= local.lastReadAt', async () => {
    setupJsdom();
    try {
        installEnv();
        const origFetch = global.fetch;
        global.fetch = async (url, opts) => {
            const sUrl = String(url);
            if (sUrl.includes('/api/v1/library/states')) {
                return {
                    ok: true,
                    status: 200,
                    json: async () => ({
                        state: {
                            path: '/test/book.txt',
                            chapter_index: 0,
                            para_index: 1,
                            last_read_at: 1000, // Older than local 5000
                        },
                    }),
                };
            }
            return origFetch(url, opts);
        };

        localStorage.setItem('book_progress:/test/book.txt', JSON.stringify({
            chapterIndex: 0,
            paraIndex: 2,
            lastReadAt: 5000,
        }));

        const { renderTextReader } = await import('./textReader.js');
        const container = viewContainer();
        await renderTextReader(container, '/test/book.txt', null, null);

        await new Promise((r) => setTimeout(r, 50));

        const saved = JSON.parse(localStorage.getItem('book_progress:/test/book.txt') || 'null');
        assert.ok(saved, 'saved progress exists');
        assert.equal(saved.paraIndex, 2, 'local paraIndex preserved');
        assert.equal(saved.lastReadAt, 5000, 'local lastReadAt preserved');

        container._cleanupReader?.();
    } finally {
        delete global.fetch;
        teardownJsdom();
    }
});

test('renderTextReader: delegates bookmark clicks and does not attach per-button listeners', async () => {
    setupJsdom();
    const origCustomEvent = global.CustomEvent;
    const origEvent = global.Event;
    global.CustomEvent = global.window.CustomEvent;
    global.Event = global.window.Event;
    try {
        const testBook = {
            title: '书签测试书',
            path: '/test/bookmark-delegation.txt',
            format: 'txt',
            chapters: [
                { title: '第一章 测验', index: 0 },
            ],
        };
        installEnv({
            book: testBook,
            chapter: {
                title: '第一章 测验',
                blocks: [
                    { type: 'text', value: '这是用于测试委托书签按钮点击的第一段文本内容，长度超过二十五。' },
                    { type: 'text', value: '这是第二段正文内容，同样超过二十五个字符以供测试添加书签功能。' },
                ],
            },
        });

        const { clearChapterCache } = await import('./api.js');
        clearChapterCache();

        let bookmarkButtonListenerCount = 0;
        const origBtnAddListener = window.HTMLButtonElement.prototype.addEventListener;
        window.HTMLButtonElement.prototype.addEventListener = function(type, listener, options) {
            if (this.classList && this.classList.contains('text-reader__para-bookmark')) {
                bookmarkButtonListenerCount++;
            }
            return origBtnAddListener.call(this, type, listener, options);
        };

        try {
            const { renderTextReader } = await import('./textReader.js');
            const { getBookmarks } = await import('./readerPrefs.js');
            const container = viewContainer();
            await renderTextReader(container, '/test/bookmark-delegation.txt', null, null);

            // Verify no direct listeners were attached to bookmark buttons
            assert.equal(bookmarkButtonListenerCount, 0, 'no direct listeners on bookmark buttons');

            const contentEl = container.querySelector('.text-reader__content');
            assert.ok(contentEl, 'content container exists');
            const btn = contentEl.querySelector('.text-reader__para-bookmark');
            assert.ok(btn, 'bookmark button exists');

            // Click the bookmark button (bubbles to contentEl)
            btn.dispatchEvent(new window.MouseEvent('click', { bubbles: true, cancelable: true }));

            const bookmarks = getBookmarks('/test/bookmark-delegation.txt');
            assert.equal(bookmarks.length, 1, 'one bookmark added via delegation');
            assert.equal(bookmarks[0].chapterIndex, 0);
            assert.equal(bookmarks[0].paragraphIndex, 0);
            assert.equal(bookmarks[0].preview, '这是用于测试委托书签按钮点击的第一段文本内容，长度超过二十五');

            // Non-bubbling click on a bookmark button does NOT reach delegated handler
            const secondP = contentEl.querySelectorAll('.text-reader__p')[1];
            const secondBtn = secondP.querySelector('.text-reader__para-bookmark');
            secondBtn.dispatchEvent(new window.MouseEvent('click', { bubbles: false, cancelable: true }));
            assert.equal(getBookmarks('/test/bookmark-delegation.txt').length, 1, 'bubbles: false does not reach delegated listener');

            // Cleanup removes delegated listener
            container._cleanupReader?.();
            secondBtn.dispatchEvent(new window.MouseEvent('click', { bubbles: true, cancelable: true }));
            assert.equal(getBookmarks('/test/bookmark-delegation.txt').length, 1, 'cleaned up reader does not handle clicks');
        } finally {
            window.HTMLButtonElement.prototype.addEventListener = origBtnAddListener;
        }
    } finally {
        if (origCustomEvent) global.CustomEvent = origCustomEvent;
        else delete global.CustomEvent;
        if (origEvent) global.Event = origEvent;
        else delete global.Event;
        delete global.fetch;
        teardownJsdom();
    }
});

test('reader deduplicates TXT headings without renumbering the bookmarked text', async () => {
    setupJsdom();
    const container = viewContainer();
    try {
        installEnv({ chapter: { title: '序章', blocks: [
            { type: 'text', value: ' 序章 ' }, { type: 'text', value: '山中一夜' },
        ] } });
        const { renderTextReader } = await import('./textReader.js');
        await renderTextReader(container, '/test/heading.txt', 0, null);
        assert.equal(container.querySelectorAll('.text-reader__p').length, 1);
        assert.equal(container.querySelector('.text-reader__p').dataset.paraIndex, '1');
        assert.equal(container.querySelector('h2').textContent, '序章');
    } finally {
        container._cleanupReader?.();
        delete global.fetch;
        teardownJsdom();
    }
});

test('a delayed book response cannot replace a newly opened book', async () => {
    setupJsdom();
    const container = viewContainer();
    try {
        installEnv();
        const respond = global.fetch;
        let release, oldSignal;
        global.fetch = (url, opts) => {
            if (url.includes('older.txt')) {
                oldSignal = opts.signal;
                return new Promise(resolve => { release = () => resolve(Response.json({ ...mockBook, title: 'old' })); });
            }
            return respond(url, opts);
        };
        const { renderTextReader } = await import('./textReader.js');
        const slow = renderTextReader(container, '/older.txt', 0, null);
        await renderTextReader(container, '/newer.txt', 0, null);
        release();
        await slow;
        assert.equal(oldSignal.aborted, true);
        assert.equal(state.path, '/newer.txt');
        assert.equal(state.book.title, mockBook.title);
    } finally {
        container._cleanupReader?.();
        delete global.fetch;
        teardownJsdom();
    }
});

test('a failed first chapter exposes a working retry without reopening the book', async () => {
    setupJsdom();
    const container = viewContainer();
    try {
        installEnv();
        const respond = global.fetch;
        let requests = 0;
        global.fetch = async (url, opts) => {
            if (url.includes('/books/chapter') && requests++ === 0) throw new Error('offline');
            return respond(url, opts);
        };
        const { renderTextReader } = await import('./textReader.js');
        await renderTextReader(container, '/retry.txt', 0, null);
        container.querySelector('.reader-load-error button').click();
        await new Promise(resolve => setImmediate(resolve));
        assert.equal(requests, 2);
        assert.ok(container.querySelector('.text-reader__chapter-title'));
    } finally {
        container._cleanupReader?.();
        delete global.fetch;
        teardownJsdom();
    }
});
