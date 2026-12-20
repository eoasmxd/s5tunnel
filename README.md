# S5Tunnel

English | [简体中文](README.zh.md)

S5Tunnel is a lightweight encrypted proxy tunnel built purely with the Go standard library and zero third-party dependencies, designed for secure access to private networks **without exposing internal IPs or service ports to the internet**.

Expose a single TLS-encrypted and Token-authenticated `S5Tunnel Server` entry point, then reach private services directly by internal IP or hostname via proxy or `PAC`.

---

## Use Cases

1. **Home Network Access**: Remotely access home NAS, router, or smart home panels without exposing login pages publicly.
2. **Office & Lab Intranet Access**: Reach internal Git servers, dashboards, databases, or test environments behind one encrypted entry point.
3. **Branch Office Unidirectional Access**: Place a Linux host or OpenWrt router as a bypass gateway in a branch office so LAN devices can access HQ intranet resources with zero per-device client setup.

---

## Key Features

- **Zero Internal Port Exposure**: Expose a single encrypted entry point publicly without revealing internal IPs or service ports.
- **Standard TLS & Access Control**: End-to-end standard TLS encryption with dynamic Token authentication to reject unauthorized probes.
- **Port SNI Multiplexing**: Share one port across the tunnel and local websites by TLS SNI.
- **Single-Port Mixed Proxy & PAC Routing**: Provide SOCKS5, HTTP/HTTPS proxy, and PAC auto-configuration on one local port.
- **Multi-Server Support**: Configure multiple server nodes with automatic routing by rules and priority.
- **Static Local Port Forwarding**: Map remote internal ports to fixed local ports for clients without proxy support.
- **Transparent Bypass Gateway & OpenWrt Plugin**: Includes Linux bypass gateway scripts and an OpenWrt LuCI plugin with zero per-device client setup.
- **Lightweight Cross-Platform**: Pure Go standard library with zero dependencies for Linux, Windows, macOS, Docker, and a Windows tray app.

---

## Quick Start

S5Tunnel includes three binaries: **S5Tunnel Server** (`s5ts`), **S5Tunnel Client** (`s5tc`), and the Windows tray app **S5Tunnel GUI** (`s5tc-gui.exe`).

### 1. S5Tunnel Server

Create `s5ts.ini` (see [conf/s5ts.ini](conf/s5ts.ini) for all options):

```ini
[common]
bind_addr = 0.0.0.0
bind_port = 3017
# bind_sni = s5t.yourdomain.com     # Optional: server SNI
token = your_secure_token
# tls_cert_file = ./server.crt      # Optional: custom TLS cert; auto-generates self-signed if unset
# tls_key_file = ./server.key

# Optional: static SNI forwarding on the same listen port; bind_addr/bind_port here are ignored
# [forward.web]
# bind_sni = www.example.com
# target_addr = 127.0.0.1
# target_port = 8443
```

Run:

```bash
./s5ts -c ./s5ts.ini
```

### 2. S5Tunnel Client

Create `s5tc.ini` (see [conf/s5tc.ini](conf/s5tc.ini) for all options):

```ini
[common]
server_addr = home.yourdomain.com
server_port = 3017
# server_sni = s5t.yourdomain.com   # Optional: TLS SNI, defaults to server_addr
token = your_secure_token
# tls_verify = true                 # Optional: verify server cert, default false
local_addr = 127.0.0.1
local_port = 1080

# Optional: multiple server nodes routed by rules and priority
# [server.office]
# server_addr = office.example.com
# server_port = 443
# token = office_token
# priority = 20

# Optional: static local port forwarding
# [forward.mysql]
# local_addr = 127.0.0.1
# local_port = 13306
# remote_addr = 192.168.1.100
# remote_port = 3306
```

- **CLI**: Run `./s5tc -c ./s5tc.ini` to expose SOCKS4/SOCKS5, HTTP/HTTPS proxy, and PAC endpoints `http://127.0.0.1:1080/pac`, `/pac/local`, and `/pac/server` on the same port.
- **Windows Tray**: Place `s5tc-gui.exe` alongside `s5tc.ini`, double-click to launch, and right-click the tray icon to switch modes or manage servers.
- **PAC Rules**: Place `pac.ini` beside the server and/or client config (see [conf/pac.ini](conf/pac.ini)). Supports `[default]`, `[proxy]`, and `[direct]`; local rules take precedence over server rules, and updates take effect automatically upon file change or server recovery.

### 3. Docker Deployment

Container images use `/etc/s5tunnel/` as the default configuration directory:

```bash
# Server
docker run -d --name s5ts --restart always --network host \
  -v /path/to/conf:/etc/s5tunnel \
  ghcr.io/eoasmxd/s5ts:latest

# Client
docker run -d --name s5tc --restart always --network host \
  -v /path/to/conf:/etc/s5tunnel \
  ghcr.io/eoasmxd/s5tc:latest
```

---

## Best Practices

### 1. Access Home LAN with a Public IP

When your home network has a public IPv4 or IPv6 address, only open the single `S5Tunnel Server` port on your router.

