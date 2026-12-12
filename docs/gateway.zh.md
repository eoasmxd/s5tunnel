# Linux 旁路透明代理网关部署指南（轻量单向 SD-WAN）

[English](gateway.md) | 简体中文 · [返回项目主页](../README.zh.md)

只要在分支机构或家庭局域网内放置一台**标准 Linux 主机**（Debian / Ubuntu / Armbian / 树莓派 / PVE 虚拟机或 LXC 容器，单网口即可，支持 `amd64`、`arm64`、`arm` 等非 `386` 架构），运行 `s5tunnel` 提供的静态二进制 `s5tc` 并配合内核路由参数与系统防火墙规则（或直接使用发布包中 `gateway/` 目录提供的现成脚本），即可改造为局域网透明代理旁路网关。

与传统双向三层组网不同，本方案专注于**单向内网访问（分支机构 → 总部）**：分支侧全员终端无需安装任何客户端即可按私有 IP 访问总部 ERP、OA、Git 等系统，同时分支其余日常公网流量直接从本地宽带出网，总部侧也无法主动路由进入分支局域网。

---

## 一、适用场景与网络拓扑

### 1.1 示例网络规划（分支机构 → 总部内网）
本文示例采用最常见的企业分支 / 办公单臂旁路拓扑（单网口 `eth0`，请按实际网卡名如 `ens18`、`enp1s0`、`end0` 替换）：

- **分支局域网网段**：`192.168.10.0/24`
- **分支主路由器**：`192.168.10.1`（继续负责宽带拨号、DHCP 分配 IP、无线 AP 等全部基础职责，**无需刷机**）
- **分支 Linux 旁路网关**：`192.168.10.2`（静态 IP，默认网关指向主路由 `192.168.10.1`）
- **总部 `S5Tunnel Server` 入口**：`203.0.113.10:3017`（示例公网 IP 与端口，也可使用域名）
- **总部私有内网段（ERP / OA / Git）**：`10.10.0.0/16`

### 1.2 三类流量路径

```mermaid
flowchart LR
    Client["分支终端 (默认网关 192.168.10.2)"] -->|"新建 TCP 目标流量 (SYN)"| Redir["旁路 PREROUTING REDIRECT :1081"]
    Redir --> S5TC["S5Tunnel Client 透明代理"]
    S5TC -->|"TLS 加密隧道"| Router["分支主路由 192.168.10.1"]
    Router --> S5TS["总部 S5Tunnel Server -> 总部 ERP/OA (10.10.0.0/16)"]

    Client -->|"UDP 443 QUIC 代理目标"| Reject["旁路 FORWARD REJECT (port-unreachable)"]
    Reject -.->|"终端毫秒级回退 TCP 443"| Redir

    Client -->|"直连流量（日常上网 / 其他 UDP / 入站回包）"| Fwd["旁路 FORWARD 转发"]
    Fwd --> Router
    Router --> Direct["本地宽带直连"]
```

- **代理 TCP 流量**：仅对新建 TCP 连接（`SYN` 首包）经旁路机 `PREROUTING` 重定向至 `S5Tunnel Client` 透明代理端口（`1081`），放行非 `SYN` 包（避免劫持已有连接或内网服务器对外回复的入站回包），通过 TLS 隧道转发至总部 `S5Tunnel Server`。
- **代理目标 QUIC（`UDP 443`，可选，默认开启）**：由旁路机 `FORWARD` 链返回 `ICMP Port Unreachable`，促使局域网浏览器和 App 在毫秒级自动回退到 TCP 443 走 `S5Tunnel` 隧道，避免无谓超时卡顿（无需部署复杂的 `TPROXY`）。
- **直连流量（日常公网流量、绕过网段、其他 UDP 及入站回包）**：经旁路机 `FORWARD` 转发交由主路由直连公网，默认不做 `MASQUERADE`（保持源 IP 不变）。

> **场景建议**：面向小型公司分支机构接入总部 ERP / OA 时，推荐使用 **`subnet` 模式**（仅代理总部内网网段如 `10.10.0.0/16`，分支日常上网全部走本地宽带直连，不占用总部出口带宽）。

