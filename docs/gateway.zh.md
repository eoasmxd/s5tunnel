# Linux 旁路透明代理网关部署指南

[English](gateway.md) | 简体中文 · [返回项目主页](../README.zh.md)

在局域网内放置一台单网口标准 Linux 主机（支持除 `linux/386` 外的常见架构），运行 `S5Tunnel Client` 并配合发布包 `gateway/` 目录中的脚本，即可作为透明代理旁路网关。该方案专注于**分支机构到总部的单向内网访问**：终端无需安装客户端，日常公网流量直接从本地宽带出网，总部侧不会反向路由进入分支局域网。

---

## 一、示例拓扑与流量路径

以下示例以单网口 `eth0` 为例，请按实际网卡名替换：

- **分支局域网段**：`192.168.10.0/24`
- **分支主路由**：`192.168.10.1`（继续负责拨号、DHCP 与无线 AP）
- **Linux 旁路网关**：`192.168.10.2`（静态 IP，默认网关指向 `192.168.10.1`）
- **总部 `S5Tunnel Server`**：`hq.yourcompany.com:3017`
- **总部内网网段**：`10.10.0.0/16`

```mermaid
flowchart LR
    Client["分支终端 (网关 192.168.10.2)"] -->|"目标网段新建 TCP (SYN)"| Redir["PREROUTING REDIRECT :1081"]
    Redir --> S5TC["S5Tunnel Client 透明代理"]
    S5TC -->|"TLS 加密隧道"| Router["分支主路由 192.168.10.1"]
    Router --> S5TS["总部 S5Tunnel Server -> 总部内网 (10.10.0.0/16)"]

    Client -->|"目标网段 UDP 443 (QUIC)"| Reject["FORWARD REJECT (port-unreachable)"]
    Reject -.->|"快速回退 TCP 443"| Redir

    Client -->|"直连流量与入站回包"| Fwd["FORWARD 转发"]
    Fwd --> Router
    Router --> Direct["本地宽带直连"]
```

- **代理 TCP 流量**：仅重定向新建连接（`SYN` 首包）至 `1081`，放行非 `SYN` 包以避免影响已有连接与内网服务器对外回包。
- **QUIC 流量**：默认对代理目标的 `UDP 443` 返回 `ICMP Port Unreachable`，促使客户端快速回退到 TCP 443 走隧道。
- **直连流量**：经旁路机转发给主路由出网，默认不做 `MASQUERADE`，保留真实终端源 IP 并避免破坏主路由端口映射。

---

## 二、前置条件

1. **固定静态 IP**：旁路机必须使用静态 IP（如 `192.168.10.2/24`），默认网关指向主路由 `192.168.10.1`，切勿通过 DHCP 获取到指向自身的网关租约。
2. **内核参数**：旁路机需要开启 `net.ipv4.ip_forward = 1` 并关闭 `net.ipv4.conf.*.send_redirects`（否则同网段下会不断向终端发 ICMP 重定向）。**使用下文一键脚本 `s5t-gw.sh` 时会自动设置并在 `stop` 时还原**，无需提前手工持久化；仅手工配置防火墙时才需自行写入 `/etc/sysctl.d/`。

---

## 三、安装与一键部署

### 1. 安装二进制与网关脚本

从发布页下载对应架构的 `s5t_<version>_linux_<arch>.tar.gz` 并部署：

```bash
tar -zxf s5t_*_linux_amd64.tar.gz
install -m 755 s5t_*_linux_amd64/s5tc /usr/local/bin/s5tc
mkdir -p /etc/s5tunnel
chmod 700 /etc/s5tunnel
cp s5t_*_linux_amd64/gateway/* /etc/s5tunnel/
chmod 755 /etc/s5tunnel/*.sh
```

`gateway/` 目录包含 `gateway.conf`（网关参数）、`s5t-gw.sh`（标准 Linux 一键启停脚本）、`s5t-gw-openwrt.sh`（无 LuCI 的 OpenWrt 命令行脚本）、`s5t-pac.sh`（`pac.ini` 解析）和 `s5t-fw.sh`（自动适配 `nftables` / `iptables + ipset`）。

### 2. 配置 `S5Tunnel Client`

写入 `/etc/s5tunnel/s5tc.ini` 并收紧权限：

```ini
[common]
server_addr = hq.yourcompany.com
server_port = 3017
# server_sni = s5t.example.com     # 可选：TLS 握手 SNI
token = your_token_here
# tls_verify = true                # 可选：校验证书

# 可选：局域网混合代理，不需要可设 local_port = 0 或删除
local_addr = 0.0.0.0
local_port = 1080

# redir_addr 必须为 0.0.0.0，切勿绑定 127.0.0.1
redir_addr = 0.0.0.0
redir_port = 1081
```

