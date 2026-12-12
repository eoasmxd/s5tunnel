# Linux Bypass Transparent Proxy Gateway Guide (Lightweight Unidirectional SD-WAN)

English | [简体中文](gateway.zh.md) · [Back to Project Home](../README.md)

Any **standard Linux host** (Debian / Ubuntu / Armbian / Raspberry Pi / Proxmox VM or LXC container with a single NIC; supports `amd64`, `arm64`, `arm`, and other architectures except `386`) can act as a LAN transparent proxy bypass gateway by running the static `s5tc` binary alongside kernel routing sysctls and firewall rules—or directly using the ready-made scripts shipped under `gateway/` in the Linux release archive.

Unlike traditional bidirectional Layer-3 site-to-site VPNs, this architecture provides **unidirectional intranet access (Branch Office -> Headquarters)**: devices on the branch LAN reach HQ ERP, OA, Git, and internal web apps by their private IPs **with zero per-device client software**, everyday internet traffic exits directly through the branch ISP, and HQ never routes back into the branch LAN.

---

## 1. Topology & Traffic Flows

### 1.1 Example Network Layout (Branch Office -> HQ Intranet)
The examples below use a standard single-NIC bypass topology (`eth0`; replace with your actual interface name such as `ens18`, `enp1s0`, or `end0`):

- **Branch LAN Subnet**: `192.168.10.0/24`
- **Branch Main Router**: `192.168.10.1` (continues handling ISP PPPoE/WAN, DHCP, and Wi-Fi—**no reflashing required**)
- **Branch Linux Bypass Gateway**: `192.168.10.2` (static IP with default gateway pointing to `192.168.10.1`)
- **HQ `S5Tunnel Server` Entry**: `203.0.113.10:3017` (example public IP/domain and port)
- **HQ Private Subnets (ERP / OA / Git)**: `10.10.0.0/16`

### 1.2 Three Traffic Paths

```mermaid
flowchart LR
    Client["Branch Device (Default GW 192.168.10.2)"] -->|"New TCP to target subnet (SYN)"| Redir["Gateway PREROUTING REDIRECT :1081"]
    Redir --> S5TC["S5Tunnel Client transparent proxy"]
    S5TC -->|"TLS encrypted tunnel"| Router["Branch Router 192.168.10.1"]
    Router --> S5TS["HQ S5Tunnel Server -> HQ ERP/OA (10.10.0.0/16)"]

    Client -->|"UDP 443 QUIC to target subnet"| Reject["Gateway FORWARD REJECT (port-unreachable)"]
    Reject -.->|"Fast TCP 443 fallback"| Redir

    Client -->|"Direct traffic (internet / other UDP / inbound replies)"| Fwd["Gateway FORWARD"]
    Fwd --> Router
    Router --> Direct["Local ISP Direct"]
```

- **Proxied TCP**: Only new TCP connections (`SYN` packets) are redirected in `PREROUTING` to `S5Tunnel Client` (`1081`). Non-`SYN` packets pass untouched so existing connections and inbound port-forwarded replies from internal servers are never hijacked.
- **QUIC (`UDP 443`, optional, enabled by default)**: `FORWARD` returns `ICMP Port Unreachable` for proxied targets so browsers and apps fall back to TCP 443 within milliseconds (avoiding complex `TPROXY` setup).
- **Direct Traffic (internet, bypassed subnets, other UDP, inbound replies)**: Forwarded through the main router to the internet without `MASQUERADE` by default, preserving original client source IPs.

> **Recommended Mode for Branch Offices**: Use **`subnet` mode** to tunnel only HQ private subnets (e.g., `10.10.0.0/16`) while keeping everyday internet traffic direct on the branch WAN.

---

## 2. Three Prerequisites on the Linux Gateway

### 2.1 Configure a Static IP
The bypass gateway **must not obtain a DHCP lease whose default gateway points to itself**. Configure a static IP via Netplan, NetworkManager, or `/etc/network/interfaces`:
- **IP Address**: `192.168.10.2/24`
- **Default Gateway**: `192.168.10.1`
- **Host DNS**: `223.5.5.5` or `192.168.10.1`

### 2.2 Enable IPv4 Forwarding and Disable ICMP Redirects
Because LAN devices and the main router share the same Layer-2 broadcast domain, `send_redirects` must be disabled so the Linux kernel does not emit ICMP Redirect packets instructing clients to bypass the gateway.

