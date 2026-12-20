# Linux Bypass Transparent Proxy Gateway Guide

English | [简体中文](gateway.zh.md) · [Back to Project Home](../README.md)

Place a single-NIC standard Linux host (any supported architecture except `linux/386`) on the LAN, run `S5Tunnel Client`, and use the scripts shipped under `gateway/` in the release archive to turn it into a transparent proxy bypass gateway. This design focuses on **unidirectional branch-to-HQ intranet access**: branch devices need no client software, regular internet traffic exits directly through the local ISP, and HQ cannot route back into the branch LAN.

---

## 1. Example Topology & Traffic Paths

The examples below use a single NIC named `eth0`; replace it with your actual interface name:

- **Branch LAN Subnet**: `192.168.10.0/24`
- **Branch Main Router**: `192.168.10.1` (continues handling WAN, DHCP, and Wi-Fi)
- **Linux Bypass Gateway**: `192.168.10.2` (static IP, default gateway `192.168.10.1`)
- **HQ `S5Tunnel Server`**: `hq.yourcompany.com:3017`
- **HQ Private Subnets**: `10.10.0.0/16`

```mermaid
flowchart LR
    Client["Branch Device (GW 192.168.10.2)"] -->|"Target subnet new TCP (SYN)"| Redir["PREROUTING REDIRECT :1081"]
    Redir --> S5TC["S5Tunnel Client transparent proxy"]
    S5TC -->|"TLS tunnel"| Router["Branch Router 192.168.10.1"]
    Router --> S5TS["HQ S5Tunnel Server -> HQ Intranet (10.10.0.0/16)"]

    Client -->|"Target subnet UDP 443 (QUIC)"| Reject["FORWARD REJECT (port-unreachable)"]
    Reject -.->|"Fast TCP 443 fallback"| Redir

    Client -->|"Direct traffic & inbound replies"| Fwd["FORWARD"]
    Fwd --> Router
    Router --> Direct["Local ISP Direct"]
```

- **Proxied TCP**: Only new connections (`SYN`) are redirected to `1081`; non-`SYN` packets pass untouched so existing connections and inbound replies from internal servers are unaffected.
- **QUIC**: Returns `ICMP Port Unreachable` for proxied `UDP 443` targets by default so clients fall back to TCP 443 quickly.
- **Direct Traffic**: Forwarded to the main router without `MASQUERADE` by default, preserving real client source IPs and existing port-forwarding rules.

---

## 2. Prerequisites

1. **Static IP**: Assign a static IP (e.g. `192.168.10.2/24`) with default gateway `192.168.10.1`. Never let the gateway receive a DHCP lease pointing to itself.
2. **Kernel Parameters**: The host needs `net.ipv4.ip_forward = 1` and `net.ipv4.conf.*.send_redirects = 0`. **The included `s5t-gw.sh` script applies these automatically on `start` and restores them on `stop`**, so manual `/etc/sysctl.d/` changes are only needed if you manage firewall rules yourself.

---

## 3. Installation & Quick Deployment

### 1. Install Binary and Gateway Scripts

Download `s5t_<version>_linux_<arch>.tar.gz` for your architecture and install:

```bash
tar -zxf s5t_*_linux_amd64.tar.gz
install -m 755 s5t_*_linux_amd64/s5tc /usr/local/bin/s5tc
mkdir -p /etc/s5tunnel
chmod 700 /etc/s5tunnel
cp s5t_*_linux_amd64/gateway/* /etc/s5tunnel/
chmod 755 /etc/s5tunnel/*.sh
```

The `gateway/` directory contains `gateway.conf` (settings), `s5t-gw.sh` (standard Linux start/stop script), `s5t-gw-openwrt.sh` (CLI script for OpenWrt without LuCI), `s5t-pac.sh` (`pac.ini` parser), and `s5t-fw.sh` (auto-selects `nftables` or `iptables + ipset`).

### 2. Configure `S5Tunnel Client`

Create `/etc/s5tunnel/s5tc.ini` and restrict permissions:

```ini
[common]
server_addr = hq.yourcompany.com
server_port = 3017
# server_sni = s5t.example.com     # Optional: TLS SNI hostname
token = your_token_here
# tls_verify = true                # Optional: verify server certificate

# Optional: LAN mixed proxy; set local_port = 0 or omit if unused
local_addr = 0.0.0.0
local_port = 1080

# redir_addr must be 0.0.0.0, never 127.0.0.1
redir_addr = 0.0.0.0
redir_port = 1081
```

