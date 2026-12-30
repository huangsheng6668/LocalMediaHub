import { state } from './state.js';
import { apiRequest, withMediaAuthToken } from './api.js';
import { elements } from './dom.js';
import { formatSize, encodeRoutePath, formatTranscodeStatus, escapeHtml } from './utils.js';
import { openVideoPlayer } from './videoPlayer.js';
import { renderSection as renderBookshelfSection } from './bookshelf.js';
import { showToast } from './toast.js';

const numberFormat = new Intl.NumberFormat('zh-CN');
const dateFormat = new Intl.DateTimeFormat('zh-CN', { year: 'numeric', month: '2-digit', day: '2-digit' });
let currentRequest;

export function cancelDashboard() {
    currentRequest?.abort();
    currentRequest = null;
}

function setStatus(status, message) {
    elements.dashboardStatus.dataset.state = status;
    elements.dashboardStatus.textContent = message;
}

function showSummary(data, message) {
    for (const [key, el] of [['texts', elements.statTexts], ['videos', elements.statVideos], ['images', elements.statImages]]) {
        el.textContent = data ? numberFormat.format(data[key]) : '—';
    }
    const items = data?.recent_videos || [];
    state.dashboardRecentFiles = items;
    const list = elements.dashboardRecent;
    list.classList.toggle('empty-state', !items.length);
    if (!items.length) {
        if (message) {
            list.textContent = message;
        } else {
            // XSS-SAFE: static empty state and settings link.
            list.innerHTML = `
                <svg width="36" height="36" viewBox="0 0 24 24" stroke="currentColor" fill="none" stroke-width="1.4" stroke-linejoin="round" aria-hidden="true"><rect x="2" y="5" width="14" height="14" rx="2"/><path d="m16 10 6-3v10l-6-3"/></svg>
                <p>媒体库中暂无视频</p>
                <a class="dashboard-link" href="#/settings">检查扫描目录</a>`;
        }
        return;
    }
    // XSS-SAFE: escaped strings, numeric index and formatted dates/sizes only.
    list.innerHTML = items.map((file, index) => {
        const thumb = withMediaAuthToken(`${state.apiBase}/api/v1/videos/${encodeRoutePath(file.path)}/thumbnail`);
        const modified = Date.parse(file.modified_time);
        const date = Number.isFinite(modified) ? ' · ' + dateFormat.format(modified) : '';
        return `
            <button type="button" class="recent-item" data-index="${index}">
                <span class="recent-item__preview">
                    <svg viewBox="0 0 24 24" width="22" height="22" fill="currentColor" aria-hidden="true"><path d="M7 4v16l13-8Z"/></svg>
                    <img class="recent-item__thumb" src="${escapeHtml(thumb)}" alt="" loading="lazy" decoding="async">
                </span>
                <span class="recent-item__body">
                    <span class="recent-item__name" title="${escapeHtml(file.name)}">${escapeHtml(file.name)}</span>
                    <span class="recent-item__detail num-tabular">${formatSize(file.size)}${date}</span>
                </span>
                <svg class="recent-item__play" viewBox="0 0 24 24" width="22" height="22" fill="none" stroke="currentColor" stroke-width="1.5" aria-hidden="true"><circle cx="12" cy="12" r="9.5"/><path d="M10 8v8l6-4Z" fill="currentColor" stroke="none"/></svg>
            </button>`;
    }).join('');
}

function showTranscode(payload) {
    const { encoder, sessions } = formatTranscodeStatus(payload);
    elements.infoTranscodeEncoder.textContent = encoder;
    elements.infoTranscodeSessions.textContent = sessions;
}

// Both panels render independently. A slow scan must not hold up the encoder
// status, and late responses from an earlier visit must not repaint this one.
export async function renderDashboard({ refresh = false } = {}) {
    cancelDashboard();
    const button = elements.btnRefreshDashboard;
    button.disabled = true;
    if (!refresh) renderBookshelfSection(elements.dashboardBookshelf, state.configLoaded);
    if (!state.configLoaded) {
        setStatus('error', '未连接');
        showSummary(null, '连接服务后可查看视频');
        showTranscode(null);
        return;
    }

    const controller = new AbortController();
    currentRequest = controller;
    const { signal } = controller;
    const options = { signal, cache: 'no-cache' };
    setStatus('loading', '正在更新…');
    const summary = apiRequest(`${state.apiBase}/api/v1/admin/dashboard`, options)
        .then(data => {
            if (signal.aborted) return;
            showSummary(data);
        })
        .catch(error => {
            if (signal.aborted) return;
            showSummary(null, '媒体库读取失败，请重试');
            throw error;
        });
    const transcode = apiRequest(`${state.apiBase}/api/v1/admin/transcode/status`, options)
        .then(data => {
            if (!signal.aborted) showTranscode(data);
        })
        .catch(error => {
            if (signal.aborted) return;
            showTranscode(null);
            throw error;
        });

    const results = await Promise.allSettled([summary, transcode]);
    if (signal.aborted) return;
    currentRequest = null;
    const failed = results.filter(r => r.status === 'rejected');
    if (failed.some(r => r.reason?.status === 401)) setStatus('error', '需要授权');
    else if (failed.length) setStatus('error', failed.length === 2 ? '更新失败' : '部分数据不可用');
    else setStatus('ready', '已连接');
    button.disabled = false;
    button.querySelector('span').textContent = failed.length ? '重试' : '刷新';
}

async function copyAddress() {
    try {
        // Clipboard API is unavailable on many plain HTTP LAN origins.
        if (navigator.clipboard?.writeText) {
            await navigator.clipboard.writeText(window.location.origin);
        } else {
            const selection = window.getSelection();
            const range = document.createRange();
            range.selectNodeContents(elements.infoHost);
            selection.removeAllRanges();
            selection.addRange(range);
            if (!document.execCommand('copy')) throw new Error('copy unavailable');
            selection.removeAllRanges();
        }
        showToast('已复制访问地址', 'success');
    } catch {
        showToast('复制失败，请手动复制访问地址', 'error');
    }
}

export function setupDashboardListeners(elements) {
    elements.btnCopyAddress.addEventListener('click', copyAddress);
    elements.btnRefreshDashboard.addEventListener('click', () => renderDashboard({ refresh: true }));
    elements.dashboardRecent.addEventListener('click', e => {
        const item = e.target.closest('button[data-index]');
        const file = item && state.dashboardRecentFiles[Number(item.dataset.index)];
        if (file) openVideoPlayer(file);
    });
    // Removing a failed thumbnail reveals the play icon underneath.
    elements.dashboardRecent.addEventListener('error', e => {
        if (e.target.matches('img.recent-item__thumb')) e.target.remove();
    }, true);
}
