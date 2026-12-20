# S5Tunnel

[English](README.md) | 简体中文

S5Tunnel 是一个零第三方依赖、纯 Go 标准库实现的轻量级加密代理隧道工具，用于在**不向公网暴露内网 IP 与业务端口**的前提下安全访问私有内网资源。

只需对外保留一个经 TLS 加密与 Token 认证的 `S5Tunnel Server` 入口，即可在客户端通过代理或 `PAC` 按原生内网 IP 和域名直接访问内网服务。

---

## 适用场景

1. **家庭内网安全访问**：远程访问家中 NAS、软路由或智能家居后台，无需将登录页面直接暴露到公网。
2. **办公与实验室私网接入**：通过统一加密入口访问内网代码仓库、构建面板、数据库或测试环境。
3. **分支机构单向内网接入**：在分支办公室部署一台 Linux 主机或 OpenWrt 路由器作为旁路网关，办公终端无需安装任何客户端即可单向访问总部内网资源。

---

## 核心特性

- **零内网端口暴露**：对外仅开放单一加密入口，不暴露内网 IP 与业务端口。
- **标准 TLS 与访问控制**：全链路标准 TLS 加密与 Token 动态认证，拒绝未授权探测。
- **端口 SNI 复用**：支持在同一端口按 TLS SNI 共存隧道与本机站点。
- **单端口混合代理与 PAC 分流**：同一本地端口提供 SOCKS5、HTTP/HTTPS 代理及 PAC 自动分流。
- **多服务端节点**：支持配置多个服务端节点，按规则与优先级自动选路。
- **静态本地端口转发**：将远端内网端口映射为本机固定端口，兼容不支持代理的客户端。
- **透明旁路网关与 OpenWrt 插件**：提供 Linux 旁路网关脚本与 OpenWrt LuCI 插件，无需终端安装客户端。
- **轻量跨平台**：纯 Go 标准库零依赖，支持 Linux、Windows、macOS、Docker 及 Windows 托盘程序。

---

## 快速使用

S5Tunnel 包含三个程序：**S5Tunnel Server**（`s5ts`）、**S5Tunnel Client**（`s5tc`）以及 Windows 托盘程序 **S5Tunnel GUI**（`s5tc-gui.exe`）。

### 1. S5Tunnel Server

编写 `s5ts.ini`，完整选项见 [conf/s5ts.ini](conf/s5ts.ini)：

```ini
[common]
bind_addr = 0.0.0.0
bind_port = 3017
# bind_sni = s5t.yourdomain.com     # 可选：服务端 SNI
token = your_secure_token
# tls_cert_file = ./server.crt      # 可选：自定义 TLS 证书，未配则自动生成自签证书
# tls_key_file = ./server.key

# 可选：同端口静态 SNI 转发，不支持单独指定 bind_addr/bind_port
# [forward.web]
# bind_sni = www.example.com
# target_addr = 127.0.0.1
# target_port = 8443
```

启动服务端：

```bash
./s5ts -c ./s5ts.ini
```

### 2. S5Tunnel Client

编写 `s5tc.ini`，完整选项见 [conf/s5tc.ini](conf/s5tc.ini)：

```ini
[common]
server_addr = home.yourdomain.com
server_port = 3017
# server_sni = s5t.yourdomain.com   # 可选：TLS 握手 SNI，留空跟随 server_addr
token = your_secure_token
# tls_verify = true                 # 可选：校验证书，默认 false
local_addr = 127.0.0.1
local_port = 1080

# 可选：多服务端节点，可按规则与优先级自动选路
# [server.office]
# server_addr = office.example.com
# server_port = 443
# token = office_token
# priority = 20

# 可选：静态本地端口转发
# [forward.mysql]
# local_addr = 127.0.0.1
# local_port = 13306
# remote_addr = 192.168.1.100
# remote_port = 3306
```

- **命令行**：执行 `./s5tc -c ./s5tc.ini`，同一端口提供 SOCKS4/SOCKS5、HTTP/HTTPS 代理及 PAC 地址 `http://127.0.0.1:1080/pac`、`/pac/local`、`/pac/server`。
- **Windows 托盘**：将 `s5tc-gui.exe` 与 `s5tc.ini` 放在同一目录双击运行，右键托盘图标即可切换模式与管理节点。
- **PAC 分流规则**：可在服务端和/或客户端配置目录放置 `pac.ini`，示例见 [conf/pac.ini](conf/pac.ini)。支持 `[default]`、`[proxy]`、`[direct]` 三段，本地规则优先于服务端规则，且离线节点恢复或本地文件更新后可自动同步生效。

### 3. Docker 部署

服务端与客户端均提供容器镜像，容器内约定配置目录为 `/etc/s5tunnel/`：

```bash
# 服务端
docker run -d --name s5ts --restart always --network host \
  -v /path/to/conf:/etc/s5tunnel \
  ghcr.io/eoasmxd/s5ts:latest

# 客户端
docker run -d --name s5tc --restart always --network host \
  -v /path/to/conf:/etc/s5tunnel \
  ghcr.io/eoasmxd/s5tc:latest
```

---

## 最佳实践

### 1. 有公网 IP 访问家庭内网

家庭宽带拥有公网 IP 或 IPv6 时，路由器上仅开放 `S5Tunnel Server` 这一个端口即可，内网业务端口无需对外映射。

