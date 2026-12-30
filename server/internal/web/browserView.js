// Browser-view feature module: extracted from app.js
// (loadRoots / loadSystemDrives / browsePath / onBrowserListClick /
//  renderBrowserList / onBreadcrumbsClick / renderBreadcrumbs /
//  triggerBrowserSearch + 5 listeners).
import { state } from './state.js';
import { showToast } from './toast.js';
import { apiRequest, withMediaAuthToken } from './api.js';
import { elements } from './dom.js';
import { formatSize, encodeRoutePath, escapeHtml, computeInitialRenderCount } from './utils.js';
import { openMedia } from './lightbox.js';
import { deleteMediaFile, deleteFolder } from './delete.js';
import { resetDecorations, refreshDecorations, decorateBrowserList, toggleFavorite, markStatus, openStatusMenu, applyListFilters, getDecorations } from './library.js';
import { mountBrowserWindow } from './browserWindow.js';
import { rememberScroll, initScrollMemory, restoreScrollMemory, clearScrollMemory, recallScroll } from './scrollMemory.js';

// Module-level variables for currently rendered items in browser list
let shownFolders = [];
let shownFiles = [];

const NAME_COLLATOR = new Intl.Collator(undefined, { numeric: true, sensitivity: 'base' });

// Keep complete data for sorting and filtering. Only generate markup and
// resolve thumbnail URLs when a batch is ready to enter the document.
const RENDER_FIRST_CHUNK = 120;
const RENDER_CHUNK_SIZE = 400;
const RENDER_CHUNK_DELAY_MS = 16;

let browserWindow = null;
let renderGeneration = 0;
let renderChunkTimer = 0;

// Invalidates any in-flight chunk chain. Must run before any code replaces
// the grid wholesale (renderBrowserList, loading notes, roots/drives lists),
// otherwise a stale append lands in the new content.
function cancelChunkRendering() {
    browserWindow?.dispose();
    browserWindow = null;
    renderGeneration++;
    if (renderChunkTimer) {
        clearTimeout(renderChunkTimer);
        renderChunkTimer = 0;
    }
}

// ── Inline SVG icon vocabulary (mirrors index.html / Task 6 icons) ──
// Monochrome currentColor stroke icons replace the former emoji glyphs in
// card templates. Sizes match the old emoji footprint: 32px in the card
// preview area, 16px inside chips/action buttons, 14px for the play glyph.
const svgIcon = (inner, size) =>
    `<svg viewBox="0 0 24 24" width="${size}" height="${size}" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">${inner}</svg>`;

const ICONS = {
    folder: () => svgIcon('<path d="M22 19a2 2 0 0 1-2 2H4a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h5l2 3h9a2 2 0 0 1 2 2z"/>', 32),
    drive: () => svgIcon('<line x1="22" y1="12" x2="2" y2="12"/><path d="M5.45 5.11 2 12v6a2 2 0 0 0 2 2h16a2 2 0 0 0 2-2v-6l-3.45-6.89A2 2 0 0 0 16.76 4H7.24a2 2 0 0 0-1.79 1.11z"/><line x1="6" y1="16" x2="6.01" y2="16"/><line x1="10" y1="16" x2="10.01" y2="16"/>', 32),
    doc: () => svgIcon('<path d="M14 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8z"/><path d="M14 2v6h6M9 13h6M9 17h6"/>', 32),
    video: () => svgIcon('<rect x="2" y="5" width="14" height="14" rx="2"/><path d="m16 10 6-3v10l-6-3"/>', 32),
    image: () => svgIcon('<rect x="3" y="3" width="18" height="18" rx="2"/><circle cx="9" cy="9" r="2"/><path d="m21 15-4.35-4.35a1 1 0 0 0-1.42 0L5 21"/>', 32),
    trash: () => svgIcon('<path d="M3 6h18M8 6V4a2 2 0 0 1 2-2h4a2 2 0 0 1 2 2v2m3 0v14a2 2 0 0 1-2 2H7a2 2 0 0 1-2-2V6"/>', 16),
    heart: () => svgIcon('<path d="M20.84 4.61a5.5 5.5 0 0 0-7.78 0L12 5.67l-1.06-1.06a5.5 5.5 0 0 0-7.78 7.78l1.06 1.06L12 21.23l7.78-7.78 1.06-1.06a5.5 5.5 0 0 0 0-7.78z"/>', 16),
    dots: () => svgIcon('<circle cx="12" cy="5" r="1"/><circle cx="12" cy="12" r="1"/><circle cx="12" cy="19" r="1"/>', 16),
    // Filled play triangle (same path as the video-controls play icon).
    play: () => `<svg viewBox="0 0 24 24" width="14" height="14" fill="currentColor" stroke="none" aria-hidden="true"><path d="M8 5v14l11-7z"/></svg>`
};