Apply transiently via `sysctl -w` (or automatically via `s5t-gw.sh`), or persist in `/etc/sysctl.d/99-s5tunnel-gateway.conf`:

```ini
net.ipv4.ip_forward = 1

net.ipv4.conf.all.send_redirects = 0
net.ipv4.conf.default.send_redirects = 0
# Replace eth0 with your actual LAN interface
net.ipv4.conf.eth0.send_redirects = 0
```

Reload persistent sysctls:

```bash
sysctl --system
```

### 2.3 Keep `MASQUERADE` Disabled by Default (Enable Only When Needed)
Direct traffic follows an asymmetric path (`Device -> Bypass Gateway -> Main Router` outbound, `Main Router -> Device` directly on L2 inbound). Keeping `MASQUERADE` **off** by default ensures:
1. Lighter L2/L3 forwarding without extra SNAT hops when no stateful firewall drops `INVALID` packets on the gateway.
2. Inbound port-forwarding (DNAT) on the main router targeting internal servers behind the bypass gateway continues to match original server source IPs cleanly.
3. The main router sees real LAN client IPs for auditing and QoS.

**When to enable `MASQUERADE`**: Only if the bypass host enforces strict stateful firewalling (such as `ufw`, `firewalld`, or explicit `ctstate INVALID` drop rules) that breaks asymmetric direct connections.

---

## 3. Install & Configure `s5tc`

### 3.1 Install `s5tc` and Gateway Scripts
Download `s5t_<version>_linux_<arch>.tar.gz` from GitHub Releases (note: transparent `REDIRECT` is not supported on `linux/386`) and extract it:

```bash
tar -zxf s5t_*_linux_amd64.tar.gz
install -m 755 s5t_*_linux_amd64/s5tc /usr/local/bin/s5tc
/usr/local/bin/s5tc -v
```

### 3.2 Create `/etc/s5tunnel/s5tc.ini`

```bash
mkdir -p /etc/s5tunnel
chmod 700 /etc/s5tunnel
```

Write `/etc/s5tunnel/s5tc.ini`:

```ini
[common]
server_addr = 203.0.113.10
server_port = 3017
token = your_token_here
# tls_verify = true

# Optional local mixed proxy (SOCKS5 + HTTP/HTTPS); set local_port = 0 or omit to disable
local_addr = 0.0.0.0
local_port = 1080

# Transparent proxy listener: redir_addr MUST be 0.0.0.0 (never 127.0.0.1)
redir_addr = 0.0.0.0
redir_port = 1081
```

Restrict file permissions:

```bash
chmod 600 /etc/s5tunnel/s5tc.ini
```

> **Why must `redir_addr` be `0.0.0.0`?**  
> On Linux, `PREROUTING -j REDIRECT` rewrites the destination IP of forwarded LAN packets to the **inbound interface's own IP** (e.g., `192.168.10.2:1081`), not `127.0.0.1`. Binding `127.0.0.1` rejects all LAN transparent proxy traffic.

Start `s5tc` natively or via Docker (`--network host` required):

```bash
# Option 1: Direct binary
/usr/local/bin/s5tc -c /etc/s5tunnel/s5tc.ini

# Option 2: Docker host network
docker run -d --name s5tc --restart always --network host -v /etc/s5tunnel:/etc/s5tunnel ghcr.io/eoasmxd/s5tc:latest
```

---

## 4. Quick Setup with Built-in Scripts (Recommended)

The `gateway/` directory in the Linux release archive (`gateway/linux/` in the repository) includes ready-to-use scripts supporting both `nftables` and `iptables + ipset`:

- `gateway.conf`: Gateway parameters (`MODE`, `LAN_IF`, `EXTRA_PROXY`, `FW_BACKEND`, `MASQUERADE`, `SELF_PROXY`, etc.)
- `s5t-gw.sh`: All-in-one start/stop/status script for standard Linux (backs up and restores runtime `sysctl` settings on `stop`)
- `s5t-gw-openwrt.sh`: CLI-only start/stop/status script for OpenWrt without LuCI or OpenWrt 22.03+ (`fw4/nftables`)
- `s5t-pac.sh`: Extracts `default_action` and IPv4/CIDR entries from a local `pac.ini`
- `s5t-fw.sh`: Firewall abstraction automatically selecting `nft` or `iptables + ipset`

