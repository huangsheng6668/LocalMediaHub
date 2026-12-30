"""Linux-only SIGINT check. Run this script as a standalone process."""
import argparse
import ctypes
import http.client
import json
import os
from pathlib import Path
import secrets
import signal
import socket
import subprocess
import sys
import tempfile
import time
from urllib.parse import urlencode


def children(pid):
    # Some kernels omit /proc/PID/task/TID/children. Read only PPIDs
    # until we know which processes are direct children of our server.
    result = set()
    for directory in Path('/proc').iterdir():
        if not directory.name.isdigit():
            continue
        try:
            fields = (directory / 'stat').read_bytes().rsplit(b') ', 1)[1].split()
            if int(fields[1]) == pid:
                result.add(int(directory.name))
        except (FileNotFoundError, ProcessLookupError, PermissionError):
            pass
    return result


def hls_encoder(pid, movie):
    for child in children(pid):
        try:
            args = Path(f'/proc/{child}/cmdline').read_bytes().split(b'\0')
        except FileNotFoundError:
            continue
        if b'-hls_segment_filename' in args and os.fsencode(movie) in args:
            return child
    raise RuntimeError('no active HLS encoder at interrupt time')


def reap():
    # Only called AFTER waiting for the server. Any direct children left
    # belong to this isolated process and were adopted from our own server.
    adopted = []
    while True:
        try:
            pid, status = os.waitpid(-1, os.WNOHANG)
        except ChildProcessError:
            return adopted
        forced = not pid
        if forced:
            owned = children(os.getpid())
            if not owned:
                continue
            pid = next(iter(owned))
            # No concurrent waiters. A live child PID cannot be reused
            # between the ownership check and kill until we reap it.
            done, status = os.waitpid(pid, os.WNOHANG)
            forced = not done
            if forced:
                os.kill(pid, signal.SIGKILL)
                _, status = os.waitpid(pid, 0)
        adopted.append(dict(pid=pid, exitCode=os.waitstatus_to_exitcode(status), killSent=forced))


def run(binary, cwd, movie):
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
    process = subprocess.Popen([binary, '--headless'], cwd=cwd, start_new_session=True,
                               stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL,
                               env={**os.environ, 'GOMAXPROCS': '1'})
    try:
        for _ in range(200):
            try:
                client.connect()
                break
            except ConnectionRefusedError:
                if process.poll() is not None:
                    raise RuntimeError('server exited before accepting requests')
                time.sleep(.05)
        url = '/api/v1/media/hls/playlist?' + urlencode({'path': str(movie)})
        client.request('GET', url)
        response = client.getresponse()
        response.read()
        if response.status != 401:
            raise RuntimeError('expected unauthenticated playlist rejection')
        client.request('GET', url, headers={'Authorization': 'Bearer ' + token})
        response = client.getresponse()
        body = response.read()
        if response.status != 200 or b'#EXTINF:' not in body or b'#EXT-X-ENDLIST' in body:
            raise RuntimeError(f'expected an in-progress playlist, HTTP {response.status}')
        encoder = hls_encoder(process.pid, movie)
        start = time.monotonic()
        process.send_signal(signal.SIGINT)
        code = process.wait(timeout=15)
        elapsed = round((time.monotonic() - start) * 1000, 2)
    finally:
        client.close()
        if process.poll() is None:
            process.kill()
            process.wait()
        adopted = reap()
    return dict(serverPID=process.pid, ffmpegPID=encoder, serverExit=code, exitWaitMs=elapsed,
                orphanFFmpeg=any(p['pid'] == encoder for p in adopted), reaped=adopted)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('before', type=Path)
    parser.add_argument('after', type=Path)
    parser.add_argument('--rounds', type=int, default=3)
    args = parser.parse_args()
    if sys.platform != 'linux' or args.rounds < 1:
        parser.error('requires Linux and positive --rounds')
    libc = ctypes.CDLL(None, use_errno=True)
    if libc.prctl(36, 1, 0, 0, 0) != 0:  # PR_SET_CHILD_SUBREAPER
        raise OSError(ctypes.get_errno(), 'cannot become a child subreaper')
    rows = []
    with tempfile.TemporaryDirectory() as temp:
        root = Path(temp)
        (root / 'media').mkdir()
        movie = root / 'media/film.mp4'
        subprocess.run(['ffmpeg', '-nostdin', '-v', 'error', '-f', 'lavfi', '-i',
                        'testsrc2=duration=30:size=320x180:rate=30', '-c:v', 'libx264', '-threads', '1',
                        '-preset', 'ultrafast', '-g', '60', '-movflags', 'faststart', str(movie)], check=True)
        for i in range(args.rounds):
            for version in (('before', 'after') if i % 2 == 0 else ('after', 'before')):
                result = run(getattr(args, version).resolve(), root / f'{i}-{version}', movie)
                rows.append(dict(version=version, round=i+1, **result))
                print(rows[-1], file=sys.stderr)
    print(json.dumps(dict(rounds=args.rounds, samples=rows, orphanCounts={
        v: sum(r['orphanFFmpeg'] for r in rows if r['version'] == v) for v in ('before', 'after')
    }), indent=2))


if __name__ == '__main__':
    main()
