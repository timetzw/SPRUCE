#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"
PARAMS_FILE="$SCRIPT_DIR/params/params.txt"
REMOTE_SERVER_DIR="${SPRUCE_REMOTE_SERVER_DIR:-~/SPRUCE/server}"
IFS=',' read -r -a HOSTS <<<"${SPRUCE_HOSTS:-local}"

sync_params=0
parties=""
for arg in "$@"; do
	if [[ "$arg" == "sync" ]]; then
		sync_params=1
	elif [[ -z "$parties" ]]; then
		parties="$arg"
	else
		echo "usage: $0 [sync] [num_parties]" >&2
		exit 1
	fi
done

if [[ -z "$parties" ]]; then
	parties="$(awk -F= '$1 == "parties" {print $2}' "$PARAMS_FILE")"
fi

if ! [[ "$parties" =~ ^[0-9]+$ ]] || (( parties < 1 )); then
	echo "usage: $0 [sync] [num_parties]" >&2
	echo "or set parties=<num_parties> in $PARAMS_FILE" >&2
	exit 1
fi

if (( sync_params )); then
	"$REPO_ROOT/tools/sync_params.sh"
fi

start_party() {
	local party="$1"
	local host="${HOSTS[$((party % ${#HOSTS[@]}))]}"
	local cmd="cd $REMOTE_SERVER_DIR && nohup ./server_bin $party params/params.txt > /tmp/party$party.log 2>&1 < /dev/null &"

	if [[ "$host" == "local" ]]; then
		echo "start party $party locally -> /tmp/party$party.log"
		bash -lc "$cmd"
	else
		echo "start party $party on $host -> /tmp/party$party.log"
		ssh "$host" "$cmd"
	fi
}

start_party 0
sleep 1

for ((party = 1; party < parties; party++)); do
	start_party "$party" &
done
wait

echo "started $parties parties"
echo "watch party 0 with: tail -f /tmp/party0.log"
