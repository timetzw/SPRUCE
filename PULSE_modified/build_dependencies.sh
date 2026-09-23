#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
JOBS="${BUILD_JOBS:-4}"
VOLEPSI_URL="https://github.com/Visa-Research/volepsi.git"
VOLEPSI_COMMIT="ec76012ed516e25d3f460af9b8680e1140a5d491"
ECELGAMAL_URL="https://github.com/JasonGaos/elgamal_openssl.git"
ECELGAMAL_COMMIT="aa4b55f350bc187eb475d11068a32d97ff196caf"
WORK=""

usage() {
	cat <<'EOF'
Usage: ./build_dependencies.sh

Downloads and builds the pinned Vole-PSI and EC-ElGamal dependencies required
by PULSE.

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
WORK="$(mktemp -d "${TMPDIR:-/tmp}/pulse-dependencies.XXXXXX")"

clone_pinned() {
	local url="$1" commit="$2" destination="$3"
	git clone --quiet --no-checkout "$url" "$destination"
	git -C "$destination" checkout --quiet --detach "$commit"
	[[ "$(git -C "$destination" rev-parse HEAD)" == "$commit" ]] || { echo "dependency revision verification failed: $url" >&2; exit 1; }
}

strip_archives() {
	local prefix="$1" archive
	while IFS= read -r -d '' archive; do strip --strip-debug "$archive"; done < <(find "$prefix" -type f -name '*.a' -print0)
}

check_identity_strings() {
	local prefix="$1" marker file
	for marker in "${HOME:-}" "${USER:-}" "$ROOT"; do
		[[ -n "$marker" ]] || continue
		while IFS= read -r -d '' file; do
			if strings -a "$file" | grep -Fq "$marker"; then
				echo "identity string remained in $file: $marker" >&2
				exit 1
			fi
		done < <(find "$prefix" -type f \( -name '*.a' -o -name '*.so' -o -name '*.so.*' \) -print0)
	done
}

replace_directory() {
	local source="$1" destination="$2" staged
	staged="${destination}.new.$$"
	case "$destination" in "$ROOT/libvolepsi"|"$ROOT/libecelgamal") ;; *) echo "refusing unexpected destination: $destination" >&2; exit 1;; esac
	rm -rf -- "$staged"
	cp -a "$source" "$staged"
	rm -rf -- "$destination"
	mv "$staged" "$destination"
}

build_volepsi() {
	local source="$WORK/volepsi-source" prefix="$WORK/volepsi-install" config
	echo "Building Vole-PSI at pinned revision $VOLEPSI_COMMIT"
	clone_pinned "$VOLEPSI_URL" "$VOLEPSI_COMMIT" "$source"
	(
		cd "$source"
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
		python3 build.py --install="$prefix" --par="$JOBS"
	)
	config="$source/out/build/linux/volePSI/config.h"
	[[ -f "$prefix/lib/libvolePSI.a" ]] || { echo "Vole-PSI build did not produce libvolePSI.a" >&2; exit 1; }
	[[ -f "$config" ]] || { echo "Vole-PSI build did not produce config.h" >&2; exit 1; }
	mkdir -p "$prefix/include/volePSI"
	cp "$config" "$prefix/include/volePSI/config.h"
	strip_archives "$prefix"
	check_identity_strings "$prefix"
	replace_directory "$prefix" "$ROOT/libvolepsi"
}

build_ecelgamal() {
	local source="$WORK/ecelgamal-source" build="$WORK/ecelgamal-build" prefix="$WORK/ecelgamal-install"
	echo "Building EC-ElGamal at pinned revision $ECELGAMAL_COMMIT"
	clone_pinned "$ECELGAMAL_URL" "$ECELGAMAL_COMMIT" "$source"
	git -C "$source" apply "$ROOT/dependency_patches/ecelgamal-random-ciphertexts.patch"
	cmake -S "$source" -B "$build" -DCMAKE_BUILD_TYPE=Release -DCMAKE_INSTALL_PREFIX="$prefix" \
		-DCMAKE_CXX_FLAGS_RELEASE="-O3 -DNDEBUG -ffile-prefix-map=$WORK=/dependency-source"
	cmake --build "$build" -j"$JOBS"
	cmake --install "$build"
	[[ -f "$prefix/lib/libECElGamal.a" ]] || { echo "EC-ElGamal build did not produce libECElGamal.a" >&2; exit 1; }
	strip_archives "$prefix"
	check_identity_strings "$prefix"
	replace_directory "$prefix" "$ROOT/libecelgamal"
}

build_volepsi
build_ecelgamal
echo "PULSE dependency build complete"