---

## 二、Linux 旁路网关的 3 个核心前置条件

### 2.1 固定静态 IP
Linux 旁路机自身**绝对不能通过主路由 DHCP 获取“将旁路机当作网关”的租约**（否则会形成网络死循环）。请通过 Netplan、NetworkManager 或 `/etc/network/interfaces` 为其配置静态 IP：
- **IP 地址**：`192.168.10.2/24`
- **默认网关**：`192.168.10.1`（指向分支主路由）
- **本机 DNS**：`223.5.5.5` 或 `192.168.10.1`

### 2.2 开启内核 IPv4 转发并关闭 ICMP Redirect
单臂旁路场景下，局域网终端和主路由在同一二层广播域。如果内核开启了 `send_redirects`，Linux 收到终端发来的直连包后会不断发送 ICMP 重定向报文劝终端改走主路由，导致分流与断流异常，因此必须关闭。

可以通过 `sysctl -w` 临时调整运行时参数（停用旁路网关时可还原），也可以创建 `/etc/sysctl.d/99-s5tunnel-gateway.conf` 持久化配置：

```ini
net.ipv4.ip_forward = 1

net.ipv4.conf.all.send_redirects = 0
net.ipv4.conf.default.send_redirects = 0
# 将 eth0 替换为实际内网网卡名
net.ipv4.conf.eth0.send_redirects = 0
```

若使用配置文件持久化，执行以下命令使其生效：

```bash
sysctl --system
```

### 2.3 直连流量默认不做 `MASQUERADE`（SNAT），仅按需开启
单臂旁路下，直连流量默认走异步路由：去程经“终端 → 旁路机 → 主路由”，回程由主路由在二层直接交给终端，不再经过旁路机。默认**不开启 `MASQUERADE`** 基于以下原因：

1. **异步直连可正常通行且更轻量**：只要旁路机未启用丢弃 `INVALID` 状态包的状态防火墙，直连 TCP/UDP 即可正常转发，且回程少绕一跳。
2. **保障内网服务器正常承接外网入站流量**：当主路由通过端口映射（DNAT）将外网请求转给默认网关指向旁路机的内网服务器时，内网服务器的回包会发往旁路机；配合防火墙**仅对 TCP `SYN` 首包做 `REDIRECT`** 且**不做 `MASQUERADE`**，回包源 IP 保持为内网服务器真实 IP，主路由能够正确匹配原有端口映射会话。若开启 `MASQUERADE`，回包源 IP 会被改写为旁路机 IP，导致主路由 NAT 会话表匹配失败，外网访问内网服务会直接失效。
3. **保留真实终端源 IP**：主路由侧看到的直连流量源 IP 仍为各自局域网终端，便于审计、统计与限速。

**何时才需要开启 `MASQUERADE`**：仅当旁路机自身开启了严格的有状态防火墙（如 `ufw`、`firewalld` 或主动配置了丢弃 `ctstate INVALID` 规则），因旁路机只见去程不见回程而将后续数据包判为 `INVALID` 丢弃、导致直连断流时，才在 `POSTROUTING` 按需添加 `MASQUERADE`（开启后会导致上述端口映射入站异常及终端源 IP 隐藏）。

---

## 三、部署 `s5tc` 与基础配置

### 3.1 安装 `s5tc` 二进制与网关脚本
从 `s5tunnel` Releases 下载对应架构的 `s5t_<version>_linux_<arch>.tar.gz`（注意：不支持 `linux/386` 架构的透明代理），解压后包含二进制文件及 `gateway/` 目录下的旁路网关脚本：

```bash
tar -zxf s5t_*_linux_amd64.tar.gz
install -m 755 s5t_*_linux_amd64/s5tc /usr/local/bin/s5tc
/usr/local/bin/s5tc -v
```

### 3.2 创建配置文件 `/etc/s5tunnel/s5tc.ini`
创建配置目录并写入 `/etc/s5tunnel/s5tc.ini`（地址与端口需分开填写）：

