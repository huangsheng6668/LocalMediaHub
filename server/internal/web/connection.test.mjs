import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { setImmediate as flush } from 'node:timers/promises';
import { setupJsdom, teardownJsdom } from './_snapshot-helpers.mjs';

test('startup 401 pauses protected work, retries the current route once and keeps local reading history', async t => {
    const { window } = setupJsdom();
    window.matchMedia = () => ({ matches: false, addEventListener() {} });
    global.HTMLElement = window.HTMLElement;
    global.MutationObserver = window.MutationObserver;
    t.after(() => {
        window.close();
        delete global.HTMLElement;
        delete global.MutationObserver;
        teardownJsdom();
    });
    // XSS-SAFE: the real markup under test, no dynamic user content.
    document.documentElement.innerHTML = readFileSync(new URL('./index.html', import.meta.url), 'utf8');
    localStorage.setItem('book_progress:/books/a.txt', JSON.stringify({ lastReadAt: Date.now() }));
    const paths = [];
    t.mock.method(global, 'fetch', async (url, options) => {
        const path = new URL(url).pathname;
        paths.push(path);
        if (options.headers?.Authorization !== 'Bearer accepted') {
            return Response.json({}, { status: 401 });
        }
        if (path.endsWith('/config')) return Response.json({ scan: { roots: [] } });
        if (path.endsWith('/dashboard')) {
            return Response.json({ texts: 2, images: 0, videos: 0, recent_videos: [] });
        }
        return Response.json({});
    });

    await import('./app.js');
    const { elements } = await import('./dom.js');
    document.dispatchEvent(new window.Event('DOMContentLoaded'));
    await flush();
    assert.deepEqual(paths, ['/api/v1/admin/config']);
    assert.equal(document.activeElement, elements.authTokenInput);
    assert.equal(localStorage.getItem('library_migrated_v1'), null);
    assert.equal(elements.btnTriggerScan.disabled, true);
    assert.match(elements.dashboardBookshelf.textContent, /a/);
    elements.authCancelBtn.click();
    elements.btnReconnect.click();
    assert.equal(document.activeElement, elements.authTokenInput);
    assert.equal(paths.length, 1);

    elements.authTokenInput.value = 'accepted';
    elements.authSaveBtn.click();
    await flush();
    assert.equal(elements.connectionNotice.hidden, true);
    assert.equal(elements.btnTriggerScan.disabled, false);
    assert.equal(elements.statTexts.textContent, '2');
    assert.equal(localStorage.getItem('library_migrated_v1'), '1');
    assert.equal(paths.filter(path => path.endsWith('/config')).length, 2);
    assert.equal(paths.filter(path => path.endsWith('/dashboard')).length, 1);
    assert.equal(paths.filter(path => path.endsWith('/states')).length, 1);
    assert.equal(elements.authModal.classList.contains('hidden'), true);

    elements.hamburgerBtn.click();
    assert.equal(elements.mainContent.inert, true);
    assert.equal(document.activeElement, elements.menuDashboard);
    document.dispatchEvent(new window.KeyboardEvent('keydown', { key: 'Escape' }));
    assert.equal(elements.mainContent.inert, false);
    assert.equal(document.activeElement, elements.hamburgerBtn);
});
