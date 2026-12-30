#!/usr/bin/env bash
# Linux, Go 1.25+, FFmpeg with libx264. Work from a fresh, private directory
# so the extracted reference and its binaries cannot affect the checkout.
set -euo pipefail
cd "$(dirname "$0")/../.."
base=${BASE_REV:-d4bd2f4}
out=$(mktemp -d "${TMPDIR:-/tmp}/lmh-bench.XXXXXXXX")
echo "Benchmark files in $out"
git archive "$base" server | tar -x -C "$out"
for file in internal/service/{scanner,transcode_hls}_bench_test.go internal/server/handler/system_bench_test.go; do
    cp "server/$file" "$out/server/$file"
done
export GOMAXPROCS=1
scan=(taskset -c "${SCAN_CPU:-1}")
encode=(taskset -c "${HLS_CPU:-2}")

build_and_measure() (
    local version=$1
    cd "$2"
    "${scan[@]}" go test -run '^$' -bench '^Benchmark(ScanLibrary10000|BuildScanIndex100000|SystemBrowse5000)$' \
        -benchtime=500ms -count=5 -benchmem -p 1 ./internal/service ./internal/server/handler | tee "$out/$version-scan.txt"
    go test -c -o "$out/$version-handler.test" ./internal/server/handler
    go test -c -o "$out/$version-service.test" ./internal/service
    go build -o "$out/$version-server" ./cmd/server
)
build_and_measure before "$out/server"
build_and_measure after server
cd "$out"
for i in {1..8}; do
    order=(before after)
    if (( i % 2 == 0 )); then order=(after before); fi
    for version in "${order[@]}"; do
        echo "Pair $i $version"
        "${scan[@]}" "./$version-handler.test" -test.run '^$' -test.bench '^BenchmarkSystemBrowse5000$/^cold$' \
            -test.benchtime=10x -test.benchmem | tee -a "$version-cold.txt"
    done
done
for i in {1..5}; do
    order=(before after)
    if (( i % 2 == 0 )); then order=(after before); fi
    for version in "${order[@]}"; do
        echo "Pair $i $version"
        "${encode[@]}" "./$version-service.test" -test.run '^$' -test.bench '^BenchmarkHlsStartup$' \
            -test.benchtime=1x | tee -a "$version-hls.txt"
        "${encode[@]}" "./$version-service.test" -test.run '^$' -test.bench '^BenchmarkHlsClientPlaylist$' \
            -test.benchtime=300ms -test.benchmem | tee -a "$version-hls.txt"
    done
done
echo "Web baseline $out/server/internal/web"
echo "Binaries $out/before-server $out/after-server"
