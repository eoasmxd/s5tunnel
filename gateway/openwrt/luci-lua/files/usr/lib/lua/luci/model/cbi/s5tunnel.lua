local nixio = require "nixio"
local http = require "luci.http"

local config_map, main_section, server_section, option
local enabled_option, local_enabled_option, redir_enabled_option, lan_if_option, dns_enabled_option, dns_upstream_option
local server_enabled_opt, server_name_opt, server_addr_opt

local function trim(value)
	return (value:gsub("^%s+", ""):gsub("%s+$", ""))
end

local function is_adding_section(section_type)
	local prefix = "cbi.cts." .. config_map.config .. "." .. section_type
	if http.formvalue(prefix) ~= nil then
		return true
	end
	local entries = http.formvaluetable(prefix)
	return type(entries) == "table" and next(entries) ~= nil
end

local function is_removing_section(section_id)
	local key = "cbi.rts." .. config_map.config .. "." .. section_id
	return http.formvalue(key) ~= nil or http.formvalue(key .. ".x") ~= nil
end

local function parse_probe_interval_seconds(value)
	local trimmed = trim(tostring(value or ""))
	if trimmed == "" then
		return 300
	end
	if trimmed:match("^%d+$") then
		local secs = tonumber(trimmed)
		if secs and secs >= 10 then
			return secs
		end
		return nil
	end
	local total = 0
	local pos = 1
	local len = #trimmed
	while pos <= len do
		local rest = trimmed:sub(pos)
		local num_str, unit, next_rel = rest:match("^(%d+)([smh])()")
		if not num_str then
			return nil
		end
		local amount = tonumber(num_str)
		if not amount then
			return nil
		end
		if unit == "s" then
			total = total + amount
		elseif unit == "m" then
			total = total + amount * 60
		elseif unit == "h" then
			total = total + amount * 3600
		end
		pos = pos + next_rel - 1
	end
	if total < 10 then
		return nil
	end
	return total
end

local function is_valid_server_name(value)
	return value ~= "" and not value:find("[%s/%[%]]")
end

local function has_host_whitespace(value)
	return value:find("%s") ~= nil
end

local function has_host_port(value)
	if value:match("^%[.-%]:") then
		return true
	end
	local _, colon_count = value:gsub(":", "")
	return colon_count == 1
end

local function is_valid_ipv4_cidr(entry)
	local ip, mask = entry:match("^(%d+%.%d+%.%d+%.%d+)/(%d+)$")
	if not ip then
		ip = entry:match("^(%d+%.%d+%.%d+%.%d+)$")
	end
	if not ip then
		return false
	end
	local octet_count = 0
	for segment in ip:gmatch("%d+") do
		local octet_value = tonumber(segment)
		if not octet_value or octet_value < 0 or octet_value > 255 then
			return false
		end
		octet_count = octet_count + 1
	end
	if octet_count ~= 4 then
		return false
	end
	if mask then
		local prefix = tonumber(mask)
		if not prefix or prefix < 0 or prefix > 32 then
			return false
		end
	end
	return true
end

local function is_valid_server_sni(value)
	local normalized = trim(tostring(value or "")):lower()
	normalized = (normalized:gsub("%.$", ""))
	if normalized == "" or normalized:find("[%s,*:]") then
		return false
	end
	if normalized:sub(1, 1) == "." or normalized:find("%.%.") then
		return false
	end
	if is_valid_ipv4_cidr(normalized) then
		return false
	end
	for label in normalized:gmatch("[^.]+") do
		if #label == 0 or #label > 63 then
			return false
		end
		if label:sub(1, 1) == "-" or label:sub(-1) == "-" then
			return false
		end
		if not label:match("^[a-z0-9_-]+$") then
			return false
		end
	end
	return true
end

local function parse_subnet_lines(value)
	local list = {}
	local seen = {}
	for line in (value or ""):gsub("\r\n", "\n"):gsub("\r", "\n"):gmatch("[^\n]+") do
		local item = trim(line:gsub("%s*[#;].*$", ""))
		if item ~= "" then
			if not is_valid_ipv4_cidr(item) then
				return nil, item
			end
			if not seen[item] then
				seen[item] = true
				table.insert(list, item)
			end
		end
	end
	return list, nil
end

