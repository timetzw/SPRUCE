#!/usr/bin/env bash
set -euo pipefail

# End-to-end SPRUCE: real preprocessing (../preprocessing, SoftSpoken k=5 by
# default) followed by the online phase consuming those shares. With
# FAKE_PREP=1 only the online phase runs, on benchmark-only triples.

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
PREP_ROOT="$(cd "$ROOT/../preprocessing" && pwd)"
TEMPLATE="$ROOT/server/params/params.txt"
PARTY_GRID=(3 4 6)
INPUT_GRID=(4096 16384 65536)
RUNTIME_DIR=""
PIDS=()
PROFILE="${NETWORK_PROFILE:-}"
BASE_PORT="${BASE_PORT:-19000}"
PREP_BASE_PORT="${PREP_BASE_PORT:-20000}"
OT_KIND="${OT_KIND:-softspoken}"
SS_K="${SS_K:-5}"
OT_THREADS="${OT_THREADS:-1}"
PREP_BUILD="${PREP_BUILD:-$PREP_ROOT/build}"
INPUT_LEN="${INPUT_LEN:-}"
THREADS="${THREADS:-}"
EXACT_PREFIX_BITS="${EXACT_PREFIX_BITS:-}"
FAKE_PREP="${FAKE_PREP:-0}"

usage() {
	cat <<'EOF'
Usage:
  ./run_experiments.sh loopback [N INPUTS]
  ./run_experiments.sh server PARTY_ID HOST0,HOST1,... [N INPUTS]

Each point first runs the preprocessing generator in ../preprocessing among all
N parties (full mesh) to produce real additive shares of ([a],[b],[c=a*b]),
sized exactly to SPRUCE's reservation. It then runs SPRUCE's online phase
(star topology) on those shares. Without N and INPUTS, all nine combinations
of N={3,4,6} and INPUTS={4096,16384,65536} run in order. A single point may
use any N in 2..30 (N < 31, the field size) and any power-of-two INPUTS >= 16.

In server mode, run one command per party (PARTY_ID 0..N-1). The host list is
ordered by party ID and may repeat a host to co-locate several parties.

Environment:
  NETWORK_PROFILE  Result label, normally LAN or WAN.
  INPUT_LEN        Element bit length kappa; default 128 (params template).
                   Use 64 to compare with DZBC25 and 128 with PULSE.
  THREADS          Threads per party; default 8 (params template).
  EXACT_PREFIX_BITS  First-layer bitmap: auto (default, params template) or 0
                   (Bloom filters only, no bitmap).
  FAKE_PREP        1 = online phase only, on benchmark-only triples.
  OT_KIND          Preprocessing OT extension: softspoken (default), silent, iknp.
  SS_K             SoftSpoken field bits; default 5.
  OT_THREADS       libOTe threads per OT instance; default 1.
  BASE_PORT        First online TCP port; default 19000.
  PREP_BASE_PORT   First preprocessing base port; default 20000. Point i uses
                   PREP_BASE_PORT + 600*i + 100*hi + lo, which stays below the
                   Linux ephemeral port range (32768+).
  BIND_HOST        Listen address in server mode; default 0.0.0.0.
  PREP_BUILD       Build directory for the preprocessing binary; default
                   ../preprocessing/build (built if missing).
  BUILD_TESTS      Set to 0 to skip Go package tests before building.
  KEEP_PREP        Set to 1 to keep the share files in the runtime directory.
EOF
}

cleanup() {
	local pid
	for pid in "${PIDS[@]}"; do kill "$pid" 2>/dev/null || true; done
	if [[ -n "$RUNTIME_DIR" && -d "$RUNTIME_DIR" && "${KEEP_PREP:-0}" != 1 ]]; then rm -rf -- "$RUNTIME_DIR"; fi
	if [[ "${KEEP_PREP:-0}" == 1 && -n "$RUNTIME_DIR" ]]; then echo "runtime directory kept: $RUNTIME_DIR" >&2; fi
}
trap cleanup EXIT INT TERM

require_command() { command -v "$1" >/dev/null 2>&1 || { echo "missing required command: $1" >&2; exit 1; }; }

