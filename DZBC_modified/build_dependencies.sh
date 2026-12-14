#!/usr/bin/env bash
set -euo pipefail

# The pinned Vole-PSI chain no longer builds as published. Without changing any
# dependency source or the global git configuration, this script:
#  1. redirects cryptoTools' coproto clone to github.com/ladnir/coproto;
#  2. serves macoro from a local mirror whose HEAD is coproto's declared pin;
#  3. pre-places Boost 1.77 (SHA-256 checked), whose original mirror is gone;
#  4. builds with compat/cxx-wrapper, which adds the standard headers that
#     GCC >= 13 no longer includes transitively.

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
JOBS="${BUILD_JOBS:-4}"
VOLEPSI_URL="https://github.com/Visa-Research/volepsi.git"
VOLEPSI_COMMIT="d5d9dd972f998ab530849db05f898bba9a051562"
MACORO_URL="https://github.com/ladnir/macoro.git"
MACORO_PIN="649ee0235b4d77f336ec8508a9502484284c4142"
BOOST_URL="https://archives.boost.io/release/1.77.0/source/boost_1_77_0.tar.bz2"
BOOST_SHA256="fc9f85fc030e233142908241af7a846e60630aa7388de9a5fafb1f3a26840854"
WORK=""

usage() {
	cat <<'EOF'
Usage: ./build_dependencies.sh

Downloads and builds the pinned Vole-PSI dependency required by DZBC into
./libvolepsi (about 20-40 minutes).

Environment:
  BUILD_JOBS  Parallel build jobs; default 4.
  BOOST_TARBALL  Optional local copy of boost_1_77_0.tar.bz2 (skips download).
EOF
}

case "${1:-}" in "") ;; -h|--help|help) usage; exit 0;; *) usage >&2; exit 2;; esac
[[ "$JOBS" =~ ^[1-9][0-9]*$ ]] || { echo "BUILD_JOBS must be a positive integer" >&2; exit 2; }

for command in git python3 cmake c++ curl tar sha256sum strip strings; do
	command -v "$command" >/dev/null 2>&1 || { echo "missing required command: $command" >&2; exit 1; }
done

cleanup() { if [[ -n "$WORK" && -d "$WORK" ]]; then rm -rf -- "$WORK"; fi; }
trap cleanup EXIT INT TERM
WORK="$(mktemp -d "${TMPDIR:-/tmp}/dzbc-dependencies.XXXXXX")"

# (2)
git clone --quiet --bare "$MACORO_URL" "$WORK/macoro.git"
git -C "$WORK/macoro.git" update-ref refs/heads/pinned "$MACORO_PIN"
git -C "$WORK/macoro.git" symbolic-ref HEAD refs/heads/pinned

# (1) and (2), visible only to this script and its children.
export GIT_CONFIG_COUNT=2
export GIT_CONFIG_KEY_0="url.https://github.com/ladnir/coproto.git.insteadOf"
export GIT_CONFIG_VALUE_0="https://github.com/Visa-Research/coproto.git"
export GIT_CONFIG_KEY_1="url.file://$WORK/macoro.git.insteadOf"
export GIT_CONFIG_VALUE_1="$MACORO_URL"

# (4)
export CXX="$ROOT/compat/cxx-wrapper"

git clone --quiet --no-checkout "$VOLEPSI_URL" "$WORK/volepsi-source"
git -C "$WORK/volepsi-source" checkout --quiet --detach "$VOLEPSI_COMMIT"
[[ "$(git -C "$WORK/volepsi-source" rev-parse HEAD)" == "$VOLEPSI_COMMIT" ]] || { echo "Vole-PSI revision verification failed" >&2; exit 1; }

# (3)
BZ="${BOOST_TARBALL:-$WORK/boost_1_77_0.tar.bz2}"
if [[ ! -f "$BZ" ]]; then curl -sfL --retry 3 -o "$BZ" "$BOOST_URL"; fi
echo "$BOOST_SHA256  $BZ" | sha256sum -c --quiet -
mkdir -p "$WORK/volepsi-source/out"
tar -xjf "$BZ" -C "$WORK/volepsi-source/out"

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
