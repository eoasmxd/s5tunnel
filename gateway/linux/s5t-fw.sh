#!/bin/sh
set -eu

SCRIPT_DIR="$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)"
GATEWAY_CONF="${S5T_GATEWAY_CONF:-$SCRIPT_DIR/gateway.conf}"
if [ ! -f "$GATEWAY_CONF" ] && [ -f "/etc/s5tunnel/gateway.conf" ]; then
	GATEWAY_CONF="/etc/s5tunnel/gateway.conf"
fi

S5TC_CONF=""
SERVER_ADDR=""
REDIR_PORT=""
MODE="auto"
LAN_IF=""
FW_BACKEND="auto"
BYPASS_PRIVATE="1"
EXTRA_BYPASS=""
EXTRA_PROXY=""
BYPASS_FILE=""
REJECT_QUIC="1"
MASQUERADE="auto"
SELF_PROXY="0"

[ -f "$GATEWAY_CONF" ] && . "$GATEWAY_CONF"
[ -z "${S5TC_CONF:-}" ] && S5TC_CONF="$SCRIPT_DIR/s5tc.ini"

RUN_DIR="/var/run/s5tunnel"
PAC_BYPASS_FILE="$RUN_DIR/bypass.list"
PAC_PROXY_FILE="$RUN_DIR/proxy.list"
PAC_MODE_FILE="$RUN_DIR/mode"
IPSET_BYPASS="s5tunnel_bypass"
IPSET_PROXY="s5tunnel_proxy"

is_openwrt() {
	[ -f /etc/openwrt_release ]
}

