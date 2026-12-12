#!/bin/sh
set -eu

SCRIPT_DIR="$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)"
RUN_DIR="/var/run/s5tunnel"

require_root() {
	if [ "$(id -u)" -ne 0 ]; then
		echo "s5t-gw-openwrt: please run this script as root" >&2
		exit 1
	fi
}

ensure_scripts() {
	for script_path in "$SCRIPT_DIR/s5t-pac.sh" "$SCRIPT_DIR/s5t-fw.sh"; do
		if [ ! -f "$script_path" ]; then
			echo "s5t-gw-openwrt: required script not found: $script_path" >&2
			exit 1
		fi
		chmod 755 "$script_path"
	done
}

do_start() {
	require_root
	ensure_scripts
	"$SCRIPT_DIR/s5t-pac.sh"
	"$SCRIPT_DIR/s5t-fw.sh" start
}

do_stop() {
	require_root
	[ -x "$SCRIPT_DIR/s5t-fw.sh" ] && "$SCRIPT_DIR/s5t-fw.sh" stop 2>/dev/null || true
	rm -rf "$RUN_DIR"
	echo "s5t-gw-openwrt: OpenWrt transparent gateway stopped"
}

do_status() {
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
