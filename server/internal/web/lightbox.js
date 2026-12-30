// Lightbox (image preview) feature module: extracted from app.js
// (openMedia + openImageLightbox + renderLightboxImage + navigateLightbox + listeners).
import { state } from './state.js';
import { elements } from './dom.js';
import { withMediaAuthToken } from './api.js';
import { encodeRoutePath } from './utils.js';
import { openVideoPlayer } from './videoPlayer.js';
import { showToast } from './toast.js';
import { openModalFocus, closeModalFocus } from './modalFocus.js';

// Open Video/Image assets with defense-in-depth text interceptor
export function openMedia(file, files = state.currentFiles) {
    if (!file) return;
    const ext = (file.extension || (file.path ? file.path.slice(file.path.lastIndexOf('.')) : '')).toLowerCase();
    const isText = file.media_type === 'text' || ['.txt', '.epub', '.mobi', '.azw3'].includes(ext);
    if (isText) {
        if (['.txt', '.epub'].includes(ext) || file.media_type === 'text') {
            window.location.hash = `#/read?path=${encodeURIComponent(file.path)}`;
        } else {
            showToast('暂不支持该格式（仅支持 .txt / .epub）', 'info');
        }
        return;
    }
    if (file.media_type === 'video') {
        openVideoPlayer(file);
    } else if (file.media_type === 'image') {
        openImageLightbox(file, files);
    }
}

let scale = 1;
let panX = 0;
let panY = 0;
let drag = null;
let stitchObserver = null;
let scrollFrame = 0;
let keyTimer = null;

function cancelRepeat() {
    clearTimeout(keyTimer);
    keyTimer = null;
}

function flushRepeat() {
    if (keyTimer !== null) showSingle();
}

function originalURL(file) {
    return withMediaAuthToken(state.isSystemBrowse
        ? state.apiBase + '/api/v1/system/original?path=' + encodeURIComponent(file.path)
        : state.apiBase + '/api/v1/images/' + encodeRoutePath(file.path) + '/original');
}

function releaseImages() {
    cancelRepeat();
    stitchObserver?.disconnect();
    stitchObserver = null;
    if (scrollFrame) cancelAnimationFrame(scrollFrame);
    scrollFrame = 0;
    drag = null;
    elements.lightboxImg.removeAttribute('src');
    for (const img of elements.lightboxStitchView.querySelectorAll('img')) releasePage(img.parentElement);
    elements.lightboxStitchView.replaceChildren();
}

function closeLightbox() {
    releaseImages();
    state.lightboxFiles = [];
    state.lightboxIndex = -1;
    closeModalFocus(elements.modalImagePreview);
}

function openImageLightbox(file, files) {
    // Keep the order and active filters of the grid the user opened.
    state.lightboxFiles = files.filter(f => f.media_type === 'image');
    state.lightboxIndex = state.lightboxFiles.findIndex(f => f.path === file.path);
    if (state.lightboxIndex < 0) {
        state.lightboxFiles = [file];
        state.lightboxIndex = 0;
    }
    openModalFocus(elements.modalImagePreview, '#btn-close-image-modal');
    renderMode();
}

function updateCaption() {
    const { lightboxFiles: files, lightboxIndex: i, lightboxStitchMode: stitch } = state;
    elements.lightboxCaption.textContent = files[i].name;
    elements.lightboxCaption.title = files[i].name;
    elements.lightboxPosition.textContent = (i + 1) + ' / ' + files.length;
    elements.btnImagePrev.disabled = files.length === 1 || (stitch && i === 0);
    elements.btnImageNext.disabled = files.length === 1 || (stitch && i === files.length - 1);
}

function showSingle() {
    cancelRepeat();
    const file = state.lightboxFiles[state.lightboxIndex];
    const img = elements.lightboxImg;
    drag = null;
    img.hidden = true;
    img.alt = file.name;
    elements.lightboxState.textContent = '正在加载原图…';
    elements.btnImageRetry.hidden = true;
    elements.lightboxZoom.hidden = true;
    setZoom(1);
    img.src = originalURL(file);
    updateCaption();
}

