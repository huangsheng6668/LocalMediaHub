// Run from any directory. Pass the extracted baseline web/ as the first
// argument. Both versions share the same browser and run in alternating order.
const { chromium } = require('playwright');
const fs = require('node:fs');
const path = require('node:path');
const assert = require('node:assert/strict');

const current = path.resolve(__dirname, '../../server/internal/web');
const delay = ms => new Promise(resolve => setTimeout(resolve, ms));
const png = Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII=', 'base64');

async function fixture(browser, root) {
    const page = await browser.newPage({ viewport: { width: 1280, height: 810 }, locale: 'zh-CN', reducedMotion: 'reduce' });
    const errors = [];
    const counts = { originals: 0, playlists: 0 };
    page.on('pageerror', e => errors.push(e.message));
    page.on('request', request => {
        const url = new URL(request.url());
        if (url.pathname.endsWith('/original')) counts.originals++;
        if (url.pathname.endsWith('/hls/playlist')) counts.playlists++;
    });
    await page.route('**/*', async route => {
        const url = new URL(route.request().url());
        const file = url.pathname === '/' ? '/index.html' : url.pathname;
        if (file.startsWith('/api/')) {
            if (file.endsWith('/config')) return route.fulfill({ json: { scan: { roots: ['/media'] }, system: {} } });
            if (file.endsWith('/folders')) return route.fulfill({ json: [] });
            if (file.endsWith('/duration')) return route.fulfill({ json: { duration: 600 } });
            if (file.endsWith('/hls/playlist')) {
                await delay(180);
                return route.fulfill({ body: '#EXTM3U\n' }).catch(() => {}); // Superseded fetch
            }
            if (file.endsWith('/original')) return route.fulfill({ body: png, contentType: 'image/png' });
            if (file.includes('thumbnail')) return route.fulfill({ status: 204 });
            return route.fulfill({ json: { states: {}, favorites: [] } });
        }
        const type = { '.css': 'text/css', '.js': 'text/javascript', '.html': 'text/html' }[path.extname(file)];
        if (!type) return route.fulfill({ status: 204 });
        return route.fulfill({ contentType: type + ';charset=utf-8', body: fs.readFileSync(path.join(root, file)) });
    });
    await page.goto('http://localhost:17894/#/browser', { waitUntil: 'networkidle' });
    return { page, errors, counts, samples: [] };
}

async function measure({ page, counts, errors }, iteration) {
    counts.originals = counts.playlists = 0;
    const result = await page.evaluate(async run => {
        const { state } = await import('/state.js');
        const { elements } = await import('/dom.js');
        const { renderBrowserList, cancelBrowserNavigation } = await import('/browserView.js');
        const { rememberScroll, clearScrollMemory } = await import('/scrollMemory.js');
        const { state: reader } = await import('/reader-state.js');
        const { renderToc } = await import('/toc.js');
        const { openMedia } = await import('/lightbox.js');
        const { openVideoPlayer } = await import('/videoPlayer.js');
        const wait = ms => new Promise(resolve => setTimeout(resolve, ms));
        async function until(done) {
            for (let i = 0; i < 200; i++) {
                if (done()) return;
                await wait(10);
            }
            throw Error('Expected final state within 2s: ' + done);
        }
        const elapsed = start => Math.round((performance.now() - start) * 10) / 10;
        const files = Array.from({ length: 4000 }, (_, i) => ({
            name: '相册' + i + '.jpg', path: '/media/' + run + '/' + i + '.jpg',
            media_type: 'image', extension: '.jpg', size: 123456,
        }));
        state.currentPath = '/media';
        state.currentFiles = files;
        state.currentFolders = [];
        const list = elements.browserList;
        const viewport = document.querySelector('.view-container');
        const anchorPath = files[3300].path;
        rememberScroll('/media', { anchorPath, offset: 0 });
        let start = performance.now();
        renderBrowserList();
        void list.offsetHeight;
        const browseMs = elapsed(start);
        const cards = list.childElementCount;
        const anchor = list.querySelector('[data-path="' + anchorPath + '"]');
        const anchorY = Math.round(anchor.getBoundingClientRect().top - viewport.getBoundingClientRect().top);
        if (anchorY < -2 || anchorY >= viewport.clientHeight) throw Error('Anchor outside viewport');
        cancelBrowserNavigation();
        clearScrollMemory('/media');
        list.replaceChildren();
        await wait(50);

        reader.book = { chapters: Array.from({ length: 10000 }, (_, i) => ({ title: '第' + i + '章·春日' })) };
        reader.currentIdx = 7300;
        const drawer = document.createElement('div');
        drawer.className = 'text-reader__drawer text-reader__drawer--hidden';
        document.body.append(drawer);
        let chapter;
        start = performance.now();
        const toc = renderToc({ drawerEl: drawer, onNavigate: idx => { chapter = idx; } });
        toc.openDrawer();
        void drawer.offsetHeight;
        const tocMs = elapsed(start);
        const rows = drawer.querySelectorAll('[data-chapter-index]').length;
        if (drawer.querySelector('[aria-current=true]')?.dataset.chapterIndex !== '7300') throw Error('Wrong chapter');
        const search = drawer.querySelector('input');
        start = performance.now();
        search.value = '9357';
        search.dispatchEvent(new Event('input'));
        void drawer.offsetHeight;
        const searchMs = elapsed(start);
        search.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true }));
        if (chapter !== 9356) throw Error('Wrong ordinal search result');
        toc.dispose();
        drawer.remove();

        openMedia(files[0], files);
        const loaded = () => !elements.lightboxImg.hidden && elements.lightboxImg.naturalWidth > 0;
        await until(loaded);
        let last;
        for (let i = 0; i < 30; i++) {
            last = performance.now();
            document.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowRight', repeat: i > 0 }));
            if (i < 29) await wait(30);
        }
        document.dispatchEvent(new KeyboardEvent('keyup', { key: 'ArrowRight' }));
        await until(() => loaded() && elements.lightboxImg.src.includes('/30.jpg/'));
        const lastImageMs = elapsed(last);
        if (state.lightboxIndex !== 30) throw Error('Lost image navigation');
        elements.btnCloseImageModal.click();

        // Exercise real player controls, session and fetch. Only the HLS
        // decoder/transport is stubbed so that seekable stays empty.
        let attached;
        window.Hls = class {
            static Events = {};
            static isSupported() { return true; }
            on() {} attachMedia() {} destroy() {}
            loadSource(url) { attached = new URL(url, location.href).searchParams.get('start'); }
        };
        await openVideoPlayer({ name: 'movie.mkv', path: '/media/' + run + '.mkv', media_type: 'video' });
        const seek = elements.videoProgress;
        await until(() => Number(seek.max) === 600);
        for (let i = 1; i <= 20; i++) {
            last = performance.now();
            seek.value = i * 20;
            seek.dispatchEvent(new Event('input'));
            seek.dispatchEvent(new Event('change'));
            if (i < 20) await wait(30);
        }
        await until(() => attached === '400');
        const lastSeekMs = elapsed(last);
        elements.btnCloseVideoModal.click();
        return { cards, anchorY, browseMs, rows, tocMs, searchMs, lastImageMs, lastSeekMs };
    }, iteration);
    assert.deepEqual(errors, []);
    return { ...result, ...counts };
}