// Reflect the current browse location in the URL hash via history.replaceState
// (fires no hashchange, so no re-render loop) — a refresh or a shared link
// then restores the same directory instead of resetting to the root.
function syncBrowserHash() {
    try {
        const base = '#/browser';
        const q = state.currentPath
            ? `${base}?path=${encodeURIComponent(state.currentPath)}${state.isSystemBrowse ? '&sys=1' : ''}`
            : base;
        history.replaceState(null, '', q);
    } catch (e) {
        // Restricted contexts (file://) — browsing works, just no URL sync.
    }
}

// A navigation owns the request as well as its follow-up decorations. Sorting
// and filtering are local redraws, so they should only cancel the chunk timer.
let navigation = null;
let showingResults = false;
let showingSearch = false;
let pendingRemovals = null;

export function cancelBrowserNavigation() {
    navigation?.abort();
    navigation = null;
    pendingRemovals = null;
    cancelChunkRendering();
    resetDecorations();
    showingResults = false;
    showingSearch = false;
}

async function requestListing(url, { loading, failure, retry, search = false }, display) {
    cancelBrowserNavigation();
    navigation = new AbortController();
    pendingRemovals = [];
    const { signal } = navigation;
    updateCount();
    shownFiles = [];
    shownFolders = [];
    state.currentFiles = [];
    state.currentFolders = [];
    if (!search && elements.browserSearchInput) elements.browserSearchInput.value = '';

    const note = document.createElement('div');
    note.className = 'browser-status-note';
    note.setAttribute('role', 'status');
    note.textContent = loading;
    elements.browserList.replaceChildren(note);
    try {
        const data = await apiRequest(url, { signal });
        // A response may already be queued when abort() fires.
        if (signal.aborted) return;
        showingSearch = search;
        const removed = pendingRemovals;
        pendingRemovals = null;
        display(data, signal, removed);
    } catch {
        if (signal.aborted) return;
        pendingRemovals = null;
        showingResults = false;
        note.className = 'browser-empty-grid';
        note.textContent = failure;
        const actions = document.createElement('p');
        const button = document.createElement('button');
        button.className = 'btn btn-primary';
        button.type = 'button';
        button.textContent = '重试';
        button.addEventListener('click', retry);
        actions.append(button);
        note.append(actions);
        elements.browserList.replaceChildren(note);
    }
}

// Root listings omit unmounted drives. Never write them to state.folders,
// which belongs to the settings editor and must retain those paths.
export function loadRoots() {
    state.currentPath = '';
    state.pathHistory = [];
    state.isSystemBrowse = false;
    syncBrowserHash();
    elements.browserBreadcrumbs.innerHTML = '<span class="crumb active">根目录</span>'; // XSS-SAFE: hardcoded literal
    return requestListing(`${state.apiBase}/api/v1/folders`, {
        loading: '正在读取共享目录…', failure: '无法读取共享目录', retry: loadRoots,
    }, renderRoots);
}

function renderRoots(folders) {
    if (!Array.isArray(folders)) throw new Error('Invalid folder list');
    updateCount(folders.length + ' 个共享目录');
    if (folders.length === 0) {
        // XSS-SAFE: pure-literal template, no interpolation
        elements.browserList.innerHTML = `
            <div class="browser-empty-grid">
                <h3>暂无可用的共享目录</h3>
                <p>请检查共享目录设置和磁盘连接。</p>
                <button class="btn btn-primary btn-browse-drives" id="btn-browse-drives">浏览系统允许的目录</button>
            </div>
        `;
        document.getElementById('btn-browse-drives')?.addEventListener('click', loadSystemDrives);
        return;
    }

    // XSS-SAFE: map returns template whose dynamic fields (path, name) are wrapped in escapeHtml()
    elements.browserList.innerHTML = folders.map(folder => {
        const pathStr = typeof folder === 'string' ? folder : (folder.path || '');
        const nameStr = typeof folder === 'object' && folder.name ? folder.name : (pathStr.replace(/\\/g, '/').split('/').filter(Boolean).pop() || pathStr);
        const safePath = escapeHtml(pathStr.replace(/\\/g, '/'));
        const safeName = escapeHtml(nameStr);
        return `
            <div class="media-card" data-action="browse" data-path="${safePath}"
                 role="button" tabindex="0" aria-label="打开共享库目录 ${safeName}">
                <div class="card-preview">
                    <span class="card-preview-icon">${ICONS.folder()}</span>
                </div>
                <div class="card-details">
                    <div class="card-title" title="${safeName}">${safeName}</div>
                    <div class="card-meta">
                        <span>共享库</span>
                    </div>
                </div>
            </div>
        `;
    }).join('');
}