local function list_network_interfaces()
	local iface_map = {}
	local addrs = nixio.getifaddrs() or {}
	for _, entry in ipairs(addrs) do
		local iface_name = entry.name
		if iface_name and iface_name ~= "lo"
			and not iface_name:match("^sit")
			and not iface_name:match("^ip6tnl") then
			if not iface_map[iface_name] then
				iface_map[iface_name] = { name = iface_name, ipv4 = nil }
			end
			if entry.family == "inet" and entry.addr and not iface_map[iface_name].ipv4 then
				iface_map[iface_name].ipv4 = entry.addr
			end
		end
	end

	local iface_list = {}
	for _, iface_info in pairs(iface_map) do
		table.insert(iface_list, iface_info)
	end
	table.sort(iface_list, function(left, right)
		return left.name < right.name
	end)
	return iface_list
end

local function has_selected_interface(raw_value)
	if type(raw_value) == "table" then
		for _, item in pairs(raw_value) do
			if trim(tostring(item or "")) ~= "" then
				return true
			end
		end
		return false
	end
	if type(raw_value) == "string" then
		return trim(raw_value) ~= ""
	end
	return false
end

local function bind_subnet_textarea(field, uci_option)
	field.rows = 8
	field.wrap = "off"
	field.rmempty = true

	field.cfgvalue = function(self, section)
		local items = self.map.uci:get_list(self.map.config, section, uci_option)
		if type(items) == "table" and #items > 0 then
			return table.concat(items, "\n")
		end
		return ""
	end

	field.validate = function(self, value, section)
		local _, invalid_entry = parse_subnet_lines(value)
		if invalid_entry then
			return nil, translate("Invalid IPv4/CIDR entry: ") .. invalid_entry
		end
		return value
	end

	field.write = function(self, section, value)
		local list = parse_subnet_lines(value)
		if list and #list > 0 then
			self.map.uci:set_list(self.map.config, section, uci_option, list)
		else
			self.map.uci:delete(self.map.config, section, uci_option)
		end
		self.map.changed = true
	end

	field.remove = function(self, section)
		self.map.uci:delete(self.map.config, section, uci_option)
		self.map.changed = true
	end
end

config_map = Map("s5tunnel", translate("S5Tunnel"), translate("Lightweight TCP transparent proxy and tunnel client."))

config_map:section(SimpleSection).template = "s5tunnel/status"

main_section = config_map:section(NamedSection, "main", "s5tunnel", translate("General Settings"))
main_section.anonymous = true
main_section.addremove = false

enabled_option = main_section:option(Flag, "enabled", translate("Enable"))
enabled_option.default = "0"
enabled_option.rmempty = false
function enabled_option.validate(self, value, section)
	if value == "1" and not is_adding_section("server") then
		local has_active = false
		for _, srv_sec in ipairs(server_section:cfgsections() or {}) do
			if not is_removing_section(srv_sec) then
				local srv_addr = server_addr_opt:formvalue(srv_sec)
				local srv_enabled
				if srv_addr ~= nil then
					srv_enabled = server_enabled_opt:formvalue(srv_sec)
				else
					srv_addr = server_addr_opt:cfgvalue(srv_sec)
					srv_enabled = server_enabled_opt:cfgvalue(srv_sec)
					if srv_enabled == nil then
						srv_enabled = server_enabled_opt.default
					end
				end
				if tostring(srv_enabled or "") == "1" and trim(tostring(srv_addr or "")) ~= "" then
					has_active = true
					break
				end
			end
		end
		if not has_active then
			return nil, translate("At least one enabled server must be configured.")
		end
	end
	return value
end

option = main_section:option(Value, "fail_threshold", translate("Fail Threshold"), translate("Consecutive tunnel failures before temporarily disabling a server (default: 10)."))
option.datatype = "and(uinteger,min(1))"
option.default = "10"
option.rmempty = false

option = main_section:option(Value, "probe_interval", translate("Probe Interval"), translate("PAC probe interval for offline servers (default: 5m, at least 10s, e.g. 5m or 300)."))
option.default = "5m"
option.rmempty = false
function option.validate(self, value, section)
	if not parse_probe_interval_seconds(value) then
		return nil, translate("Probe interval must be at least 10s (e.g. 5m, 300s, or 300).")
	end
	return trim(tostring(value or ""))
end

