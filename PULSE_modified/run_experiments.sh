#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
PARTY_GRID=(3 4 6)
INPUT_GRID=(4096 16384 65536)
BUILD_DIR=""
PROFILE="${NETWORK_PROFILE:-}"
THREADS="${THREADS:-4}"
BASE_PORT="${BASE_PORT:-12000}"

usage() {
	cat <<'EOF'
Usage:
  ./run_experiments.sh loopback [N INPUTS]
  ./run_experiments.sh server PARTY_ID HOST0,HOST1,... [N INPUTS]

Without N and INPUTS, all nine combinations of N={3,4,6} and
INPUTS={4096,16384,65536} run in order.

Environment:
  NETWORK_PROFILE  Result label, normally LAN or WAN.
  THREADS          Worker threads per party; default 4.
  BUILD_JOBS       Parallel build jobs; default 4.
  BASE_PORT        First point's base TCP port; default 12000.
  BIND_HOST        Local listen address in server mode; default 0.0.0.0.
EOF
}

cleanup() { if [[ -n "$BUILD_DIR" && -d "$BUILD_DIR" ]]; then rm -rf -- "$BUILD_DIR"; fi; }
trap cleanup EXIT INT TERM

validate_point() {
	case "$1" in 3|4|6) ;; *) echo "N must be 3, 4, or 6" >&2; exit 2;; esac
	case "$2" in 4096|16384|65536) ;; *) echo "INPUTS must be 4096, 16384, or 65536" >&2; exit 2;; esac
}

point_index() {
	local ni ii
	case "$1" in 3) ni=0;; 4) ni=1;; 6) ni=2;; esac
	case "$2" in 4096) ii=0;; 16384) ii=1;; 65536) ii=2;; esac
	echo $((ni * 3 + ii))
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
	if [[ ! -f "$ROOT/libvolepsi/lib/libvolePSI.a" || ! -f "$ROOT/libecelgamal/lib/libECElGamal.a" ]]; then
		"$ROOT/build_dependencies.sh"
	fi
	BUILD_DIR="$(mktemp -d)"
	cmake -S "$ROOT" -B "$BUILD_DIR" -DCMAKE_BUILD_TYPE=Release
	cmake --build "$BUILD_DIR" -j"${BUILD_JOBS:-4}"
}

print_result() {
	local n="$1" inputs="$2" log="$3" party="$4" time comm profile
	time="$(awk -v p="P${party}:" '$1 == p && $2 == "online-only" {print $5}' "$log" | tail -1)"
	comm="$(awk -v p="P${party}:" '$1 == p && $2 == "communication" && $3 == "cost" {print $5}' "$log" | tail -1)"
	profile="${PROFILE:-loopback}"
	[[ -n "$time" && -n "$comm" ]] || { echo "could not parse PULSE metrics" >&2; exit 1; }
	printf 'RESULT protocol=PULSE profile=%s parties=%s inputs_per_party=%s party_id=%s online_ms=%s communication_mib=%s status=PASS\n' "$profile" "$n" "$inputs" "$party" "$time" "$comm"
}

run_loopback_point() {
	local n="$1" inputs="$2" log
	log="$BUILD_DIR/pulse-$n-$inputs.log"
	echo "POINT protocol=PULSE profile=${PROFILE:-loopback} parties=$n inputs_per_party=$inputs"
	"$BUILD_DIR/main" "$n" "$inputs" "$THREADS" | tee "$log"
	[[ "$(grep -c 'online-only time' "$log")" -eq "$n" ]]
	print_result "$n" "$inputs" "$log" 0
}

SERVER_PARTY=""
SERVER_HOSTS=""
run_server_point() {
	local n="$1" inputs="$2" idx port log
	if ((SERVER_PARTY >= n)); then return; fi
	idx="$(point_index "$n" "$inputs")"; port=$((BASE_PORT + idx * 1000)); log="$BUILD_DIR/pulse-p${SERVER_PARTY}-$n-$inputs.log"
	echo "POINT protocol=PULSE profile=${PROFILE:-server} parties=$n inputs_per_party=$inputs party_id=$SERVER_PARTY"
	"$BUILD_DIR/main" --party-id "$SERVER_PARTY" --num-parties "$n" --num-elements "$inputs" --threads "$THREADS" --hosts "$SERVER_HOSTS" --listen-host "${BIND_HOST:-0.0.0.0}" --base-port "$port" | tee "$log"
	print_result "$n" "$inputs" "$log" "$SERVER_PARTY"
}

case "${1:-}" in
	loopback) shift; PROFILE="${PROFILE:-loopback}"; prepare_build; for_each_point run_loopback_point "$@";;
	server)
		shift
		if (( $# < 2 )); then usage >&2; exit 2; fi
		SERVER_PARTY="$1"; SERVER_HOSTS="$2"; shift 2
		[[ "$SERVER_PARTY" =~ ^[0-5]$ ]] || { echo "PARTY_ID must be 0 through 5" >&2; exit 2; }
		PROFILE="${PROFILE:-server}"; prepare_build; for_each_point run_server_point "$@"
		;;
	-h|--help|help) usage;;
	*) usage >&2; exit 2;;
esac
