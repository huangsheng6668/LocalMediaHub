#!/usr/bin/env bash
set -eu
cd "$(dirname "$0")"
case "$(uname -s)-$(uname -m)" in
    Linux-x86_64) test_bin=device-test-linux ;;
    Darwin-arm64) test_bin=device-test-macos-arm64 ;;
    Darwin-x86_64) test_bin=device-test-macos ;;
    *) echo 'Unsupported host. Build tools/perf/device from source.' >&2; exit 1 ;;
esac
exec "./$test_bin" "$@"