# N <= 30 because SPRUCE works over F_31: the union step adds one count per
# party at each Bloom position, and N >= 31 could wrap a count to zero. For more
# parties, use a larger prime below 256 (e.g. 251): set the modulus in
# make_field.go, run `go run make_field.go` to regenerate modp/, use the
# preprocessing binary for that prime (spruce_prep_p251 in place of spruce_prep
# in prepare_runtime), and raise the 30 here and in the PARTY_ID check below.
validate_point() {
	[[ "$1" =~ ^[0-9]+$ ]] && (( $1 >= 2 && $1 <= 30 )) || { echo "N must be in 2..30" >&2; exit 2; }
	[[ "$2" =~ ^[0-9]+$ ]] && (( $2 >= 16 && ($2 & ($2 - 1)) == 0 )) || { echo "INPUTS must be a power of two >= 16" >&2; exit 2; }
}

# Grid points get distinct ports so a full-matrix run never reuses a port that
# may still be in TIME_WAIT; any other single point uses index 0.
point_index() {
	local n="$1" inputs="$2" ni ii
	case "$n" in 3) ni=0;; 4) ni=1;; 6) ni=2;; *) echo 0; return;; esac
	case "$inputs" in 4096) ii=0;; 16384) ii=1;; 65536) ii=2;; *) echo 0; return;; esac
	echo $((ni * 4 + ii))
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
	if [[ "$FAKE_PREP" != 1 && ! -x "$PREP_BUILD/spruce_prep" ]]; then
		require_command cmake
		if [[ ! -f "$PREP_ROOT/libvolepsi/lib/liblibOTe.a" && -z "${LIBOTE_PREFIX:-}" ]]; then "$PREP_ROOT/build_dependencies.sh"; fi
		cmake -S "$PREP_ROOT" -B "$PREP_BUILD" -DCMAKE_BUILD_TYPE=Release ${LIBOTE_PREFIX:+-DLIBOTE_PREFIX="$LIBOTE_PREFIX"} >/dev/null
		cmake --build "$PREP_BUILD" -j"${BUILD_JOBS:-4}" --target spruce_prep >/dev/null
	fi
	if [[ "$FAKE_PREP" != 1 ]]; then cp "$PREP_BUILD/spruce_prep" "$RUNTIME_DIR/spruce_prep"; fi
	if [[ "${BUILD_TESTS:-1}" != 0 ]]; then (cd "$ROOT" && go test -buildvcs=false ./modp ./fp8 ./mycrypto ./server); fi
	(cd "$ROOT" && go build -buildvcs=false -o "$RUNTIME_DIR/server_bin" ./server)
	openssl req -x509 -newkey rsa:2048 -sha256 -days 1 -nodes -keyout "$RUNTIME_DIR/server.key" -out "$RUNTIME_DIR/server.crt" -subj "/CN=experiment" >/dev/null 2>&1
}

make_params() {
	local n="$1" inputs="$2" address="$3" listen="$4" output="$5"
	awk -F= '$1 != "parties" && $1 != "inputs_per_party" && $1 != "address_0" && $1 != "listen_address_0" { print }' "$TEMPLATE" >"$output"
	printf 'parties=%s\ninputs_per_party=%s\naddress_0=%s\nlisten_address_0=%s\n' "$n" "$inputs" "$address" "$listen" >>"$output"
	if [[ -n "$INPUT_LEN" ]]; then sed -i '/^input_len=/d' "$output"; echo "input_len=$INPUT_LEN" >>"$output"; fi
	if [[ -n "$THREADS" ]]; then sed -i '/^threads_per_party=/d' "$output"; echo "threads_per_party=$THREADS" >>"$output"; fi
	if [[ -n "$EXACT_PREFIX_BITS" ]]; then sed -i '/^exact_prefix_bits=/d' "$output"; echo "exact_prefix_bits=$EXACT_PREFIX_BITS" >>"$output"; fi
}

prep_args() { echo "-ot $OT_KIND -ss-k $SS_K -ot-threads $OT_THREADS"; }

