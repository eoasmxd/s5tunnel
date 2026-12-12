# OpenWrt / LuCI Bypass Gateway Plugin Guide

English | [简体中文](openwrt.zh.md) · [Back to Project Home](../README.md)

`gateway/openwrt/luci-lua/` provides a minimal LuCI web UI and init service for **OpenWrt / ImmortalWrt 18.06–21.02** (Lua CBI + `fw3` `iptables/ipset` + `procd` + `opkg`), packaging the static `s5tc` binary, inline transparent proxy rules, service scripts, and bilingual translations into a single SDK-free `.ipk`.

> **Compatibility Note**:  
> - For **OpenWrt 18.06–21.02** (Lua LuCI + `fw3`), install this `.ipk` plugin.  
> - For LuCI-less firmware or **OpenWrt 22.03+** (`fw4` / `nftables`), use `gateway/s5t-gw-openwrt.sh` included in the Linux release archive (auto-detects `fw4`/`nftables`; see [gateway.md](gateway.md)).

---

## 1. Installation & Removal

### 1.1 Mainstream Release Packages

GitHub Releases ship three ready-to-use packages with `/usr/bin/s5tc` bundled:

| OpenWrt Package | Target Hardware |
| :--- | :--- |
| `luci-app-s5tunnel_<ver>_x86_64.ipk` | x86_64 soft routers, mini PCs, Proxmox / ESXi VMs |
| `luci-app-s5tunnel_<ver>_aarch64_generic.ipk` | R2S / R4S / R5S, MT798x, and other ARM64 routers |
| `luci-app-s5tunnel_<ver>_mipsel_24kc.ipk` | MT7621 and other little-endian MIPS routers (`softfloat`) |

### 1.2 Install / Remove Commands

```sh
opkg update
opkg install luci-app-s5tunnel_<ver>_<arch>.ipk

# Optional: install dns2socks if forwarding internal HQ DNS domains
opkg install dns2socks

# Uninstall (stops service and cleans up firewall/ucitrack hooks)
opkg remove luci-app-s5tunnel
```

`/etc/config/s5tunnel` is listed in `conffiles`, so user settings are preserved across package upgrades.

---

## 2. Quick Setup: Branch Office Access to HQ ERP / OA

Open **`Services -> S5Tunnel`** in LuCI (supports English and Simplified Chinese automatically).

### 2.1 Basic Tunnel Settings
- **Enable**: Check to enable
- **Server Address**: HQ `S5Tunnel Server` public domain or IP (e.g., `hq.yourcompany.com` or `203.0.113.10`)
- **Server Port**: e.g., `3017`
- **Token**: Matching authentication token from HQ `s5ts.ini`
- **Verify TLS Certificate**: Check if HQ uses a publicly trusted CA certificate; leave unchecked for self-signed certs

### 2.2 Transparent Proxy (`subnet` mode recommended)
- **Enable Transparent Proxy**: Check to enable
- **Transparent Proxy Port**: Default `1081`
- **LAN Interfaces**: Select inbound interface(s) listed dynamically with IPv4 addresses (e.g., `br-lan (192.168.10.1)` or `eth0 (192.168.10.2)`)
- **Proxy Mode**: Select **`Subnet (Proxy Specified Subnets Only)`** (`subnet`)
- **Target Proxy Subnets**: Enter HQ internal subnets or hosts one per line (empty lines and `#` comments are ignored):
  ```text
  # HQ ERP / OA / Internal Git subnets
  10.10.0.0/16
  ```
- **Reject QUIC (UDP 443)**: Recommended enabled (only applies to target subnets)
- **Proxy Router Traffic** / **Enable MASQUERADE**: Both disabled by default; keep `MASQUERADE` off on main routers and standard bypass routers unless a stateful firewall drops asymmetric direct packets

### 2.3 Optional: Private HQ Domain Resolution (`DNS2SOCKS`)

If HQ ERP / OA relies on private internal hostnames (e.g., `erp.corp.local`):
1. In **S5Tunnel**:
   - Check **Enable Local Proxy** (default `0.0.0.0:1080`)
   - Check **Enable DNS2SOCKS**
   - Keep **DNS Listen Port** at `5335`
   - Set **Upstream DNS Server** to HQ's internal DNS (`IP:PORT`, e.g., `10.10.0.53:53`; left empty by default, and `dns2socks` is skipped if left blank)
