#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "$0")" && pwd)"
if [[ ! -f "$ROOT/libvolepsi/lib/libvolePSI.a" || ! -f "$ROOT/libecelgamal/lib/libECElGamal.a" ]]; then
    "$ROOT/build_dependencies.sh"
fi
BUILD_DIR="$(mktemp -d)"
LOG_FILE="$(mktemp)"

cleanup() {
    rm -rf "$BUILD_DIR"
    rm -f "$LOG_FILE"
}
trap cleanup EXIT

cmake -S "$ROOT" -B "$BUILD_DIR" -DCMAKE_BUILD_TYPE=Release
cmake --build "$BUILD_DIR" -j"${BUILD_JOBS:-4}"
"$BUILD_DIR/main" 3 256 4 | tee "$LOG_FILE"

test "$(grep -c 'online-only time' "$LOG_FILE")" -eq 3
grep -q 'Number of parties:3' "$LOG_FILE"
grep -q 'Size of input set:256' "$LOG_FILE"
echo 'PULSE test passed: all 3 parties completed.'
