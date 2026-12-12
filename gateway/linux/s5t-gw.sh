#!/bin/sh
set -eu

SCRIPT_DIR="$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)"
RUN_DIR="/var/run/s5tunnel"
SYSCTL_BACKUP_FILE="$RUN_DIR/sysctl.bak"

require_root() {
	if [ "$(id -u)" -ne 0 ]; then
		echo "s5t-gw: please run this script as root" >&2
		exit 1
	fi
}

detect_default_if() {
	if command -v ip >/dev/null 2>&1; then
		ip route show default 2>/dev/null | awk 'NR==1 { print $5 }' || true
	fi
}

backup_sysctl() {
	[ -f "$SYSCTL_BACKUP_FILE" ] && return 0
	mkdir -p "$RUN_DIR"
	default_if="$1"
	: > "$SYSCTL_BACKUP_FILE"
	for key in \
		net.ipv4.ip_forward \
		net.ipv4.conf.all.send_redirects \
		net.ipv4.conf.default.send_redirects; do
		sysctl_value="$(sysctl -n "$key" 2>/dev/null || true)"
		[ -n "$sysctl_value" ] && printf '%s=%s\n' "$key" "$sysctl_value" >> "$SYSCTL_BACKUP_FILE"
	done
	if [ -n "$default_if" ]; then
		key="net.ipv4.conf.${default_if}.send_redirects"
		sysctl_value="$(sysctl -n "$key" 2>/dev/null || true)"
		[ -n "$sysctl_value" ] && printf '%s=%s\n' "$key" "$sysctl_value" >> "$SYSCTL_BACKUP_FILE"
	fi
}

ensure_scripts() {
	for script_path in "$SCRIPT_DIR/s5t-pac.sh" "$SCRIPT_DIR/s5t-fw.sh"; do
		if [ ! -f "$script_path" ]; then
			echo "s5t-gw: required script not found: $script_path" >&2
			exit 1
		fi
		chmod 755 "$script_path"
	done
}

do_start() {
	require_root
	ensure_scripts

	default_if="$(detect_default_if)"
	backup_sysctl "$default_if"

	sysctl -w net.ipv4.ip_forward=1 >/dev/null 2>&1 || true
	sysctl -w net.ipv4.conf.all.send_redirects=0 >/dev/null 2>&1 || true
	sysctl -w net.ipv4.conf.default.send_redirects=0 >/dev/null 2>&1 || true
	[ -n "$default_if" ] && sysctl -w "net.ipv4.conf.${default_if}.send_redirects=0" >/dev/null 2>&1 || true

	"$SCRIPT_DIR/s5t-pac.sh"
	"$SCRIPT_DIR/s5t-fw.sh" start
}

do_stop() {
	require_root
	[ -x "$SCRIPT_DIR/s5t-fw.sh" ] && "$SCRIPT_DIR/s5t-fw.sh" stop 2>/dev/null || true

	if [ -f "$SYSCTL_BACKUP_FILE" ]; then
		sysctl -p "$SYSCTL_BACKUP_FILE" >/dev/null 2>&1 || true
	fi
	rm -rf "$RUN_DIR"
	echo "s5t-gw: transparent gateway stopped and runtime sysctl restored"
}

do_status() {
	ip_forward_value="$(sysctl -n net.ipv4.ip_forward 2>/dev/null || echo unknown)"
	echo "sysctl: ip_forward=$ip_forward_value"
	if [ -x "$SCRIPT_DIR/s5t-fw.sh" ]; then
		"$SCRIPT_DIR/s5t-fw.sh" status
	fi
}

case "${1:-}" in
	start)  do_start ;;
	stop)   do_stop ;;
	status) do_status ;;
	*)      echo "Usage: $0 {start|stop|status}" >&2; exit 1 ;;
esac
