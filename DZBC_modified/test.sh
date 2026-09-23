#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "$0")" && pwd)"
if [[ ! -f "$ROOT/libvolepsi/lib/libvolePSI.a" ]]; then
    "$ROOT/build_dependencies.sh"
fi
BUILD_DIR="$(mktemp -d)"
RUN_DIR="$(mktemp -d)"

cleanup() {
    rm -rf "$BUILD_DIR" "$RUN_DIR"
}
trap cleanup EXIT

cmake -S "$ROOT" -B "$BUILD_DIR" -DCMAKE_BUILD_TYPE=Release
cmake --build "$BUILD_DIR" -j"${BUILD_JOBS:-4}"
mkdir -p "$RUN_DIR/offline" "$RUN_DIR/sc"
cd "$RUN_DIR"

"$BUILD_DIR/main" -genSC -k 3 -nn 8

pids=()
for party in 0 1 2; do
    "$BUILD_DIR/main" -preGen -k 3 -nn 8 -r "$party" -port 23120 \
        >"preprocess-party${party}.log" 2>&1 &
    pids+=("$!")
done
for pid in "${pids[@]}"; do
    wait "$pid"
done

pids=()
for party in 0 1 2; do
    "$BUILD_DIR/main" -psu -k 3 -nn 8 -r "$party" -port 24120 \
        >"online-party${party}.log" 2>&1 &
    pids+=("$!")
done
for pid in "${pids[@]}"; do
    wait "$pid"
done

grep -q 'Success!  union size: 258' online-party0.log
grep 'Success!  union size: 258' online-party0.log
echo 'SK-MPSU test passed.'
