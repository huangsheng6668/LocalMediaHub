import { state } from './state.js';
import { renderTextReader } from './textReader.js';
import { render as renderBookshelf } from './bookshelf.js';
import { cancelBrowserNavigation, loadSystemDrives } from './browserView.js';
import { cancelDashboard } from './dashboard.js';

// hashParams: tiny helper to extract query params from a hash like
// #/read?path=foo%20bar. Returns an empty Map when there is no query string.
function hashParams(hash) {
    const qIdx = hash.indexOf('?');
    if (qIdx < 0) return new Map();
    const params = new Map();
    new URLSearchParams(hash.slice(qIdx + 1)).forEach((v, k) => params.set(k, v));
    return params;
}

export function handleRoute(elements, renderDashboard, loadRoots, browsePath, renderBookmarks, renderSettings) {
    const hash = window.location.hash || '#/dashboard';

    if (!hash.startsWith('#/read') && elements.viewReader && typeof elements.viewReader._cleanupReader === 'function') {
        try {
            elements.viewReader._cleanupReader();
        } finally {
            elements.viewReader._cleanupReader = null;
        }
    }

    // Set active tab on body dataset for view-specific layout overrides
    let activeTab = '';
    if (hash.startsWith('#/dashboard')) activeTab = 'dashboard';
    else if (hash.startsWith('#/browser')) activeTab = 'browser';
    else if (hash.startsWith('#/bookmarks')) activeTab = 'bookmarks';
    else if (hash.startsWith('#/settings')) activeTab = 'settings';
    else if (hash.startsWith('#/read')) activeTab = 'read';
    else if (hash.startsWith('#/bookshelf')) activeTab = 'bookshelf';
    if (state.activeTab === 'browser' && activeTab !== 'browser') cancelBrowserNavigation();
    if (state.activeTab === 'dashboard' && activeTab !== 'dashboard') cancelDashboard();
    // Offline reader links need the normal header so the user can leave
    // without relying on the reader toolbar, which has not mounted yet.
    document.body.dataset.activeTab = activeTab === 'read' && !state.configLoaded ? '' : activeTab;

    // De-activate all tabs and menu selections
    [elements.viewDashboard, elements.viewBrowser, elements.viewBookmarks, elements.viewSettings, elements.viewReader].forEach(v => {
        if (v) v.classList.remove('active');
    });
    [elements.menuDashboard, elements.menuBrowser, elements.menuBookshelf, elements.menuBookmarks, elements.menuSettings].forEach(m => {
        if (m) {
            m.classList.remove('active');
            m.removeAttribute('aria-current');
        }
    });

    if (hash.startsWith('#/dashboard')) {
        state.activeTab = 'dashboard';
        if (elements.pageTitle) elements.pageTitle.textContent = '仪表盘';
        if (elements.menuDashboard) {
            elements.menuDashboard.classList.add('active');
            elements.menuDashboard.setAttribute('aria-current', 'page');
        }
        if (elements.viewDashboard) elements.viewDashboard.classList.add('active');
        renderDashboard();
    } else if (hash.startsWith('#/browser')) {
        state.activeTab = 'browser';
        if (elements.pageTitle) elements.pageTitle.textContent = '媒体共享库';
        if (elements.menuBrowser) {
            elements.menuBrowser.classList.add('active');
            elements.menuBrowser.setAttribute('aria-current', 'page');
        }
        if (elements.viewBrowser) elements.viewBrowser.classList.add('active');

        if (!state.configLoaded) {
            cancelBrowserNavigation();
            elements.browserList.textContent = '连接服务后可浏览媒体库';
            return;
        }

        // Restore a deep-browsed location from the URL (written by
        // browserView.syncBrowserHash): #/browser?path=...&sys=1.
        const params = hashParams(hash);
        const pathParam = params.get('path');
        if (pathParam) {
            state.isSystemBrowse = params.get('sys') === '1';
            state.currentPath = pathParam;
            if (state.isSystemBrowse && state.currentPath === '/system') {
                // Pseudo-path for the drive-list view.
                loadSystemDrives();
            } else {
                browsePath(state.currentPath);
            }
        } else if (!state.currentPath) {
            loadRoots();
        } else {
            browsePath(state.currentPath);
        }
    } else if (hash.startsWith('#/bookmarks')) {
        state.activeTab = 'bookmarks';
        if (elements.pageTitle) elements.pageTitle.textContent = '书签管理';
        if (elements.menuBookmarks) {
            elements.menuBookmarks.classList.add('active');
            elements.menuBookmarks.setAttribute('aria-current', 'page');
        }
        if (elements.viewBookmarks) elements.viewBookmarks.classList.add('active');
        renderBookmarks();
    } else if (hash.startsWith('#/settings')) {
        state.activeTab = 'settings';
        if (elements.pageTitle) elements.pageTitle.textContent = '系统设置';
        if (elements.menuSettings) {
            elements.menuSettings.classList.add('active');
            elements.menuSettings.setAttribute('aria-current', 'page');
        }
        if (elements.viewSettings) elements.viewSettings.classList.add('active');
        renderSettings();
    } else if (hash.startsWith('#/read')) {
        // Text reader view (Task 15). No sidebar menu entry — entered by
        // clicking a .txt / .epub card in the browser. Bookshelf wiring (T16)
        // will also feed into this same view via #/read?path=...
        state.activeTab = 'read';
        if (elements.pageTitle) elements.pageTitle.textContent = '阅读';
        if (elements.viewReader) {
            elements.viewReader.classList.add('active');
            if (!state.configLoaded) {
                elements.viewReader.textContent = '连接服务后可继续阅读';
                return;
            }
            const params = hashParams(hash);
            const path = params.get('path') || '';
            const chapter = params.get('chapter');
            const para = params.get('para');
            renderTextReader(elements.viewReader, path, chapter, para);
        }
    } else if (hash.startsWith('#/bookshelf')) {
        // Bookshelf view (Task 16): scans localStorage for every book_progress
        // entry and renders a grid of clickable cards. Shares the same off-menu
        // #view-reader section that #/read uses.
        state.activeTab = 'bookshelf';
        if (elements.pageTitle) elements.pageTitle.textContent = '书架';
        if (elements.menuBookshelf) {
            elements.menuBookshelf.classList.add('active');
            elements.menuBookshelf.setAttribute('aria-current', 'page');
        }
        if (elements.viewReader) {
            elements.viewReader.classList.add('active');
            renderBookshelf(elements.viewReader, state.configLoaded);
        }
    }
}