1. Start `S5Tunnel Server` at home and `S5Tunnel Client` on your laptop following Quick Start.
2. Place `pac.ini` beside the server or client config with your home subnets and domains:
   ```ini
   [proxy]
   192.168.1.0/24
   home.arpa
   lan

   [direct]
   # Optional: exclude conflicting IPs when on another LAN using the same subnet
   # 192.168.1.1
   ```
3. **Enable PAC Mode**: `s5tc-gui.exe` uses PAC Mode by default on Windows; on macOS/Linux, point automatic proxy configuration to `http://127.0.0.1:1080/pac`. PAC Mode is recommended over Global Mode because it saves home upload bandwidth and avoids Windows Global Mode bypassing private IP ranges.

### 2. Access Home LAN Without a Public IP via [L4Tunnel](https://github.com/eoasmxd/l4tunnel)

Behind CGNAT, bind `S5Tunnel Server` to loopback at home and expose only that single encrypted port through `L4Tunnel` on a public VPS:

1. Bind home `s5ts.ini` to loopback:
   ```ini
   [common]
   bind_addr = 127.0.0.1
   bind_port = 3017
   token = your_strong_s5t_token
   ```
2. Run `L4Tunnel Server` on the VPS (for example port `3007`), and add a single forward in home `l4tc.ini`:
   ```ini
   [s5tunnel]
   local_ip = 127.0.0.1
   local_port = 3017
   remote_port = 3017
   ```
3. Point your laptop `s5tc.ini` to port `3017` on the VPS with the same `pac.ini` as above.

### 3. Single-Port SNI Multiplexing

Share a single port across multiple services by TLS SNI, supporting multiple hostnames and at most one non-SNI fallback. The examples below use port `443`:

1. **With a Public IP**
   - Configure `s5ts.ini` on `443` with `bind_sni`, and optionally add `[forward.*]` to pass unmatched traffic to a local site:
     ```ini
     [common]
     bind_addr = 0.0.0.0
     bind_port = 443
     bind_sni = s5t.yourdomain.com
     token = your_strong_s5t_token

     [forward.web]
     target_addr = 127.0.0.1
     target_port = 8443
     ```
     When `bind_sni` is omitted, `S5Tunnel Server` acts as the fallback and can still coexist with named `[forward.*]` rules.
   - Connect `s5tc.ini` to `443`; set `server_sni` explicitly when connecting by IP or an unregistered hostname.

2. **Without a Public IP (with L4Tunnel)**
   - Run `L4Tunnel Server` on public VPS port `443` with `bind_sni = l4t.yourdomain.com`, adding `[forward.web]` if you also host a local site;
   - Run home `S5Tunnel Server` on `127.0.0.1:3017`, and configure home `L4Tunnel Client` to connect to `443` with `remote_port = 443` and `remote_sni = s5t.yourdomain.com`;
   - Connect your laptop `S5Tunnel Client` to `s5t.yourdomain.com:443`.

3. **Using with Nginx (Optional)**
   - If port `443` is already managed by Nginx, run `S5Tunnel Server` or `L4Tunnel Server` on a loopback port, enable `ssl_preread` in Nginx `stream` to pass traffic by hostname, and connect clients to public `443`.

### 4. Branch Office Unidirectional Intranet Access

Deploy a Linux host or OpenWrt router as a bypass gateway at a branch office so LAN devices can reach HQ intranet resources without installing client software:

```text
Branch Devices ─► Branch Bypass Gateway (S5Tunnel Client :1081) ══TLS══► HQ S5Tunnel Server (:3017) ─► HQ Intranet
   └─ Regular internet traffic ──────────────────────────────────────────────────────────────────────► Direct via branch WAN
```

- Set `redir_addr = 0.0.0.0` and `redir_port = 1081` in the branch `s5tc.ini`, choose `subnet` mode, and list only HQ subnets so everyday internet traffic stays direct;
- For private HQ domain names, enable DNS2SOCKS in the OpenWrt plugin pointing to HQ internal DNS.

See [Linux Bypass Gateway Guide](docs/gateway.md) and [OpenWrt / LuCI Plugin Guide](docs/openwrt.md) for full setup details.

---

## Build

### 1. Direct Go Build

```bash
go build -ldflags "-s -w" -o bin/s5ts ./cmd/s5ts
go build -ldflags "-s -w" -o bin/s5tc ./cmd/s5tc
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -ldflags "-s -w -H=windowsgui" -o bin/s5tc-gui.exe ./cmd/s5tc-gui
```

### 2. Using Makefile

```bash
make          # Build server and client locally
make gui      # Build Windows system tray client
make release  # Cross-compile and package for all platforms
make openwrt  # Build OpenWrt LuCI .ipk packages only
```

### 3. Local Docker Build

```bash
docker build -f docker/Dockerfile.server -t s5ts .
docker build -f docker/Dockerfile.client -t s5tc .
```

---

## License

S5Tunnel is licensed under the MIT License. See [LICENSE](LICENSE) for details.
