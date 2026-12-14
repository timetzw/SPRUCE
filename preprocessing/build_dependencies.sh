#!/usr/bin/env bash
set -euo pipefail

# Builds the libOTe stack used by the SPRUCE preprocessing generator.
#
# It pins the same Vole-PSI revision as PULSE_modified (DZBC_modified pins an
# older revision whose libOTe fetches a coproto URL that no longer exists).
# The bundled libOTe is
# configured with Silent OT, SoftSpoken OT and IKNP enabled. Only libOTe,
# cryptoTools, coproto and macoro are linked by this directory.

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
JOBS="${BUILD_JOBS:-4}"
VOLEPSI_URL="https://github.com/Visa-Research/volepsi.git"
VOLEPSI_COMMIT="ec76012ed516e25d3f460af9b8680e1140a5d491"
WORK=""

usage() {
	cat <<'EOF'
Usage: ./build_dependencies.sh

Downloads and builds the pinned Vole-PSI/libOTe dependency into ./libvolepsi.

Environment:
  BUILD_JOBS  Parallel build jobs; default 4.
EOF
}

case "${1:-}" in "") ;; -h|--help|help) usage; exit 0;; *) usage >&2; exit 2;; esac
[[ "$JOBS" =~ ^[1-9][0-9]*$ ]] || { echo "BUILD_JOBS must be a positive integer" >&2; exit 2; }

for command in git python3 cmake c++; do
	command -v "$command" >/dev/null 2>&1 || { echo "missing required command: $command" >&2; exit 1; }
done

cleanup() { if [[ -n "$WORK" && -d "$WORK" ]]; then rm -rf -- "$WORK"; fi; }
trap cleanup EXIT INT TERM
WORK="$(mktemp -d "${TMPDIR:-/tmp}/spruce-prep-dependencies.XXXXXX")"

git clone --quiet --no-checkout "$VOLEPSI_URL" "$WORK/volepsi-source"
git -C "$WORK/volepsi-source" checkout --quiet --detach "$VOLEPSI_COMMIT"
[[ "$(git -C "$WORK/volepsi-source" rev-parse HEAD)" == "$VOLEPSI_COMMIT" ]] || { echo "Vole-PSI revision verification failed" >&2; exit 1; }

(
	cd "$WORK/volepsi-source"
	python3 build.py --par="$JOBS" \
		-DVOLE_PSI_ENABLE_BOOST=ON \
		-DVOLE_PSI_ENABLE_GMW=ON \
		-DVOLE_PSI_ENABLE_CPSI=OFF \
		-DVOLE_PSI_ENABLE_OPPRF=OFF \
		-DCMAKE_BUILD_TYPE=Release
	python3 build.py --install="$WORK/volepsi-install" --par="$JOBS"
)

PREFIX="$WORK/volepsi-install"
[[ -f "$PREFIX/lib/liblibOTe.a" ]] || { echo "build did not produce liblibOTe.a" >&2; exit 1; }
grep -q "define ENABLE_SILENTOT ON" "$PREFIX/include/libOTe/config.h" || { echo "libOTe was built without Silent OT" >&2; exit 1; }

STAGED="$ROOT/libvolepsi.new.$$"
rm -rf -- "$STAGED"
cp -a "$PREFIX" "$STAGED"
rm -rf -- "$ROOT/libvolepsi"
mv "$STAGED" "$ROOT/libvolepsi"
echo "preprocessing dependency build complete"