local_enabled_option = main_section:option(Flag, "local_enabled", translate("Enable Local Proxy"), translate("Enable local SOCKS5/HTTP mixed proxy."))
local_enabled_option.default = "1"
local_enabled_option.rmempty = false

option = main_section:option(Value, "local_addr", translate("Local Proxy Address"), translate("Listen address for local SOCKS5/HTTP mixed proxy."))
option.datatype = "ip4addr"
option.default = "0.0.0.0"
option:depends("local_enabled", "1")

option = main_section:option(Value, "local_port", translate("Local Proxy Port"))
option.datatype = "port"
option.default = "1080"
option:depends("local_enabled", "1")

redir_enabled_option = main_section:option(Flag, "redir_enabled", translate("Enable Transparent Proxy"), translate("Intercept LAN TCP traffic via iptables REDIRECT."))
redir_enabled_option.default = "0"
redir_enabled_option.rmempty = false
function redir_enabled_option.validate(self, value, section)
	if enabled_option:formvalue(section) == "1" then
		if value ~= "1" and local_enabled_option:formvalue(section) ~= "1" then
			return nil, translate("Local mixed proxy or transparent proxy must be enabled at least one.")
		end
		if value == "1" and not has_selected_interface(lan_if_option:formvalue(section)) then
			return nil, translate("At least one inbound interface must be selected when transparent proxy is enabled.")
		end
	end
	return value
end

option = main_section:option(Value, "redir_port", translate("Transparent Proxy Port"))
option.datatype = "port"
option.default = "1081"
option:depends("redir_enabled", "1")

lan_if_option = main_section:option(MultiValue, "lan_if", translate("LAN Interfaces"), translate("Select inbound interfaces for transparent proxy."))
lan_if_option.widget = "checkbox"
lan_if_option.delimiter = " "
lan_if_option.rmempty = true
lan_if_option:depends("redir_enabled", "1")
local known_interfaces = {}
for _, iface_info in ipairs(list_network_interfaces()) do
	known_interfaces[iface_info.name] = true
	local label = iface_info.ipv4 and (iface_info.name .. " (" .. iface_info.ipv4 .. ")") or iface_info.name
	lan_if_option:value(iface_info.name, label)
end
local saved_lan_if = config_map.uci:get("s5tunnel", "main", "lan_if")
if type(saved_lan_if) == "string" then
	for iface_name in saved_lan_if:gmatch("%S+") do
		if not known_interfaces[iface_name] then
			known_interfaces[iface_name] = true
			lan_if_option:value(iface_name, iface_name)
		end
	end
end

option = main_section:option(ListValue, "redir_mode", translate("Proxy Mode"))
option:value("subnet", translate("Subnet (Proxy Specified Subnets Only)"))
option:value("global", translate("Global (Bypass Specified Subnets)"))
option.default = "subnet"
option:depends("redir_enabled", "1")

option = main_section:option(Flag, "bypass_private", translate("Bypass Private Subnets"), translate("Bypass RFC1918, CGNAT and reserved IPv4 subnets."))
option.default = "1"
option.rmempty = false
option:depends({ redir_enabled = "1", redir_mode = "global" })

option = main_section:option(TextValue, "bypass_subnets", translate("Extra Bypass Subnets"), translate("One IPv4 or CIDR per line. Empty lines and # comments are ignored."))
bind_subnet_textarea(option, "bypass_subnets")
option:depends({ redir_enabled = "1", redir_mode = "global" })

option = main_section:option(TextValue, "proxy_subnets", translate("Target Proxy Subnets"), translate("One IPv4 or CIDR per line. Empty lines and # comments are ignored."))
bind_subnet_textarea(option, "proxy_subnets")
option:depends({ redir_enabled = "1", redir_mode = "subnet" })

option = main_section:option(Flag, "reject_quic", translate("Reject QUIC (UDP 443)"), translate("Return ICMP Port Unreachable for target UDP 443 to force TCP fallback."))
option.default = "1"
option.rmempty = false
option:depends("redir_enabled", "1")

option = main_section:option(Flag, "self_proxy", translate("Proxy Router Traffic"), translate("Also redirect TCP traffic initiated by the router itself."))
option.default = "0"
option.rmempty = false
option:depends("redir_enabled", "1")

