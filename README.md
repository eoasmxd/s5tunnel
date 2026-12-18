# S5Tunnel (Secure Private Network Access Tunnel)

English | [简体中文](README.zh.md)

S5Tunnel is a lightweight encrypted proxy tunnel implemented purely using the Go standard library (zero third-party dependencies), designed for **secure remote access to private networks without exposing internal IPs or service ports to the public internet**.

Instead of forwarding ports one by one for Home Assistant, Vaultwarden, NAS web panels, or router admin pages, you only need to expose a single TLS-encrypted and Token-authenticated `S5Tunnel Server` entry point. On your personal computer, run `S5Tunnel Client` (or the single-file Windows tray program `S5Tunnel GUI`) and enable the built-in `PROXY` / `PAC` configuration to access internal services directly by their private IP or hostname.

---

## Use Cases

1. **Home Lab & Smart Home Access**: Securely access Vaultwarden, Home Assistant (`8123`), NAS web UI (`5000`/`443`), router admin pages, or internal cameras without exposing sensitive login interfaces directly on the internet.
2. **Office & Lab Intranet Access**: Reach internal git servers, CI dashboards, databases, or test environments behind a single encrypted gateway.
3. **Small Business & Branch Office Unidirectional Intranet Access**: Deploy a single Linux host or OpenWrt router as a bypass gateway in a branch office so LAN devices (PCs, mobile devices, POS/scanners) can securely access HQ ERP, OA, finance, or internal Git servers by private IP/domain **with zero per-device client installation**. Connectivity is strictly unidirectional (branch -> HQ), isolating branch LANs from HQ exposure.
4. **Unified Single Entry Point**: Replace fragile multi-port forwarding rules with one authenticated tunnel entry, reducing your public attack surface to a single port.

---

## Key Features

- **Zero Internal Port Exposure**: Expose only a single encrypted tunnel entry publicly while keeping internal IPs and service ports completely unreachable from the internet.
- **Standard TLS & Access Control**: End-to-end standard TLS encryption with dynamic Token authentication, rejecting unauthorized access and invalid probes.
- **Single-Port Mixed Proxy & PAC Routing**: Serve SOCKS5, HTTP/HTTPS proxy, and PAC auto-configuration on one local port for precise subnet and domain routing.
- **Static Local Port Forwarding**: Configure `[forward.<name>]` sections to map remote internal or loopback TCP ports directly to fixed local ports for apps without proxy support.
- **Transparent Bypass Gateway & OpenWrt Plugin**: Includes Linux (`nftables` / `iptables`) bypass gateway scripts and an OpenWrt LuCI plugin supporting targeted HQ private subnet routing without modifying client devices.
- **Lightweight Cross-Platform & Windows Tray**: Pure Go standard library implementation (zero third-party dependencies) for Linux, Windows, macOS, and Docker, including the single-file Windows tray program `S5Tunnel GUI`.

---

## Quick Start

S5Tunnel provides three standalone binaries: **S5Tunnel Server** (`s5ts`), **S5Tunnel Client** (`s5tc`), and the Windows system tray program **S5Tunnel GUI** (`s5tc-gui.exe`).

### 1. S5Tunnel Server (`s5ts`)

`s5ts.ini`:
```ini
[common]
bind_addr = 0.0.0.0
bind_port = 3017
token = your_secure_token
# tls_cert_file = ./server.crt
# tls_key_file = ./server.key
```

Run:
```bash
./s5ts -c ./s5ts.ini
```

### 2. S5Tunnel Client (`s5tc` / `s5tc-gui`)

`s5tc.ini`:
```ini
[common]
server_addr = your.domain.or.ip
server_port = 3017
token = your_secure_token
local_addr = 127.0.0.1
local_port = 1080
```

- **S5Tunnel Client (CLI)**:
  ```bash
  ./s5tc -c ./s5tc.ini
  ```
  Provides SOCKS4/SOCKS5, HTTP/HTTPS proxy, and PAC endpoints (`http://127.0.0.1:1080/pac`, `/pac/local`, `/pac/server`; see [conf/pac.ini](conf/pac.ini)) on the same port.

- **S5Tunnel GUI (`s5tc-gui.exe`)**:
  Place `s5tc-gui.exe` alongside `s5tc.ini` (and optional `pac.ini`), double-click to launch, and right-click the tray icon to switch proxy modes.

### 3. Docker Deployment

