"""Linux steady playback check using both actual server binaries at normal cache limits."""
import argparse
from concurrent.futures import ThreadPoolExecutor
import http.client
import json
import os
import re
from pathlib import Path
import secrets
import signal
import socket
import subprocess
import tempfile
import time
from urllib.parse import urlencode, urlsplit


def process_sample(pid, cwd):
    proc = Path(f"/proc/{pid}")
    status = (proc / 'status').read_text().splitlines()
    sizes = {s.split(':')[0]: int(s.split()[1]) for s in status if s.startswith(('VmRSS:', 'VmHWM:'))}
    cache = cwd / '.cache' / 'hls'
    files = [p for p in cache.glob('*/*') if p.is_file()]
    return dict(rssKiB=sizes['VmRSS'], peakKiB=sizes['VmHWM'], fd=len(list((proc / 'fd').iterdir())),
                hlsFiles=len(files), hlsBytes=sum(p.stat().st_size for p in files))


def run(binary, cwd, movie, seconds):
    cwd.mkdir()
    with socket.socket() as sock:
        sock.bind(('127.0.0.1', 0))
        port = sock.getsockname()[1]
    token = secrets.token_hex(24)
    config = (Path(__file__).resolve().parents[2] / 'server/config.example.yaml').read_text()
    config = config.replace('host: "0.0.0.0"', 'host: "127.0.0.1"').replace('port: 8000', f'port: {port}')
    config = config.replace('token: ""', f'token: "{token}"', 1).replace('  roots: []', '  roots: ' + json.dumps([str(movie.parent)]))
    if token not in config or 'host: "127.0.0.1"' not in config or str(movie.parent) not in config:
        raise RuntimeError('unexpected configuration template')
    (cwd / 'config.yaml').write_text(config)
    client = http.client.HTTPConnection('127.0.0.1', port, timeout=35)
    headers = {'Authorization': 'Bearer ' + token}
    query = urlencode({'path': str(movie)})
    playlist = '/api/v1/media/hls/playlist?' + query
    stream = '/api/v1/media/stream?' + query

    def read(path, status=200, **extra):
        client.request('GET', path, headers={**headers, **extra})
        res = client.getresponse()
        body = res.read()
        if res.status != status or not body:
            raise RuntimeError(f'HTTP {res.status} length {len(body)}')
        return body

    gc_log = cwd / 'stderr.log'
    with gc_log.open('wb') as stderr:
        child = subprocess.Popen(
            [binary, '--headless'], cwd=cwd, stdout=subprocess.DEVNULL, stderr=stderr,
            env={**os.environ, 'GOMAXPROCS': '1', 'GODEBUG': 'gctrace=1'})
    try:
        for _ in range(100):
            try:
                client.connect()
                break
            except ConnectionRefusedError:
                if child.poll() is not None:
                    raise RuntimeError('server exited')
                time.sleep(.1)
        for _ in range(30):
            body = read(playlist)
            if b'#EXT-X-ENDLIST' in body:
                break
            time.sleep(.3)
        else:
            raise RuntimeError('transcode never finished')
        segments = [s for s in body.decode().splitlines() if s and not s.startswith('#')]
        if not segments or any(urlsplit(s).path != '/api/v1/media/hls/segment' for s in segments):
            raise RuntimeError('unexpected segment list')
        reference = movie.read_bytes()
        rows = []
        start = time.monotonic()
        transferred = hits = 0
        for tick in range(seconds * 4 + 1):
            time.sleep(max(0, start + tick / 4 - time.monotonic()))
            if tick % 20 == 0:
                rows.append(dict(t=round(time.monotonic() - start, 3), **process_sample(child.pid, cwd)))
            if tick == seconds * 4:
                break
            pos = (tick * 65536) % (len(reference) - 65536)
            part = read(stream, 206, Range=f'bytes={pos}-{pos+65535}')
            if part != reference[pos:pos+65536]:
                raise RuntimeError('incorrect range bytes')
            transferred += len(part)
            if tick % 4 == 0:
                if read(playlist) != body:
                    raise RuntimeError('completed playlist changed')
                transferred += len(read(segments[(tick // 4) % len(segments)]))
                hits += 1
        # Extract only Go's rounded post-GC live size, never HTTP logs.
        live = [dict(t=float(at), liveMiB=int(mb)) for at, mb in re.findall(
            rb'^gc \d+ @([0-9.]+)s .*? [0-9]+->[0-9]+->([0-9]+) MB', gc_log.read_bytes(), re.M)]
        return dict(gcSinceProcessStart=live, rangeRequests=seconds*4, playlistRequests=hits, segmentRequests=hits,
                    mediaBytes=transferred, samples=rows)
    finally:
        client.close()
        if child.poll() is None:
            child.send_signal(signal.SIGINT)
        if child.wait(timeout=30):
            raise RuntimeError('unclean server shutdown')


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('before', type=Path)
    parser.add_argument('after', type=Path)
    parser.add_argument('--seconds', default=240, type=int)
    args = parser.parse_args()
    if args.seconds < 5 or args.seconds % 5:
        parser.error('use a positive multiple of five seconds')
    with tempfile.TemporaryDirectory() as directory, ThreadPoolExecutor(2) as pool:
        root = Path(directory)
        (root / 'media').mkdir()
        movie = root / 'media/film.mp4'
        subprocess.run(['ffmpeg', '-nostdin', '-v', 'error', '-f', 'lavfi', '-i',
                        'testsrc2=duration=12:size=320x180:rate=30', '-c:v', 'libx264', '-threads', '1',
                        '-preset', 'ultrafast', '-g', '60', '-movflags', 'faststart', str(movie)], check=True)
        futures = {v: pool.submit(run, getattr(args, v).resolve(), root / v, movie, args.seconds)
                   for v in ('before', 'after')}
        print(json.dumps({v: f.result() for v, f in futures.items()}))