// Browser-only regression checks. These run outside the timed samples.
async function checkWindow({ page, errors }) {
    await page.evaluate(async () => {
        const { state } = await import('/state.js');
        const { renderBrowserList } = await import('/browserView.js');
        state.currentPath = '/window';
        state.currentFiles = Array.from({ length: 4001 }, (_, i) => ({
            name: 'image' + i, path: '/window/' + i, media_type: 'image', extension: '.jpg', size: 12345,
        }));
        renderBrowserList();
    });
    const view = page.locator('.view-container');
    const list = page.locator('#browser-list');
    await view.evaluate(el => { el.scrollTop = el.scrollHeight; });
    await list.locator('[data-path="/window/4000"]').first().waitFor({ timeout: 3000 });
    await view.evaluate(el => { el.scrollTop = el.scrollHeight / 2; });
    await page.waitForFunction(() => document.querySelector('#browser-list [data-path="/window/2000"]'));
    const checkPosition = async () => {
        await page.evaluate(async () => {
            await new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve)));
            const view = document.querySelector('.view-container');
            const list = document.querySelector('#browser-list');
            const anchor = list.querySelector('[data-path="/window/2000"]');
            if (!anchor || list.childElementCount > 180 ||
                Math.abs(anchor.getBoundingClientRect().top - view.getBoundingClientRect().top) > view.clientHeight) {
                throw Error('Layout switch lost scroll position or mounted too many cards');
            }
        });
    };
    await page.locator('[data-layout=list]').evaluate(btn => btn.click());
    await checkPosition();
    await page.setViewportSize({ width: 390, height: 820 });
    await checkPosition();
    await page.locator('[data-layout=grid]').evaluate(btn => btn.click());
    await checkPosition();
    await view.evaluate(el => { el.scrollTop = 0; });
    await list.locator('[data-path="/window/0"]').first().waitFor({ timeout: 3000 });
    await page.evaluate(async () => {
        const { state } = await import('/state.js');
        const { renderBrowserList } = await import('/browserView.js');
        const { elements } = await import('/dom.js');
        const { handleRoute } = await import('/router.js');
        state.configLoaded = false;
        handleRoute(elements);
        document.querySelector('.view-container').dispatchEvent(new Event('scroll'));
        await new Promise(resolve => requestAnimationFrame(resolve));
        if (elements.browserList.classList.contains('browser-window') ||
            elements.browserList.textContent !== '连接服务后可浏览媒体库') throw Error('Stale window while disconnected');
        state.configLoaded = true;
        state.currentFiles = state.currentFiles.slice(0, 3);
        renderBrowserList();
        const list = document.querySelector('#browser-list');
        if (list.style.paddingTop || list.style.paddingBottom || list.childElementCount !== 3) throw Error('Stale window');
    });
    assert.deepEqual(errors, []);
}

(async () => {
    const browser = await chromium.launch({ headless: true, executablePath: process.env.CHROMIUM || '/usr/bin/chromium' });
    try {
        const fixtures = {};
        if (process.argv[2]) fixtures.before = await fixture(browser, path.resolve(process.argv[2]));
        fixtures.after = await fixture(browser, current);
        const rounds = Number(process.env.ROUNDS || 5);
        for (let i = 0; i <= rounds; i++) {
            const pages = Object.values(fixtures);
            for (const fixture of i % 2 ? pages.reverse() : pages) {
                const sample = await measure(fixture, i);
                if (i) fixture.samples.push(sample); // discard warmup
            }
        }
        await checkWindow(fixtures.after);
        const output = { chromium: browser.version(), node: process.version };
        for (const [version, { samples }] of Object.entries(fixtures)) {
            const median = {};
            for (const key of Object.keys(samples[0])) {
                const sorted = samples.map(row => row[key]).sort((a, b) => a - b);
                median[key] = (sorted[Math.floor((rounds - 1) / 2)] + sorted[Math.floor(rounds / 2)]) / 2;
            }
            output[version] = { median, samples };
        }
        console.log(JSON.stringify(output, null, 2));
    } finally {
        await browser.close();
    }
})().catch(error => { console.error(error); process.exitCode = 1; });