print_result() {
	local n="$1" inputs="$2" prep_log="$3" online_log="$4" prep_ms="NA" prep_sent="NA" prep_total="NA" elapsed sent total profile load_ms="NA" e2e_ms="NA" mode="real"
	elapsed="$(awk '/^elapsed:/ {print $2}' "$online_log" | tail -1)"
	sent="$(awk '/^P0 sent:/ {print $3}' "$online_log" | tail -1)"
	total="$(awk '/^total communication:/ {print $3}' "$online_log" | tail -1)"
	profile="${PROFILE:-loopback}"
	if [[ "$FAKE_PREP" == 1 ]]; then
		mode="fake"
		grep -q '^FAKE_PREPROCESSING' "$online_log" || { echo "online phase did not use benchmark preprocessing" >&2; exit 1; }
	else
		grep -q '^REAL_PREPROCESSING' "$online_log" || { echo "online phase did not load real preprocessing" >&2; exit 1; }
		prep_ms="$(grep -oE 'prep_ms_max=[0-9.]+' "$prep_log" | cut -d= -f2)"
		prep_sent="$(grep -oE 'p0_sent_mib=[0-9.]+' "$prep_log" | cut -d= -f2)"
		prep_total="$(grep -oE 'total_comm_mib=[0-9.]+' "$prep_log" | cut -d= -f2)"
		load_ms="$(grep -oE 'load_ms=[0-9]+' "$online_log" | cut -d= -f2)"
		# End to end = preprocessing (slowest party) + online. Loading the share
		# file is the hand-off between the two separate programs; it is reported
		# on its own and not counted.
		e2e_ms="$(awk -v a="$prep_ms" -v b="$elapsed" 'BEGIN { printf "%.0f", a + b }')"
	fi
	grep -q "PASS: union has $((n * inputs)) elements" "$online_log" || { grep -E 'PASS|FAIL' "$online_log" >&2; exit 1; }
	printf 'RESULT protocol=SPRUCE profile=%s parties=%s inputs_per_party=%s input_len=%s preprocessing=%s prep=%s(k=%s) prep_ms=%s prep_p0_sent_mib=%s prep_total_sent_mib=%s online_ms=%s e2e_ms=%s share_load_ms=%s p0_sent_mib=%s total_communication_mib=%s status=PASS\n' \
		"$profile" "$n" "$inputs" "$(awk -F= '$1=="input_len"{v=$2} END{print v}' "${online_log%/*}/params-$n-$inputs.txt")" "$mode" "$OT_KIND" "$SS_K" "$prep_ms" "$prep_sent" "$prep_total" "$elapsed" "$e2e_ms" "$load_ms" "$sent" "$total"
}

run_loopback_point() {
	local n="$1" inputs="$2" idx port pport params party pid failed=0 nb args hosts=""
	idx="$(point_index "$n" "$inputs")"; port=$((BASE_PORT + idx)); pport=$((PREP_BASE_PORT + 600 * idx))
	params="$RUNTIME_DIR/params-$n-$inputs.txt"
	make_params "$n" "$inputs" "127.0.0.1:$port" "127.0.0.1:$port" "$params"
	nb="$("$RUNTIME_DIR/server_bin" count "$params")"
	for ((party=0; party<n; party++)); do hosts+="${hosts:+,}127.0.0.1"; done
	read -r -a args <<<"$(prep_args)"
	echo "POINT protocol=SPRUCE profile=${PROFILE:-loopback} parties=$n inputs_per_party=$inputs triples=$nb fake_prep=$FAKE_PREP"
	mkdir -p "$RUNTIME_DIR/prep-$n-$inputs"

	if [[ "$FAKE_PREP" != 1 ]]; then
		PIDS=()
		for ((party=0; party<n; party++)); do
			"$RUNTIME_DIR/spruce_prep" -n "$n" -p "$party" -triples "$nb" -hosts "$hosts" -port "$pport" "${args[@]}" \
				-out "$RUNTIME_DIR/prep-$n-$inputs" >"$RUNTIME_DIR/prep${party}-$n-$inputs.log" 2>&1 &
			PIDS+=("$!")
		done
		for pid in "${PIDS[@]}"; do if ! wait "$pid"; then failed=1; fi; done
		PIDS=()
		if ((failed)); then tail -n 50 "$RUNTIME_DIR"/prep*-$n-$inputs.log >&2; exit 1; fi
	fi

	for ((party=0; party<n; party++)); do
		local share=()
		[[ "$FAKE_PREP" == 1 ]] || share=("prep-$n-$inputs/spruce_prep_N${n}_P${party}.bin")
		(cd "$RUNTIME_DIR" && exec ./server_bin "$party" "$params" "${share[@]}") \
			>"$RUNTIME_DIR/p${party}-$n-$inputs.log" 2>&1 &
		PIDS+=("$!")
	done
	for pid in "${PIDS[@]}"; do if ! wait "$pid"; then failed=1; fi; done
	PIDS=()
	if ((failed)); then tail -n 100 "$RUNTIME_DIR"/p*-$n-$inputs.log >&2; exit 1; fi
	print_result "$n" "$inputs" "$RUNTIME_DIR/prep0-$n-$inputs.log" "$RUNTIME_DIR/p0-$n-$inputs.log"
	[[ "${KEEP_PREP:-0}" == 1 ]] || rm -rf -- "$RUNTIME_DIR/prep-$n-$inputs"
}

SERVER_PARTY=""
SERVER_HOSTS=""
run_server_point() {
	local n="$1" inputs="$2" idx port pport coordinator listen params log plog nb args hosts share=()
	if ((SERVER_PARTY >= n)); then return; fi
	(( $(tr ',' '\n' <<<"$SERVER_HOSTS" | wc -l) >= n )) || { echo "host list must name parties 0 through $((n - 1))" >&2; exit 2; }
	idx="$(point_index "$n" "$inputs")"; port=$((BASE_PORT + idx)); pport=$((PREP_BASE_PORT + 600 * idx))
	coordinator="${SERVER_HOSTS%%,*}:$port"; listen="${BIND_HOST:-0.0.0.0}:$port"
	params="$RUNTIME_DIR/params-$n-$inputs.txt"; log="$RUNTIME_DIR/p${SERVER_PARTY}-$n-$inputs.log"; plog="$RUNTIME_DIR/prep${SERVER_PARTY}-$n-$inputs.log"
	make_params "$n" "$inputs" "$coordinator" "$listen" "$params"
	nb="$("$RUNTIME_DIR/server_bin" count "$params")"
	hosts="$(cut -d, -f1-"$n" <<<"$SERVER_HOSTS")"
	read -r -a args <<<"$(prep_args)"
	echo "POINT protocol=SPRUCE profile=${PROFILE:-server} parties=$n inputs_per_party=$inputs party_id=$SERVER_PARTY triples=$nb fake_prep=$FAKE_PREP"
	mkdir -p "$RUNTIME_DIR/prep-$n-$inputs"
	if [[ "$FAKE_PREP" != 1 ]]; then
		"$RUNTIME_DIR/spruce_prep" -n "$n" -p "$SERVER_PARTY" -triples "$nb" -hosts "$hosts" -bind "${BIND_HOST:-0.0.0.0}" \
			-port "$pport" "${args[@]}" -out "$RUNTIME_DIR/prep-$n-$inputs" | tee "$plog"
		share=("prep-$n-$inputs/spruce_prep_N${n}_P${SERVER_PARTY}.bin")
	fi
	(cd "$RUNTIME_DIR" && ./server_bin "$SERVER_PARTY" "$params" "${share[@]}") | tee "$log"
	if ((SERVER_PARTY == 0)); then print_result "$n" "$inputs" "$plog" "$log"; fi
	[[ "${KEEP_PREP:-0}" == 1 ]] || rm -rf -- "$RUNTIME_DIR/prep-$n-$inputs"
}

case "${1:-}" in
	loopback) shift; PROFILE="${PROFILE:-loopback}"; prepare_runtime; for_each_point run_loopback_point "$@";;
	server)
		shift
		if (( $# < 2 )); then usage >&2; exit 2; fi
		SERVER_PARTY="$1"; SERVER_HOSTS="$2"; shift 2
		[[ "$SERVER_PARTY" =~ ^[0-9]+$ ]] && (( SERVER_PARTY < 30 )) || { echo "PARTY_ID must be 0 through N-1" >&2; exit 2; }
		PROFILE="${PROFILE:-server}"; prepare_runtime; for_each_point run_server_point "$@"
		;;
	-h|--help|help) usage;;
	*) usage >&2; exit 2;;
esac
