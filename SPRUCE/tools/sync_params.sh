#!/usr/bin/env bash
set -euo pipefail

# Sync a parameter file to supplied machines.

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"

PARAMS_REL="${1:-server/params/params.txt}"
PARAMS_SRC="$REPO_ROOT/$PARAMS_REL"
REMOTE_REPO="${SPRUCE_REMOTE_REPO:-~/SPRUCE}"
IFS=',' read -r -a HOSTS <<<"${SPRUCE_HOSTS:-}"

if [[ -z "${SPRUCE_HOSTS:-}" ]]; then
	echo "set SPRUCE_HOSTS to a comma-separated host list" >&2
	exit 2
fi

if [[ ! -f "$PARAMS_SRC" ]]; then
	echo "params file not found: $PARAMS_SRC" >&2
	exit 1
fi

local_fqdn="$(hostname -f 2>/dev/null || hostname)"
local_short="$(hostname -s 2>/dev/null || hostname)"
params_dir="$(dirname "$PARAMS_REL")"

for host in "${HOSTS[@]}"; do
	host_short="${host%%.*}"
	if [[ "$host" == "$local_fqdn" || "$host_short" == "$local_short" ]]; then
		echo "skip local host: $host"
		continue
	fi

	echo "sync $PARAMS_REL -> $host:$REMOTE_REPO/$PARAMS_REL"
	ssh "$host" "mkdir -p $REMOTE_REPO/$params_dir"

	if command -v rsync >/dev/null 2>&1; then
		rsync -av "$PARAMS_SRC" "$host:$REMOTE_REPO/$PARAMS_REL"
	else
		scp "$PARAMS_SRC" "$host:$REMOTE_REPO/$PARAMS_REL"
	fi
done