```bash
chmod 600 /etc/s5tunnel/s5tc.ini
```

`REDIRECT` rewrites LAN packets to the inbound interface IP rather than loopback, so `redir_addr` must be `0.0.0.0`.

Start `S5Tunnel Client`:

```bash
/usr/local/bin/s5tc -c /etc/s5tunnel/s5tc.ini
```

If running via Docker, use `--network host` and mount `/etc/s5tunnel`. Gateway scripts must still run on the host, and note that Docker changes the host `FORWARD` policy to `DROP` (see Section 6).

### 3. Configure and Start the Gateway Script

Edit `/etc/s5tunnel/gateway.conf` (`subnet` mode is recommended for branch-to-HQ access):

```ini
S5TC_CONF="/etc/s5tunnel/s5tc.ini"
MODE="subnet"
EXTRA_PROXY="10.10.0.0/16"
# Leave LAN_IF empty to auto-detect, or set explicitly e.g. LAN_IF="eth0"
LAN_IF=""
```

Manage the gateway:

```bash
/etc/s5tunnel/s5t-gw.sh start
/etc/s5tunnel/s5t-gw.sh status
/etc/s5tunnel/s5t-gw.sh stop
```

---

## 4. Firewall & Routing Principles

If integrating into an existing firewall, refer directly to [gateway/linux/s5t-fw.sh](../gateway/linux/s5t-fw.sh). Key principles:

- **Split Modes**: `subnet` mode proxies only configured target subnets without injecting all RFC1918 ranges into bypass sets; `global` mode proxies all IPv4 traffic except bypass entries.
- **Loop Prevention**: The script automatically extracts `server_addr` from `[common]` and every `[server.*]` section, resolves them to IPv4, and adds them alongside reserved ranges and `255.255.255.255/32` to the bypass set.
- **Isolation**: Rules live in an isolated `table ip s5tunnel` (`nftables`) or dedicated custom chains (`iptables`) and sets so stopping removes everything cleanly.
- **Conservative Defaults**: Both host proxying (`OUTPUT`) and `MASQUERADE` default to off. Enable `MASQUERADE=1` only if a strict stateful firewall drops asymmetric direct traffic.

---

## 5. DNS & Client Onboarding

### 1. DNS
- **Keep existing DNS (simplest)**: Devices use `192.168.10.2` as gateway and keep `192.168.10.1` or public DNS; UDP 53 forwards normally through the gateway.
- **Unified gateway/DNS or private HQ domains**: Run caching `dnsmasq` on the gateway with DHCP disabled, and optionally pair with `dns2socks` over local port `1080` to resolve private HQ domains via HQ internal DNS.

### 2. Onboarding Devices
1. **Test one device first**: Manually set its gateway to `192.168.10.2` and DNS to `192.168.10.1`, confirming HQ intranet access works while internet traffic still uses the branch ISP.
2. **Roll out via DHCP**: Update the main router's DHCP default gateway option to `192.168.10.2` and reconnect devices. Do not change the router's own LAN/WAN settings or switch the Linux gateway to DHCP.

---

## 6. Verification & Troubleshooting

Quick checks:

```bash
ss -tulnp | grep 1081               # Confirm 1081 binds on 0.0.0.0 or *
/etc/s5tunnel/s5t-gw.sh status      # Check sysctl and firewall rule counters
```

Common pitfalls:

1. **Docker `FORWARD` policy**: Docker sets `filter` `FORWARD` default policy to `DROP`, blocking direct traffic. Allow inbound forwarding on `eth0` and `RELATED,ESTABLISHED` replies, keeping the QUIC `REJECT` rule before `ACCEPT`.
2. **`ufw` / `firewalld`**: Stateful host firewalls may block `1081/tcp` or drop asymmetric direct packets as `INVALID`. Disable the stateful firewall or explicitly allow forwarding and `1081/tcp` inbound; enable `MASQUERADE=1` only if keeping it.
3. **Domain / DDNS server addresses**: Bypass sets match IPv4 only. Re-run the script when the server IP changes, and ensure DNS resolves before enabling `SELF_PROXY=1`.
4. **Native IPv6 bypass**: Transparent proxying covers IPv4 only; disable or adjust router IPv6 distribution if dual-stack clients bypass the gateway.
5. **Port exposure**: Never forward ports `1080` or `1081` to the public internet on your router.
