#!/usr/bin/env bash
# Package only named files. Never include device traces, serials or debug keys.
set -euo pipefail
cd "$(dirname "$0")"
export LMH_COMPARE=${LMH_COMPARE:-r5-r6}
case "$LMH_COMPARE" in
    r5-r6) out="$PWD/../../../.cache/r6" ;;
    r6-followup) out="$PWD/../../../.cache/r6b" ;;
    r6-recovery) out="$PWD/../../../.cache/r6c" ;;
    r6-tail) out="$PWD/../../../.cache/r6g" ;;
    r6-early) out="$PWD/../../../.cache/r6f" ;;
    r6-budget) out="$PWD/../../../.cache/r6e" ;;
    r6-reuse) out="$PWD/../../../.cache/r6d" ;;
    *) echo 'Unknown LMH_COMPARE' >&2; exit 2 ;;
esac
kit="$out/device-kit"
mkdir -p "$kit"
cp "$out"/{before,after}.apk run.sh README.md "$kit/"
sed 's/\r*$/\r/' run.cmd > "$kit/run.cmd"
export CGO_ENABLED=0
build() {
    GOOS=$1 GOARCH=$2 go build -trimpath -ldflags="-s -w -X main.comparisonID=$LMH_COMPARE" -o "$kit/$3" .
}
build windows amd64 device-test.exe
build linux amd64 device-test-linux
build darwin arm64 device-test-macos-arm64
build darwin amd64 device-test-macos
cd "$kit"
ffmpeg -nostdin -loglevel error -y -f lavfi -i 'testsrc2=duration=84:size=960x540:rate=30' \
    -threads 1 -preset veryfast -c:v libx264 -pix_fmt yuv420p -g 60 -b:v 1600k -maxrate 1800k \
    -bufsize 3200k -movflags +faststart -an movie.mp4
python3 - <<'PY'
import hashlib
import os
from pathlib import Path
from zipfile import ZipFile, ZIP_DEFLATED
files = ['README.md', 'run.cmd', 'run.sh', 'device-test.exe', 'device-test-linux',
         'device-test-macos', 'device-test-macos-arm64', 'movie.mp4', 'before.apk', 'after.apk']
# Refuse stale probes and production APKs, even if an APK was renamed.
comparison = os.environ["LMH_COMPARE"]
versions = {
    "r5-r6": ("1.6.3", "1.6.4"),
    "r6-followup": ("1.6.4", "1.6.5"),
    "r6-recovery": ("1.6.5", "1.6.6"),
    "r6-tail": ("1.6.9", "1.6.10"),
    "r6-early": ("1.6.8", "1.6.9"),
    "r6-budget": ("1.6.7", "1.6.8"),
    "r6-reuse": ("1.6.6", "1.6.7"),
}[comparison]
for variant, version in zip(("before", "after"), versions):
    with ZipFile(variant + '.apk') as apk:
        app = 'com.juziss.localmediahub.measure.' + variant
        manifest = apk.read('AndroidManifest.xml')
        for marker in (app, version, '.BenchActivity'):
            if not any(marker.encode(codec) in manifest for codec in ('utf-8', 'utf-16-le')):
                raise SystemExit('Wrong APK for ' + variant + ', expected ' + marker)
        markers = {b'seek-applied', b'drag-up'}
        if comparison != "r5-r6":
            markers.update({b'frameStages', b'dragHz'})
        if comparison in ("r6-recovery", "r6-reuse", "r6-budget", "r6-early", "r6-tail"):
            markers.update({b'badgeDrawMS', b'sourceReads'})
        if version != '1.6.3':
            markers.add(b'SeekRangeDataSource;')
        if comparison in ('r6-reuse', 'r6-budget', 'r6-early', 'r6-tail'):
            markers.add(b'rangeEvents')
        if version in ('1.6.5', '1.6.6', '1.6.7', '1.6.8', '1.6.9', '1.6.10'):
            markers.add(b'PlaybackSources;')
        if version in ('1.6.6', '1.6.7', '1.6.8', '1.6.9', '1.6.10'):
            markers.add(b'validatedAt')
        if version == '1.6.7':
            markers.add(b'replayStart')
        if comparison in ('r6-early', 'r6-tail'):
            markers.update({b'framePipeline', b'earlyStarts', b'drag-return'})
        if comparison == 'r6-tail':
            markers.update({b'startChecks', b'loadChecks'})
        if version == '1.6.10':
            markers.update({b'DirectTransfer;', b'cancelInterrupted', b'SeekSessionPlayer;'})
        if version in ('1.6.9', '1.6.10'):
            markers.update({b'SeekBufferGrowth;', b'cadenceMs'})
        if version == '1.6.8':
            markers.update({b'retryHead', b'previousWasRapid'})
        for item in apk.namelist():
            if item.endswith('.dex'):
                data = apk.read(item)
                markers = {s for s in markers if s not in data}
        if markers:
            raise SystemExit('Stale ' + variant + ' APK, missing ' + str(markers))
def checksum(name):
    return hashlib.sha256(Path(name).read_bytes()).hexdigest() + '  ' + name + '\n'
readme = Path("README.md")
readme.write_text("**本包版本**  before " + versions[0] + " → after " + versions[1] +
                  "\n\n" + readme.read_text(encoding="utf-8"), encoding="utf-8")
Path('SHA256SUMS').write_text(''.join(map(checksum, files)))
folder = 'LocalMediaHub-Android-' + ('R5-R6' if comparison == 'r5-r6' else '-'.join(versions))
name = '../' + folder + '.zip'
with ZipFile(name, 'w', ZIP_DEFLATED, compresslevel=2) as z:
    for item in files + ['SHA256SUMS']:
        z.write(item, folder + '/' + item)
with ZipFile(name) as z:
    assert z.testzip() is None
print(checksum(name))
PY