// System browsing uses the separate system.allowed_roots list.
export function loadSystemDrives() {
    state.isSystemBrowse = true;
    state.currentPath = '/system';
    syncBrowserHash();
    elements.browserBreadcrumbs.innerHTML = '<button type="button" class="crumb" data-action="load-roots">根目录</button><span class="crumb active">系统目录</span>'; // XSS-SAFE: hardcoded literal
    return requestListing(`${state.apiBase}/api/v1/system/drives`, {
        loading: '正在读取系统目录…', failure: '无法读取系统目录', retry: loadSystemDrives,
    }, renderDrives);
}

function renderDrives(drives) {
    if (!Array.isArray(drives)) throw new Error('Invalid drive list');
    updateCount(drives.length + ' 个系统目录');
    if (!drives.length) {
        elements.browserList.innerHTML = '<div class="browser-status-note">未配置允许浏览的系统目录</div>'; // XSS-SAFE: hardcoded literal
        return;
    }
    // XSS-SAFE: map returns template whose dynamic field (drive) is wrapped in escapeHtml()
    elements.browserList.innerHTML = drives.map(drive => {
        const safePath = escapeHtml(drive.replace(/\\/g, '/'));
        return `
            <div class="media-card" data-action="browse" data-path="${safePath}"
                 role="button" tabindex="0" aria-label="打开系统目录 ${escapeHtml(drive)}">
                <div class="card-preview">
                    <span class="card-preview-icon">${ICONS.drive()}</span>
                </div>
                <div class="card-details">
                    <div class="card-title">${escapeHtml(drive)}</div>
                    <div class="card-meta">
                        <span>系统目录</span>
                    </div>
                </div>
            </div>
        `;
    }).join('');
}

function redrawResults() {
    // The sort/filter controls are also visible over the roots, pending
    // and error views. Keep those in place until there is data to filter.
    if (showingResults) renderBrowserList();
}

// A delete response may arrive while a later search or navigation is in
// flight. Suppress the removed rows without canceling that newer request.
function withoutRemoved(entries, removed) {
    if (!removed.length) return entries;
    return entries.filter(entry => !removed.some(({ path, recursive }) =>
        entry.path === path || (recursive && (entry.path.startsWith(path + '/') || entry.path.startsWith(path + '\\'))),
    ));
}

export function refreshAfterDelete(path, recursive) {
    const removal = { path, recursive };
    if (pendingRemovals) {
        pendingRemovals.push(removal);
        return;
    }
    if (!showingResults) return;
    const files = withoutRemoved(state.currentFiles, [removal]);
    const folders = withoutRemoved(state.currentFolders, [removal]);
    if (files.length === state.currentFiles.length && folders.length === state.currentFolders.length) return;
    if (!showingSearch && !elements.browserSearchInput?.value) return browsePath(state.currentPath, true);
    state.currentFiles = files;
    state.currentFolders = folders;
    redrawResults();
}

function showResults(data, signal, removed) {
    if (!Array.isArray(data?.folders) || !Array.isArray(data?.files)) throw new Error('Invalid listing');
    state.currentFolders = withoutRemoved(data.folders, removed);
    state.currentFiles = withoutRemoved(data.files, removed);
    showingResults = true;
    renderBrowserList();
    // Fetch once per navigation, even if a filter initially hides every card.
    refreshDecorations(redrawResults, signal);
}

// Browse specific path
// bypassCache: append a cache-busting query param so the browser re-fetches
// the list after mutations (delete/add) instead of serving a stale cached
// response. Required because server-side JSON list endpoints are served with
// Cache-Control: max-age=N for bandwidth savings.
export function browsePath(path, bypassCache = false) {
    if (!path) return loadRoots();
    if (state.isSystemBrowse && path === '/system') return loadSystemDrives();
    state.currentPath = path;
    syncBrowserHash();

    let url = `${state.apiBase}/api/v1/folders/${encodeRoutePath(path)}/browse`;
    if (state.isSystemBrowse) {
        url = `${state.apiBase}/api/v1/system/browse?path=${encodeURIComponent(path)}`;
    }
    if (bypassCache) {
        url += `${url.includes('?') ? '&' : '?'}_t=${Date.now()}`;
    }

    renderBreadcrumbs(path);
    return requestListing(url, {
        loading: '正在读取目录…', failure: '无法读取当前目录', retry: () => browsePath(path, true),
    }, showResults);
}

