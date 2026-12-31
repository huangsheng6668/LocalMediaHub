#!/usr/bin/env bash
# Linux + Go 1.25. Run from this checkout with a clean environment.
set -euo pipefail
cd "$(dirname "$0")/../.."
out=$(mktemp -d "${TMPDIR:-/tmp}/lmh-media.XXXXXXXX")
echo "Results in $out"
git archive "${BASE_REV:-c4681da}" server | tar -x -C "$out"
for file in internal/service/{streaming_range,transcode_hls_restore}_bench_test.go internal/server/handler/search_bench_test.go; do
    cp "server/$file" "$out/server/$file"
done
build() (
    cd "$2"
    go test -c -o "$out/$1-service.test" ./internal/service
    go test -c -o "$out/$1-search.test" ./internal/server/handler
)
build before "$out/server"
build after server
cd "$out"
export GOMAXPROCS=4
args=(-test.run '^$' -test.benchmem)
./after-search.test -test.run '^TestThumbnailBatchScheduling$' -test.v | tee thumbnail.txt
for i in {1..5}; do
    order=(before after)
    if (( i % 2 == 0 )); then order=(after before); fi
    for v in "${order[@]}"; do
        echo "Pair $i $v"
        {
            "./$v-service.test" "${args[@]}" -test.bench '^BenchmarkDirectStreamHTTP$' -test.benchtime=350ms -test.cpu=2
            "./$v-service.test" "${args[@]}" -test.bench '^BenchmarkHlsColdRestore$' -test.benchtime=10x
            "./$v-search.test" "${args[@]}" -test.bench '^BenchmarkSearch100000$' -test.benchtime=350ms -test.cpu=1,4
        } | tee "$i-$v.txt"
    done
done
# Keep syscall tracing separate from timing. Trace only the synthetic test.
if [[ ${TRACE:-0} == 1 ]]; then
    for v in before after; do
        strace -f -yy -e trace=read,sendfile -o "$v.trace" "./$v-service.test" \
            -test.run '^$' -test.bench '^BenchmarkDirectStreamHTTP$' -test.benchtime=1x -test.cpu=2
    done
fi
# Recheck the large sequential transfer with a longer sampling window.
if [[ ${LONG:-0} == 1 ]]; then
    for i in {1..5}; do
        order=(before after)
        if (( i % 2 == 0 )); then order=(after before); fi
        for v in "${order[@]}"; do
            "./$v-service.test" "${args[@]}" -test.bench '^BenchmarkDirectStreamHTTP$/^Long8M$' \
                -test.benchtime=2s -test.cpu=2 | tee "$i-$v-long.txt"
        done
    done
fi
awk 'BEGIN {
    OFS=","
    print "benchmark","pair","variant","iterations","ns_per_op","bytes_allocated_per_op","allocations_per_op"
}
$1 ~ /^Benchmark/ && $4=="ns/op" && $NF=="allocs/op" {
    split(FILENAME, parts, /[-.]/)
    sub(/^Benchmark/, "", $1)
    if (parts[3]=="long") $1=$1 "/2s"
    print $1,parts[1],parts[2],$2,$3,$(NF-3),$(NF-1)
}' [1-5]-*.txt > measurements.csv
echo "Measurements in $out/measurements.csv"
