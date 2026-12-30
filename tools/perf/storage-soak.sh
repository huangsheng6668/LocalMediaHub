#!/usr/bin/env bash
# Linux with /proc, taskset, Go 1.25+ and Python 3. Use LMH_STORAGE_ROUNDS
# and LMH_STORAGE_TIMEOUT=2h for longer runs. 14 rounds by default.
set -euo pipefail
root=$(cd "$(dirname "$0")/../.." && pwd)
if [[ ${1:-} == --summarize ]]; then
    out=$(cd "${2:?expected directory with go-before.json and go-after.json}" && pwd)
else
    cd "$root"
    out=$(mktemp -d "${TMPDIR:-/tmp}/lmh-storage.XXXXXXXX")
    out=$(cd "$out" && pwd)
    echo "Raw storage reports in $out"
    git archive "${BASE_REV:-4ada4d8}" server | tar -x -C "$out"
    file=internal/service/storage_endurance_linux_test.go
    cp "server/$file" "$out/server/$file"
    measure() (
        cd "$2"
        LMH_STORAGE_TRACE="$out/go-$1.json" GOMAXPROCS=1 \
            taskset -c "${STORAGE_CPU:-1}" go test ./internal/service \
            -run '^TestStorageEndurance$' -count=1 -timeout="${LMH_STORAGE_TIMEOUT:-10m}" -v
    )
    measure before "$out/server"
    measure after "$root/server"
fi

python3 - "$out" <<'PY'
import json
from pathlib import Path
import sys

folder = Path(sys.argv[1])
result = {}
for version in ("before", "after"):
    data = json.loads((folder / f"go-{version}.json").read_text())
    samples = data.pop("samples")
    bursts = [s for s in samples if s["Phase"] == "burst"]
    if len(bursts) != data["rounds"] or [s["Phase"] for s in samples[-3:]] != ["idle", "idle-gc", "shutdown"]:
        raise SystemExit(f"{version} trace incomplete")
    if result and data != result["before"]["configuration"]:
        raise SystemExit("workload and Go settings must match")
    initial, idle, gc, final = samples[0], *samples[-3:]
    result[version] = {
        "configuration": data,
        "sample_count": len(samples),
        "load_ms": bursts[-1]["MS"], "trace_ms": final["MS"],
        "process_peak_rss_bytes": max(s["PeakRSSKiB"] for s in samples) * 1024,
        "sampled_max": {k: max(s[k] for s in samples) for k in (
            "HeapAlloc", "Goroutines", "Durations", "JPEGCount",
            "JPEGCapacityBytes", "DiskJPEGCount", "DiskJPEGBytes", "DurationFileBytes")},
        "allocated_bytes": final["TotalAlloc"] - initial["TotalAlloc"],
        "gc_before_forced_idle_gc": idle["NumGC"] - initial["NumGC"],
        "gc_pause_ns_before_forced_idle_gc": idle["PauseTotalNS"] - initial["PauseTotalNS"],
        "last_burst": bursts[-1], "idle": idle, "idle_gc": gc, "shutdown": final,
    }
output = folder / "go-summary.json"
output.write_text(json.dumps(result, indent=2) + "\n")
print(f"Summary in {output}")
PY
