#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
PARTY_GRID=(3 4 6)
INPUT_GRID=(256 4096 16384 65536)
BUILD_DIR="${BUILD_DIR:-}"
OWN_BUILD=0
PIDS=()
PROFILE="${NETWORK_PROFILE:-}"
BASE_PORT="${PREP_BASE_PORT:-20000}"
BIND_HOST="${BIND_HOST:-0.0.0.0}"
OT_THREADS="${OT_THREADS:-1}"
OT_KIND="${OT_KIND:-softspoken}"
SS_K="${SS_K:-5}"
PRIME="${PRIME:-31}"
CHUNK="${CHUNK:-524288}"
VERIFY="${VERIFY:-0}"

usage() {
	cat <<'EOF'
Usage:
  ./run_experiments.sh loopback [N INPUTS]
  ./run_experiments.sh server PARTY_ID HOST0,HOST1,... [N INPUTS]
  ./run_experiments.sh triples N COUNT          (loopback, explicit triple count)

Generates SPRUCE's ([a],[r],[c=a*r]) preprocessing over F_31 with pairwise
OT-based OLE (SoftSpoken by default). Without N and INPUTS, every combination of N={3,4,6} and
INPUTS={256,4096,16384,65536} runs in order. The triple count per point is
SPRUCE's triple count for input_len=128, bits_per_layer=4, fpr=0.02 and
exact_prefix_bits=0.

In server mode start every party concurrently with its own PARTY_ID; parties
whose ID is >= N skip that point. The topology is a full mesh: for each pair
the higher ID listens on PREP_BASE_PORT + 100*hi + lo.

Environment:
  NETWORK_PROFILE  Result label, normally LAN or WAN.
  OT_KIND          OT extension: softspoken (default), silent or iknp.
  SS_K             SoftSpoken field bits; default 5 (as in DZBC).
  PRIME            Arithmetic prime: 31 (SPRUCE, default) or 251.
  OT_THREADS       libOTe threads per OT instance; default 1.
  CHUNK            Max candidates per OT batch; default 524288 (bounds memory).
  VERIFY           1 = reconstruct and check every triple at party 0 (untimed).
  PREP_BASE_PORT   Base port; default 20000. Each point uses its own offset of
                   600, staying below the Linux ephemeral range (32768+).
  BIND_HOST        Listen address in server mode; default 0.0.0.0.
  LIBOTE_PREFIX    Use an existing libOTe install instead of ./libvolepsi.
  BUILD_DIR        Reuse a build directory instead of a temporary one.
EOF
}

cleanup() {
	local pid
	for pid in "${PIDS[@]}"; do kill "$pid" 2>/dev/null || true; done
	if (( OWN_BUILD )) && [[ -n "$BUILD_DIR" && -d "$BUILD_DIR" ]]; then rm -rf -- "$BUILD_DIR"; fi
}
trap cleanup EXIT INT TERM

validate_point() {
	case "$1" in 3|4|6) ;; *) echo "N must be 3, 4, or 6" >&2; exit 2;; esac
	case "$2" in 256|4096|16384|65536) ;; *) echo "INPUTS must be 256, 4096, 16384, or 65536" >&2; exit 2;; esac
}

point_port() {
	local ni ii
	case "$1" in 3) ni=0;; 4) ni=1;; 6) ni=2;; *) ni=3;; esac
	case "$2" in 256) ii=0;; 4096) ii=1;; 16384) ii=2;; 65536) ii=3;; *) ii=4;; esac
	echo $((BASE_PORT + (ni * 5 + ii) * 600))
}

