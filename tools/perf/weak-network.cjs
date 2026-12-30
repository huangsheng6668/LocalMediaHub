// Real browser + embedded app + signed local HTTP + real MediaSource/FFmpeg.
// Generate a fresh private library per comparison, prime identical completed
// transcodes, then vary only the binary. No external traffic or media.
const { chromium } = require('playwright');
const { spawn, execFileSync } = require('node:child_process');
const { randomBytes } = require('node:crypto');
const { once } = require('node:events');
const { createServer } = require('node:net');
const { setTimeout: wait } = require('node:timers/promises');
const fs = require('node:fs');
const path = require('node:path');
const os = require('node:os');
const assert = require('node:assert/strict');

// With LMH_COLD_HLS=1 each sample starts its own server with no prior FFmpeg session.
const cold = process.env.LMH_COLD_HLS === '1';
const profile = { latency: 180, downloadThroughput: 500000, uploadThroughput: 125000 };
const directHoldMs = 9500;
const stallMs = 11500;
const offlineMs = 9500;
const returnDeadlineMs = 4500;
const sleepUntil = async (condition, message) => {
    for (let i = 0; i < 200; i++) {
        if (await condition()) return;
        await wait(100);
    }
    throw Error(message);
};

async function launch(root, binary) {
    const cwd = fs.mkdtempSync(path.join(root, 'server-'));
    const socket = createServer();
    socket.listen(0, '127.0.0.1');
    await once(socket, 'listening');
    const { port } = socket.address();
    socket.close();
    await once(socket, 'close');
    const origin = 'http://127.0.0.1:' + port;
    const media = path.join(root, 'media');
    const token = randomBytes(24).toString('hex');
    const config = fs.readFileSync(path.resolve(__dirname, '../../server/config.example.yaml'), 'utf8')
        .replace('host: "0.0.0.0"', 'host: "127.0.0.1"').replace('port: 8000', 'port: ' + port)
        .replace('token: ""', 'token: "' + token + '"').replace('  roots: []', '  roots: ' + JSON.stringify([media]));
    assert(config.includes('host: "127.0.0.1"') && config.includes(token) && config.includes(media));
    fs.writeFileSync(path.join(cwd, 'config.yaml'), config, { mode: 0o600 });
    const child = spawn(path.resolve(binary), ['--headless'], { cwd, stdio: 'ignore' });
    const exited = once(child, 'exit');
    async function stop() {
        if (child.exitCode === null) child.kill('SIGINT');
        await exited;
    }
    try {
        await sleepUntil(() => fetch(origin).then(r => r.ok).catch(() => false), 'No server');
        const mkv = path.join(media, 'film.mkv');
        for (const anchor of cold ? [] : [12, 4, 1]) {
            const url = origin + '/api/v1/media/hls/playlist?path=' + encodeURIComponent(mkv) + '&start=' + anchor;
            await sleepUntil(async () => {
                const r = await fetch(url, { headers: { Authorization: 'Bearer ' + token } });
                assert.equal(r.status, 200);
                return (await r.text()).includes('#EXT-X-ENDLIST');
            }, 'Unfinished transcode');
        }
        return { origin, token, mkv, mp4: path.join(media, 'film.mp4'), stop };
    } catch (e) { await stop(); throw e; }
}