function setZoom(value) {
    scale = Math.max(1, Math.min(4, value));
    const frame = elements.lightboxSingleView;
    const img = elements.lightboxImg;
    const clamp = (v, overflow) => {
        const limit = Math.max(0, overflow / 2);
        return Math.min(limit, Math.max(-limit, v));
    };
    if (scale === 1) {
        panX = panY = 0;
    } else {
        panX = clamp(panX, img.offsetWidth * scale - frame.clientWidth);
        panY = clamp(panY, img.offsetHeight * scale - frame.clientHeight);
    }
    img.style.transform = 'translate(' + panX + 'px,' + panY + 'px) scale(' + scale + ')';
    frame.classList.toggle('zoomed', scale > 1);
    const controls = elements.lightboxZoom;
    controls.querySelector('[data-zoom=reset]').textContent = scale * 100 + '%';
    controls.querySelector('[data-zoom=in]').disabled = scale === 4;
    controls.querySelector('[data-zoom=out]').disabled = scale === 1;
}

function renderMode() {
    releaseImages();
    const stitch = state.lightboxStitchMode;
    elements.btnImageModeToggle.textContent = stitch ? '单张模式' : '拼接模式';
    elements.lightboxSingleView.hidden = stitch;
    elements.lightboxStitchView.hidden = !stitch;
    elements.lightboxZoom.hidden = true;
    if (stitch) {
        updateCaption();
        renderStitch();
    } else showSingle();
}

function navigate(dir, repeating = false) {
    const count = state.lightboxFiles.length;
    if (count < 2) return;
    if (state.lightboxStitchMode) {
        const index = Math.max(0, Math.min(count - 1, state.lightboxIndex + dir));
        elements.lightboxStitchView.children[index].scrollIntoView({ block: 'start' });
    } else {
        state.lightboxIndex = (state.lightboxIndex + dir + count) % count;
        if (!repeating) return showSingle();
        // The first key press is immediate. During OS repeat keep the counter
        // responsive without downloading every intermediate full-resolution file.
        if (keyTimer === null) {
            drag = null;
            elements.lightboxImg.hidden = true;
            elements.lightboxImg.removeAttribute('src');
            elements.lightboxZoom.hidden = true;
            elements.btnImageRetry.hidden = true;
            elements.lightboxState.textContent = '正在切换图片…';
        }
        updateCaption();
        clearTimeout(keyTimer);
        keyTimer = setTimeout(showSingle, 120); // lost keyup / focus change
    }
}

// Reserve space before assigning a source. Without a height the entire
// directory of lazy images can look visible during the first layout.
function renderStitch() {
    const view = elements.lightboxStitchView;
    const fragment = document.createDocumentFragment();
    if (typeof IntersectionObserver !== 'undefined') {
        stitchObserver = new IntersectionObserver((entries, observer) => {
            if (stitchObserver !== observer) return;
            for (const { target, isIntersecting } of entries) {
                if (isIntersecting) loadPage(target);
                else releasePage(target);
            }
        }, { root: view, rootMargin: '100% 0px' });
    }
    state.lightboxFiles.forEach((file, i) => {
        const page = document.createElement('div');
        page.className = 'stitch-image-item';
        page.dataset.index = i;
        fragment.append(page);
        if (stitchObserver) stitchObserver.observe(page);
        else loadPage(page);
    });
    view.append(fragment);
    view.children[state.lightboxIndex].scrollIntoView({ block: 'start' });
}

function releasePage(page) {
    const img = page.querySelector('img');
    if (img) {
        img.onload = img.onerror = null;
        img.removeAttribute('src');
    }
    page.replaceChildren();
}

function loadPage(page) {
    if (page.firstElementChild?.tagName === 'IMG') return;
    const file = state.lightboxFiles[Number(page.dataset.index)];
    const img = document.createElement('img');
    img.alt = file.name;
    if (!stitchObserver) img.loading = 'lazy';
    img.decoding = 'async';
    img.onload = () => {
        if (page.firstElementChild !== img) return;
        // Preserve the layout after releasing an offscreen original.
        page.style.aspectRatio = img.naturalWidth + ' / ' + img.naturalHeight;
    };
    img.onerror = () => {
        if (page.firstElementChild !== img) return;
        const button = document.createElement('button');
        button.textContent = '重新加载 · ' + file.name;
        button.onclick = () => loadPage(page);
        page.replaceChildren(button);
    };
    page.replaceChildren(img);
    img.src = originalURL(file);
}