for_each_point() {
	local callback="$1" n inputs
	shift
	if (( $# == 2 )); then validate_point "$1" "$2"; "$callback" "$1" "$2"; return; fi
	if (( $# != 0 )); then usage >&2; exit 2; fi
	for n in "${PARTY_GRID[@]}"; do for inputs in "${INPUT_GRID[@]}"; do "$callback" "$n" "$inputs"; done; done
}

prepare_build() {
	command -v cmake >/dev/null 2>&1 || { echo "missing required command: cmake" >&2; exit 1; }
	local prefix="${LIBOTE_PREFIX:-$ROOT/libvolepsi}"
	if [[ ! -f "$prefix/lib/liblibOTe.a" ]]; then
		[[ -z "${LIBOTE_PREFIX:-}" ]] || { echo "LIBOTE_PREFIX has no liblibOTe.a: $prefix" >&2; exit 1; }
		"$ROOT/build_dependencies.sh"
	fi
	case "$PRIME" in 31) BIN_NAME=spruce_prep;; 251) BIN_NAME=spruce_prep_p251;; *) echo "PRIME must be 31 or 251" >&2; exit 2;; esac
	if [[ -z "$BUILD_DIR" ]]; then BUILD_DIR="$(mktemp -d)"; OWN_BUILD=1; fi
	cmake -S "$ROOT" -B "$BUILD_DIR" -DCMAKE_BUILD_TYPE=Release -DLIBOTE_PREFIX="$prefix" >/dev/null
	cmake --build "$BUILD_DIR" -j"${BUILD_JOBS:-4}" >/dev/null
}

common_args() {
	local args=(-chunk "$CHUNK" -ot-threads "$OT_THREADS" -ot "$OT_KIND" -ss-k "$SS_K" -trace)
	(( VERIFY )) && args+=(-verify)
	echo "${args[@]}"
}

print_header() { printf '%s\n' "${PROFILE:+profile=$PROFILE }point N=$1 $2"; }

run_loopback_count() {
	local n="$1" countflag="$2" count="$3" port="$4" i failed=0
	local bin="$BUILD_DIR/$BIN_NAME" args
	read -r -a args <<<"$(common_args)"
	PIDS=()
	for ((i = 1; i < n; i++)); do
		"$bin" -n "$n" -p "$i" "$countflag" "$count" -port "$port" -hosts "$(hosts_local "$n")" "${args[@]}" >/dev/null &
		PIDS+=("$!")
	done
	"$bin" -n "$n" -p 0 "$countflag" "$count" -port "$port" -hosts "$(hosts_local "$n")" "${args[@]}" || failed=1
	for i in "${PIDS[@]}"; do wait "$i" || failed=1; done
	PIDS=()
	return "$failed"
}

hosts_local() { local n="$1" i out=""; for ((i = 0; i < n; i++)); do out+="${out:+,}127.0.0.1"; done; echo "$out"; }

loopback_point() {
	print_header "$1" "inputs=$2"
	run_loopback_count "$1" -inputs "$2" "$(point_port "$1" "$2")"
}

server_point() {
	local n="$1" inputs="$2" hosts args
	(( PARTY_ID < n )) || { echo "party $PARTY_ID skips N=$n inputs=$inputs"; return; }
	hosts="$(cut -d, -f1-"$n" <<<"$HOST_LIST")"
	read -r -a args <<<"$(common_args)"
	(( PARTY_ID == 0 )) && print_header "$n" "inputs=$inputs"
	"$BUILD_DIR/$BIN_NAME" -n "$n" -p "$PARTY_ID" -inputs "$inputs" -hosts "$hosts" \
		-bind "$BIND_HOST" -port "$(point_port "$n" "$inputs")" "${args[@]}"
}

mode="${1:-}"
case "$mode" in
	-h|--help|help|"") usage; [[ -n "$mode" ]] && exit 0 || exit 2;;
	loopback)
		shift
		prepare_build
		for_each_point loopback_point "$@"
		;;
	triples)
		shift
		(( $# == 2 )) || { usage >&2; exit 2; }
		prepare_build
		print_header "$1" "triples=$2"
		run_loopback_count "$1" -triples "$2" "$((BASE_PORT + 15 * 600))"
		;;
	server)
		shift
		(( $# >= 2 )) || { usage >&2; exit 2; }
		PARTY_ID="$1"; HOST_LIST="$2"; shift 2
		[[ "$PARTY_ID" =~ ^[0-9]+$ ]] || { echo "PARTY_ID must be a non-negative integer" >&2; exit 2; }
		(( $(tr ',' '\n' <<<"$HOST_LIST" | wc -l) >= 6 )) || { echo "host list must name parties 0 through 5" >&2; exit 2; }
		prepare_build
		for_each_point server_point "$@"
		;;
	*) usage >&2; exit 2;;
esac