```bash
mkdir -p /etc/s5tunnel
chmod 700 /etc/s5tunnel
```

写入 `/etc/s5tunnel/s5tc.ini`：

```ini
[common]
# 服务端主机名或 IP（不含端口）与端口
server_addr = 203.0.113.10
server_port = 3017

# 认证密码（与服务端 s5ts.ini 保持一致）
token = your_token_here

# 是否使用系统默认受信任 CA 校验服务端证书（自签证书保持注释或 false）
# tls_verify = true

# 可选：局域网混合代理（SOCKS5 + HTTP/HTTPS）；不需要可设 local_port = 0 或删除这两行
local_addr = 0.0.0.0
local_port = 1080

# 透明代理监听地址与端口：redir_addr 必须为 0.0.0.0，严禁绑 127.0.0.1
redir_addr = 0.0.0.0
redir_port = 1081
```

收紧权限以保护 `token`：

```bash
chmod 600 /etc/s5tunnel/s5tc.ini
```

> **为什么 `redir_addr` 必须是 `0.0.0.0`？**  
> 内核对来自局域网设备的入站包执行 `REDIRECT` 时，会将目标 IP 改写为**入站网卡自身 IP**（`192.168.10.2:1081`）而非 `127.0.0.1`。如果 `s5tc` 只监听 `127.0.0.1:1081`，局域网设备的透明代理连接会全部被拒绝。

启动 `s5tc`（宿主机或 Docker `--network host` 模式均可）：

```bash
# 方式 1：直接运行二进制
/usr/local/bin/s5tc -c /etc/s5tunnel/s5tc.ini

# 方式 2：若使用 Docker 运行 s5tc，必须配合 --network host 以便接管宿主机 REDIRECT 流量
docker run -d --name s5tc --restart always --network host -v /etc/s5tunnel:/etc/s5tunnel ghcr.io/eoasmxd/s5tc:latest
```

---

## 四、使用内置脚本一键启用（推荐）

Linux 发布压缩包内的 `gateway/` 目录（仓库源码位于 `gateway/linux/`）已内置自动适配 `nftables` 与 `iptables + ipset` 的旁路网关控制脚本：

- `gateway.conf`：旁路网关参数配置（如 `MODE`、`LAN_IF`、`EXTRA_PROXY`、`FW_BACKEND`、`MASQUERADE`、`SELF_PROXY` 等）
- `s5t-gw.sh`：标准 Linux 一键启停脚本（自动开启内核转发、关闭 `send_redirects` 并在 `stop` 时精确还原）
- `s5t-gw-openwrt.sh`：OpenWrt 命令行版启停脚本（供无 LuCI 的固件或使用 `fw4/nftables` 的 OpenWrt 22.03+ 直接在 SSH 中调用）
- `s5t-pac.sh`：解析同目录 `pac.ini` 中的 `[default]`、`[proxy]`、`[direct]` IPv4/CIDR 到运行时规则
- `s5t-fw.sh`：底层防火墙引擎封装（自动选择 `nft` 或 `iptables + ipset`）

### 分支机构接入总部内网的典型配置（`subnet` 模式）

1. 将脚本与配置复制到 `/etc/s5tunnel/`：
   ```bash
   cp s5t_*_linux_*/gateway/* /etc/s5tunnel/
   chmod 755 /etc/s5tunnel/*.sh
   ```
2. 编辑 `/etc/s5tunnel/gateway.conf`（仅代理总部内网网段，如 `10.10.0.0/16`）：
   ```ini
   S5TC_CONF="/etc/s5tunnel/s5tc.ini"
   MODE="subnet"
   EXTRA_PROXY="10.10.0.0/16"
   # LAN_IF 留空可自动探测默认网卡，也可显式指定如 LAN_IF="eth0"
   LAN_IF=""
   ```
   *(若留 `MODE="auto"`，则会读取 `s5tc.ini` 同目录 `pac.ini` 中的 `[default] action` 与 IPv4/CIDR 列表。)*
