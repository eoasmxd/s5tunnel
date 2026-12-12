#!/bin/sh
set -eu

SCRIPT_DIR="$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)"
GATEWAY_CONF="${S5T_GATEWAY_CONF:-$SCRIPT_DIR/gateway.conf}"
if [ ! -f "$GATEWAY_CONF" ] && [ -f "/etc/s5tunnel/gateway.conf" ]; then
	GATEWAY_CONF="/etc/s5tunnel/gateway.conf"
fi

S5TC_CONF=""
MODE="auto"
[ -f "$GATEWAY_CONF" ] && . "$GATEWAY_CONF"
[ -z "${S5TC_CONF:-}" ] && S5TC_CONF="$SCRIPT_DIR/s5tc.ini"

RUN_DIR="/var/run/s5tunnel"
mkdir -p "$RUN_DIR"

parse_pac_ini() {
	ini_file="$1"
	out_action="$2"
	out_bypass="$3"
	out_proxy="$4"
	awk -v action_file="$out_action" -v bypass_file="$out_bypass" -v proxy_file="$out_proxy" '
		BEGIN { section = "" }
		{
			gsub(/\r/, "")
			line = $0
			sub(/^[ \t]+/, "", line)
			sub(/[ \t]+$/, "", line)
			if (line == "" || line ~ /^[#;]/) next
			if (line ~ /^\[.*\]$/) {
				section = tolower(substr(line, 2, length(line) - 2))
				gsub(/^[ \t]+|[ \t]+$/, "", section)
				next
			}
			sub(/[ \t]+[#;].*$/, "", line)
			gsub(/[ \t]+$/, "", line)
			if (section == "default" && line ~ /^action[ \t]*=/) {
				action_value = tolower(line)
				sub(/^action[ \t]*=[ \t]*/, "", action_value)
				if (action_value == "proxy" || action_value == "direct") print action_value > action_file
			} else if (section == "direct" || section == "proxy") {
				target_file = (section == "direct") ? bypass_file : proxy_file
				if (line ~ /^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+\/[0-9]+$/) {
					print line >> target_file
				} else if (line ~ /^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+$/) {
					printf "%s/32\n", line >> target_file
				}
			}
		}
	' "$ini_file"
}

deduplicate_file() {
	target_file="$1"
	[ -s "$target_file" ] || return 0
	awk '!seen[$0]++' "$target_file" > "${target_file}.tmp" && mv "${target_file}.tmp" "$target_file"
}

ACTION_TEMP_FILE="$RUN_DIR/action.tmp"
BYPASS_LIST_FILE="$RUN_DIR/bypass.list"
PROXY_LIST_FILE="$RUN_DIR/proxy.list"

: > "$ACTION_TEMP_FILE"
: > "$BYPASS_LIST_FILE"
: > "$PROXY_LIST_FILE"

PAC_INI="$(dirname -- "$S5TC_CONF")/pac.ini"
if [ -f "$PAC_INI" ]; then
	parse_pac_ini "$PAC_INI" "$ACTION_TEMP_FILE" "$BYPASS_LIST_FILE" "$PROXY_LIST_FILE"
fi

deduplicate_file "$BYPASS_LIST_FILE"
deduplicate_file "$PROXY_LIST_FILE"

PAC_ACTION="$(cat "$ACTION_TEMP_FILE" 2>/dev/null || true)"
rm -f "$ACTION_TEMP_FILE"

FINAL_MODE="$MODE"
if [ "$FINAL_MODE" = "auto" ]; then
	case "$PAC_ACTION" in
		proxy)  FINAL_MODE="global" ;;
		direct) FINAL_MODE="subnet" ;;
		*)      FINAL_MODE="global" ;;
	esac
fi

printf '%s\n' "$FINAL_MODE" > "$RUN_DIR/mode"
echo "s5t-pac: mode=$FINAL_MODE bypass=$(wc -l < "$BYPASS_LIST_FILE" | tr -d ' ') proxy=$(wc -l < "$PROXY_LIST_FILE" | tr -d ' ')"
