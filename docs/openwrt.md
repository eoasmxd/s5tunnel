# OpenWrt / LuCI Bypass Gateway Plugin Guide

English | [简体中文](openwrt.zh.md) · [Back to Project Home](../README.md)

`gateway/openwrt/luci-lua/` provides a lightweight LuCI plugin for **OpenWrt / ImmortalWrt 18.06–21.02**, packaging the static `S5Tunnel Client` binary, init script, transparent proxy rules, and bilingual UI into a single `.ipk`.

> **Compatibility**: Use this plugin on OpenWrt 18.06–21.02 (Lua LuCI + `fw3`). For LuCI-less firmware or OpenWrt 22.03+ (`fw4` / `nftables`), use `gateway/s5t-gw-openwrt.sh` from the Linux release archive; see [gateway.md](gateway.md).

---

## 1. Installation & Removal

GitHub Releases provide three ready-to-use packages with `/usr/bin/s5tc` bundled:

| OpenWrt Package | Target Hardware |
| :--- | :--- |
| `luci-app-s5tunnel_<ver>_x86_64.ipk` | x86_64 soft routers, mini PCs, Proxmox / ESXi VMs |
| `luci-app-s5tunnel_<ver>_aarch64_generic.ipk` | R2S / R4S / R5S, MT798x, and other ARM64 routers |
| `luci-app-s5tunnel_<ver>_mipsel_24kc.ipk` | MT7621 and other little-endian MIPS routers (`softfloat`) |

```sh
# Run opkg update only if missing dependencies (luci-base, ipset, resolveip)
opkg update
opkg install luci-app-s5tunnel_<ver>_<arch>.ipk

# Optional: install dns2socks when forwarding private HQ DNS domains
opkg install dns2socks

# Uninstall and clean up service/firewall hooks
opkg remove luci-app-s5tunnel
```

`/etc/config/s5tunnel` is listed in `conffiles`, so existing settings are preserved across upgrades.

---

## 2. Quick Setup: Branch Office Access to HQ Intranet

Open **`Services -> S5Tunnel`** in LuCI (supports English and Simplified Chinese automatically).

### 2.1 Add Server Nodes
Add one or more entries under **Servers** (routed by PAC specificity and priority):
- **Enable**: Toggle on
- **Name**: Unique server identifier
- **Server Address**: HQ `S5Tunnel Server` domain or IP, e.g. `hq.yourcompany.com`
- **Server Port**: e.g. `3017`
- **Server SNI (optional)**: Explicit TLS SNI hostname; defaults to Server Address when empty
- **Token**: Matching `token` in HQ `s5ts.ini`
- **Verify TLS**: Enable for trusted CA certificates; leave off for self-signed certificates
- **Priority**: Smaller value means higher priority

### 2.2 General Settings & Transparent Proxy
- **Enable**: Main switch (at least one enabled server is required)
- **Fail Threshold / Probe Interval**: Defaults to `10` and `5m`
- **Enable Transparent Proxy**: Enable on port `1081`
- **LAN Interfaces**: Select inbound interfaces such as `br-lan` or bypass gateway `eth0`
- **Proxy Mode**: Choose **Subnet (`subnet`)** and list HQ private subnets one per line under **Target Proxy Subnets**, e.g. `10.10.0.0/16`
- **Reject QUIC**: Keep enabled to trigger fast TCP fallback
- **Proxy Router Traffic / Enable `MASQUERADE`**: Both default to off; enable `MASQUERADE` only if a strict stateful firewall drops asymmetric direct packets

> For bypass gateway setups, set the main router's DHCP default gateway option to this router's IP, or point selected clients to it.

### 2.3 Optional: Resolve Private HQ Domains (`DNS2SOCKS`)
1. Enable both **Enable Local Proxy** and **Enable DNS2SOCKS**, keep listen port `5335`, and set **Upstream DNS Server** to HQ internal DNS, e.g. `10.10.0.53:53`.
2. In OpenWrt **`Network -> DHCP and DNS -> General Settings -> DNS forwardings`**, add:
   ```text
   /corp.local/127.0.0.1#5335
   ```
   If the server address is a domain name, keep that domain resolving via direct local DNS to avoid startup deadlock.

---

## 3. Configuration Storage

Persistent settings live in `/etc/config/s5tunnel` with a `main` section and one or more `server` sections (`config server`). At startup, the init script renders `/var/etc/s5tc.ini` on tmpfs with mode `0600` and always sets `redir_addr = 0.0.0.0`.

---

## 4. Troubleshooting & Notes

```sh
busybox ps -w | grep -E 's5tc|dns2socks'
netstat -tulnp | grep -E '1080|1081|5335'
ipset list s5tunnel_bypass
iptables -t nat -L S5TUNNEL -n -v
logread | grep -iE 's5tunnel|s5tc|dns2socks' | tail -n 30
cat /var/etc/s5tc.ini
```

- **No `linux/386` support**: Transparent proxy redirect is unsupported on 32-bit x86; common router architectures are supported.
- **Firewall reload persistence**: Automatically registers `/var/etc/s5tunnel.include` and `firewall.s5tunnel` so `fw3` reloads restore the proxy chains.
- **DDNS updates**: After a server IP change, click Save & Apply or run `/etc/init.d/s5tunnel reload` to refresh bypass sets.
- **IPv6 note**: Transparent proxy rules cover IPv4 only.

---

## 5. Manual Packaging (No OpenWrt SDK Required)

Building `.lmo` translation files requires **`python3`** (or `python`):

```sh
# Option 1: Build all 3 mainstream architectures via Makefile
make openwrt

# Option 2: Package a custom binary, version, and output directory
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -ldflags "-s -w" -o /tmp/s5tc ./cmd/s5tc
sh ./gateway/openwrt/luci-lua/pack-ipk.sh \
  --version 1.1.0 \
  --arch aarch64_generic \
  --bin /tmp/s5tc \
  --out-dir ./packages
```

`pack-ipk.sh` defaults the `control` `Architecture` field to `all` for broader sub-architecture compatibility; pass `--pkg-arch <arch>` to pin an exact architecture.
