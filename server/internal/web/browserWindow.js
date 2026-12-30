// Keep complete rows on both sides of the viewport. CSS still owns breakpoints
// and column widths. Fixed grid tracks make offscreen geometry independent of
// thumbnail loads, titles, and the number of already rendered cards.
export function cardRange(total, columns, firstRow, visibleRows) {
    const rows = Math.ceil(total / columns);
    const row = Math.max(0, Math.min(firstRow, rows - 1));
    const extra = Math.max(3, visibleRows);
    const start = Math.max(0, row - extra) * columns;
    const end = Math.min(total, (row + visibleRows + extra) * columns);
    return { start, end };
}

// Moving the window by one row should not detach the images and controls
// that are still in view. The ranges are half-open and use global indices.
export function patchCards(list, old, next, build) {
    if (!old || old.end <= next.start || old.start >= next.end) {
        list.replaceChildren(build(next.start, next.end));
        return;
    }
    for (let i = old.start; i < next.start; i++) list.firstElementChild.remove();
    for (let i = old.end; i > next.end; i--) list.lastElementChild.remove();
    if (next.start < old.start) list.prepend(build(next.start, old.start));
    if (next.end > old.end) list.append(build(old.end, next.end));
}

export function mountBrowserWindow({ list, viewport, total, anchorIndex, build, remember }) {
    if (total < 480 || typeof ResizeObserver === 'undefined' || !viewport?.clientHeight || !list.clientWidth) return null;
    list.replaceChildren();
    list.classList.add('browser-window');
    let columns, stride, gap, bottom, range, visible;
    let frame = 0;
    let disposed = false;
    const depth = () => viewport.getBoundingClientRect().top - list.getBoundingClientRect().top;

    function fill(row) {
        const next = cardRange(total, columns, row, visible);
        const before = next.start / columns;
        const after = Math.ceil((total - next.end) / columns);
        list.style.paddingTop = before * stride + 'px';
        list.style.paddingBottom = bottom + after * stride + 'px';
        patchCards(list, range, next, build);
        range = next;
    }

    function measure(initial) {
        if (disposed || !list.clientWidth) return;
        const style = getComputedStyle(list);
        const tracks = style.gridTemplateColumns.split(/\s+/).length;
        const nextGap = parseFloat(style.rowGap);
        const step = parseFloat(style.gridAutoRows) + nextGap;
        const height = Math.ceil(viewport.clientHeight / step) + 1;
        if (columns === tracks && stride === step && visible === height && gap === nextGap) return;
        const y = depth();
        const index = initial ? Math.max(0, anchorIndex)
            : Math.min(total - 1, Math.max(0, Math.floor(y / stride)) * columns);
        const offset = initial || y < 0 ? 0 : Math.min(y % stride, step - nextGap - 1);
        if (initial) bottom = parseFloat(style.paddingBottom);
        columns = tracks;
        stride = step;
        visible = height;
        gap = nextGap;
        const row = Math.floor(index / columns);
        fill(row);
        if (!initial && y >= 0) viewport.scrollTop += row * stride + offset - depth();
    }

    function update() {
        frame = 0;
        const y = depth();
        const row = Math.max(0, Math.min(Math.ceil(total / columns) - 1, Math.floor((y + gap) / stride)));
        const start = row * columns;
        const end = Math.min(total, start + visible * columns);
        // Refill only when nearing an edge. A fling can skip the entire window.
        if ((range.start > 0 && start < range.start + columns * 2) ||
            (range.end < total && end > range.end - columns * 2)) fill(row);
        const card = list.children[start - range.start];
        if (card) remember({ anchorPath: card.dataset.path, offset: Math.round(row * stride - y) });
    }

    function schedule() {
        if (!frame) frame = requestAnimationFrame(update);
    }

    measure(true);
    const resize = new ResizeObserver(() => measure(false));
    resize.observe(viewport);
    resize.observe(list);
    viewport.addEventListener('scroll', schedule, { passive: true });
    schedule();
    return {
        reflow: () => measure(false),
        dispose() {
            disposed = true;
            resize.disconnect();
            viewport.removeEventListener('scroll', schedule);
            if (frame) cancelAnimationFrame(frame);
            list.classList.remove('browser-window');
            list.style.paddingTop = list.style.paddingBottom = '';
        },
    };
}
