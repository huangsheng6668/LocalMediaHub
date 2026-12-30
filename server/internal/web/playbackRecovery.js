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
    let online = true;
    let networkRetry = false;

    function waitForConnection() {
        if (timer !== null) timers.clearTimeout(timer);
        timer = null;
        onStatus('网络已断开，连接恢复后自动重试', true);
    }

    function executeRetry() {
        timer = null;
        const retry = recovery;
        recovery = null;
        networkRetry = false;
        if (!retry) return;
        attempt++;
        onStatus('正在重新连接…', false);
        retry();
    }

    function cancelRetry() {
        if (timer !== null) timers.clearTimeout(timer);
        timer = null;
        recovery = null;
        networkRetry = false;
    }

    function reset() {
        cancelRetry();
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
        // Only park actual transport failures. Never turn an online event
        // into a retry for permissions, an exhausted budget or Retry-After.
        networkRetry = status === 0 && !retryAfter;
        if (networkRetry && !online) return waitForConnection();
        const message = [429, 503].includes(status) ? '服务繁忙' : '网络中断';
        onStatus(message + '，' + Math.ceil(delay / 1000) + ' 秒后重试（' + (attempt + 1) + '/3）', false);
        timer = timers.setTimeout(executeRetry, delay);
    }

    return {
        failed, reset, cancelRetry,
        setOnline(value) {
            if (online === value) return;
            online = value;
            if (!networkRetry || !recovery) return;
            if (online) executeRetry();
            else waitForConnection();
        },
        get pending() { return recovery !== null; },
        retryNow() {
            const retry = recovery;
            if (!retry) return;
            reset();
            onStatus('正在重新连接…', false);
            retry();
        },
        playing(now) {
            cancelRetry();
            healthySince ??= now;
            if (now - healthySince >= 15000) attempt = 0;
        },
        interrupted() { healthySince = null; },
    };
}
