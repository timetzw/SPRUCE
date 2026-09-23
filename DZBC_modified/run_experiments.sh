#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
PARTY_GRID=(3 4 6)
INPUT_GRID=(4096 16384 65536)
BUILD_DIR=""
RUNTIME_DIR=""
PIDS=()
PROFILE="${NETWORK_PROFILE:-}"
THREADS="${THREADS:-1}"
PRE_BASE_PORT="${PRE_BASE_PORT:-23000}"
ONLINE_BASE_PORT="${ONLINE_BASE_PORT:-34000}"

usage() {
	cat <<'EOF'
Usage:
  ./run_experiments.sh loopback [N INPUTS]
  ./run_experiments.sh prepare-sc OUTPUT_DIRECTORY [N INPUTS]
  ./run_experiments.sh server PARTY_ID HOST0,HOST1,... SC_DIRECTORY [N INPUTS]

Without N and INPUTS, all nine combinations of N={3,4,6} and
INPUTS={4096,16384,65536} run in order. prepare-sc must be run once; copy its
complete output directory unchanged to every supplied machine before server mode.

Environment:
  NETWORK_PROFILE   Result label, normally LAN or WAN.
  THREADS           Protocol threads per party; default 1.
  BUILD_JOBS        Parallel build jobs; default 4.
  BIND_HOST         Local listen address in server mode; default 0.0.0.0.
  PRE_BASE_PORT     First preprocessing base port; default 23000.
  ONLINE_BASE_PORT  First online base port; default 34000.
EOF
}

cleanup() {
	local pid
	for pid in "${PIDS[@]}"; do kill "$pid" 2>/dev/null || true; done
	if [[ -n "$BUILD_DIR" && -d "$BUILD_DIR" ]]; then rm -rf -- "$BUILD_DIR"; fi
	if [[ -n "$RUNTIME_DIR" && -d "$RUNTIME_DIR" ]]; then rm -rf -- "$RUNTIME_DIR"; fi
}
trap cleanup EXIT INT TERM

validate_point() {
	case "$1" in 3|4|6) ;; *) echo "N must be 3, 4, or 6" >&2; exit 2;; esac
	case "$2" in 4096|16384|65536) ;; *) echo "INPUTS must be 4096, 16384, or 65536" >&2; exit 2;; esac
}

input_exponent() { case "$1" in 4096) echo 12;; 16384) echo 14;; 65536) echo 16;; esac; }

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
	if [[ ! -f "$ROOT/libvolepsi/lib/libvolePSI.a" ]]; then
		"$ROOT/build_dependencies.sh"
	fi
	BUILD_DIR="$(mktemp -d)"; RUNTIME_DIR="$(mktemp -d)"
	cmake -S "$ROOT" -B "$BUILD_DIR" -DCMAKE_BUILD_TYPE=Release
	cmake --build "$BUILD_DIR" -j"${BUILD_JOBS:-4}"
}

wait_all() {
	local pid failed=0
	for pid in "${PIDS[@]}"; do if ! wait "$pid"; then failed=1; fi; done
	PIDS=()
	return "$failed"
}