Separate lightweight images are provided for `S5Tunnel Server` and `S5Tunnel Client` (published to `ghcr.io` and Docker Hub). The default configuration directory inside containers is `/etc/s5tunnel/`:

#### S5Tunnel Server (`s5ts`)
```bash
# Mount host config directory (containing s5ts.ini and optional pac.ini) to container /etc/s5tunnel
docker run -d \
  --name s5ts \
  --restart always \
  --network host \
  -v /path/to/conf:/etc/s5tunnel \
  ghcr.io/eoasmxd/s5ts:latest
```

#### S5Tunnel Client (`s5tc`)
```bash
# Mount host config directory (containing s5tc.ini and optional pac.ini) to container /etc/s5tunnel
docker run -d \
  --name s5tc \
  --restart always \
  --network host \
  -v /path/to/conf:/etc/s5tunnel \
  ghcr.io/eoasmxd/s5tc:latest
```

---

## Best Practices

### 1. With a Public IP (IPv4/IPv6 + DDNS) — Single Entry Point for Home HA / NAS

When your home broadband has a public IP (paired with DDNS if dynamic), **only open/forward the single `S5Tunnel Server` port (e.g., `3017`) on your router or host**. Keep Home Assistant (`8123`), NAS (`5000`), and router admin interfaces completely closed to the internet.

1. **Home `S5Tunnel Server` Config (`s5ts.ini`)** (running on your home NAS, router, or Docker host):
   ```ini
   [common]
   bind_addr = 0.0.0.0
   bind_port = 3017
   token = your_strong_s5t_token
   ```
2. **Laptop `S5Tunnel Client` Config (`s5tc.ini`)**:
   ```ini
   [common]
   server_addr = home.yourdomain.com
   server_port = 3017
   token = your_strong_s5t_token
   local_addr = 127.0.0.1
   local_port = 1080
   ```
3. **Home or Laptop PAC Rules (`pac.ini`)** (you can place `pac.ini` centrally beside `s5ts.ini` on the server to publish `[proxy]` rules, and/or place a local `pac.ini` beside `s5tc.ini` for local exceptions or a client-side `[default]` policy):
   ```ini
   [proxy]
   192.168.1.0/24
   home.arpa
   lan

   [direct]
   # Optional: exclude conflicting local IPs when you are on another LAN using the same subnet
   # 192.168.1.1
   ```
   *(See [conf/pac.ini](conf/pac.ini) and adjust the networks/domains to match your home LAN.)*

4. **Enable Built-in System Proxy on Your Computer**:
   - **Windows**: Double-click `S5Tunnel GUI` (`s5tc-gui.exe` with `s5tc.ini` and optional `pac.ini` beside it). It enters **PAC Mode** by default (automatically merging server and local rules).
   - **macOS / Linux Desktop**: Start `S5Tunnel Client` (`./s5tc -c ./s5tc.ini`), then set your OS Network Settings automatic proxy configuration URL to `http://127.0.0.1:1080/pac` (or `/pac/local`, `/pac/server`).
   - **Why PAC Mode instead of Global Mode?** In addition to saving home upload bandwidth on everyday internet traffic, Windows **Global Mode** bypasses `192.168.*` / `10.*` / `172.16.*`–`172.31.*` and `<local>` by default, which prevents private home IPs from entering the tunnel. **PAC Mode** handles internal subnets and hostnames cleanly.

5. **Usage**: Open your browser directly to `http://192.168.1.100:8123` (Home Assistant) or `http://192.168.1.10:5000` (NAS) as if you were at home.

### 2. Without a Public IP (CGNAT / Double NAT) — Expose S5Tunnel via [L4Tunnel](https://github.com/eoasmxd/l4tunnel)