// Delegated click dispatcher for the browser grid
function onBrowserListClick(e, onDeleted) {
    const actionEl = e.target.closest('[data-action]');
    if (!actionEl) return;
    const action = actionEl.dataset.action;
    const idx = Number(actionEl.dataset.index);
    const clickedPath = actionEl.dataset.path || actionEl.closest('[data-path]')?.dataset.path;
    const targetFile = (clickedPath ? shownFiles.find(item => item && item.path === clickedPath) : null) || (Number.isFinite(idx) ? shownFiles[idx] : null);
    const targetFolder = (clickedPath ? shownFolders.find(item => item && item.path === clickedPath) : null) || (Number.isFinite(idx) ? shownFolders[idx] : null);

    if (action === 'browse') {
        browsePath(actionEl.dataset.path || (targetFolder ? targetFolder.path : ''));
    } else if (action === 'fav-toggle') {
        toggleFavorite(actionEl.dataset.path, actionEl.dataset.isDir === '1',
            actionEl.dataset.title || '', actionEl.dataset.mediaType || '',
            redrawResults);
    } else if (action === 'status-menu') {
        openStatusMenu(actionEl, actionEl.dataset.path, redrawResults);
    } else if (action === 'open') {
        if (targetFile) {
            const rawExt = (targetFile.extension || (targetFile.path ? targetFile.path.slice(targetFile.path.lastIndexOf('.')) : '')).toLowerCase();
            const ext = rawExt.startsWith('.') ? rawExt : (rawExt ? '.' + rawExt : '');
            const isText = targetFile.media_type === 'text' || ['.txt', '.epub', '.mobi', '.azw3'].includes(ext);
            if (isText) {
                if (['.txt', '.epub'].includes(ext)) {
                    window.location.hash = `#/read?path=${encodeURIComponent(targetFile.path)}`;
                } else {
                    showToast('暂不支持该格式（仅支持 .txt / .epub）', 'info');
                }
                return;
            }
            openMedia(targetFile, shownFiles);
        }
    } else if (action === 'text-open') {
        // Text/ebook open (Task 15): route to the reader view. Tag/delete
        // buttons inside the card have their own data-action and stop
        // propagation implicitly via .closest() returning the inner button.
        if (targetFile) {
            window.location.hash = `#/read?path=${encodeURIComponent(targetFile.path)}`;
        }
    } else if (action === 'text-unsupported') {
        showToast('暂不支持该格式（仅支持 .txt / .epub）', 'info');

    } else if (action === 'delete-folder') {
        if (targetFolder && clickedPath === targetFolder.path) deleteFolder(targetFolder, onDeleted);
    } else if (action === 'delete-file') {
        if (targetFile && clickedPath === targetFile.path) deleteMediaFile(targetFile, onDeleted);
    }
}

function sortMediaItems(items, field, order, isFolder = false) {
    if (!Array.isArray(items)) return [];
    const mult = order === 'desc' ? -1 : 1;
    return [...items].sort((a, b) => {
        let cmp = 0;
        if (field === 'modified_time') {
            const timeA = a.modified_time ? new Date(a.modified_time).getTime() : 0;
            const timeB = b.modified_time ? new Date(b.modified_time).getTime() : 0;
            cmp = timeA - timeB;
        } else if (field === 'size') {
            const sizeA = isFolder ? 0 : (a.size || 0);
            const sizeB = isFolder ? 0 : (b.size || 0);
            cmp = sizeA - sizeB;
        } else if (field === 'extension') {
            const extA = isFolder ? '' : (a.extension || '').toLowerCase();
            const extB = isFolder ? '' : (b.extension || '').toLowerCase();
            cmp = extA.localeCompare(extB);
        }

        if (cmp === 0 || field === 'name') {
            const nameA = a.name || '';
            const nameB = b.name || '';
            const nameCmp = NAME_COLLATOR.compare(nameA, nameB);
            return mult * (field === 'name' ? nameCmp : (cmp !== 0 ? cmp : nameCmp));
        }

        return mult * cmp;
    });
}