async function measure(browser, server) {
    const page = await browser.newPage({ viewport: { width: 1280, height: 810 } });
    const cdp = await page.context().newCDPSession(page);
    const network = offline => cdp.send('Network.emulateNetworkConditions', { ...profile, offline });
    const issues = [];
    page.on('pageerror', e => issues.push(e.message));
    const delivered = new Set();
    const playlists = { 1: 0, 4: 0, 12: 0 };
    let directAttempts = 0;
    let offline = false, offlineRequests = 0, delayed = 0, range = false;
    page.on('request', req => {
        const url = new URL(req.url());
        if (offline && url.pathname.startsWith('/api/v1/media/')) offlineRequests++;
        if (url.pathname.endsWith('/hls/playlist')) playlists[url.searchParams.get('start')]++;
    });
    page.on('response', r => {
        const target = new URL(r.url());
        if (target.pathname.endsWith('/media/stream') && r.status() === 206) range = true;
        if (!offline && r.ok() && target.pathname.endsWith('/hls/segment') &&
            target.searchParams.get('name') === 'seg00000.ts') delivered.add(Number(target.searchParams.get('start')));
    });
    await page.route('**/api/v1/media/hls/segment*', async route => {
        const q = new URL(route.request().url()).searchParams;
        if (q.get('start') === '4' && q.get('name') === 'seg00001.ts' && ++delayed === 1) await wait(stallMs);
        await route.continue().catch(() => {}); // first attempt may have timed out
    });
    // Hold the first Range request without delivering a status or body.
    if (!cold) await page.route('**/api/v1/media/stream*', async route => {
        if (++directAttempts === 1) await wait(directHoldMs);
        await route.continue().catch(() => {});
    });
    try {
        await page.goto(server.origin + '/#/browser');
        await page.fill('#auth-token-input', server.token);
        await page.press('#auth-token-input', 'Enter');
        await page.waitForSelector('.media-card');
        await cdp.send('Network.enable');
        await network(false);
        await page.evaluate(async ({ mp4, mkv }) => {
            const { openVideoPlayer } = await import('/videoPlayer.js');
            const { saveProgress } = await import('/videoProgress.js');
            const v = document.querySelector('video');
            window.measurement = { stalls: [], previousSrc: '' };
            const m = window.measurement;
            const time = () => performance.now();
            v.addEventListener('waiting', () => {
                if (m.stage === 'seek' && v.currentTime > 2.5 && !m.waitAt) m.waitAt = time();
            });
            v.addEventListener('playing', () => {
                if (m.stage === 'seek' && m.waitAt) {
                    m.stalls.push(Math.round(time() - m.waitAt));
                    m.waitAt = null;
                }
            });
            window.action = (stage, value) => {
                m.stage = stage;
                m.previousSrc = stage === 'direct' ? '' : v.currentSrc;
                m.start = time();
                m.ready = null;
                function frame(_, meta) {
                    if (stage !== m.stage) return;
                    if (v.currentSrc && v.currentSrc !== m.previousSrc && v.readyState >= 2 &&
                        !v.paused && meta.mediaTime < 2 && (stage === 'direct' ? v.currentSrc.includes('/api/v1/media/stream?') : v.currentSrc.startsWith('blob:'))) {
                        m.ready = Math.round(time() - m.start);
                    } else v.requestVideoFrameCallback(frame);
                }
                if (stage === 'direct' || stage === 'hls') {
                    const file = stage === 'direct' ? mp4 : mkv;
                    if (stage === 'hls') saveProgress(file, { positionMs: 12000, durationMs: 32000 });
                    openVideoPlayer({ name: file.split('/').pop(), path: file, media_type: 'video' });
                } else {
                    const timeline = document.querySelector('#video-progress');
                    timeline.value = value;
                    for (const event of ['input', 'change']) timeline.dispatchEvent(new Event(event));
                }
                v.requestVideoFrameCallback(frame);
            };
        }, { mp4: server.mp4, mkv: server.mkv });
        const action = (stage, value) => page.evaluate(([name, at]) => window.action(name, at), [stage, value]);
        async function ready() {
            await page.waitForFunction(() => window.measurement.ready !== null, null, { timeout: 15000 });
            return page.evaluate(() => window.measurement.ready);
        }
        let directSilentMs, silentRequests;
        if (!cold) {
            await action('direct');
            directSilentMs = await ready();
            assert(range);
            silentRequests = directAttempts;
            range = false;
            await page.click('#btn-close-video-modal');
        }
        await action('direct');
        const directMs = await ready();
        assert(range);
        await page.click('#btn-close-video-modal');
        await action('hls');
        const hlsMs = await ready();
        assert(delivered.has(12));
        if (cold) {
            assert.deepEqual(issues, []);
            return { directMs, hlsMs, playlists: playlists[12] };
        }
        await action('seek', 4);
        const seekMs = await ready();
        assert(delivered.has(4));
        await page.waitForFunction(() => document.querySelector('video').currentTime > 4.5, null, { timeout: 23000 });
        assert(delayed > 0 && playlists[4] > 0 && playlists[12] > 0);
        const stalls = await page.evaluate(() => window.measurement.stalls.filter(ms => ms >= 50));
        await network(true);
        offline = true;
        await action('outage', 1);
        await wait(offlineMs);
        const offlineConfirmed = await page.evaluate(() => !navigator.onLine && window.measurement.ready === null);
        assert(offlineConfirmed);
        offline = false;
        const backAt = await page.evaluate(() => performance.now() - window.measurement.start);
        await network(false);
        const reconnected = await page.waitForFunction(() => window.measurement.ready !== null, null,
            { timeout: returnDeadlineMs }).then(() => true, e => {
                if (e.name !== 'TimeoutError') throw e;
                return false;
            });
        const reconnectMs = reconnected ? Math.round(await ready() - backAt) : null;
        const retryButton = await page.locator('#btn-video-retry').isVisible();
        if (reconnected) assert(delivered.has(1));
        await page.click('#btn-close-video-modal');
        assert.deepEqual(issues, []);
        return { directSilentMs, silentRequests, directMs, hlsMs, seekMs, playlists, secondFragmentAttempts: delayed, stalls,
            offlineRequests, reconnected, reconnectMs, retryButton };
    } finally {
        await page.close();
    }
}

