#!/usr/bin/env bash
set -euo pipefail

# Apply, show, or clear Linux tc/netem network emulation for experiments.
# tc changes usually require sudo.

IFS=',' read -r -a HOSTS <<<"${SPRUCE_HOSTS:-local}"

IFACE="eth0"
NETEM_RATE="${NETEM_RATE:-10gbit}"
NETEM_LIMIT="${NETEM_LIMIT:-500000}"
FQ_LIMIT="${FQ_LIMIT:-500000}"
FQ_FLOW_LIMIT="${FQ_FLOW_LIMIT:-150000}"
REMOTE_REPO="${SPRUCE_REMOTE_REPO:-~/SPRUCE}"
SUDO="${SUDO:-sudo -n}"
STATE_FILE="${NETEM_STATE_FILE:-/tmp/psu_netem_sysctl_state}"
SSH_OPTS=(-o BatchMode=yes -o PasswordAuthentication=no)
# Linux sysctls commonly cap these integer fields at 2^31-1. This is the
# practical 2GB-class max without tripping signed integer limits.
BUFFER_BYTES="${NETEM_BUFFER_BYTES:-2147483647}"

usage() {
	cat <<'EOF'
Usage:
  tools/netem.sh apply [delay]
  tools/netem.sh clear
  tools/netem.sh show

  tools/netem.sh apply-all [delay]
  tools/netem.sh clear-all
  tools/netem.sh show-all

Examples:
  tools/netem.sh apply 50ms
  tools/netem.sh show
  tools/netem.sh clear

  tools/netem.sh apply-all 50ms
  tools/netem.sh show-all
  tools/netem.sh clear-all

Notes:
  - This applies outbound delay on eth0.
  - Apply defaults to a 10gbit outbound rate, netem limit 500000, fq limit
    500000, and fq flow_limit 150000 packets. Override them with NETEM_RATE,
    NETEM_LIMIT, FQ_LIMIT, and FQ_FLOW_LIMIT; all-host commands propagate the
    values to every host.
  - Apply also enables BBR, sets the default qdisc to fq, and raises rmem/wmem
    defaults and maxima to 2GB-class values. Clear restores the saved sysctl
    values before removing netem so the original default qdisc is recreated.
  - all-host commands use non-interactive SSH and sudo. Configure SSH keys and
    passwordless sudo first; otherwise the command fails instead of prompting.
  - If applied on all machines, traffic in both directions is delayed because
    each endpoint delays its own outbound packets.
  - all-host commands assume this script has already been synced to
    ${SPRUCE_REMOTE_REPO:-~/SPRUCE}/tools/netem.sh on every machine.
EOF
}

require_cmd() {
	if ! command -v "$1" >/dev/null 2>&1; then
		echo "missing required command: $1" >&2
		exit 1
	fi
}

validate_queue_limits() {
	local name value
	for name in NETEM_LIMIT FQ_LIMIT FQ_FLOW_LIMIT; do
		value="${!name}"
		if ! [[ "$value" =~ ^[1-9][0-9]*$ ]]; then
			echo "error: $name must be a positive integer, got: $value" >&2
			exit 2
		fi
	done

	if ((FQ_FLOW_LIMIT > FQ_LIMIT)); then
		echo "error: FQ_FLOW_LIMIT ($FQ_FLOW_LIMIT) cannot exceed FQ_LIMIT ($FQ_LIMIT)" >&2
		exit 2
	fi

	if ! [[ "$NETEM_RATE" =~ ^[1-9][0-9]*(bit|kbit|mbit|gbit|tbit)$ ]]; then
		echo "error: NETEM_RATE must be a positive tc rate such as 5gbit, got: $NETEM_RATE" >&2
		exit 2
	fi
}

local_name_matches() {
	local host="$1"
	if [[ "$host" == "local" ]]; then
		return 0
	fi
	local host_short="${host%%.*}"
	local local_fqdn local_short

	local_fqdn="$(hostname -f 2>/dev/null || hostname)"
	local_short="$(hostname -s 2>/dev/null || hostname)"

	[[ "$host" == "$local_fqdn" || "$host_short" == "$local_short" ]]
}

sysctl_get() {
	sysctl -n "$1" 2>/dev/null || true
}

sysctl_set() {
	local key="$1"
	local value="$2"
	$SUDO sysctl -w "$key=$value"
}

save_sysctl_state() {
	local key
	for key in \
		net.ipv4.tcp_congestion_control \
		net.ipv4.tcp_slow_start_after_idle \
		net.core.default_qdisc \
		net.core.rmem_max \
		net.core.wmem_max \
		net.ipv4.tcp_rmem \
		net.ipv4.tcp_wmem
	do
		if ! grep -qF "$key=" "$STATE_FILE" 2>/dev/null; then
			printf '%s=%s\n' "$key" "$(sysctl_get "$key")"
		fi
	done >>"$STATE_FILE"
}