// Render folder & file cards in browser grid
function buildFolderCardHtml(folder, index) {
    const safePath = escapeHtml(folder.path.replace(/\\/g, '/'));
    const safeName = escapeHtml(folder.name);
    return `
            <div class="media-card" data-action="browse" data-path="${safePath}" data-media-type="folder"
                 role="button" tabindex="0" aria-label="打开文件夹 ${safeName}">
                <div class="card-preview">
                    <span class="card-preview-icon">${ICONS.folder()}</span>
                </div>
                <div class="card-actions-overlay">
                    ${state.enableDelete && !folder.is_root ? `<button class="card-action-btn delete-btn" title="删除文件夹" aria-label="删除文件夹 ${safeName}" data-action="delete-folder" data-path="${safePath}" data-index="${index}">${ICONS.trash()}</button>` : ''}
                    <button class="card-action-btn fav-btn" title="收藏" aria-label="收藏 ${safeName}" data-action="fav-toggle" data-path="${escapeHtml(folder.path)}" data-is-dir="1" data-title="${safeName}" data-media-type="folder">${ICONS.heart()}</button>
                </div>
                <div class="card-details">
                    <div class="card-title" title="${safeName}">${safeName}</div>
                    <div class="card-meta">
                        <span>文件夹</span>
                    </div>
                </div>
            </div>
        `;
}

function buildFileCardHtml(file, index) {
    const rawExt = (file.extension || (file.path ? file.path.slice(file.path.lastIndexOf('.')) : '')).toLowerCase();
    const ext = rawExt.startsWith('.') ? rawExt : (rawExt ? '.' + rawExt : '');
    const isTextExt = ['.txt', '.epub', '.mobi', '.azw3'].includes(ext);
    const isText = file.media_type === 'text' || isTextExt;
    const isVideo = file.media_type === 'video' && !isTextExt;

    // Text / ebook files (Task 15): render as a "document card" with a doc
    // icon instead of a thumbnail. .txt and .epub open the reader at
    // #/read?path=...; other text extensions (mobi/azw3) are surfaced by
    // the scanner under media_type=text but cannot be opened by the reader
    // — show a "暂不支持" badge and a toast on click so the user knows why
    // nothing happens.
    if (isText) {
        const isUnsupportedText = !['.txt', '.epub'].includes(ext);
        // Both .txt and .epub use the doc icon; the extension badge
        // (TXT/EPUB) in card-meta distinguishes the two formats.
        const docIcon = ICONS.doc();
        const safeName = escapeHtml(file.name);
        const safeExt = escapeHtml(file.extension || ext);
        const unsupportedBadge = isUnsupportedText
            ? '<span class="card-badge card-badge--unsupported">暂不支持</span>'
            : '';
        return `
                <div class="media-card text-card ${isUnsupportedText ? 'text-card--unsupported' : ''}"
                     data-action="${isUnsupportedText ? 'text-unsupported' : 'text-open'}"
                     data-path="${escapeHtml(file.path)}"
                     data-media-type="text"
                     data-index="${index}"
                     role="button" tabindex="0"
                     aria-label="${isUnsupportedText ? '不支持的格式' : '阅读'} ${safeName}">
                    <div class="card-preview">
                        <span class="card-preview-icon">${docIcon}</span>
                    </div>
                    <div class="card-actions-overlay">
                        <button class="card-action-btn fav-btn" title="收藏" aria-label="收藏 ${safeName}" data-action="fav-toggle" data-path="${escapeHtml(file.path)}" data-is-dir="0" data-title="${safeName}" data-media-type="text">${ICONS.heart()}</button>
                        <button class="card-action-btn dots-btn" title="阅读状态" aria-label="设置阅读状态 ${safeName}" data-action="status-menu" data-path="${escapeHtml(file.path)}">${ICONS.dots()}</button>
                        ${state.enableDelete ? `<button class="card-action-btn delete-btn" title="删除文件" aria-label="删除文件 ${safeName}" data-action="delete-file" data-path="${escapeHtml(file.path)}" data-index="${index}">${ICONS.trash()}</button>` : ''}
                    </div>
                    <div class="card-details">
                        <div class="card-title" title="${safeName}">${safeName}</div>
                        <div class="card-meta">
                            <span class="card-badge">${safeExt.toUpperCase()}</span>
                            ${unsupportedBadge}
                            <span>${formatSize(file.size)}</span>
                        </div>
                    </div>
                </div>
            `;
    }

    // Keyword consumed by the thumbnail error handler below (maps to the
    // SVG vocabulary — never interpolated raw into the DOM).
    const fallbackIcon = isVideo ? 'video' : 'image';
    const safeName = escapeHtml(file.name);
    const thumbUrl = withMediaAuthToken(state.isSystemBrowse
        ? `${state.apiBase}/api/v1/system/thumbnail?path=${encodeURIComponent(file.path)}`
        : `${state.apiBase}/api/v1/${isVideo ? 'videos' : 'images'}/${encodeRoutePath(file.path)}/thumbnail`);
    const previewHtml = `<img src="${escapeHtml(thumbUrl)}" class="card-thumb" alt="${safeName}" loading="lazy" decoding="async">`;
    const playOverlay = isVideo ? `
        <div class="play-overlay">
            <div class="play-button-circle">${ICONS.play()}</div>
        </div>` : '';
    const safeExt = escapeHtml(file.extension);

    return `
            <div class="media-card" data-action="open" data-path="${escapeHtml(file.path)}" data-media-type="${isVideo ? 'video' : 'image'}" data-index="${index}"
                 role="button" tabindex="0" aria-label="${isVideo ? '播放' : '查看'} ${safeName}">
                <div class="card-preview" data-fallback-icon="${fallbackIcon}">
                    ${previewHtml}
                    ${playOverlay}
                </div>
                <div class="card-actions-overlay">
                    <button class="card-action-btn fav-btn" title="收藏" aria-label="收藏 ${safeName}" data-action="fav-toggle" data-path="${escapeHtml(file.path)}" data-is-dir="0" data-title="${safeName}" data-media-type="${isVideo ? 'video' : 'image'}">${ICONS.heart()}</button>
                    ${state.enableDelete ? `<button class="card-action-btn delete-btn" title="删除文件" aria-label="删除文件 ${safeName}" data-action="delete-file" data-path="${escapeHtml(file.path)}" data-index="${index}">${ICONS.trash()}</button>` : ''}
                </div>
                <div class="card-details">
                    <div class="card-title" title="${safeName}">${safeName}</div>
                    <div class="card-meta">
                        <span class="card-badge">${safeExt.toUpperCase()}</span>
                        <span>${formatSize(file.size)}</span>
                    </div>
                </div>
            </div>
        `;
}