### Branch-to-HQ Configuration (`subnet` mode)

1. Copy scripts and config into `/etc/s5tunnel/`:
   ```bash
   cp s5t_*_linux_*/gateway/* /etc/s5tunnel/
   chmod 755 /etc/s5tunnel/*.sh
   ```
2. Edit `/etc/s5tunnel/gateway.conf`:
   ```ini
   S5TC_CONF="/etc/s5tunnel/s5tc.ini"
   MODE="subnet"
   EXTRA_PROXY="10.10.0.0/16"
   LAN_IF=""
   ```
   *(Leaving `MODE="auto"` derives `global`/`subnet` mode and CIDR lists from `pac.ini` next to `s5tc.ini`.)*
3. Control and check status:
   ```bash
   /etc/s5tunnel/s5t-gw.sh start
   /etc/s5tunnel/s5t-gw.sh status
   /etc/s5tunnel/s5t-gw.sh stop
   ```

---

## 5. Firewall Rules Reference (Manual Setup)

### 5.1 Split Modes & Rule Conventions
- **`subnet` mode (recommended for branch -> HQ)**: Proxies only `proxy_v4` (`s5tunnel_proxy`) while keeping everything else direct. The bypass set includes reserved ranges (including `255.255.255.255/32`) and `S5Tunnel Server` IP(s), **without** auto-bypassing all RFC1918/CGNAT ranges so remote HQ subnets (`10.10.0.0/16`) can enter the tunnel.
- **`global` mode**: Proxies all TCP traffic except `bypass_v4` (`s5tunnel_bypass`), which automatically includes RFC1918/CGNAT ranges (`BYPASS_PRIVATE=1`).
- **Rule guarantees**:
  1. Redirect only TCP `SYN` packets (`! --syn` returns immediately).
  2. Reject target `UDP 443` (QUIC) with `ICMP Port Unreachable` by default.
  3. Gateway host `OUTPUT` proxy and `MASQUERADE` remain disabled unless explicitly enabled.

### 5.2 Option A: `nftables` (Debian 11+ / Ubuntu 22.04+ / Armbian / OpenWrt `fw4`)

Uses an isolated `table ip s5tunnel` without modifying host tables (`subnet` example for HQ `10.10.0.0/16`):

```nft
#!/usr/sbin/nft -f

table ip s5tunnel
delete table ip s5tunnel

table ip s5tunnel {
    set bypass_v4 {
        type ipv4_addr
        flags interval
        auto-merge
        elements = {
            0.0.0.0/8,
            127.0.0.0/8,
            169.254.0.0/16,
            224.0.0.0/4,
            240.0.0.0/4,
            255.255.255.255/32,
            203.0.113.10
        }
    }

    set proxy_v4 {
        type ipv4_addr
        flags interval
        auto-merge
        elements = {
            10.10.0.0/16
        }
    }

    chain redirect_tcp {
        ip daddr @bypass_v4 return
        tcp flags & (fin|syn|rst|ack) != syn return
        ip daddr @proxy_v4 meta l4proto tcp redirect to :1081
    }

    chain prerouting {
        type nat hook prerouting priority dstnat - 1; policy accept;
        iifname "eth0" meta l4proto tcp jump redirect_tcp
    }

    chain reject_quic {
        ip daddr @bypass_v4 return
        ip daddr @proxy_v4 udp dport 443 reject with icmp type port-unreachable
    }

    chain forward {
        type filter hook forward priority filter - 1; policy accept;
        iifname "eth0" udp dport 443 jump reject_quic
    }
}
```

Validate, apply, or tear down:

```bash
nft -c -f /etc/s5tunnel/s5tunnel.nft
nft -f /etc/s5tunnel/s5tunnel.nft
nft delete table ip s5tunnel
```

### 5.3 Option B: `iptables + ipset` (Legacy Linux / OpenWrt `fw3`)

Uses dedicated custom chains (`S5TUNNEL`, `S5TUNNEL_QUIC`, optional `S5TUNNEL_MASQ`) and `ipset` hash:net sets (`s5tunnel_bypass`, `s5tunnel_proxy`):