1. 参照“快速使用”启动家中 `S5Tunnel Server` 与随身电脑 `S5Tunnel Client`。
2. 在服务端或客户端配置目录放置 `pac.ini`，填入家中内网网段与域名：
   ```ini
   [proxy]
   192.168.1.0/24
   home.arpa
   lan

   [direct]
   # 可选：当前所在外部局域网网段冲突时排除指定 IP
   # 192.168.1.1
   ```
3. **电脑端启用 PAC 模式**：Windows 双击 `s5tc-gui.exe` 默认即为 PAC 模式；macOS/Linux 在系统网络设置中将自动代理地址设为 `http://127.0.0.1:1080/pac`。推荐使用 PAC 模式而非全局模式，既节省家中上行带宽，也可避免 Windows 全局模式默认绕过内网 IP 导致无法访问。

### 2. 无公网 IP 配合 [L4Tunnel](https://github.com/eoasmxd/l4tunnel) 访问内网

处于运营商大内网时，只需让家中 `S5Tunnel Server` 监听回环地址，再用 `L4Tunnel` 将这唯一加密端口映射到公网 VPS：

1. 家中 `s5ts.ini` 改为仅监听本机回环：
   ```ini
   [common]
   bind_addr = 127.0.0.1
   bind_port = 3017
   token = your_strong_s5t_token
   ```
2. 在公网 VPS 启动 `L4Tunnel Server` 监听控制端口如 `3007`，家中 `L4Tunnel Client` 仅配置一条转发：
   ```ini
   [s5tunnel]
   local_ip = 127.0.0.1
   local_port = 3017
   remote_port = 3017
   ```
3. 随身电脑 `s5tc.ini` 指向公网 VPS 的 `3017` 端口并配合实践 1 的 `pac.ini` 使用即可。

### 3. 单端口 SNI 复用

支持在同一端口按 TLS SNI 复用多种服务，可配置多个域名与至多一个无 SNI 兜底，以下以 `443` 端口为例：

1. **有公网 IP 直接复用**
   - 服务端 `s5ts.ini` 监听 `443` 并指定 `bind_sni`，可选用 `[forward.*]` 将未匹配流量兜底转给本机站点：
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
     留空 `bind_sni` 时 `S5Tunnel Server` 作为兜底，仍可搭配带 `bind_sni` 的 `[forward.*]` 规则使用。
   - 客户端 `s5tc.ini` 连接 `443`；若通过 IP 或未注册域名连接，可显式设置 `server_sni`。

2. **无公网 IP 配合 L4Tunnel 复用**
   - 公网 VPS 的 `L4Tunnel Server` 监听 `443` 并设置 `bind_sni = l4t.yourdomain.com`，如需托管本机站点再添加 `[forward.web]` 兜底；
   - 家中 `s5ts.ini` 监听 `127.0.0.1:3017`，家中 `L4Tunnel Client` 连接公网 `443` 并设置 `remote_port = 443`、`remote_sni = s5t.yourdomain.com`；
   - 随身电脑 `S5Tunnel Client` 连接 `s5t.yourdomain.com:443` 即可。

3. **配合 Nginx 使用（可选）**
   - 若公网 `443` 已由 Nginx 托管，将 `S5Tunnel Server` 或 `L4Tunnel Server` 设为监听本地回环端口，在 Nginx `stream` 中开启 `ssl_preread` 按域名透传至对应端口，客户端仍连接公网 `443`。

### 4. 分支机构单向内网接入

在分支办公室部署一台 Linux 主机或 OpenWrt 路由器作为旁路网关，即可让分支全员无客户端单向访问总部内网：

```text
分支终端 ─► 分支旁路网关 (S5Tunnel Client :1081) ══TLS══► 总部 S5Tunnel Server (:3017) ─► 总部内网
   └─ 日常公网流量 ───────────────────────────────────────────────────────────────────► 分支宽带直连
```

- 分支旁路网关 `s5tc.ini` 配置 `redir_addr = 0.0.0.0`、`redir_port = 1081`，分流模式选 `subnet` 并仅填总部网段，日常外网流量不占用总部宽带；
- 如需解析总部内部私有域名，可在 OpenWrt 插件启用 DNS2SOCKS 指向总部内网 DNS。

详细部署与防火墙配置请参见：[Linux 旁路网关指南](docs/gateway.zh.md)、[OpenWrt / LuCI 插件指南](docs/openwrt.zh.md)。

---

## 构建与编译

### 1. 原生 Go 编译

```bash
go build -ldflags "-s -w" -o bin/s5ts ./cmd/s5ts
go build -ldflags "-s -w" -o bin/s5tc ./cmd/s5tc
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -ldflags "-s -w -H=windowsgui" -o bin/s5tc-gui.exe ./cmd/s5tc-gui
```

### 2. 使用 Makefile

```bash
make          # 本地编译服务端与客户端
make gui      # 编译 Windows 托盘客户端
make release  # 全平台交叉编译与打包
make openwrt  # 仅编译打包 OpenWrt LuCI 插件
```

### 3. 本地构建 Docker 镜像

```bash
docker build -f docker/Dockerfile.server -t s5ts .
docker build -f docker/Dockerfile.client -t s5tc .
```

---

## 开源协议

本项目采用 MIT License 协议开源，详见 [LICENSE](LICENSE)。