function findAnchorIndex(path) {
    if (!path) return -1;
    // Folder card data-path uses slashes. File paths retain the server form.
    const folder = shownFolders.findIndex(f => f.path.replace(/\\/g, '/') === path);
    if (folder >= 0) return folder;
    const file = shownFiles.findIndex(f => f.path === path);
    return file < 0 ? -1 : shownFolders.length + file;
}

function buildBatch(start, end) {
    const html = [];
    for (let i = start; i < end; i++) {
        const fileIndex = i - shownFolders.length;
        html.push((fileIndex < 0
            ? buildFolderCardHtml(shownFolders[i], i)
            : buildFileCardHtml(shownFiles[fileIndex], fileIndex)).trim());
    }

    // Decorate only the new nodes. A full patch still runs when server
    // decorations arrive or the user changes a favorite or reading status.
    const batch = document.createElement('template');
    batch.innerHTML = html.join(''); // XSS-SAFE: both card builders escape dynamic fields.
    decorateBrowserList(batch.content);
    return batch.content;
}

function scheduleChunkAppend(nextIndex, total, generation) {
    renderChunkTimer = setTimeout(() => {
        renderChunkTimer = 0;
        if (generation !== renderGeneration) return;
        const end = Math.min(total, nextIndex + RENDER_CHUNK_SIZE);
        elements.browserList.append(buildBatch(nextIndex, end));
        if (end < total) scheduleChunkAppend(end, total, generation);
        else restoreScrollMemory(document.querySelector('.view-container'), state.currentPath);
    }, RENDER_CHUNK_DELAY_MS);
}

export function renderBrowserList() {
    cancelChunkRendering();
    const generation = renderGeneration;

    state.currentFolders = sortMediaItems(state.currentFolders, state.sortField, state.sortOrder, true);
    state.currentFiles = sortMediaItems(state.currentFiles, state.sortField, state.sortOrder, false);

    const filtered = applyListFilters(state.currentFolders, state.currentFiles, getDecorations(),
        { favoritesOnly: state.favoritesOnly, statusFilter: state.statusFilter });
    shownFolders = filtered.folders;
    shownFiles = filtered.files;

    const total = shownFolders.length + shownFiles.length;
    const summary = [shownFolders.length && shownFolders.length + ' 个文件夹', shownFiles.length && shownFiles.length + ' 个文件'].filter(Boolean);
    updateCount((showingSearch ? '搜索结果 · ' : '') + (summary.join(' · ') || '0 项'));

    if (!total) {
        const msg = (state.favoritesOnly || state.statusFilter != null)
            ? '当前筛选下无匹配内容'
            : showingSearch ? '没有匹配的搜索结果' : '当前目录为空（无媒体文件）';
        elements.browserList.innerHTML = `<div class="browser-empty-grid">${msg}</div>`; // XSS-SAFE: hardcoded literal
        return;
    }

    const anchorIndex = findAnchorIndex(recallScroll(state.currentPath)?.anchorPath);
    const viewport = document.querySelector('.view-container');
    browserWindow = mountBrowserWindow({
        list: elements.browserList, viewport, total, anchorIndex, build: buildBatch,
        remember: anchor => rememberScroll(state.currentPath, anchor),
    });
    if (browserWindow) {
        if (!restoreScrollMemory(viewport, state.currentPath)) viewport.scrollTop = 0;
        return;
    }
    const initialCount = computeInitialRenderCount(total, RENDER_FIRST_CHUNK, anchorIndex);
    elements.browserList.replaceChildren(buildBatch(0, initialCount));
    restoreScrollMemory(viewport, state.currentPath);
    if (initialCount < total) scheduleChunkAppend(initialCount, total, generation);
}