3. 启停与查看状态：
   ```bash
   /etc/s5tunnel/s5t-gw.sh start
   /etc/s5tunnel/s5t-gw.sh status
   /etc/s5tunnel/s5t-gw.sh stop
   ```

---

## 五、透明代理防火墙原理解析与手工配置

若需要自行集成到现有防火墙或排查规则，防火墙层围绕以下原则组织规则：

### 5.1 分流模式与规则约定

- **`subnet` 模式（推荐用于企业分支接入总部）**：仅代理目标网段集合（`proxy_v4` / `s5tunnel_proxy`），其余全部直连。绕过集合仍保留协议保留段（含 `255.255.255.255/32`）、`S5Tunnel Server` 公网 IP 及显式直连项，但**不自动注入全部 RFC1918/CGNAT 私网段**，避免误挡需要代理的总部内网段（如 `10.10.0.0/16`）。
- **`global` 模式**：全局代理 + 绕过集合（`bypass_v4` / `s5tunnel_bypass`）。绕过集合默认包含协议保留段、RFC1918/CGNAT 私网段、`S5Tunnel Server` 公网 IP 及可选额外直连 CIDR。
- **核心规则约定**：
  1. **仅重定向 TCP `SYN` 首包**：匹配到非 `SYN` 包直接 `RETURN`，放行已有连接及内网服务器的入站回包；
  2. **QUIC 阻断（`UDP 443`）**：默认开启以促使客户端毫秒级回退 TCP 443，可按需关闭；
  3. **本机代理（`OUTPUT`）与 `MASQUERADE`**：默认均关闭，仅在确有需要时按需开启。

### 5.2 方案 A：`nftables`（Debian 11+ / Ubuntu 22.04+ / Armbian 原生自带）

使用完全独立的 `table ip s5tunnel`，不修改宿主机原有的其他防火墙表；停用时一条 `nft delete table ip s5tunnel` 即可彻底清零。

