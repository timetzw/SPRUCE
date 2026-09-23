#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"
REMOTE_REPO="${SPRUCE_REMOTE_REPO:-~/SPRUCE}"
IFS=',' read -r -a HOSTS <<<"${SPRUCE_HOSTS:-}"

if [[ -z "${SPRUCE_HOSTS:-}" ]]; then
	echo "set SPRUCE_HOSTS to a comma-separated host list" >&2
	exit 2
fi

(cd "$REPO_ROOT" && go build -buildvcs=false -o server/server_bin ./server)
for host in "${HOSTS[@]}"; do
	rsync -av "$REPO_ROOT/server/server_bin" "$host:$REMOTE_REPO/server/server_bin"
done
