#!/usr/bin/env bash
set -euo pipefail

# Kill any remaining server_bin processes locally and on supplied hosts.
# Set SPRUCE_HOSTS to a comma-separated host list; use "local" for this host.

IFS=',' read -r -a HOSTS <<<"${SPRUCE_HOSTS:-local}"

kill_cmd='pkill -x server_bin 2>/dev/null || true'

for host in "${HOSTS[@]}"; do
	if [[ "$host" == "local" ]]; then
		echo "cleanup local host"
		bash -lc "$kill_cmd"
	else
		echo "cleanup $host"
		ssh "$host" "$kill_cmd"
	fi
done

echo "cleanup complete"
