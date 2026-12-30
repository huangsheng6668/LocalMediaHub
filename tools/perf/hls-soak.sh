#!/usr/bin/env bash
# Linux, modern /proc with pidfd, Go 1.25+, Python 3, FFmpeg + libx264.
# Copy the same measurement source into an isolated baseline checkout.
# Use --summarize DIR to recompute the summary without rerunning the workload.
set -euo pipefail
root=$(cd "$(dirname "$0")/../.." && pwd)
if [[ ${1:-} == --summarize ]]; then
    out=$(cd "${2:?expected directory with hls-before.json and hls-after.json}" && pwd)
else
    cd "$root"
    base=${BASE_REV:-4ada4d8}
    cpu=${HLS_CPU:-2}
    out=$(mktemp -d "${TMPDIR:-/tmp}/lmh-hls-soak.XXXXXXXX")
    echo "Raw HLS reports in $out"
    git archive "$base" server | tar -x -C "$out"
    file=internal/service/transcode_soak_linux_test.go
    cp "server/$file" "$out/server/$file"
    measure() (
        local version=$1
        cd "$2"
        go test -c -o "$out/hls-$version.test" ./internal/service
        cd "$out"
        LMH_HLS_REPORT="$out/hls-$version.json" GOMAXPROCS=1 \
            taskset -c "$cpu" "./hls-$version.test" -test.run '^$' \
            -test.bench '^BenchmarkHlsSoak$' -test.benchtime=1x \
            2>&1 | tee "hls-$version.log"
    )
    measure before "$out/server"
    measure after "$root/server"
fi

python3 - "$out" <<'PY'
import json
from pathlib import Path
import sys

folder = Path(sys.argv[1])
reports = {}
for version in ('before', 'after'):
    raw = json.loads((folder / f'hls-{version}.json').read_text())
    phases = raw.pop('Phases')
    if len(phases) != 3:
        raise SystemExit(f'{version}: missing phases, wait until the benchmark exits')
    summary = reports[version] = dict(raw, Phases={})
    for phase in phases:
        start, end = phase['Before'], phase['PostGC']
        samples = [start, *phase['Samples'], phase['PreClose'], end]
        if phase['BeforeCancel'] is not None:
            samples.append(phase['BeforeCancel'])
        peak = {key: max(row[key] for row in samples) for key in (
            'DiskBytes', 'HeapBytes', 'RssBytes', 'ChildRssBytes', 'Active',
            'Running', 'Completed', 'Queued', 'FFmpeg', 'FDs', 'Goroutines')}
        summary['Phases'][phase['Name']] = {
            'Samples': len(phase['Samples']), 'DurationMs': end['ElapsedMs'],
            'Outcomes': phase['Outcomes'], 'Starts': end['Starts'],
            'ChildCpuMs': end['ChildCpuMs'] - start['ChildCpuMs'],
            'AllocatedBytes': end['AllocatedBytes'] - start['AllocatedBytes'],
            'HeapAfterGcDeltaBytes': end['HeapBytes'] - start['HeapBytes'],
            'Peaks': peak, 'PreClose': phase['PreClose'], 'CloseMs': phase['CloseMs'],
            'PostGC': end,
        }
    if not any(p['Peaks']['FFmpeg'] for p in summary['Phases'].values()):
        print(f'{version}: pidfd samples unavailable, ignore child RSS/process counts', file=sys.stderr)
output = folder / 'hls-summary.json'
output.write_text(json.dumps(reports, indent=2) + '\n')
print(f'Summary in {output}')
PY