option = main_section:option(Flag, "masquerade", translate("Enable MASQUERADE"), translate("Enable POSTROUTING MASQUERADE only when stateful firewall drops asynchronous bypass traffic."))
option.default = "0"
option.rmempty = false
option:depends("redir_enabled", "1")

dns_enabled_option = main_section:option(Flag, "dns_enabled", translate("Enable DNS2SOCKS"), translate("Forward DNS queries to remote DNS server via local SOCKS5 proxy. Point DHCP/DNS forwardings to 127.0.0.1#<port> (keep direct DNS if server address is a domain)."))
dns_enabled_option.default = "0"
dns_enabled_option.rmempty = false
function dns_enabled_option.validate(self, value, section)
	if enabled_option:formvalue(section) == "1" and value == "1" then
		if local_enabled_option:formvalue(section) ~= "1" then
			return nil, translate("Local mixed proxy must be enabled when DNS2SOCKS is enabled.")
		end
		if trim(tostring(dns_upstream_option:formvalue(section) or "")) == "" then
			return nil, translate("Upstream DNS server must be specified when DNS2SOCKS is enabled.")
		end
	end
	return value
end

option = main_section:option(Value, "dns_port", translate("DNS Listen Port"), translate("Listen port on 127.0.0.1 for DNS2SOCKS."))
option.datatype = "port"
option.default = "5335"
option:depends("dns_enabled", "1")

dns_upstream_option = main_section:option(Value, "dns_upstream", translate("Upstream DNS Server"), translate("Remote DNS server as IP:PORT (e.g. headquarters internal DNS 10.10.0.53:53)."))
dns_upstream_option.datatype = "hostport"
dns_upstream_option.placeholder = "10.10.0.53:53"
dns_upstream_option:depends("dns_enabled", "1")

server_section = config_map:section(TypedSection, "server", translate("Servers"), translate("Configure remote S5Tunnel servers. Traffic is routed by server PAC specificity and priority (smaller value means higher priority)."))
server_section.anonymous = true
server_section.addremove = true

server_enabled_opt = server_section:option(Flag, "enabled", translate("Enable"))
server_enabled_opt.default = "1"
server_enabled_opt.rmempty = false

server_name_opt = server_section:option(Value, "name", translate("Name"))
server_name_opt.rmempty = false
function server_name_opt.validate(self, value, section)
	local trimmed = trim(tostring(value or ""))
	if not is_valid_server_name(trimmed) then
		return nil, translate("Server name cannot be empty or contain spaces, '/', '[', or ']'.")
	end
	for _, other_section in ipairs(server_section:cfgsections() or {}) do
		if other_section ~= section and not is_removing_section(other_section) then
			local other_name = self:formvalue(other_section)
			if other_name == nil then
				other_name = self:cfgvalue(other_section)
			end
			if trim(tostring(other_name or "")) == trimmed then
				return nil, translate("Duplicate server name: ") .. trimmed
			end
		end
	end
	return trimmed
end

server_addr_opt = server_section:option(Value, "server_addr", translate("Server Address"))
server_addr_opt.rmempty = false
function server_addr_opt.validate(self, value, section)
	local trimmed = trim(tostring(value or ""))
	if trimmed == "" or has_host_whitespace(trimmed) then
		return nil, translate("Server address cannot be empty or contain spaces.")
	end
	if has_host_port(trimmed) then
		return nil, translate("Server address should not include port; use Server Port instead.")
	end
	return trimmed
end

option = server_section:option(Value, "server_port", translate("Server Port"))
option.datatype = "port"
option.default = "3017"
option.rmempty = false

option = server_section:option(Value, "server_sni", translate("Server SNI"))
option.rmempty = true
function option.validate(self, value, section)
	local trimmed = trim(tostring(value or ""))
	if trimmed == "" then
		return ""
	end
	if not is_valid_server_sni(trimmed) then
		return nil, translate("Invalid server SNI hostname (single exact domain, no wildcards or IP).")
	end
	local normalized = trimmed:lower()
	normalized = (normalized:gsub("%.$", ""))
	return normalized
end

option = server_section:option(Value, "token", translate("Token"))
option.password = true

option = server_section:option(Flag, "tls_verify", translate("Verify TLS"))
option.default = "0"
option.rmempty = false

option = server_section:option(Value, "priority", translate("Priority"))
option.datatype = "integer"
option.default = "10"
option.rmempty = false

return config_map
