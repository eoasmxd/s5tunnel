module("luci.controller.s5tunnel", package.seeall)

function index()
	if not nixio.fs.access("/etc/config/s5tunnel") then
		return
	end

	entry({"admin", "services", "s5tunnel"}, cbi("s5tunnel"), _("S5Tunnel"), 60).dependent = true
	entry({"admin", "services", "s5tunnel", "status"}, call("get_status")).leaf = true
end

function get_status()
	local status = {}
	local uci = luci.model.uci.cursor()
	status.running = luci.sys.call("busybox ps -w | grep '[s]5tc -c /var/etc/s5tc.ini' >/dev/null 2>&1") == 0
	status.dns_enabled = (uci:get("s5tunnel", "main", "dns_enabled") == "1")
	if status.dns_enabled then
		local dns_port = uci:get("s5tunnel", "main", "dns_port") or "5335"
		if not dns_port:match("^%d+$") then
			dns_port = "5335"
		end
		local dns_check_cmd = string.format("busybox ps -w | grep -Eq '[d]ns2socks .*127\\.0\\.0\\.1[: ]%s -q([ \\t]|$)' >/dev/null 2>&1", dns_port)
		status.dns_running = luci.sys.call(dns_check_cmd) == 0
	end
	luci.http.prepare_content("application/json")
	luci.http.write_json(status)
end