```bash
chmod 600 /etc/s5tunnel/s5tc.ini
```

`REDIRECT` 会将局域网入站包目标改写为入站网卡 IP 而非回环地址，因此 `redir_addr` 必须为 `0.0.0.0`。

启动 `S5Tunnel Client`：

```bash
/usr/local/bin/s5tc -c /etc/s5tunnel/s5tc.ini
```

若使用 Docker 运行，必须添加 `--network host` 并挂载 `/etc/s5tunnel`；同时注意网关脚本仍需在宿主机执行，且 Docker 默认会将宿主机 `FORWARD` 策略改为 `DROP`，需按第六节放行内网转发。

### 3. 配置并启用旁路网关脚本

编辑 `/etc/s5tunnel/gateway.conf`（分支接入总部推荐使用 `subnet` 模式，仅代理总部网段）：

```ini
S5TC_CONF="/etc/s5tunnel/s5tc.ini"
MODE="subnet"
EXTRA_PROXY="10.10.0.0/16"
# LAN_IF 留空自动探测默认网卡，也可手动指定如 LAN_IF="eth0"
LAN_IF=""
```

启停与查看状态：

```bash
/etc/s5tunnel/s5t-gw.sh start
/etc/s5tunnel/s5t-gw.sh status
/etc/s5tunnel/s5t-gw.sh stop
```

---

## 四、防火墙与路由原则

若需自行集成到现有防火墙，可遵循以下原则，完整规则实现直接参考 [gateway/linux/s5t-fw.sh](../gateway/linux/s5t-fw.sh)：

- **分流模式**：`subnet` 模式仅代理指定目标网段，不自动绕过全部 RFC1918 私网段，避免误挡总部内网；`global` 模式代理除绕过列表外的全部 IPv4 流量。
- **防环路绕过**：脚本会自动提取 `s5tc.ini` 中 `[common]` 及所有 `[server.*]` 的 `server_addr` 解析为 IPv4 并加入绕过集合，同时绕过协议保留段与 `255.255.255.255/32`。
- **独立管理隔离**：使用独立的 `table ip s5tunnel`（`nftables`）或自定义链（`iptables`）与集合，停止时可彻底清理而不影响宿主机原有规则。
- **默认保守策略**：本机代理（`OUTPUT`）与 `MASQUERADE` 默认均关闭；仅在确认宿主机存在丢弃异步直连包的状态防火墙时才按需开启 `MASQUERADE`。

---

## 五、DNS 与终端接入

### 1. DNS 配置
- **直接沿用（最简）**：终端网关指向 `192.168.10.2`，DNS 保留主路由 `192.168.10.1` 或公共 DNS，查询包经旁路机正常直连转发。
- **统一网关与 DNS / 解析总部私有域**：可在旁路机部署纯转发缓存 `dnsmasq`（禁用 DHCP 避免冲突），如需解析总部私有域名则搭配 `dns2socks` 通过本地 `1080` 代理转发至总部内网 DNS。

### 2. 终端接入
1. **单机验证**：先选一台电脑手动将网关设为 `192.168.10.2`、DNS 设为 `192.168.10.1`，确认可访问总部内网且日常上网仍走分支本地出口。
2. **全网生效**：在分支主路由 DHCP 设置中将下发的默认网关改为 `192.168.10.2`，终端重连网络即可生效。切勿修改主路由自身 LAN/WAN 配置，也勿将旁路机改为 DHCP。

---

## 六、验收与常见排查

常用检查命令：

```bash
ss -tulnp | grep 1081               # 确认监听在 0.0.0.0 或 *
/etc/s5tunnel/s5t-gw.sh status      # 查看内核参数与防火墙规则命中
```

常见问题：

1. **Docker 共存导致直连断网**：Docker 会把 `filter` 表 `FORWARD` 默认策略改为 `DROP`。需放行 `eth0` 入站转发与 `RELATED,ESTABLISHED` 回包，并确保 QUIC `REJECT` 规则位于 `ACCEPT` 之前。
2. **`ufw` / `firewalld` 拦截**：状态防火墙会拦截 `1081/tcp` 入站或将异步直连包判为 `INVALID` 丢弃。建议关闭常规状态防火墙，或明确放行转发与 `1081/tcp` 入站，确需保留时再开启 `MASQUERADE=1`。
3. **服务端使用域名或 DDNS**：防火墙绕过集合仅匹配 IPv4；服务端 IP 变化后需重新执行脚本刷新规则，开启 `SELF_PROXY=1` 前须确保域名可正常解析。
4. **原生 IPv6 绕过**：透明代理仅作用于 IPv4，若双栈终端优先走公网 IPv6 直连主路由，需按需在主路由调整 IPv6 下发策略。
5. **端口暴露安全**：切勿在主路由上将 `1080` 或 `1081` 端口映射到公网。
