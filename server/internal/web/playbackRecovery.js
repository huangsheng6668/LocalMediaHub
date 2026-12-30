// Extra recovery after the browser or hls.js has exhausted its own retries.
// Retry-After is a minimum. Long server delays need a manual decision.
export function retryDelay(status, attempt, retryAfter, now = Date.now()) {
    const backoff = [1000, 2500, 5000][attempt];
    if (backoff == null || ![0, 408, 429, 500, 502, 503, 504].includes(status)) return null;
    const seconds = Number(retryAfter);
    const hint = Number.isFinite(seconds) ? seconds * 1000 : Date.parse(retryAfter) - now;
    if (hint > 30000) return null;
    return Math.max(backoff, hint || 0);
}

// A retry belongs to one source. Short bursts of successful playback must
// not restart the retry budget on a flapping connection.
export function createRecovery(onStatus, timers = globalThis) {
    let attempt = 0;
    let timer = null;
    let recovery = null;
    let healthySince = null;

    function reset() {
        if (timer !== null) timers.clearTimeout(timer);
        timer = null;
        recovery = null;
        healthySince = null;
        attempt = 0;
    }

    function failed(status, retryAfter, retry) {
        if (recovery) return;
        healthySince = null;
        recovery = retry;
        const delay = retryDelay(status, attempt, retryAfter);
        if (delay == null) {
            const message = status === 401 || status === 403 ? '无权播放，请检查访问令牌'
                : status === 404 ? '视频或分片不可用' : '播放中断';
            onStatus(message, true);
            return;
        }
        attempt++;
        const message = [429, 503].includes(status) ? '服务繁忙' : '网络中断';
        onStatus(message + '，' + Math.ceil(delay / 1000) + ' 秒后重试（' + attempt + '/3）', false);
        timer = timers.setTimeout(() => {
            timer = null;
            recovery = null;
            onStatus('正在重新连接…', false);
            retry();
        }, delay);
    }

    return {
        failed, reset,
        get pending() { return recovery !== null; },
        retryNow() {
            const retry = recovery;
            if (!retry) return;
            reset();
            onStatus('正在重新连接…', false);
            retry();
        },
        playing(now) {
            if (timer !== null) timers.clearTimeout(timer);
            timer = null;
            recovery = null;
            healthySince ??= now;
            if (now - healthySince >= 15000) attempt = 0;
        },
        interrupted() { healthySince = null; },
    };
}
