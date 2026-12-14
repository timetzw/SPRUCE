#!/usr/bin/env bash
# Build every component and place the binaries in bin/:
#   bin/spruce_server   SPRUCE online protocol (Go)            <- SPRUCE/
#   bin/spruce_prep     SPRUCE Beaver-triple preprocessing      <- preprocessing/
#   bin/dzbc            DZBC25 / SK-MPSU baseline               <- DZBC_modified/
#   bin/pulse           PULSE baseline                          <- PULSE_modified/
#
# Usage: scripts/build_all.sh [spruce|prep|dzbc|pulse ...]   (default: all)
# Environment: BUILD_JOBS (default: number of CPUs), SKIP_TESTS=1 to skip go test.
#
# The C++ components first build their pinned dependencies (each directory's
# build_dependencies.sh), in parallel; already-built dependencies are reused.
set -euo pipefail
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
BIN="$ROOT/bin"; LOGS="$ROOT/build-logs"
mkdir -p "$BIN" "$LOGS"
NCPU="$(nproc 2>/dev/null || echo 4)"
export BUILD_JOBS="${BUILD_JOBS:-$NCPU}"
TARGETS=("$@"); ((${#TARGETS[@]})) || TARGETS=(spruce prep dzbc pulse)
want() { local t; for t in "${TARGETS[@]}"; do [[ "$t" == "$1" ]] && return 0; done; return 1; }

step() { printf '\n==> %s\n' "$*"; }

if want spruce; then
	step "SPRUCE online (Go)"
	command -v go >/dev/null || { echo "Go >= 1.25.7 is required (see scripts/install_deps_ubuntu.sh)" >&2; exit 1; }
	(cd "$ROOT/SPRUCE"
	 if [[ "${SKIP_TESTS:-0}" != 1 ]]; then go test -buildvcs=false ./modp ./fp8 ./mycrypto ./server; fi
	 go build -buildvcs=false -o "$BIN/spruce_server" ./server)
fi

# Dependency builds (in parallel, each logged).
declare -A DEPDIR=([prep]=preprocessing [dzbc]=DZBC_modified [pulse]=PULSE_modified)
declare -A DEPLIB=([prep]=libvolepsi/lib/liblibOTe.a [dzbc]=libvolepsi/lib/libvolePSI.a [pulse]=libvolepsi/lib/libvolePSI.a)
PIDS=(); NAMES=()
DEP_JOBS=$(( BUILD_JOBS / 3 > 0 ? BUILD_JOBS / 3 : 1 ))
for t in prep dzbc pulse; do
	want "$t" || continue
	d="$ROOT/${DEPDIR[$t]}"
	if [[ -f "$d/${DEPLIB[$t]}" && ( "$t" != pulse || -d "$d/libecelgamal" ) ]]; then continue; fi
	step "dependencies for ${DEPDIR[$t]} (log: build-logs/deps-$t.log)"
	(cd "$d" && BUILD_JOBS="$DEP_JOBS" ./build_dependencies.sh) >"$LOGS/deps-$t.log" 2>&1 &
	PIDS+=("$!"); NAMES+=("$t")
done
fail=0
for i in "${!PIDS[@]}"; do
	if ! wait "${PIDS[$i]}"; then echo "dependency build failed: ${NAMES[$i]} (see build-logs/deps-${NAMES[$i]}.log)" >&2; tail -n 30 "$LOGS/deps-${NAMES[$i]}.log" >&2; fail=1; fi
done
((fail == 0)) || exit 1

if want prep; then
	step "SPRUCE preprocessing (C++)"
	cmake -S "$ROOT/preprocessing" -B "$ROOT/preprocessing/build" -DCMAKE_BUILD_TYPE=Release >"$LOGS/prep.log"
	cmake --build "$ROOT/preprocessing/build" -j"$BUILD_JOBS" --target spruce_prep >>"$LOGS/prep.log"
	cp "$ROOT/preprocessing/build/spruce_prep" "$BIN/spruce_prep"
fi
if want dzbc; then
	step "DZBC25 baseline (C++)"
	cmake -S "$ROOT/DZBC_modified" -B "$ROOT/DZBC_modified/build" -DCMAKE_BUILD_TYPE=Release >"$LOGS/dzbc.log"
	cmake --build "$ROOT/DZBC_modified/build" -j"$BUILD_JOBS" >>"$LOGS/dzbc.log"
	cp "$ROOT/DZBC_modified/build/main" "$BIN/dzbc"
fi
if want pulse; then
	step "PULSE baseline (C++)"
	cmake -S "$ROOT/PULSE_modified" -B "$ROOT/PULSE_modified/build" -DCMAKE_BUILD_TYPE=Release >"$LOGS/pulse.log"
	cmake --build "$ROOT/PULSE_modified/build" -j"$BUILD_JOBS" >>"$LOGS/pulse.log"
	cp "$ROOT/PULSE_modified/build/main" "$BIN/pulse"
fi

step "built binaries"
ls -l "$BIN"
