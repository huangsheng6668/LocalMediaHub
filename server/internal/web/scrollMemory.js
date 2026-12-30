// 锚点式滚动记忆：按目录路径记住"首个可见卡片 + 视口内偏移"，重渲染后按锚点卡片复位。
import { state } from './state.js';

const memory = new Map(); // dirPath -> { anchorPath, offset }

// The browser grid fills rows in DOM order. All cards in a row share a
// bottom edge, so find the first bottom strictly below the viewport top.
// Read geometry lazily to avoid measuring the entire directory on scroll.
export function captureScrollAnchor(cards, containerTop = 0, measure = card => card) {
    let low = 0;
    let high = cards?.length || 0;
    let first = null;
    while (low < high) {
        const mid = Math.floor((low + high) / 2);
        const card = measure(cards[mid]);
        if (card && card.bottom > containerTop) {
            first = card;
            high = mid;
        } else {
            low = mid + 1;
        }
    }
    return first && { anchorPath: first.path, offset: Math.round(first.top - containerTop) };
}

// 目标 scrollTop = 当前滚动 + 锚点当前视口内偏移 - 捕获 offset。
// 必须用 getBoundingClientRect 差值而非 offsetTop：浏览器列表的滚动容器链
// （.media-card → .browser-grid → .view-section → .view-container）没有任何定位
// 祖先，offsetParent 是 body，offsetTop 会混入容器顶以上的常量偏移（≈57px）。
export function restoreScrollTop(elTopInContainer, containerScrollTop, offset = 0) {
    return Math.round(elTopInContainer + (containerScrollTop || 0) - (offset || 0));
}

export function rememberScroll(dirPath, anchor) {
    if (anchor) memory.set(dirPath, anchor);
}

export function recallScroll(dirPath) {
    return memory.get(dirPath) || null;
}

export function clearScrollMemory(dirPath) {
    if (dirPath) memory.delete(dirPath);
    else memory.clear();
}

function measureCard(el) {
    const { top, bottom } = el.getBoundingClientRect();
    return { path: el.dataset.path, top, bottom };
}

export function initScrollMemory(container) {
    if (!container) return;
    // A live collection follows chunk appends and whole-list replacements.
    const list = container.querySelector('#browser-list') || container;
    const cards = list.children;
    let lastCapture = -Infinity;
    container.addEventListener('scroll', () => {
        // A virtual grid updates its own anchor after filling the new window.
        if (document.body.dataset.activeTab !== 'browser' || list.classList?.contains('browser-window')) return;
        const now = Date.now();
        if (now - lastCapture < 200) return;
        if (!cards[0]?.matches('.media-card[data-path]')) return;
        lastCapture = now;
        const anchor = captureScrollAnchor(cards, container.getBoundingClientRect().top, measureCard);
        rememberScroll(state.currentPath, anchor);
    }, { passive: true });
}

export function restoreScrollMemory(container, dirPath) {
    const mem = recallScroll(dirPath);
    if (!mem || !container) return false;
    const escapeFn = (typeof CSS !== 'undefined' && CSS.escape)
        ? CSS.escape
        : ((typeof window !== 'undefined' && window.CSS && window.CSS.escape)
            ? window.CSS.escape
            : null);
    const escaped = escapeFn ? escapeFn(mem.anchorPath) : mem.anchorPath.replace(/"/g, '\\"');
    const el = container.querySelector(`.media-card[data-path="${escaped}"]`);
    if (!el) return false; // 锚点消失（排序/筛选/内容变化）→ 安全放弃
    const elTopInContainer = el.getBoundingClientRect().top - container.getBoundingClientRect().top;
    container.scrollTop = restoreScrollTop(elTopInContainer, container.scrollTop, mem.offset);
    return true;
}