slice_hosts() {
	local hosts="$1" count="$2" i joined=""
	IFS=',' read -r -a host_array <<<"$hosts"
	(( ${#host_array[@]} >= count )) || { echo "host list needs at least $count entries" >&2; exit 2; }
	for ((i=0; i<count; i++)); do [[ -n "$joined" ]] && joined+=","; joined+="${host_array[i]}"; done
	echo "$joined"
}

print_result() {
	local n="$1" inputs="$2" online_log="$3" pre_log="$4" online_ms online_comm offline_s offline_comm
	online_ms="$(awk '/^P1 online-only time/ {print $5}' "$online_log" | tail -1)"
	online_comm="$(awk '/^P1 communication cost/ {print $5}' "$online_log" | tail -1)"
	offline_s="$(awk '/^P1 offline preGen time cost/ {print $7}' "$pre_log" | tail -1)"
	offline_comm="$(awk '/^P1 offline preGen communication cost/ {print $7}' "$pre_log" | tail -1)"
	grep -q "Success!  union size: $((inputs + n - 1))" "$online_log"
	[[ -n "$online_ms" && -n "$online_comm" && -n "$offline_s" && -n "$offline_comm" ]] || { echo "could not parse DZBC metrics" >&2; exit 1; }
	printf 'RESULT protocol=DZBC profile=%s parties=%s inputs_per_party=%s online_ms=%s online_communication_mib=%s offline_s=%s offline_communication_mib=%s status=PASS\n' "${PROFILE:-loopback}" "$n" "$inputs" "$online_ms" "$online_comm" "$offline_s" "$offline_comm"
}

generate_sc() {
	local n="$1" inputs="$2" destination="$3" work
	work="$RUNTIME_DIR/sc-$n-$inputs"
	mkdir -p "$work" "$destination"
	ln -s "$destination" "$work/sc"
	(cd "$work" && "$BUILD_DIR/main" -genSC -k "$n" -n "$inputs" -nn "$(input_exponent "$inputs")")
}

run_loopback_point() {
	local n="$1" inputs="$2" idx pre_port online_port work party
	idx="$(point_index "$n" "$inputs")"; pre_port=$((PRE_BASE_PORT + idx * 1000)); online_port=$((ONLINE_BASE_PORT + idx * 1000)); work="$RUNTIME_DIR/run-$n-$inputs"
	mkdir -p "$work/offline" "$work/sc"
	(cd "$work" && "$BUILD_DIR/main" -genSC -k "$n" -n "$inputs" -nn "$(input_exponent "$inputs")")
	echo "POINT protocol=DZBC profile=${PROFILE:-loopback} parties=$n inputs_per_party=$inputs"
	PIDS=(); for ((party=0; party<n; party++)); do (cd "$work" && "$BUILD_DIR/main" -preGen -k "$n" -n "$inputs" -nn "$(input_exponent "$inputs")" -nt "$THREADS" -r "$party" -port "$pre_port") >"$work/pre-p${party}.log" 2>&1 & PIDS+=("$!"); done
	if ! wait_all; then tail -n 100 "$work"/pre-p*.log >&2; exit 1; fi
	PIDS=(); for ((party=0; party<n; party++)); do (cd "$work" && "$BUILD_DIR/main" -psu -k "$n" -n "$inputs" -nn "$(input_exponent "$inputs")" -nt "$THREADS" -r "$party" -port "$online_port") >"$work/online-p${party}.log" 2>&1 & PIDS+=("$!"); done
	if ! wait_all; then tail -n 100 "$work"/online-p*.log >&2; exit 1; fi
	print_result "$n" "$inputs" "$work/online-p0.log" "$work/pre-p0.log"
}

SC_OUTPUT=""
prepare_sc_point() { echo "PREPARE_SC parties=$1 inputs_per_party=$2"; generate_sc "$1" "$2" "$SC_OUTPUT"; }

SERVER_PARTY=""
SERVER_HOSTS=""
SERVER_SC=""
run_server_point() {
	local n="$1" inputs="$2" idx pre_port online_port work hosts
	if ((SERVER_PARTY >= n)); then return; fi
	idx="$(point_index "$n" "$inputs")"; pre_port=$((PRE_BASE_PORT + idx * 1000)); online_port=$((ONLINE_BASE_PORT + idx * 1000)); work="$RUNTIME_DIR/run-$n-$inputs"; hosts="$(slice_hosts "$SERVER_HOSTS" "$n")"
	mkdir -p "$work/offline"; ln -s "$SERVER_SC" "$work/sc"
	echo "POINT protocol=DZBC profile=${PROFILE:-server} parties=$n inputs_per_party=$inputs party_id=$SERVER_PARTY"
	(cd "$work" && "$BUILD_DIR/main" -preGen -k "$n" -n "$inputs" -nn "$(input_exponent "$inputs")" -nt "$THREADS" -r "$SERVER_PARTY" -hosts "$hosts" -bind "${BIND_HOST:-0.0.0.0}" -port "$pre_port") | tee "$work/pre.log"
	(cd "$work" && "$BUILD_DIR/main" -psu -k "$n" -n "$inputs" -nn "$(input_exponent "$inputs")" -nt "$THREADS" -r "$SERVER_PARTY" -hosts "$hosts" -bind "${BIND_HOST:-0.0.0.0}" -port "$online_port") | tee "$work/online.log"
	if ((SERVER_PARTY == 0)); then print_result "$n" "$inputs" "$work/online.log" "$work/pre.log"; fi
}

case "${1:-}" in
	loopback) shift; PROFILE="${PROFILE:-loopback}"; prepare_build; for_each_point run_loopback_point "$@";;
	prepare-sc)
		shift; if (( $# < 1 )); then usage >&2; exit 2; fi
		mkdir -p "$1"; SC_OUTPUT="$(cd "$1" && pwd)"; shift; prepare_build; for_each_point prepare_sc_point "$@"; echo "SC_DIRECTORY=$SC_OUTPUT"
		;;
	server)
		shift; if (( $# < 3 )); then usage >&2; exit 2; fi
		SERVER_PARTY="$1"; SERVER_HOSTS="$2"; SERVER_SC="$(cd "$3" && pwd)"; shift 3
		[[ "$SERVER_PARTY" =~ ^[0-5]$ ]] || { echo "PARTY_ID must be 0 through 5" >&2; exit 2; }
		PROFILE="${PROFILE:-server}"; prepare_build; for_each_point run_server_point "$@"
		;;
	-h|--help|help) usage;;
	*) usage >&2; exit 2;;
esac