// Delegated click dispatcher for breadcrumbs
function onBreadcrumbsClick(e) {
    const actionEl = e.target.closest('[data-action]');
    if (!actionEl) return;
    const action = actionEl.dataset.action;
    if (action === 'load-roots') {
        loadRoots();
    } else if (action === 'crumb') {
        browsePath(actionEl.dataset.path || '');
    }
}

// Render Breadcrumbs
function renderBreadcrumbs(path) {
    // Slice the original path so an absolute POSIX path keeps its leading
    // slash, and Windows drive roots get exactly one trailing separator.
    const segments = [...path.matchAll(/[^/\\]+/g)];
    let html = '<button type="button" class="crumb" data-action="load-roots">根目录</button>';

    segments.forEach((match, index) => {
        const seg = match[0];
        let currentAccumulated = path.slice(0, match.index + seg.length);
        if (/^[a-z]:$/i.test(currentAccumulated)) currentAccumulated += '/';

        const isLast = index === segments.length - 1;
        if (isLast) {
            html += `<span class="crumb active">${escapeHtml(seg)}</span>`;
        } else {
            html += `<button type="button" class="crumb" data-action="crumb" data-path="${escapeHtml(currentAccumulated)}">${escapeHtml(seg)}</button>`;
        }
    });

    elements.browserBreadcrumbs.innerHTML = html; // XSS-SAFE: html built with escapeHtml-wrapped segment/path values above
}

// Filter current files recursively in Browser
function triggerBrowserSearch() {
    if (!state.configLoaded) return;
    const query = elements.browserSearchInput.value.trim();
    if (!query) return browsePath(state.currentPath);

    const path = state.currentPath;
    const url = `${state.apiBase}/api/v1/search?q=${encodeURIComponent(query)}&path=${encodeURIComponent(path)}`;
    // XSS-SAFE: dynamic fields (path, query) wrapped in escapeHtml()
    elements.browserBreadcrumbs.innerHTML = `
        <button type="button" class="crumb" data-action="crumb" data-path="${escapeHtml(path)}">返回目录</button>
        <span class="crumb active" data-search>“${escapeHtml(query)}” 的搜索结果</span>
    `;
    return requestListing(url, {
        loading: '正在搜索…', failure: '搜索失败', retry: triggerBrowserSearch, search: true,
    }, showResults);
}

function updateCount(label = '') {
    const count = document.getElementById('browser-count');
    if (count) count.textContent = label;
    const reset = document.getElementById('btn-clear-filters');
    if (reset) reset.hidden = !showingResults || !(state.favoritesOnly || state.statusFilter);
}

function setupLayout(list) {
    const layout = document.getElementById('browser-layout');
    if (!layout) return;
    function select(mode) {
        list.classList.toggle('browser-list-view', mode === 'list');
        for (const button of layout.querySelectorAll('button')) {
            button.setAttribute('aria-pressed', String(button.dataset.layout === mode));
        }
    }
    select(localStorage.getItem('lmh_browser_layout') === 'list' ? 'list' : 'grid');
    layout.addEventListener('click', event => {
        const button = event.target.closest('button');
        if (!button) return;
        select(button.dataset.layout);
        browserWindow?.reflow();
        localStorage.setItem('lmh_browser_layout', button.dataset.layout);
    });
}

