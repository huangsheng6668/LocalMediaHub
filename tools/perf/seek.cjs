// A second check using real Go servers, hls.js and FFmpeg, no network mocks.
// node tools/perf/seek.cjs ./old-server ./new-server
const { chromium } = require('playwright');
const { execFileSync, spawn } = require('node:child_process');
const { randomBytes } = require('node:crypto');
const fs = require('node:fs');
const path = require('node:path');
const os = require('node:os');
const { once } = require('node:events');
const { createServer } = require('node:net');
const { setTimeout: wait } = require('node:timers/promises');

async function run(browser, binary, root) {
    const temp = fs.mkdtempSync(path.join(root, 'instance-'));
    const socket = createServer();
    socket.listen(0, '127.0.0.1');
    await once(socket, 'listening');
    const { port } = socket.address();
    socket.close();
    await once(socket, 'close');
    const url = 'http://127.0.0.1:' + port;
    const token = randomBytes(20).toString('hex');
    const media = path.join(root, 'media');
    const config = fs.readFileSync(path.resolve(__dirname, '../../server/config.example.yaml'), 'utf8')
        .replace('host: "0.0.0.0"', 'host: "127.0.0.1"').replace('port: 8000', 'port: ' + port)
        .replace('token: ""', 'token: "' + token + '"').replace('  roots: []', '  roots: ' + JSON.stringify([media]))
        .replace('  max_sessions: 3', '  max_sessions: 1');
    if (!config.includes('host: "127.0.0.1"') || !config.includes(token)) throw Error('Unexpected config');
    fs.writeFileSync(path.join(temp, 'config.yaml'), config, { mode: 0o600 });
    const page = await browser.newPage({ viewport: { width: 1280, height: 810 } });
    const child = spawn(path.resolve(binary), ['--headless'], { cwd: temp });
    const exited = once(child, 'exit');
    let log = '';
    for (const stream of [child.stderr, child.stdout]) stream.on('data', data => { log += data; });
    const starts = () => (log.match(/hls transcode session started/g) || []).length;
    try {
        for (let i = 0; i < 100; i++) {
            if (child.exitCode !== null) throw Error('Server exited during startup');
            if (await fetch(url).then(r => r.ok).catch(() => false)) break;
            await wait(100);
        }
        await page.goto(url + '/#/browser');
        await page.fill('#auth-token-input', token);
        await page.press('#auth-token-input', 'Enter');
        await page.click('.media-card');
        await page.click('.media-card[data-media-type=video]');
        await page.waitForFunction(() => document.querySelector('video').currentTime > 0);
        await page.click('#btn-video-play-pause');
        await page.evaluate(() => { document.querySelector('video').currentTime = 25; });
        await page.waitForFunction(() => !document.querySelector('video').seeking);
        await page.click('#btn-video-source');
        await page.waitForFunction(() => {
            const video = document.querySelector('video');
            return video.currentSrc.startsWith('blob:') && video.readyState >= 2 && video.paused &&
                document.querySelector('#video-time-display').textContent.startsWith('00:25');
        });
        const previousSrc = await page.locator('video').first().evaluate(v => v.currentSrc);
        const initial = starts();
        if (initial !== 1) throw Error('Expected one initial HLS encoder, got ' + initial);
        let playlists = 0;
        page.on('request', req => {
            const target = new URL(req.url());
            if (target.pathname.endsWith('/hls/playlist') && target.searchParams.get('start') !== '25') playlists++;
        });
        const finalSegment = page.waitForResponse(response => {
            const url = new URL(response.url());
            return response.ok() && url.pathname.endsWith('/hls/segment') && url.searchParams.get('start') === '8';
        });
        const last = await page.evaluate(async () => {
            const el = document.querySelector('#video-progress');
            for (let i = 22; i >= 8; i--) {
                el.value = i;
                el.dispatchEvent(new Event('input'));
                el.dispatchEvent(new Event('change'));
                if (i > 8) await new Promise(resolve => setTimeout(resolve, 40));
            }
            return performance.now();
        });
        await finalSegment;
        await page.waitForFunction(oldSrc => {
            const video = document.querySelector('video');
            return video.currentSrc.startsWith('blob:') && video.currentSrc !== oldSrc &&
                video.readyState >= 2 && video.paused &&
                document.querySelector('#video-time-display').textContent.startsWith('00:08') &&
                video.currentTime < 1 && video.buffered.length > 0;
        }, previousSrc);
        const readyMs = Math.round(await page.evaluate(() => performance.now()) - last);
        const encoders = starts() - initial;
        if (!encoders) throw Error('No encoder for final seek');
        return { playlists, encoders, readyMs };
    } finally {
        await page.close();
        if (child.exitCode === null) child.kill('SIGINT');
        await exited;
    }
}

(async () => {
    const [before, after] = process.argv.slice(2);
    if (!before || !after) throw Error('Supply both server binaries');
    const root = fs.mkdtempSync(path.join(os.tmpdir(), 'lmh-seek-'));
    const browser = await chromium.launch({ executablePath: process.env.CHROMIUM || '/usr/bin/chromium', headless: true });
    try {
        fs.mkdirSync(path.join(root, 'media'));
        execFileSync('ffmpeg', ['-loglevel', 'error', '-f', 'lavfi', '-i', 'testsrc2=duration=36:size=640x360:rate=30',
            '-f', 'lavfi', '-i', 'sine=frequency=440:duration=36', '-c:v', 'libx264', '-preset', 'ultrafast',
            '-c:a', 'aac', '-shortest', path.join(root, 'media', 'test.mp4')]);
        const results = { before: [], after: [] };
        for (let i = 0; i < Number(process.env.ROUNDS || 5); i++) {
            const entries = Object.entries({ before, after });
            for (const [version, binary] of i % 2 ? entries.reverse() : entries) {
                const sample = await run(browser, binary, root);
                console.error(version, i + 1, sample);
                results[version].push(sample);
            }
        }
        console.log(JSON.stringify(results, null, 2));
    } finally {
        await browser.close();
        fs.rmSync(root, { recursive: true, force: true });
    }
})().catch(e => { console.error(e); process.exitCode = 1; });