read_s5tc_ini() {
	key="$1"
	[ -f "$S5TC_CONF" ] || return 0
	awk -v target="$key" '
		BEGIN { in_common = 0 }
		{
			gsub(/\r/, "")
			line = $0
			sub(/^[ \t]+/, "", line)
			sub(/[ \t]+$/, "", line)
			if (line == "" || line ~ /^[#;]/) next
			if (line ~ /^\[.*\]$/) {
				section = substr(line, 2, length(line) - 2)
				gsub(/^[ \t]+|[ \t]+$/, "", section)
				in_common = (section == "common")
				next
			}
			if (!in_common) next
			pos = index(line, "=")
			if (pos == 0) next
			cfg_key = substr(line, 1, pos - 1)
			cfg_val = substr(line, pos + 1)
			gsub(/^[ \t]+|[ \t]+$/, "", cfg_key)
			gsub(/^[ \t]+|[ \t]+$/, "", cfg_val)
			sub(/[ \t]+[#;].*$/, "", cfg_val)
			gsub(/[ \t]+$/, "", cfg_val)
			if (cfg_key == target) {
				print cfg_val
				exit
			}
		}
	' "$S5TC_CONF"
}

read_s5tc_server_addrs() {
	[ -f "$S5TC_CONF" ] || return 0
	awk '
		BEGIN { in_server_section = 0 }
		{
			gsub(/\r/, "")
			line = $0
			sub(/^[ \t]+/, "", line)
			sub(/[ \t]+$/, "", line)
			if (line == "" || line ~ /^[#;]/) next
			if (line ~ /^\[.*\]$/) {
				section = substr(line, 2, length(line) - 2)
				gsub(/^[ \t]+|[ \t]+$/, "", section)
				in_server_section = (section == "common" || section ~ /^server\./)
				next
			}
			if (!in_server_section) next
			pos = index(line, "=")
			if (pos == 0) next
			cfg_key = substr(line, 1, pos - 1)
			cfg_val = substr(line, pos + 1)
			gsub(/^[ \t]+|[ \t]+$/, "", cfg_key)
			gsub(/^[ \t]+|[ \t]+$/, "", cfg_val)
			sub(/[ \t]+[#;].*$/, "", cfg_val)
			gsub(/[ \t]+$/, "", cfg_val)
			if (cfg_key == "server_addr" && cfg_val != "" && !seen[cfg_val]++) {
				print cfg_val
			}
		}
	' "$S5TC_CONF"
}

detect_fw_backend() {
	if [ "$FW_BACKEND" != "auto" ]; then
		printf '%s\n' "$FW_BACKEND"
		return
	fi
	if is_openwrt; then
		if [ -x /sbin/fw4 ] && command -v nft >/dev/null 2>&1; then
			echo "nft"
		else
			echo "iptables"
		fi
		return
	fi
	if command -v nft >/dev/null 2>&1; then
		echo "nft"
	else
		echo "iptables"
	fi
}

detect_lan_if() {
	if [ -n "$LAN_IF" ]; then
		printf '%s\n' "$LAN_IF"
		return
	fi
	if is_openwrt; then
		if command -v ubus >/dev/null 2>&1; then
			lan_iface="$(ubus call network.interface.lan status 2>/dev/null | awk -F'"' '/"l3_device"/ { print $4; exit }' || true)"
			if [ -n "$lan_iface" ]; then
				printf '%s\n' "$lan_iface"
				return
			fi
		fi
		echo "br-lan"
		return
	fi
	if command -v ip >/dev/null 2>&1; then
		lan_iface="$(ip route show default 2>/dev/null | awk 'NR==1 { print $5 }' || true)"
		if [ -n "$lan_iface" ]; then
			printf '%s\n' "$lan_iface"
			return
		fi
	fi
	echo "eth0"
}

resolve_server_ips() {
	host="$1"
	[ -n "$host" ] || return 0
	case "$host" in
		\[*\]) host="${host#[}"; host="${host%]}" ;;
	esac
	if printf '%s\n' "$host" | grep -Eq '^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+$'; then
		printf '%s\n' "$host"
		return 0
	fi
	if command -v resolveip >/dev/null 2>&1; then
		ips="$(resolveip -4 -t 5 "$host" 2>/dev/null || true)"
		if [ -n "$ips" ]; then
			printf '%s\n' "$ips"
			return 0
		fi
	fi
	if command -v getent >/dev/null 2>&1; then
		ips="$(getent ahostsv4 "$host" 2>/dev/null | awk '{ print $1 }' | awk '!seen[$0]++' || true)"
		if [ -n "$ips" ]; then
			printf '%s\n' "$ips"
			return 0
		fi
	fi
	if command -v nslookup >/dev/null 2>&1; then
		ips="$(nslookup "$host" 2>/dev/null | awk '
			/^Name:/ { in_answer = 1; next }
			in_answer && /^Address/ {
				for (field_idx = 2; field_idx <= NF; field_idx++) {
					if ($field_idx ~ /^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+$/) print $field_idx
				}
			}
		' | awk '!seen[$0]++' || true)"
		if [ -n "$ips" ]; then
			printf '%s\n' "$ips"
			return 0
		fi
	fi
	return 1
}

normalize_cidr_stream() {
	awk '
		{
			gsub(/\r/, "")
			sub(/^[ \t]+/, "")
			sub(/[ \t]+$/, "")
			sub(/[ \t]*[#;].*$/, "")
			if ($0 ~ /^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+\/[0-9]+$/) {
				print $0
			} else if ($0 ~ /^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+$/) {
				printf "%s/32\n", $0
			}
		}
	' | awk '!seen[$0]++'
}

resolve_effective_mode() {
	if [ "$MODE" = "auto" ]; then
		if [ -s "$PAC_MODE_FILE" ]; then
			pac_mode="$(tr -d ' \r\n' < "$PAC_MODE_FILE")"
			if [ "$pac_mode" = "global" ] || [ "$pac_mode" = "subnet" ]; then
				printf '%s\n' "$pac_mode"
				return
			fi
		fi
		echo "subnet"
		return
	fi
	printf '%s\n' "$MODE"
}

resolve_effective_masquerade() {
	if [ "$MASQUERADE" = "auto" ]; then
		echo "0"
		return
	fi
	printf '%s\n' "$MASQUERADE"
}

build_bypass_file() {
	output_file="$1"
	server_ips="$2"
	mode="$3"
	{
		cat <<'EOF'
0.0.0.0/8
127.0.0.0/8
169.254.0.0/16
224.0.0.0/4
240.0.0.0/4
255.255.255.255/32
EOF
		if [ "$mode" = "global" ] && [ "$BYPASS_PRIVATE" = "1" ]; then
			cat <<'EOF'
10.0.0.0/8
100.64.0.0/10
172.16.0.0/12
192.168.0.0/16
EOF
		fi
		[ -n "$server_ips" ] && printf '%s\n' "$server_ips"
		[ -f "$PAC_BYPASS_FILE" ] && cat "$PAC_BYPASS_FILE"
		for item in $EXTRA_BYPASS; do
			printf '%s\n' "$item"
		done
		[ -n "$BYPASS_FILE" ] && [ -f "$BYPASS_FILE" ] && cat "$BYPASS_FILE"
	} | normalize_cidr_stream > "$output_file"
}

build_proxy_file() {
	output_file="$1"
	{
		[ -f "$PAC_PROXY_FILE" ] && cat "$PAC_PROXY_FILE"
		for item in $EXTRA_PROXY; do
			printf '%s\n' "$item"
		done
	} | normalize_cidr_stream > "$output_file"
}

join_nft_elements() {
	awk 'NF { if (elem_count++) printf ", "; printf "%s", $0 }' "$1"
}

nft_stop() {
	command -v nft >/dev/null 2>&1 || return 0
	nft delete table ip s5tunnel 2>/dev/null || true
}

nft_start() {
	mode="$1"
	lan_if="$2"
	redir_port="$3"
	masquerade="$4"
	enable_self="$5"
	bypass_file="$6"
	proxy_file="$7"

	nft_stop

	bypass_elements="$(join_nft_elements "$bypass_file")"
	proxy_elements=""
	[ -s "$proxy_file" ] && proxy_elements="$(join_nft_elements "$proxy_file")"

	if [ "$mode" = "subnet" ] && [ -z "$proxy_elements" ]; then
		echo "s5t-fw: subnet mode has empty proxy list; only MASQUERADE (if enabled) will apply" >&2
	fi

	nft_ruleset_file="/tmp/s5tunnel.nft.$$"
	{
		echo "table ip s5tunnel {"
		echo "    set bypass_v4 {"
		echo "        type ipv4_addr"
		echo "        flags interval"
		echo "        auto-merge"
		echo "        elements = { $bypass_elements }"
		echo "    }"
		if [ "$mode" = "subnet" ] && [ -n "$proxy_elements" ]; then
			echo "    set proxy_v4 {"
			echo "        type ipv4_addr"
			echo "        flags interval"
			echo "        auto-merge"
			echo "        elements = { $proxy_elements }"
			echo "    }"
		fi

		if [ "$mode" = "global" ] || [ -n "$proxy_elements" ]; then
			echo "    chain redirect_tcp {"
			echo "        ip daddr @bypass_v4 return"
			echo "        tcp flags & (fin|syn|rst|ack) != syn return"
			if [ "$mode" = "global" ]; then
				echo "        meta l4proto tcp redirect to :$redir_port"
			else
				echo "        ip daddr @proxy_v4 meta l4proto tcp redirect to :$redir_port"
			fi
			echo "    }"
			echo "    chain prerouting {"
			echo "        type nat hook prerouting priority dstnat - 1; policy accept;"
			echo "        iifname \"$lan_if\" meta l4proto tcp jump redirect_tcp"
			echo "    }"

			if [ "$REJECT_QUIC" = "1" ]; then
				echo "    chain reject_quic {"
				echo "        ip daddr @bypass_v4 return"
				if [ "$mode" = "global" ]; then
					echo "        udp dport 443 reject with icmp type port-unreachable"
				else
					echo "        ip daddr @proxy_v4 udp dport 443 reject with icmp type port-unreachable"
				fi
				echo "    }"
				echo "    chain forward {"
				echo "        type filter hook forward priority filter - 1; policy accept;"
				echo "        iifname \"$lan_if\" udp dport 443 jump reject_quic"
				echo "    }"
			fi

			if [ "$enable_self" = "1" ]; then
				echo "    chain output {"
				echo "        type nat hook output priority dstnat - 1; policy accept;"
				echo "        meta l4proto tcp jump redirect_tcp"
				echo "    }"
				if [ "$REJECT_QUIC" = "1" ]; then
					echo "    chain output_quic {"
					echo "        type filter hook output priority filter - 1; policy accept;"
					echo "        udp dport 443 jump reject_quic"
					echo "    }"
				fi
			fi
		fi

		if [ "$masquerade" = "1" ]; then
			echo "    chain postrouting {"
			echo "        type nat hook postrouting priority srcnat - 1; policy accept;"
			echo "        oifname \"$lan_if\" masquerade"
			echo "    }"
		fi
		echo "}"
	} > "$nft_ruleset_file"

	nft -f "$nft_ruleset_file"
	rm -f "$nft_ruleset_file"
}

iptables_clear_jumps() {
	table="$1"
	chain="$2"
	target="$3"
	iptables -t "$table" -S "$chain" 2>/dev/null | awk -v table_name="$table" -v target_jump="$target" '
		length($0) >= length(target_jump) && substr($0, length($0) - length(target_jump) + 1) == target_jump {
			sub(/^-A /, "-D ", $0)
			printf "iptables -t %s %s\n", table_name, $0
		}
	' | while IFS= read -r delete_cmd; do
		$delete_cmd 2>/dev/null || true
	done
}

iptables_stop() {
	command -v iptables >/dev/null 2>&1 || return 0

	iptables_clear_jumps nat PREROUTING "-j S5TUNNEL"
	iptables_clear_jumps nat OUTPUT "-j S5TUNNEL"
	iptables -t nat -F S5TUNNEL 2>/dev/null || true
	iptables -t nat -X S5TUNNEL 2>/dev/null || true

	iptables_clear_jumps filter FORWARD "-j S5TUNNEL_QUIC"
	iptables_clear_jumps filter OUTPUT "-j S5TUNNEL_QUIC"
	iptables -t filter -F S5TUNNEL_QUIC 2>/dev/null || true
	iptables -t filter -X S5TUNNEL_QUIC 2>/dev/null || true

	iptables_clear_jumps nat POSTROUTING "-j S5TUNNEL_MASQ"
	iptables -t nat -F S5TUNNEL_MASQ 2>/dev/null || true
	iptables -t nat -X S5TUNNEL_MASQ 2>/dev/null || true

	if command -v ipset >/dev/null 2>&1; then
		ipset destroy "$IPSET_BYPASS" 2>/dev/null || true
		ipset destroy "$IPSET_PROXY" 2>/dev/null || true
		ipset destroy s5t_bypass 2>/dev/null || true
	fi
}

iptables_start() {
	mode="$1"
	lan_if="$2"
	redir_port="$3"
	masquerade="$4"
	enable_self="$5"
	bypass_file="$6"
	proxy_file="$7"

	iptables_stop

	if [ "$masquerade" = "1" ]; then
		iptables -t nat -N S5TUNNEL_MASQ
		iptables -t nat -A S5TUNNEL_MASQ -o "$lan_if" -j MASQUERADE
		iptables -t nat -A POSTROUTING -j S5TUNNEL_MASQ
	fi

	if [ "$mode" = "subnet" ] && [ ! -s "$proxy_file" ]; then
		echo "s5t-fw: subnet mode has empty proxy list; only MASQUERADE (if enabled) will apply" >&2
		return 0
	fi

	use_ipset=0
	if command -v ipset >/dev/null 2>&1; then
		use_ipset=1
		{
			echo "create $IPSET_BYPASS hash:net family inet -exist"
			echo "flush $IPSET_BYPASS"
			awk -v setname="$IPSET_BYPASS" '{ printf "add %s %s -exist\n", setname, $0 }' "$bypass_file"
		} | ipset -! restore

		if [ "$mode" = "subnet" ]; then
			{
				echo "create $IPSET_PROXY hash:net family inet -exist"
				echo "flush $IPSET_PROXY"
				awk -v setname="$IPSET_PROXY" '{ printf "add %s %s -exist\n", setname, $0 }' "$proxy_file"
			} | ipset -! restore
		fi
	fi

	iptables -t nat -N S5TUNNEL
	if [ "$use_ipset" -eq 1 ]; then
		iptables -t nat -A S5TUNNEL -m set --match-set "$IPSET_BYPASS" dst -j RETURN
	else
		while IFS= read -r cidr; do
			[ -n "$cidr" ] && iptables -t nat -A S5TUNNEL -d "$cidr" -j RETURN
		done < "$bypass_file"
	fi

	iptables -t nat -A S5TUNNEL -p tcp ! --syn -j RETURN
	if [ "$mode" = "global" ]; then
		iptables -t nat -A S5TUNNEL -p tcp -j REDIRECT --to-ports "$redir_port"
	elif [ "$use_ipset" -eq 1 ]; then
		iptables -t nat -A S5TUNNEL -p tcp -m set --match-set "$IPSET_PROXY" dst -j REDIRECT --to-ports "$redir_port"
	else
		while IFS= read -r cidr; do
			[ -n "$cidr" ] && iptables -t nat -A S5TUNNEL -p tcp -d "$cidr" -j REDIRECT --to-ports "$redir_port"
		done < "$proxy_file"
	fi
	iptables -t nat -A PREROUTING -i "$lan_if" -p tcp -j S5TUNNEL

	if [ "$REJECT_QUIC" = "1" ]; then
		iptables -t filter -N S5TUNNEL_QUIC
		if [ "$use_ipset" -eq 1 ]; then
			iptables -t filter -A S5TUNNEL_QUIC -m set --match-set "$IPSET_BYPASS" dst -j RETURN
		else
			while IFS= read -r cidr; do
				[ -n "$cidr" ] && iptables -t filter -A S5TUNNEL_QUIC -d "$cidr" -j RETURN
			done < "$bypass_file"
		fi
		if [ "$mode" = "global" ]; then
			iptables -t filter -A S5TUNNEL_QUIC -p udp --dport 443 -j REJECT --reject-with icmp-port-unreachable
		elif [ "$use_ipset" -eq 1 ]; then
			iptables -t filter -A S5TUNNEL_QUIC -p udp --dport 443 -m set --match-set "$IPSET_PROXY" dst -j REJECT --reject-with icmp-port-unreachable
		else
			while IFS= read -r cidr; do
				[ -n "$cidr" ] && iptables -t filter -A S5TUNNEL_QUIC -p udp --dport 443 -d "$cidr" -j REJECT --reject-with icmp-port-unreachable
			done < "$proxy_file"
		fi
		iptables -t filter -I FORWARD 1 -i "$lan_if" -p udp --dport 443 -j S5TUNNEL_QUIC
	fi

	if [ "$enable_self" = "1" ]; then
		iptables -t nat -A OUTPUT -p tcp -j S5TUNNEL
		if [ "$REJECT_QUIC" = "1" ]; then
			iptables -t filter -I OUTPUT 1 -p udp --dport 443 -j S5TUNNEL_QUIC
		fi
	fi
}

do_start() {
	redir_port="${REDIR_PORT:-}"
	if [ -z "$redir_port" ]; then
		redir_port="$(read_s5tc_ini redir_port)"
	fi
	if [ -z "$redir_port" ] || [ "$redir_port" = "0" ]; then
		echo "s5t-fw: redir_port is disabled or missing (check REDIR_PORT in $GATEWAY_CONF or $S5TC_CONF)" >&2
		exit 1
	fi
	server_ips=""
	unresolved_hosts=""
	if [ -n "${SERVER_ADDR:-}" ]; then
		server_ips="$(resolve_server_ips "$SERVER_ADDR" || true)"
		if [ -z "$server_ips" ]; then
			unresolved_hosts="$SERVER_ADDR"
		fi
	else
		server_hosts="$(read_s5tc_server_addrs)"
		for host in $server_hosts; do
			resolved="$(resolve_server_ips "$host" || true)"
			if [ -n "$resolved" ]; then
				if [ -n "$server_ips" ]; then
					server_ips="$server_ips
$resolved"
				else
					server_ips="$resolved"
				fi
			else
				if [ -n "$unresolved_hosts" ]; then
					unresolved_hosts="$unresolved_hosts, $host"
				else
					unresolved_hosts="$host"
				fi
			fi
		done
	fi

	enable_self="$SELF_PROXY"
	if [ -n "$unresolved_hosts" ]; then
		echo "s5t-fw: warning: failed to resolve server_addr ($unresolved_hosts)" >&2
		if [ "$enable_self" = "1" ]; then
			echo "s5t-fw: disabling SELF_PROXY to prevent routing loop" >&2
			enable_self="0"
		fi
	fi

	backend="$(detect_fw_backend)"
	lan_if="$(detect_lan_if)"
	mode="$(resolve_effective_mode)"
	masquerade="$(resolve_effective_masquerade)"

	mkdir -p "$RUN_DIR"
	bypass_list_file="/tmp/s5tunnel_bypass.$$"
	proxy_list_file="/tmp/s5tunnel_proxy.$$"
	build_bypass_file "$bypass_list_file" "$server_ips" "$mode"
	build_proxy_file "$proxy_list_file"

	if [ "$backend" = "nft" ]; then
		nft_start "$mode" "$lan_if" "$redir_port" "$masquerade" "$enable_self" "$bypass_list_file" "$proxy_list_file"
	else
		iptables_start "$mode" "$lan_if" "$redir_port" "$masquerade" "$enable_self" "$bypass_list_file" "$proxy_list_file"
	fi

	rm -f "$bypass_list_file" "$proxy_list_file"
	echo "s5t-fw: started (backend=$backend mode=$mode lan_if=$lan_if redir_port=$redir_port masquerade=$masquerade quic_reject=$REJECT_QUIC self=$enable_self)"
}

do_stop() {
	nft_stop
	iptables_stop
	echo "s5t-fw: stopped"
}

do_status() {
	backend="$(detect_fw_backend)"
	lan_if="$(detect_lan_if)"
	mode="$(resolve_effective_mode)"
	echo "backend=$backend mode=$mode lan_if=$lan_if"
	if [ "$backend" = "nft" ] && command -v nft >/dev/null 2>&1; then
		if nft list table ip s5tunnel >/dev/null 2>&1; then
			echo "nftables: active (table ip s5tunnel)"
		else
			echo "nftables: inactive"
		fi
	elif command -v iptables >/dev/null 2>&1; then
		if iptables -t nat -L S5TUNNEL >/dev/null 2>&1; then
			echo "iptables: active (chain S5TUNNEL)"
		else
			echo "iptables: inactive"
		fi
	fi
}

case "${1:-}" in
	start)  do_start ;;
	stop)   do_stop ;;
	status) do_status ;;
	*)      echo "Usage: $0 {start|stop|status}" >&2; exit 1 ;;
esac