export function setupBrowserListeners(elements, onDeleted) {
    setupLayout(elements.browserList);
    initScrollMemory(document.querySelector('.view-container'));

    const chipsBox = document.getElementById('browser-filter-chips');
    if (chipsBox) {
        function refreshChips() {
            for (const chip of chipsBox.querySelectorAll('.filter-chip')) {
                const active = chip.id === 'chip-favorites'
                    ? state.favoritesOnly : state.statusFilter === (chip.dataset.status || null);
                chip.dataset.active = String(active);
                chip.setAttribute('aria-pressed', String(active));
            }
        }
        function applyFilters() {
            refreshChips();
            clearScrollMemory(state.currentPath);
            redrawResults();
        }
        refreshChips();
        document.getElementById('btn-clear-filters')?.addEventListener('click', () => {
            state.favoritesOnly = false;
            state.statusFilter = null;
            applyFilters();
            chipsBox.querySelector('[data-status=""]')?.focus();
        });
        chipsBox.addEventListener('click', (e) => {
            const chip = e.target.closest('.filter-chip');
            if (!chip) return;
            if (chip.id === 'chip-favorites') {
                state.favoritesOnly = !state.favoritesOnly;
            } else if (chip.classList.contains('filter-chip--status')) {
                const val = chip.dataset.status || null;
                state.statusFilter = state.statusFilter === val ? null : val;
            }
            applyFilters();
        });
    }

    // Sort controls listener & initial UI sync
    if (elements.browserSortSelect) {
        elements.browserSortSelect.value = state.sortField;
        elements.browserSortSelect.addEventListener('change', (e) => {
            state.sortField = e.target.value;
            localStorage.setItem('lmh_browser_sort_field', state.sortField);
            clearScrollMemory(state.currentPath);
            redrawResults();
        });
    }

    if (elements.btnBrowserSortOrder && elements.sortOrderIcon) {
        elements.sortOrderIcon.textContent = state.sortOrder === 'desc' ? '↓' : '↑';
        elements.btnBrowserSortOrder.setAttribute('title', state.sortOrder === 'desc' ? '降序' : '升序');
        elements.btnBrowserSortOrder.addEventListener('click', () => {
            state.sortOrder = state.sortOrder === 'asc' ? 'desc' : 'asc';
            localStorage.setItem('lmh_browser_sort_order', state.sortOrder);
            elements.sortOrderIcon.textContent = state.sortOrder === 'desc' ? '↓' : '↑';
            elements.btnBrowserSortOrder.setAttribute('title', state.sortOrder === 'desc' ? '降序' : '升序');
            clearScrollMemory(state.currentPath);
            redrawResults();
        });
    }

    // Search Box Listener
    elements?.btnBrowserSearch?.addEventListener('click', triggerBrowserSearch);
    elements?.browserSearchInput?.addEventListener('keydown', (e) => {
        if (e.isComposing) return;
        if (e.key === 'Enter') triggerBrowserSearch();
        if (e.key === 'Escape') {
            e.preventDefault();
            elements.browserSearchInput.value = '';
            if (elements.browserBreadcrumbs.querySelector('[data-search]')) browsePath(state.currentPath);
        }
    });
    elements?.browserSearchInput?.addEventListener('search', () => {
        if (!elements.browserSearchInput.value && elements.browserBreadcrumbs.querySelector('[data-search]')) {
            browsePath(state.currentPath);
        }
    });

    // Delegated click handling for browser list (folders, files, roots, drives)
    elements?.browserList?.addEventListener('click', e => onBrowserListClick(e, onDeleted));

    // 卡片是 div（role="button" + tabindex="0"），需要显式键盘支持才能被 Tab
    // 到达并用 Enter / Space 激活 —— 此前键盘用户完全无法操作媒体网格。
    // 只处理落在卡片本体上的按键：卡片内部的收藏 / 删除按钮是原生 <button>，
    // 它们自己会处理 Enter / Space，重复处理会让一次按键触发两次动作。
    elements?.browserList?.addEventListener('keydown', (e) => {
        if (e.key !== 'Enter' && e.key !== ' ') return;
        const card = e.target.closest('[data-action]');
        if (!card || card !== e.target) return;
        if (card.tagName === 'BUTTON') return;
        e.preventDefault(); // Space 的默认行为是滚动页面
        onBrowserListClick({ target: card }, onDeleted);
    });

    // Delegated click handling for breadcrumbs
    elements?.browserBreadcrumbs?.addEventListener('click', onBreadcrumbsClick);

    // Delegated thumbnail error fallback (img 'error' does not bubble -> capture phase)
    elements?.browserList?.addEventListener('error', (e) => {
        const img = e.target;
        if (img instanceof HTMLImageElement && img.classList.contains('card-thumb')) {
            const wrapper = img.closest('.card-preview');
            if (wrapper) {
                img.style.display = 'none';
                const fallback = document.createElement('span');
                fallback.className = 'card-preview-icon';
                // Fixed literal SVG from the ICONS map; the dataset keyword only
                // selects between two literals and is never interpolated.
                // XSS-SAFE: pure-literal icon markup, no dynamic interpolation
                fallback.innerHTML = wrapper.dataset.fallbackIcon === 'video' ? ICONS.video() : ICONS.image();
                wrapper.appendChild(fallback);
            }
        }
    }, true);
}