function followStitchScroll() {
    if (scrollFrame) return;
    scrollFrame = requestAnimationFrame(() => {
        scrollFrame = 0;
        const view = elements.lightboxStitchView;
        if (view.hidden || !view.childElementCount) return;
        let low = 0;
        let high = view.childElementCount - 1;
        const top = view.getBoundingClientRect().top + 2;
        while (low < high) {
            const mid = (low + high) >> 1;
            if (view.children[mid].getBoundingClientRect().bottom <= top) low = mid + 1;
            else high = mid;
        }
        if (view.scrollTop + view.clientHeight >= view.scrollHeight - 1 && view.scrollTop > 0) {
            low = view.childElementCount - 1;
        }
        if (state.lightboxIndex === low) return;
        state.lightboxIndex = low;
        updateCaption();
    });
}

export function setupLightboxListeners(elements) {
    const frame = elements.lightboxSingleView;
    const img = elements.lightboxImg;
    elements.btnCloseImageModal.addEventListener('click', closeLightbox);
    elements.btnImagePrev.addEventListener('click', () => navigate(-1));
    elements.btnImageNext.addEventListener('click', () => navigate(1));
    elements.btnImageRetry.addEventListener('click', showSingle);
    elements.btnImageModeToggle.addEventListener('click', () => {
        state.lightboxStitchMode = !state.lightboxStitchMode;
        localStorage.setItem('lightboxStitchMode', state.lightboxStitchMode);
        renderMode();
    });
    elements.lightboxStitchView.addEventListener('scroll', followStitchScroll, { passive: true });
    img.addEventListener('load', () => {
        if (!img.hasAttribute('src')) return;
        elements.lightboxState.textContent = '';
        img.hidden = false;
        elements.lightboxZoom.hidden = false;
    });
    img.addEventListener('error', () => {
        if (!img.hasAttribute('src')) return;
        elements.lightboxState.textContent = '原图加载失败';
        elements.btnImageRetry.hidden = false;
    });
    elements.lightboxZoom.addEventListener('click', e => {
        const action = e.target.closest('button')?.dataset.zoom;
        if (action) setZoom(action === 'reset' ? 1 : scale + (action === 'in' ? 0.5 : -0.5));
    });
    frame.addEventListener('dblclick', () => {
        if (!img.hidden) setZoom(scale > 1 ? 1 : 2);
    });
    frame.addEventListener('pointerdown', e => {
        if (!e.isPrimary || e.button !== 0 || img.hidden) return;
        frame.setPointerCapture(e.pointerId);
        drag = { id: e.pointerId, x: e.clientX, y: e.clientY, panX, panY };
    });
    frame.addEventListener('pointermove', e => {
        if (drag?.id !== e.pointerId || scale === 1) return;
        panX = drag.panX + e.clientX - drag.x;
        panY = drag.panY + e.clientY - drag.y;
        setZoom(scale);
    });
    frame.addEventListener('pointerup', e => {
        if (drag?.id !== e.pointerId) return;
        const dx = e.clientX - drag.x;
        const dy = e.clientY - drag.y;
        drag = null;
        if (scale === 1 && Math.abs(dx) >= 48 && Math.abs(dx) > Math.abs(dy) * 1.5) navigate(dx > 0 ? -1 : 1);
    });
    frame.addEventListener('lostpointercapture', () => { drag = null; });
    window.addEventListener('resize', () => {
        if (state.lightboxFiles.length && !frame.hidden) setZoom(scale);
    });
    document.addEventListener('keyup', e => {
        if (e.key === 'ArrowLeft' || e.key === 'ArrowRight') flushRepeat();
    });
    document.addEventListener('keydown', e => {
        if (!elements.modalImagePreview.classList.contains('active') || e.ctrlKey || e.metaKey || e.altKey) return;
        if (e.key === 'ArrowLeft') navigate(-1, e.repeat);
        else if (e.key === 'ArrowRight') navigate(1, e.repeat);
        else if (e.key === 'Escape') closeLightbox();
        else if (!elements.lightboxZoom.hidden && ['+', '=', '-', '0'].includes(e.key)) {
            setZoom(e.key === '0' ? 1 : scale + (e.key === '-' ? -0.5 : 0.5));
        } else return;
        e.preventDefault();
    });
}