```bash
LAN_IF="eth0"
SERVER_IP="203.0.113.10"
REDIR_PORT="1081"

ipset -! restore <<EOF
create s5tunnel_bypass hash:net family inet -exist
flush s5tunnel_bypass
add s5tunnel_bypass 0.0.0.0/8 -exist
add s5tunnel_bypass 127.0.0.0/8 -exist
add s5tunnel_bypass 169.254.0.0/16 -exist
add s5tunnel_bypass 224.0.0.0/4 -exist
add s5tunnel_bypass 240.0.0.0/4 -exist
add s5tunnel_bypass 255.255.255.255/32 -exist
add s5tunnel_bypass $SERVER_IP -exist
create s5tunnel_proxy hash:net family inet -exist
flush s5tunnel_proxy
add s5tunnel_proxy 10.10.0.0/16 -exist
EOF

iptables -t nat -N S5TUNNEL
iptables -t nat -A S5TUNNEL -m set --match-set s5tunnel_bypass dst -j RETURN
iptables -t nat -A S5TUNNEL -p tcp ! --syn -j RETURN
iptables -t nat -A S5TUNNEL -p tcp -m set --match-set s5tunnel_proxy dst -j REDIRECT --to-ports "$REDIR_PORT"
iptables -t nat -A PREROUTING -i "$LAN_IF" -p tcp -j S5TUNNEL

iptables -t filter -N S5TUNNEL_QUIC
iptables -t filter -A S5TUNNEL_QUIC -m set --match-set s5tunnel_bypass dst -j RETURN
iptables -t filter -A S5TUNNEL_QUIC -p udp --dport 443 -m set --match-set s5tunnel_proxy dst -j REJECT --reject-with icmp-port-unreachable
iptables -t filter -I FORWARD 1 -i "$LAN_IF" -p udp --dport 443 -j S5TUNNEL_QUIC
```

---

## 6. DNS Strategy

- **Option 1 (Zero extra software)**: Clients set Default Gateway to `192.168.10.2` and keep DNS pointing to the branch router `192.168.10.1` (or public DNS). Standard UDP 53 traffic passes straight through `FORWARD`.
- **Option 2 (Local `dnsmasq` cache on the gateway)**: If DHCP points both Gateway and DNS to `192.168.10.2`, run `dnsmasq` in DNS-only mode (`no-dhcp-interface=eth0`). Internal HQ domains can be mapped directly via `address=/erp.corp.local/10.10.0.20` or forwarded through `dns2socks` to HQ internal DNS (`10.10.0.53:53`). *(Note: disable/unmask `systemd-resolved` port 53 conflict on Ubuntu if used.)*

---

## 7. Client Onboarding

1. **Single-device test**: Manually configure one test workstation with IP `192.168.10.50/24`, Gateway `192.168.10.2`, and DNS `192.168.10.1` (or `192.168.10.2`). Verify HQ ERP/OA (`http://10.10.0.20:8080`) opens while external IP checks still show the branch ISP IP.
2. **Branch-wide rollout**: Update the branch main router's **LAN DHCP Default Gateway** option to `192.168.10.2` and reconnect clients. *(Never change the Linux bypass gateway itself to DHCP.)*

---

## 8. Verification & Troubleshooting

```bash
ss -tulnp | grep 1081
sysctl net.ipv4.ip_forward net.ipv4.conf.all.send_redirects net.ipv4.conf.eth0.send_redirects
/etc/s5tunnel/s5t-gw.sh status
```

Common pitfalls:
1. **Docker host `FORWARD` policy**: Docker sets `filter FORWARD` default policy to `DROP`, breaking direct forwarded traffic. Allow LAN forwarding on `eth0` while keeping `S5TUNNEL_QUIC` evaluated first.
2. **`ufw` / `firewalld`**: Stateful host firewalls often drop asymmetric direct traffic as `INVALID`. Allow `1081/tcp` and stateless forwarding, or enable `MASQUERADE="1"` in `gateway.conf`.
3. **DDNS IP changes**: Server bypass sets match IPv4 addresses resolved at rule load time; reload `s5t-fw.sh` when `S5Tunnel Server`'s public IP changes.
4. **Native IPv6**: Transparent rules cover IPv4 only; disable or coordinate IPv6 if dual-stack clients bypass IPv4.
5. **`local_addr = 0.0.0.0`**: Keep port `1080`/`1081` strictly LAN-internal and never expose them on WAN port forwarding.

