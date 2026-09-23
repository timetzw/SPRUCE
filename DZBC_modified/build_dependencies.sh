#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
JOBS="${BUILD_JOBS:-4}"
VOLEPSI_URL="https://github.com/Visa-Research/volepsi.git"
VOLEPSI_COMMIT="d5d9dd972f998ab530849db05f898bba9a051562"
WORK=""

usage() {
	cat <<'EOF'
Usage: ./build_dependencies.sh

Downloads and builds the pinned Vole-PSI dependency required by DZBC.

Environment:
  BUILD_JOBS  Parallel build jobs; default 4.
EOF
}

case "${1:-}" in "") ;; -h|--help|help) usage; exit 0;; *) usage >&2; exit 2;; esac
[[ "$JOBS" =~ ^[1-9][0-9]*$ ]] || { echo "BUILD_JOBS must be a positive integer" >&2; exit 2; }

for command in git python3 cmake c++ strip strings; do
	command -v "$command" >/dev/null 2>&1 || { echo "missing required command: $command" >&2; exit 1; }
done

cleanup() { if [[ -n "$WORK" && -d "$WORK" ]]; then rm -rf -- "$WORK"; fi; }
trap cleanup EXIT INT TERM
WORK="$(mktemp -d "${TMPDIR:-/tmp}/dzbc-dependencies.XXXXXX")"

git clone --quiet --no-checkout "$VOLEPSI_URL" "$WORK/volepsi-source"
git -C "$WORK/volepsi-source" checkout --quiet --detach "$VOLEPSI_COMMIT"
[[ "$(git -C "$WORK/volepsi-source" rev-parse HEAD)" == "$VOLEPSI_COMMIT" ]] || { echo "Vole-PSI revision verification failed" >&2; exit 1; }

(
	cd "$WORK/volepsi-source"
	CFLAGS="-ffile-prefix-map=$WORK=/dependency-source" \
	CXXFLAGS="-ffile-prefix-map=$WORK=/dependency-source" \
	python3 build.py --par="$JOBS" \
		-DVOLE_PSI_ENABLE_BOOST=ON \
		-DVOLE_PSI_ENABLE_GMW=ON \
		-DVOLE_PSI_ENABLE_CPSI=OFF \
		-DVOLE_PSI_ENABLE_OPPRF=OFF \
		-DCMAKE_BUILD_TYPE=Release
	CFLAGS="-ffile-prefix-map=$WORK=/dependency-source" \
	CXXFLAGS="-ffile-prefix-map=$WORK=/dependency-source" \
	python3 build.py --install="$WORK/volepsi-install" --par="$JOBS"
)

PREFIX="$WORK/volepsi-install"
CONFIG="$WORK/volepsi-source/out/build/linux/volePSI/config.h"
[[ -f "$PREFIX/lib/libvolePSI.a" ]] || { echo "Vole-PSI build did not produce libvolePSI.a" >&2; exit 1; }
[[ -f "$CONFIG" ]] || { echo "Vole-PSI build did not produce config.h" >&2; exit 1; }
mkdir -p "$PREFIX/include/volePSI"
cp "$CONFIG" "$PREFIX/include/volePSI/config.h"

while IFS= read -r -d '' archive; do strip --strip-debug "$archive"; done < <(find "$PREFIX" -type f -name '*.a' -print0)
for marker in "${HOME:-}" "${USER:-}" "$ROOT"; do
	[[ -n "$marker" ]] || continue
	while IFS= read -r -d '' file; do
		if strings -a "$file" | grep -Fq "$marker"; then
			echo "identity string remained in $file: $marker" >&2
			exit 1
		fi
	done < <(find "$PREFIX" -type f \( -name '*.a' -o -name '*.so' -o -name '*.so.*' \) -print0)
done

STAGED="$ROOT/libvolepsi.new.$$"
rm -rf -- "$STAGED"
cp -a "$PREFIX" "$STAGED"
rm -rf -- "$ROOT/libvolepsi"
mv "$STAGED" "$ROOT/libvolepsi"
echo "DZBC dependency build complete"
