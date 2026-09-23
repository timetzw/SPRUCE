#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
TEMPLATE="$ROOT/server/params/params.txt"
PARTY_GRID=(3 4 6)
INPUT_GRID=(4096 16384 65536)
RUNTIME_DIR=""
PIDS=()
PROFILE="${NETWORK_PROFILE:-}"
BASE_PORT="${BASE_PORT:-19000}"

usage() {
	cat <<'EOF'
Usage:
  ./run_experiments.sh loopback [N INPUTS]
  ./run_experiments.sh server PARTY_ID HOST0,HOST1,... [N INPUTS]

Without N and INPUTS, all nine combinations of N={3,4,6} and
INPUTS={4096,16384,65536} run in order.

Environment:
  NETWORK_PROFILE  Result label, normally LAN or WAN.
  BASE_PORT        First TCP port; default 19000.
  BIND_HOST        Party 0 listen address in server mode; default 0.0.0.0.
  BUILD_TESTS      Set to 0 to skip package tests before building.
EOF
}

cleanup() {
	local pid
	for pid in "${PIDS[@]}"; do kill "$pid" 2>/dev/null || true; done
	if [[ -n "$RUNTIME_DIR" && -d "$RUNTIME_DIR" ]]; then rm -rf -- "$RUNTIME_DIR"; fi
}
trap cleanup EXIT INT TERM

require_command() { command -v "$1" >/dev/null 2>&1 || { echo "missing required command: $1" >&2; exit 1; }; }

validate_point() {
	case "$1" in 3|4|6) ;; *) echo "N must be 3, 4, or 6" >&2; exit 2;; esac
	case "$2" in 4096|16384|65536) ;; *) echo "INPUTS must be 4096, 16384, or 65536" >&2; exit 2;; esac
}

point_index() {
	local n="$1" inputs="$2" ni ii
	case "$n" in 3) ni=0;; 4) ni=1;; 6) ni=2;; esac
	case "$inputs" in 4096) ii=0;; 16384) ii=1;; 65536) ii=2;; esac
	echo $((ni * 3 + ii))
}

for_each_point() {
	local callback="$1" n inputs
	shift
	if (( $# == 2 )); then validate_point "$1" "$2"; "$callback" "$1" "$2"; return; fi
	if (( $# != 0 )); then usage >&2; exit 2; fi
	for n in "${PARTY_GRID[@]}"; do for inputs in "${INPUT_GRID[@]}"; do "$callback" "$n" "$inputs"; done; done
}

prepare_runtime() {
	require_command go; require_command openssl
	RUNTIME_DIR="$(mktemp -d)"
	if [[ "${BUILD_TESTS:-1}" != 0 ]]; then (cd "$ROOT" && go test -buildvcs=false ./modp ./mycrypto ./server); fi
	(cd "$ROOT" && go build -buildvcs=false -o "$RUNTIME_DIR/server_bin" ./server)
	openssl req -x509 -newkey rsa:2048 -sha256 -days 1 -nodes -keyout "$RUNTIME_DIR/server.key" -out "$RUNTIME_DIR/server.crt" -subj "/CN=experiment" >/dev/null 2>&1
}

make_params() {
	local n="$1" inputs="$2" address="$3" listen="$4" output="$5"
	awk -F= '$1 != "parties" && $1 != "inputs_per_party" && $1 != "address_0" && $1 != "listen_address_0" { print }' "$TEMPLATE" >"$output"
	printf 'parties=%s\ninputs_per_party=%s\naddress_0=%s\nlisten_address_0=%s\n' "$n" "$inputs" "$address" "$listen" >>"$output"
}

print_result() {
	local n="$1" inputs="$2" log="$3" elapsed sent total profile
	elapsed="$(awk '/^elapsed:/ {print $2}' "$log" | tail -1)"
	sent="$(awk '/^P0 sent:/ {print $3}' "$log" | tail -1)"
	total="$(awk '/^total communication:/ {print $3}' "$log" | tail -1)"
	profile="${PROFILE:-loopback}"
	grep -q "PASS: union has $((n * inputs)) elements" "$log"
	printf 'RESULT protocol=SPRUCE profile=%s parties=%s inputs_per_party=%s online_ms=%s p0_sent_mib=%s total_communication_mib=%s status=PASS\n' "$profile" "$n" "$inputs" "$elapsed" "$sent" "$total"
}

run_loopback_point() {
	local n="$1" inputs="$2" idx port params party pid failed=0
	idx="$(point_index "$n" "$inputs")"; port=$((BASE_PORT + idx)); params="$RUNTIME_DIR/params-$n-$inputs.txt"
	make_params "$n" "$inputs" "127.0.0.1:$port" "127.0.0.1:$port" "$params"
	echo "POINT protocol=SPRUCE profile=${PROFILE:-loopback} parties=$n inputs_per_party=$inputs"
	PIDS=()
	for ((party=0; party<n; party++)); do (cd "$RUNTIME_DIR" && exec ./server_bin "$party" "$params") >"$RUNTIME_DIR/p${party}-$n-$inputs.log" 2>&1 & PIDS+=("$!"); done
	for pid in "${PIDS[@]}"; do if ! wait "$pid"; then failed=1; fi; done
	PIDS=()
	if ((failed)); then tail -n 100 "$RUNTIME_DIR"/p*-$n-$inputs.log >&2; exit 1; fi
	print_result "$n" "$inputs" "$RUNTIME_DIR/p0-$n-$inputs.log"
}

SERVER_PARTY=""
SERVER_HOSTS=""
run_server_point() {
	local n="$1" inputs="$2" idx port coordinator listen params log
	if ((SERVER_PARTY >= n)); then return; fi
	idx="$(point_index "$n" "$inputs")"; port=$((BASE_PORT + idx)); coordinator="${SERVER_HOSTS%%,*}:$port"; listen="${BIND_HOST:-0.0.0.0}:$port"
	params="$RUNTIME_DIR/params-$n-$inputs.txt"; log="$RUNTIME_DIR/p${SERVER_PARTY}-$n-$inputs.log"
	make_params "$n" "$inputs" "$coordinator" "$listen" "$params"
	echo "POINT protocol=SPRUCE profile=${PROFILE:-server} parties=$n inputs_per_party=$inputs party_id=$SERVER_PARTY"
	(cd "$RUNTIME_DIR" && ./server_bin "$SERVER_PARTY" "$params") | tee "$log"
	if ((SERVER_PARTY == 0)); then print_result "$n" "$inputs" "$log"; fi
}

case "${1:-}" in
	loopback) shift; PROFILE="${PROFILE:-loopback}"; prepare_runtime; for_each_point run_loopback_point "$@";;
	server)
		shift
		if (( $# < 2 )); then usage >&2; exit 2; fi
		SERVER_PARTY="$1"; SERVER_HOSTS="$2"; shift 2
		[[ "$SERVER_PARTY" =~ ^[0-5]$ ]] || { echo "PARTY_ID must be 0 through 5" >&2; exit 2; }
		[[ -n "$SERVER_HOSTS" ]] || { echo "host list must not be empty" >&2; exit 2; }
		PROFILE="${PROFILE:-server}"; prepare_runtime; for_each_point run_server_point "$@"
		;;
	-h|--help|help) usage;;
	*) usage >&2; exit 2;;
esac