2. In **`Network -> DHCP and DNS -> General Settings -> DNS forwardings`**, forward only the private domain suffix while leaving all regular internet queries on local ISP DNS:
   ```text
   /corp.local/127.0.0.1#5335
   ```
   *(If `Server Address` uses a domain name such as `hq.yourcompany.com`, ensure it resolves via direct local DNS rather than `127.0.0.1#5335` to avoid startup resolution loops.)*

---

## 3. UCI Configuration Reference (`/etc/config/s5tunnel`)

All persistent settings live in `/etc/config/s5tunnel` (`NamedSection 'main'`), which renders `/var/etc/s5tc.ini` (`0600`) in tmpfs on startup:

| Option | Type | Default | Description |
| :--- | :--- | :--- | :--- |
| `enabled` | `bool` | `'0'` | Master service switch |
| `server_addr` | `string` | `''` | Remote `S5Tunnel Server` IP or domain (without port) |
| `server_port` | `port` | `'3017'` | Remote `S5Tunnel Server` port |
| `token` | `string` | `''` | Shared authentication token |
| `tls_verify` | `bool` | `'0'` | Verify server certificate against system CAs |
| `local_enabled` | `bool` | `'1'` | Enable local SOCKS5/HTTP mixed proxy |
| `local_addr` | `ip4addr` | `'0.0.0.0'` | Local mixed proxy listen address |
| `local_port` | `port` | `'1080'` | Local mixed proxy listen port |
| `redir_enabled` | `bool` | `'0'` | Enable transparent TCP proxy |
| `redir_port` | `port` | `'1081'` | Transparent proxy port (`redir_addr` fixed to `0.0.0.0`) |
| `lan_if` | `string` | `''` | Space-separated inbound interface name(s) |
| `redir_mode` | `enum` | `'subnet'` | `subnet` (proxy specified subnets only) or `global` (bypass list) |
| `bypass_private` | `bool` | `'1'` | `global` mode only: auto-bypass RFC1918 & CGNAT ranges |
| `bypass_subnets` | `list(cidr4)` | empty | `global` mode only: extra IPv4/CIDR bypass list |
| `proxy_subnets` | `list(cidr4)` | empty | `subnet` mode only: target IPv4/CIDR proxy list |
| `reject_quic` | `bool` | `'1'` | Return `ICMP Port Unreachable` on target UDP 443 |
| `self_proxy` | `bool` | `'0'` | Proxy TCP connections initiated by the router itself (`OUTPUT`) |
| `masquerade` | `bool` | `'0'` | Attach `POSTROUTING MASQUERADE` on `lan_if` |
| `dns_enabled` | `bool` | `'0'` | Manage `dns2socks` alongside `s5tc` (requires `local_enabled='1'`) |
| `dns_port` | `port` | `'5335'` | Local `127.0.0.1` listen port for `dns2socks` |
| `dns_upstream` | `hostport` | `''` | Remote upstream DNS (`IP:PORT`, e.g., `10.10.0.53:53`) |

---

## 4. Verification & Troubleshooting

```sh
busybox ps -w | grep -E 's5tc|dns2socks'
netstat -tulnp | grep -E '1080|1081|5335'
ipset list s5tunnel_bypass
ipset list s5tunnel_proxy -t
iptables -t nat -L S5TUNNEL -n -v
iptables -t filter -L S5TUNNEL_QUIC -n -v
logread | grep -iE 's5tunnel|s5tc|dns2socks' | tail -n 30
```

Notes:
- **`linux/386` unsupported**: Transparent proxy redirection is unsupported on 32-bit x86; mainstream router architectures (`x86_64`, `aarch64`, `arm`, `mips`, `mipsle`, `mips64le`) are supported.
- **`fw3` reload persistence**: `/var/etc/s5tunnel.include` and `firewall.s5tunnel` automatically restore chains when `/etc/init.d/firewall reload` runs.
- **DDNS & IPv6**: Re-apply or run `/etc/init.d/s5tunnel reload` if a DDNS server IP changes; firewall rules are IPv4-only.

---

## 5. Custom Packaging (No OpenWrt SDK Required)

```sh
# Build all 3 mainstream .ipk packages from the repository root
make openwrt

# Or package a custom binary/version directly
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -ldflags "-s -w" -o /tmp/s5tc ./cmd/s5tc
sh ./gateway/openwrt/luci-lua/pack-ipk.sh \
  --version 1.1.0 \
  --arch aarch64_generic \
  --bin /tmp/s5tc \
  --out-dir ./packages
```