以下以企业分支 **`subnet` 模式（仅代理总部 `10.10.0.0/16`）** 为例（**请将其中的 `eth0` 与 `203.0.113.10` 替换为实际网卡名与 `S5Tunnel Server` IPv4 地址**）：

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
            # 必绕过：S5Tunnel 服务端公网 IP（防环路）
            203.0.113.10
        }
    }

    set proxy_v4 {
        type ipv4_addr
        flags interval
        auto-merge
        elements = {
            # 总部内网 ERP / OA 网段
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

> **说明**：`table ip s5tunnel` 为 IPv4 专属表，因此拒绝语句必须使用 `reject with icmp type port-unreachable`（而不是 `icmpx`）。若需改为 `global` 模式，将 RFC1918 / CGNAT 网段加入 `bypass_v4` 并去掉规则中的 `ip daddr @proxy_v4` 限定即可。

#### 可选扩展

- **让旁路机本机流量也走代理（默认关闭）**：开启前必须确保 `S5Tunnel Server` 真实 IPv4 已成功解析并加入 `bypass_v4`，否则会引发死循环断网：

```nft
    chain output {
        type nat hook output priority dstnat - 1; policy accept;
        meta l4proto tcp jump redirect_tcp
    }

    chain output_quic {
        type filter hook output priority filter - 1; policy accept;
        udp dport 443 jump reject_quic
    }
```

- **按需开启 `MASQUERADE`（默认关闭）**：仅当宿主机存在严格状态防火墙导致异步直连断流时追加：

```nft
    chain postrouting {
        type nat hook postrouting priority srcnat - 1; policy accept;
        oifname "eth0" masquerade
    }
```

#### 规则校验、加载与清理

```bash
nft -c -f /etc/s5tunnel/s5tunnel.nft
nft -f /etc/s5tunnel/s5tunnel.nft
nft delete table ip s5tunnel
```

---

### 5.3 方案 B：`iptables + ipset`（兼容老版本系统/内核）

若系统无 `nftables`（例如较老的 Debian/CentOS），可通过 `iptables` 建立完全独立的自定义链（`S5TUNNEL`、`S5TUNNEL_QUIC`、按需 `S5TUNNEL_MASQ`）配合 `ipset` 集合（`s5tunnel_bypass`、`s5tunnel_proxy`）进行隔离管理：

```bash
LAN_IF="eth0"
SERVER_IP="203.0.113.10"
REDIR_PORT="1081"

# 1. 创建 ipset 集合（绕过段与总部代理目标段）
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

# 2. TCP 重定向链（仅对 SYN 首包重定向）
iptables -t nat -N S5TUNNEL
iptables -t nat -A S5TUNNEL -m set --match-set s5tunnel_bypass dst -j RETURN
iptables -t nat -A S5TUNNEL -p tcp ! --syn -j RETURN
iptables -t nat -A S5TUNNEL -p tcp -m set --match-set s5tunnel_proxy dst -j REDIRECT --to-ports "$REDIR_PORT"
iptables -t nat -A PREROUTING -i "$LAN_IF" -p tcp -j S5TUNNEL

# 3. QUIC 阻断链（可选，默认开启）
iptables -t filter -N S5TUNNEL_QUIC
iptables -t filter -A S5TUNNEL_QUIC -m set --match-set s5tunnel_bypass dst -j RETURN
iptables -t filter -A S5TUNNEL_QUIC -p udp --dport 443 -m set --match-set s5tunnel_proxy dst -j REJECT --reject-with icmp-port-unreachable
iptables -t filter -I FORWARD 1 -i "$LAN_IF" -p udp --dport 443 -j S5TUNNEL_QUIC
```

- **清理规则**：从 `PREROUTING`、`OUTPUT`、`FORWARD`、`POSTROUTING` 删除对应跳转后，清空并销毁 `S5TUNNEL`、`S5TUNNEL_QUIC`、`S5TUNNEL_MASQ` 自定义链，再执行 `ipset destroy s5tunnel_bypass` 与 `ipset destroy s5tunnel_proxy`。

---

## 六、DNS 配置策略

因为旁路机默认开启了直连 UDP 转发，局域网设备无论使用什么 DNS，只要不开启本机环路，都可以正常工作：

- **做法 1（零额外软件，最省事）**
  - 终端把“默认网关”设为旁路机 `192.168.10.2`，**DNS 直接保留分支主路由 `192.168.10.1` 或公共 DNS（如 `223.5.5.5`）**；
  - 终端发往外部 DNS 的 UDP 53 会通过旁路机 `FORWARD` 正常直连解析，无需在 Linux 上装任何 DNS 服务。
- **做法 2（统一网关与 DNS 地址，体验更好）**
  - 若希望在分支 DHCP 里把“网关”和“DNS”都填成 `192.168.10.2`，可在旁路机上运行纯转发缓存的 `dnsmasq`（关闭 DHCP，避免与主路由冲突）：
    ```ini
    # /etc/dnsmasq.d/s5tunnel.conf
    listen-address=192.168.10.2,127.0.0.1
    bind-interfaces
    no-dhcp-interface=eth0
    no-resolv
    server=223.5.5.5
    server=119.29.29.29
    cache-size=2048
    ```
  - 若需在分支局域网内解析总部私有域名（如 `erp.corp.local`），可在上述 `dnsmasq` 中添加固定解析 `address=/erp.corp.local/10.10.0.20`，或借助 `dns2socks` 通过本地 `1080` SOCKS5 代理将 `/corp.local/` 转发给总部内网 DNS（如 `10.10.0.53:53`）。
  - *(注：如果系统是 Ubuntu 且自带 `systemd-resolved` 占用了 53 端口，请先释放 53 端口或改用做法 1。)*

---

## 七、终端接入方式（先单机、后全网）

### 7.1 单设备手动测试（强烈建议先验证）
选一台办公电脑，将 IPv4 改为手动配置：
- **IP 地址**：`192.168.10.50`（子网掩码 `255.255.255.0`）
- **默认网关**：`192.168.10.2`
- **DNS 服务器**：`192.168.10.1`（若启用了 `dnsmasq` 做法 2 则填 `192.168.10.2`）

验证能直接访问总部 ERP/OA 内网地址（如 `http://10.10.0.20:8080`），同时访问日常公网时出口 IP 仍为分支宽带本地 IP。

### 7.2 全网自动生效
单机验证无误后，进入分支主路由后台的 **LAN / DHCP 服务设置**：
- 将 DHCP 下发的 **默认网关** 改为 `192.168.10.2`；
- 将 DHCP 下发的 **DNS 服务器** 保持为主路由 `192.168.10.1`（或旁路机 `192.168.10.2`，取决于第六节选型）；
- 办公室终端断开重连 Wi-Fi/网线后即全自动接入。

> **重要提醒**：修改主路由的 **DHCP 网关** 时，切勿改动主路由自身的 LAN IP 与 WAN 上网方式，也切勿把 Linux 旁路机自身改成 DHCP 获取。

---

## 八、验收与排障清单

### 8.1 旁路机状态检查

```bash
# 1. 确认 1081 端口监听在 0.0.0.0（或 *）上，而不是 127.0.0.1
ss -tulnp | grep 1081

# 2. 检查内核转发与重定向参数
sysctl net.ipv4.ip_forward net.ipv4.conf.all.send_redirects net.ipv4.conf.eth0.send_redirects

# 3. 使用内置脚本或直接查看规则命中计数
/etc/s5tunnel/s5t-gw.sh status
nft list table ip s5tunnel   # 或 iptables -t nat -L S5TUNNEL -n -v
```

### 8.2 5 个常见坑与排查要点

1. **Docker 共存导致直连断网**：
   宿主机安装 Docker 后，Docker 会自动把内核 `filter` 表 `FORWARD` 链的默认策略改为 `DROP`。这会导致所有不走 `S5Tunnel` 的直连流量（以及 DNS/游戏等 UDP）全部被丢弃。  
   **解决**：放行内网接口转发，例如在 `iptables` 中加入 `iptables -I FORWARD 1 -i eth0 -j ACCEPT` 和 `iptables -I FORWARD 1 -o eth0 -m conntrack --ctstate RELATED,ESTABLISHED -j ACCEPT`（注意仍需保证 `S5TUNNEL_QUIC` 的 `REJECT` 规则位于 `ACCEPT` 之前，或仅在 `ACCEPT` 前执行 `S5TUNNEL_QUIC`）。
2. **`ufw` / `firewalld` 拦截**：
   如果系统启用了 `ufw` 或 `firewalld`，一方面会拦截入站到 `1081` 端口的重定向包或转发包，另一方面状态防火墙会将单臂异步路由的直连后续数据包判为 `INVALID` 丢弃，导致直连断流。建议关闭宿主机常规状态防火墙，或明确放行 `eth0` 的 `1081/tcp` 入站及无状态路由转发；若确需保留状态防火墙，再按需在 `POSTROUTING` 启用 `MASQUERADE`。
3. **`S5Tunnel Server` 使用域名 / DDNS 且公网 IP 变更**：
   防火墙集合中的服务端绕过目标仅按 IPv4 地址匹配。如果 `server_addr` 使用域名（尤其是 DDNS 域名），加载规则前必须解析为 IPv4 写入绕过列表；当服务端公网 IP 发生变化时，需重新解析并刷新防火墙规则。尤其在开启本机代理（`OUTPUT`）时，若域名解析失败应禁止开启本机代理，以防环路断网。
4. **宽带原生 IPv6 绕过**：
   本方案透明代理规则针对 IPv4。若主路由开启了原生 IPv6 且终端获取到公网 IPv6 地址，访问双栈网站时终端可能会优先走 IPv6 直连主路由而绕过 IPv4 旁路网关。需按需在主路由关闭 IPv6 下发或协调双栈策略。
5. **`local_addr` 安全暴露提醒**：
   若配置了 `local_addr = 0.0.0.0` 和 `local_port = 1080`，仅在局域网内使用，切勿在主路由上将 `1080` 或 `1081` 端口映射到公网。