When your home broadband is behind CGNAT with no public IP, you do not need to create separate port-forwarding rules for Home Assistant, Vaultwarden, NAS, router UI, and every internal host—nor expose their web login panels directly on a public VPS port. Instead, **keep `S5Tunnel Server` bound to loopback at home and use [L4Tunnel](https://github.com/eoasmxd/l4tunnel) to expose only that single encrypted `S5Tunnel Server` port through your VPS**:

1. **Home `S5Tunnel Server` Config (`s5ts.ini`)** (only listens on loopback; never exposed to LAN/WAN directly):
   ```ini
   [common]
   bind_addr = 127.0.0.1
   bind_port = 3017
   token = your_strong_s5t_token
   ```
2. **Public VPS `L4Tunnel Server` Config (`l4ts.ini`)** (receives the reverse tunnel control channel from home):
   ```ini
   [common]
   bind_addr = 0.0.0.0
   bind_port = 3007
   token = your_strong_l4t_token
   ```
3. **Home `L4Tunnel Client` Config (`l4tc.ini`)** (forwards the local `S5Tunnel Server` port to port `3017` on the VPS):
   ```ini
   [common]
   server_addr = your.vps.ip
   server_port = 3007
   token = your_strong_l4t_token

   [s5tunnel]
   local_ip = 127.0.0.1
   local_port = 3017
   remote_port = 3017
   ```
4. **Laptop `S5Tunnel Client` Config (`s5tc.ini`)** (connects to the `S5Tunnel Server` entry exposed on the VPS, paired with the same `pac.ini` as Practice 1):
   ```ini
   [common]
   server_addr = your.vps.ip
   server_port = 3017
   token = your_strong_s5t_token
   local_addr = 127.0.0.1
   local_port = 1080
   ```

The VPS port `3017` exposes only a single TLS-encrypted and Token-authenticated `S5Tunnel Server` entry—no internal IP or application UI is ever exposed publicly, and a single rule unlocks access to your entire home subnet.

### 3. Single-Port Multiplexing — Share Public Port 443 Across L4Tunnel, S5Tunnel, and Websites via Nginx `stream` SNI

Because both `S5Tunnel Server` and `L4Tunnel Server` run over standard TLS and their clients automatically send TLS SNI when configured with domain names, **you can multiplex the `L4Tunnel` control channel, the `S5Tunnel` entry point, and your regular HTTPS websites onto the single public port `443` using Nginx's Layer-4 `stream` module and `ssl_preread`**—no need to open `3007` or `3017` on your public firewall:

1. **Server Setup** (loopback-only listeners; firewall only exposes port `443`):
   - **Home `S5Tunnel Server` (`s5ts.ini`)**: `bind_addr = 127.0.0.1`, `bind_port = 3017`
   - **Public VPS `L4Tunnel Server` (`l4ts.ini`)** (when paired with L4Tunnel behind CGNAT): `bind_addr = 127.0.0.1`, `bind_port = 3007` (with home `L4Tunnel Client` forwarding local `3017` to port `3017` on the VPS)
2. **Public Nginx Configuration (top-level `stream` block in `nginx.conf`)**:
   ```nginx
   stream {
       map $ssl_preread_server_name $backend_name {
           # Dedicated domain for L4Tunnel Server (only needed when using L4Tunnel)
           l4t.yourdomain.com    l4tunnel_server;
           # Dedicated domain for S5Tunnel Server
           s5t.yourdomain.com    s5tunnel_server;
           # All other domains -> route to local Nginx Layer-7 HTTPS
           default               web_backend;
       }

       upstream l4tunnel_server {
           server 127.0.0.1:3007;
       }

       upstream s5tunnel_server {
           server 127.0.0.1:3017;
       }

       upstream web_backend {
           server 127.0.0.1:8443; # Local Nginx https server
       }

       server {
           listen 443;
           ssl_preread on; # Inspect SNI without terminating TLS
           proxy_pass $backend_name;
       }
   }
   ```
   *(If your home network has a public IP running `S5Tunnel Server` directly, simply omit `l4t.yourdomain.com` and `l4tunnel_server`.)*
3. **Client Configurations (both connect via port `443` using dedicated domain names)**:
   - **Home `L4Tunnel Client` (`l4tc.ini`)**:
     ```ini
     [common]
     server_addr = l4t.yourdomain.com
     server_port = 443
     token = your_strong_l4t_token

     [s5tunnel]
     local_ip = 127.0.0.1
     local_port = 3017
     remote_port = 3017
     ```
   - **Laptop `S5Tunnel Client` (`s5tc.ini`)**:
     ```ini
     [common]
     server_addr = s5t.yourdomain.com
     server_port = 443
     token = your_strong_s5t_token
     local_addr = 127.0.0.1
     local_port = 1080
     ```

### 4. Branch Office Unidirectional Intranet Access — Linux / OpenWrt Bypass Gateway for HQ ERP / OA

For small companies or remote branch offices, you do **not** need heavy bidirectional Layer-3 site-to-site VPNs, commercial SD-WAN appliances, or VPN software on every employee workstation. Deploy a single `S5Tunnel Server` at headquarters and place one Linux host or OpenWrt router as a bypass gateway on the branch LAN so the whole branch can securely reach HQ ERP, OA, finance, or internal code repositories:

```text
Branch Devices (192.168.10.x) ─► Branch Bypass Gateway (S5Tunnel Client :1081) ══TLS══► HQ S5Tunnel Server (:3017) ─► HQ ERP/OA (10.10.0.0/16)
      └─ Regular internet traffic ──────────────────────────────────────────────────────────────────────► Direct via branch WAN
```

1. **HQ `S5Tunnel Server` (`s5ts.ini`)** (deployed at HQ public entry, or behind `L4Tunnel` / Nginx port-443 SNI):
   ```ini
   [common]
   bind_addr = 0.0.0.0
   bind_port = 3017
   token = your_strong_s5t_token
   ```
2. **Branch Bypass Gateway `S5Tunnel Client` (`s5tc.ini`)** (`redir_addr` must be `0.0.0.0`):
   ```ini
   [common]
   server_addr = hq.yourcompany.com
   server_port = 3017
   token = your_strong_s5t_token
   redir_addr = 0.0.0.0
   redir_port = 1081
   ```
3. **Route Only HQ Private Subnets (`subnet` mode)**:
   - Set gateway split mode to **`subnet`** and list only HQ subnets (e.g., `10.10.0.0/16`). Everyday internet traffic stays direct on the branch WAN without consuming HQ bandwidth, and HQ never routes into the branch LAN.
   - If HQ ERP / OA uses private internal domains (e.g., `erp.corp.local`), enable **DNS2SOCKS** in the OpenWrt plugin pointing to HQ internal DNS (e.g., `10.10.0.53:53`), and forward only that domain to `127.0.0.1#5335` in `DHCP/DNS`.

For full network topology, kernel tuning, firewall rules, and LuCI plugin installation details, see:
- Linux Bypass Gateway Guide: [docs/gateway.md](docs/gateway.md)
- OpenWrt / LuCI Plugin Guide: [docs/openwrt.md](docs/openwrt.md)

---

## Configuration

### S5Tunnel Server ([conf/s5ts.ini](conf/s5ts.ini))

```ini
[common]
bind_addr = 0.0.0.0
bind_port = 3017
token = 12345678
# tls_cert_file = ./server.crt
# tls_key_file = ./server.key
```

### S5Tunnel Client ([conf/s5tc.ini](conf/s5tc.ini))

```ini
[common]
server_addr = 127.0.0.1
server_port = 3017
token = 12345678
# tls_verify = true
local_addr = 127.0.0.1
local_port = 1080
# Linux transparent proxy (iptables/nftables REDIRECT, Linux only)
# redir_addr = 0.0.0.0
# redir_port = 1081

# Static local port forwarding (optional; omit server to auto-route by online server rules and priority)
# [forward.mysql]
# local_addr = 127.0.0.1
# local_port = 13306
# remote_addr = 192.168.1.100
# remote_port = 3306
# server = default
```

### PAC Rules ([conf/pac.ini](conf/pac.ini))

`pac.ini` uses a simple sectioned format and can be placed beside `s5ts.ini` on the server (fetched once on startup) and/or beside `s5tc.ini` on the client:
- `[default]`: Optional `action = direct` (default) or `action = proxy` for unmatched hosts (client-only).
- `[proxy]`: One entry per line (IPv4, IPv4 CIDR, or domain suffix) routed through S5Tunnel.
- `[direct]`: One entry per line routed directly, taking priority over `[proxy]` on the same side (local rules take priority over server rules).
- Local client endpoints: `/pac` (merged server + local), `/pac/local` (local only), `/pac/server` (server only).

---

## Build

Pure Go standard library implementation with zero third-party dependencies:

### 1. Direct Go Build (Recommended, Cross-Platform)

```bash
go build -o s5ts ./cmd/s5ts
go build -o s5tc ./cmd/s5tc
# Windows windowless system tray client
GOOS=windows GOARCH=amd64 go build -ldflags "-s -w -H=windowsgui" -o s5tc-gui.exe ./cmd/s5tc-gui
```

### 2. Using Makefile

```bash
# Local build
make

# Cross-compile and package all platforms (including Linux gateway scripts and OpenWrt .ipk packages)
make release

# Build OpenWrt LuCI .ipk packages only (x86_64 / aarch64_generic / mipsel_24kc)
make openwrt
```

### 3. Local Docker Build

```bash
docker build -f docker/Dockerfile.server -t s5ts .
docker build -f docker/Dockerfile.client -t s5tc .
```

---

## License

S5Tunnel is licensed under the MIT License. See [LICENSE](LICENSE) for details.