apply_system_tuning() {
	require_cmd sysctl

	save_sysctl_state

	if command -v modprobe >/dev/null 2>&1; then
		$SUDO modprobe tcp_bbr 2>/dev/null || true
	elif [[ -x /sbin/modprobe ]]; then
		$SUDO /sbin/modprobe tcp_bbr 2>/dev/null || true
	fi

	if ! sysctl_get net.ipv4.tcp_available_congestion_control | grep -qw bbr; then
		echo "error: bbr is not listed in tcp_available_congestion_control" >&2
		exit 1
	fi

	local tcp_rmem tcp_wmem rmem_min wmem_min
	read -r rmem_min _ <<<"$(sysctl_get net.ipv4.tcp_rmem)"
	read -r wmem_min _ <<<"$(sysctl_get net.ipv4.tcp_wmem)"
	tcp_rmem="${rmem_min:-4096} $BUFFER_BYTES $BUFFER_BYTES"
	tcp_wmem="${wmem_min:-4096} $BUFFER_BYTES $BUFFER_BYTES"

	echo "apply host tuning: tcp_congestion_control=bbr tcp_slow_start_after_idle=0 default_qdisc=fq buffer_max=$BUFFER_BYTES"
	sysctl_set net.core.default_qdisc fq
	sysctl_set net.ipv4.tcp_congestion_control bbr
	sysctl_set net.ipv4.tcp_slow_start_after_idle 0
	sysctl_set net.core.rmem_max "$BUFFER_BYTES"
	sysctl_set net.core.wmem_max "$BUFFER_BYTES"
	sysctl_set net.ipv4.tcp_rmem "$tcp_rmem"
	sysctl_set net.ipv4.tcp_wmem "$tcp_wmem"
}

restore_system_tuning() {
	require_cmd sysctl

	if [[ ! -f "$STATE_FILE" ]]; then
		echo "no saved sysctl state found at $STATE_FILE; leaving host tuning unchanged"
		return
	fi

	echo "restore host tuning from $STATE_FILE"
	while IFS='=' read -r key value; do
		if [[ -n "$key" && -n "$value" ]]; then
			sysctl_set "$key" "$value"
		fi
	done <"$STATE_FILE"
	rm -f "$STATE_FILE"
}

show_system_tuning() {
	require_cmd sysctl

	sysctl \
		net.ipv4.tcp_available_congestion_control \
		net.ipv4.tcp_congestion_control \
		net.ipv4.tcp_slow_start_after_idle \
		net.core.default_qdisc \
		net.core.rmem_max \
		net.core.wmem_max \
		net.ipv4.tcp_rmem \
		net.ipv4.tcp_wmem 2>/dev/null || true
}

run_local() {
	local action="$1"
	shift

	require_cmd tc

	case "$action" in
		apply)
			local delay="${1:-50ms}"
			validate_queue_limits
			apply_system_tuning
			echo "apply netem delay=$delay rate=$NETEM_RATE iface=$IFACE netem_limit=$NETEM_LIMIT fq_limit=$FQ_LIMIT fq_flow_limit=$FQ_FLOW_LIMIT"
			$SUDO tc qdisc replace dev "$IFACE" root handle 1: netem delay "$delay" rate "$NETEM_RATE" limit "$NETEM_LIMIT"
			if ! $SUDO tc qdisc replace dev "$IFACE" parent 1:1 handle 10: fq limit "$FQ_LIMIT" flow_limit "$FQ_FLOW_LIMIT"; then
				echo "warning: could not attach fq under netem; BBR sysctl tuning was still applied" >&2
			fi
			tc qdisc show dev "$IFACE"
			show_system_tuning
			;;
		clear)
			echo "clear netem iface=$IFACE"
			restore_system_tuning
			$SUDO tc qdisc del dev "$IFACE" root 2>/dev/null || true
			tc qdisc show dev "$IFACE"
			show_system_tuning
			;;
		show)
			echo "show netem iface=$IFACE"
			echo "configured rate and limits: netem_rate=$NETEM_RATE netem_limit=$NETEM_LIMIT fq_limit=$FQ_LIMIT fq_flow_limit=$FQ_FLOW_LIMIT"
			tc qdisc show dev "$IFACE"
			show_system_tuning
			;;
		*)
			usage
			exit 2
			;;
	esac
}

run_all() {
	local local_action="$1"
	shift

	require_cmd ssh

	local saw_local=0
	local status=0
	for host in "${HOSTS[@]}"; do
		if local_name_matches "$host"; then
			saw_local=1
		else
			if [[ "$local_action" == "clear" ]]; then
				if ! run_remote "$host" "$local_action" "$@"; then
					status=1
				fi
			else
				run_remote "$host" "$local_action" "$@"
			fi
		fi
	done

	if [[ "$saw_local" == "1" ]]; then
		echo "== local =="
		run_local "$local_action" "$@"
	fi

	return "$status"
}

run_remote() {
	local host="$1"
	local local_action="$2"
	shift 2

	local quoted_args quoted_env
	printf -v quoted_args '%q ' "$@"
	printf -v quoted_env 'NETEM_RATE=%q NETEM_LIMIT=%q FQ_LIMIT=%q FQ_FLOW_LIMIT=%q NETEM_BUFFER_BYTES=%q NETEM_STATE_FILE=%q' \
		"$NETEM_RATE" "$NETEM_LIMIT" "$FQ_LIMIT" "$FQ_FLOW_LIMIT" "$BUFFER_BYTES" "$STATE_FILE"

	echo "== $host =="
	ssh "${SSH_OPTS[@]}" "$host" "cd $REMOTE_REPO && $quoted_env ./tools/netem.sh $local_action $quoted_args"
}

main() {
	local action="${1:-}"
	if [[ -z "$action" || "$action" == "-h" || "$action" == "--help" ]]; then
		usage
		exit 0
	fi
	shift

	case "$action" in
		apply|clear|show)
			run_local "$action" "$@"
			;;
		apply-all)
			run_all apply "$@"
			;;
		clear-all)
			run_all clear "$@"
			;;
		show-all)
			run_all show "$@"
			;;
		*)
			usage
			exit 2
			;;
	esac
}

main "$@"
