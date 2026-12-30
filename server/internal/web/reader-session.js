// Per-book position, resume and active reading time. This module owns the
// heartbeat, progress debounce and page visibility lifecycle.
import { reportState, fetchState, computeReportPayload } from './library.js';
import { createReadingTimer } from './readingTimer.js';
import { visibleProgress } from './progress.js';

const STORAGE_PREFIX = 'book_progress:';

// Pure helper: decide which chapter/paragraph to open at. URL params win
// (TOC / bookmark deep links); otherwise the saved localStorage progress
// restores chapter + first-visible paragraph. Legacy payloads without
// paraIndex degrade to chapter-top. Exported for unit testing.
export function resolveResume({ chapterParam, paraParam, saved, chapterCount }) {
    const maxIdx = Math.max(0, chapterCount - 1);
    let startIdx = 0;
    let resumePara = null;
    if (chapterParam !== undefined && chapterParam !== null) {
        startIdx = clamp(parseInt(chapterParam, 10) || 0, 0, maxIdx);
        if (paraParam !== undefined && paraParam !== null) {
            resumePara = parseInt(paraParam, 10) || 0;
        }
    } else if (saved) {
        startIdx = clamp(saved.chapterIndex || 0, 0, maxIdx);
        const p = saved.paraIndex || 0;
        if (p > 0) resumePara = p;
    }
    return { startIdx, resumePara };
}

// Per-book progress persistence (localStorage, best-effort).
function loadProgress(p) {
    try { return JSON.parse(localStorage.getItem(STORAGE_PREFIX + p) || 'null'); }
    catch (e) { return null; }
}
function saveProgress(p, prog) {
    try { localStorage.setItem(STORAGE_PREFIX + p, JSON.stringify(prog)); }
    catch (e) { /* Quota / private mode — ignore. */ }
}

function clamp(n, lo, hi) { return Math.max(lo, Math.min(hi, n)); }

export function createReadingSession({
    path, chapterCount, chapterParam, paraParam, content, signal, getCurrentIndex, isScroll,
}) {
    const saved = loadProgress(path);
    const resume = resolveResume({ chapterParam, paraParam, saved, chapterCount });
    // Start the state request alongside the initial chapter fetch. Application
    // waits for that render and checks for a newer navigation before writing.
    const remote = chapterParam == null && paraParam == null ? fetchState(path, signal) : null;
    const timer = createReadingTimer();
    let lastReported = null;
    let progressDelay = null;
    // Programmatic scrolls during local resume and prepending a chapter must
    // not preempt a newer remote position. Direct user interaction does.
    let moved = false;
    for (const event of ['wheel', 'keydown', 'pointerdown']) {
        content.addEventListener(event, () => { moved = true; }, { once: true, passive: true, signal });
    }

    async function restoreRemote(stillInitial, navigate) {
        if (!remote) return;
        const srv = (await remote)?.state;
        if (signal.aborted || moved || !stillInitial() || !srv?.last_read_at ||
            srv.last_read_at <= (saved?.lastReadAt || 0)) return;
        const chapterIndex = srv.chapter_index;
        if (!Number.isInteger(chapterIndex) || chapterIndex < 0 || chapterIndex >= chapterCount) return;
        const paraIndex = Math.max(0, Number(srv.para_index) || 0);
        if ((paraIndex > 0 || chapterIndex !== getCurrentIndex()) &&
            !await navigate(chapterIndex, paraIndex)) return;
        if (!signal.aborted) saveProgress(path, { chapterIndex, paraIndex, lastReadAt: srv.last_read_at });
    }

    function rememberChapter(chapterIndex, initial = false) {
        if (!initial || !saved) {
            saveProgress(path, { chapterIndex, paraIndex: 0, lastReadAt: Date.now() });
        }
        lastReported = null;
    }

    function persistVisible(delta) {
        // A hidden or detached reader has no layout. Never replace the saved
        // position with the tail of an invisible, preloaded chapter.
        if (!content.isConnected || content.offsetParent === null) return;
        const position = visibleProgress(content, getCurrentIndex(), isScroll());
        if (!position) return;
        const { chapterIndex, paraIndex } = position;
        const local = { chapterIndex, paraIndex, lastReadAt: Date.now() };
        saveProgress(path, local);
        const report = computeReportPayload({ ...position, totalChapters: chapterCount });
        lastReported = { ...local, ...report };
        reportState(path, { ...lastReported, readSecondsDelta: delta ?? timer.takeDelta() });
    }

    function scheduleSave() {
        clearTimeout(progressDelay);
        progressDelay = setTimeout(() => {
            progressDelay = null;
            persistVisible();
        }, 800);
    }

    function flushTime() {
        const delta = timer.takeDelta();
        if (delta <= 0) return;
        // A whole interval can pass before the first scroll event.
        if (!lastReported) persistVisible(delta);
        else reportState(path, { ...lastReported, lastReadAt: Date.now(), readSecondsDelta: delta });
    }

    function hide() {
        if (!timer.isRunning()) return;
        clearTimeout(progressDelay);
        progressDelay = null;
        timer.stop();
        persistVisible();
        flushTime();
    }

    function visibilityChanged() {
        if (document.hidden) hide();
        else timer.start();
    }

    if (!document.hidden) timer.start();
    const heartbeat = setInterval(flushTime, 30000);
    heartbeat.unref?.(); // Don't keep a node:test process alive.
    window.addEventListener('pagehide', hide);
    document.addEventListener('visibilitychange', visibilityChanged);

    function dispose() {
        clearInterval(heartbeat);
        clearTimeout(progressDelay);
        window.removeEventListener('pagehide', hide);
        document.removeEventListener('visibilitychange', visibilityChanged);
        timer.stop();
        if (progressDelay !== null) persistVisible();
        flushTime();
    }

    return { ...resume, rememberChapter, scheduleSave, restoreRemote, dispose };
}