(async () => {
    const rounds = Number(process.env.ROUNDS ?? 3);
    assert(Number.isSafeInteger(rounds) && rounds > 0, 'ROUNDS must be a positive integer');
    assert.equal(process.argv.length, 4, 'Supply baseline and candidate server binaries');
    const root = fs.mkdtempSync(path.join(os.tmpdir(), 'lmh-weak-'));
    const browser = await chromium.launch({ executablePath: process.env.CHROMIUM || '/usr/bin/chromium',
        args: ['--autoplay-policy=no-user-gesture-required'] });
    const servers = {};
    const results = { chromium: browser.version(), profile, samples: {},
        ...(cold ? { cold: true } : { directHoldMs, stallMs, offlineMs, returnDeadlineMs }) };
    try {
        fs.mkdirSync(path.join(root, 'media'));
        const mp4 = path.join(root, 'media', 'film.mp4');
        execFileSync('ffmpeg', ['-loglevel', 'error', '-f', 'lavfi', '-i', 'testsrc2=duration=32:size=320x180:rate=30',
            '-c:v', 'libx264', '-preset', 'ultrafast', '-g', '60', '-movflags', 'faststart', mp4]);
        execFileSync('ffmpeg', ['-loglevel', 'error', '-i', mp4, '-c', 'copy', path.join(root, 'media', 'film.mkv')]);
        for (const [i, binary] of process.argv.slice(2, 4).entries()) {
            const version = i ? 'after' : 'before';
            servers[version] = cold ? binary : await launch(root, binary);
            results.samples[version] = [];
        }
        for (let i = 0; i < rounds; i++) {
            const entries = Object.entries(servers);
            for (const [version, server] of i % 2 ? entries.reverse() : entries) {
                const instance = cold ? await launch(root, server) : server;
                const sample = await measure(browser, instance).finally(() => cold && instance.stop());
                console.error(version, JSON.stringify(sample));
                results.samples[version].push(sample);
            }
        }
        console.log(JSON.stringify(results, null, 2));
    } finally {
        await browser.close();
        if (!cold) for (const server of Object.values(servers)) await server.stop();
        fs.rmSync(root, { recursive: true, force: true });
    }
})().catch(e => { console.error(e); process.exitCode = 1; });
