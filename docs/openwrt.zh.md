# OpenWrt / LuCI 旁路网关插件使用指南

[English](openwrt.md) | 简体中文 · [返回项目主页](../README.zh.md)

`gateway/openwrt/luci-lua/` 提供了面向 **OpenWrt / ImmortalWrt 18.06–21.02**（Lua CBI + `fw3` `iptables/ipset` + `procd` + `opkg`）的极简 LuCI 图形化管理插件，将静态编译的 `s5tc` 二进制、服务守护脚本、内联透明代理规则与中英文界面打包为单一 `.ipk` 安装包（免 SDK）。

> **适用版本提示**：  
> - 若路由器为 **OpenWrt 18.06–21.02**（带传统 Lua LuCI 与 `fw3`），请使用本插件（`.ipk`）。  
> - 若路由器为无 LuCI 的精简固件或 **OpenWrt 22.03+**（`fw4` / `nftables`），请使用 Linux 发布包内附带的 `gateway/s5t-gw-openwrt.sh`（底层自动识别 `fw4` 与 `nftables`，用法参见 [gateway.zh.md](gateway.zh.md)）。

---

## 一、安装与卸载

### 1.1 下载对应架构的 `.ipk`

GitHub Releases 同步发布三个主流路由器架构的一体化包（均已内嵌 `/usr/bin/s5tc`，安装即用）：

| OpenWrt 发布包 | 适用常见设备 |
| :--- | :--- |
| `luci-app-s5tunnel_<ver>_x86_64.ipk` | x86_64 软路由、工控机、PVE / ESXi 虚拟机 |
| `luci-app-s5tunnel_<ver>_aarch64_generic.ipk` | R2S / R4S / R5S、MT798x 等 ARM64 路由器 |
| `luci-app-s5tunnel_<ver>_mipsel_24kc.ipk` | MT7621 等小端 MIPS 硬路由（SoftFloat） |

### 1.2 安装与卸载命令

```sh
# 建议先更新软件源（仅在缺少依赖包时需要：luci-base, ipset, resolveip）
opkg update
opkg install luci-app-s5tunnel_<ver>_<arch>.ipk

# 可选：若需托管转发总部私有域名 DNS，可同时安装 dns2socks
opkg install dns2socks

# 卸载插件（自动停止服务并清理防火墙与 ucitrack 钩子）
opkg remove luci-app-s5tunnel
```

> 升级覆盖安装时，`/etc/config/s5tunnel` 已列入 `conffiles`，原有配置会被自动保留；若插件包内新增了配置项，可在 LuCI 页面重新保存一次即可生效。

---

## 二、快速配置：分支机构接入总部内网（ERP / OA）

安装完成后，在路由器 Web 界面进入 **`服务 (Services) -> S5Tunnel`**（支持中英文自动切换）。

### 2.1 基础连接
- **启用**：勾选开启
- **服务端地址**：填写总部 `S5Tunnel Server` 的公网域名或 IP（如 `hq.yourcompany.com` 或 `203.0.113.10`）
- **服务端端口**：例如 `3017`
- **连接密码**：与总部 `s5ts.ini` 中 `token` 保持一致
- **校验 TLS 证书**：若总部使用受信任 CA 证书（如 Let's Encrypt）可勾选；自签证书保持关闭

### 2.2 透明代理（推荐 `subnet` 分流模式）
- **启用透明代理**：勾选开启
- **透明代理端口**：保持默认 `1081`
- **局域网接口**：勾选需要接管透明代理的入站接口（界面会自动枚举本机接口及 IPv4，如 `br-lan (192.168.10.1)` 或旁路由的 `eth0 (192.168.10.2)`）
- **分流模式**：选择 **`网段模式（仅代理指定目标网段）`（`subnet`）**
- **代理目标网段**：每行填写一个总部内网网段或单 IP（自动忽略空行与 `#` 注释），例如：
  ```text
  # 总部内网 ERP / OA / Git 网段
  10.10.0.0/16
  ```
- **阻断 QUIC（UDP 443）**：建议保持开启（仅针对代理目标网段，促使浏览器快速回退 TCP）
- **代理路由器本机流量**：默认关闭
- **启用 `MASQUERADE`**：默认关闭。主路由（`fw3` 已负责 WAN NAT）与常规旁路由均无需开启，可保持终端及内网服务器真实源 IP；仅当旁路由自身开启了严格状态防火墙导致异步直连断流时按需开启

> 若作为分支**旁路由**部署（不负责宽带拨号），别忘了在分支主路由 DHCP 中将“默认网关”下发为该旁路由 IP，或把旁路由的固定 IP 与网关正确指向上级主路由。

### 2.3 可选：解析总部内网私有域名（`DNS2SOCKS`）

若总部 ERP / OA 使用内部私有域名（如 `erp.corp.local`、`oa.corp.local`），可通过内置的 `DNS2SOCKS` 托管把指定内部域名的解析经由加密隧道转给总部内网 DNS（如 `10.10.0.53:53`）：

1. 在 S5Tunnel 页面：
   - 勾选 **启用本地混合代理**（默认监听 `0.0.0.0:1080`）
   - 勾选 **启用 DNS2SOCKS**
   - **DNS 监听端口**：保持默认 `5335`
   - **上游 DNS 服务器**：填写总部内网 DNS 地址（格式 `IP:PORT`，如 `10.10.0.53:53`；留空时将跳过启动 `dns2socks`）
2. 在 OpenWrt **`网络 -> DHCP/DNS -> 常规设置 -> DNS 转发`** 中添加总部私有域规则（不改变其他日常域名走本地默认 DNS）：
   ```text
   /corp.local/127.0.0.1#5335
   ```
   > **提示**：若 S5Tunnel 的 **服务端地址** 填的是域名（如 `hq.yourcompany.com`），请确保主域名走本地直连 DNS（不要把它匹配进 `127.0.0.1#5335`），以防路由器开机启动阶段解析死锁。

---

## 三、UCI 配置字段参考（`/etc/config/s5tunnel`）

全部持久化配置收敛在唯一的 `/etc/config/s5tunnel`（NamedSection `main`）中，运行时以 `0600` 权限在内存盘渲染为 `/var/etc/s5tc.ini`：

| 字段 | 类型 | 默认值 | 说明 |
| :--- | :--- | :--- | :--- |
| `enabled` | `bool` | `'0'` | 服务总开关 |
| `server_addr` | `string` | `''` | 远端 `S5Tunnel Server` IP 或域名（不含端口） |
| `server_port` | `port` | `'3017'` | 远端 `S5Tunnel Server` 端口 |
| `token` | `string` | `''` | 与服务端一致的认证密码 |
| `tls_verify` | `bool` | `'0'` | 是否使用系统默认受信任 CA 校验服务端证书 |
| `local_enabled` | `bool` | `'1'` | 是否启用本地混合代理（SOCKS5 + HTTP） |
| `local_addr` | `ip4addr` | `'0.0.0.0'` | 本地混合代理监听地址 |
| `local_port` | `port` | `'1080'` | 本地混合代理监听端口 |
| `redir_enabled` | `bool` | `'0'` | 是否启用透明代理 |
| `redir_port` | `port` | `'1081'` | 透明代理本地监听端口（`/var/etc/s5tc.ini` 固定写 `redir_addr = 0.0.0.0`） |
| `lan_if` | `string` | `''` | 入站透明代理网卡名（多选空格分隔） |
| `redir_mode` | `enum` | `'subnet'` | 分流模式：`subnet`（仅代理指定目标网段）或 `global`（全局+绕过） |
| `bypass_private` | `bool` | `'1'` | 仅 `global` 模式生效：自动绕过 RFC1918 / CGNAT 网段 |
| `bypass_subnets` | `list(cidr4)` | 空 | 仅 `global` 模式生效：额外绕过的 IPv4 / CIDR 列表 |
| `proxy_subnets` | `list(cidr4)` | 空 | 仅 `subnet` 模式生效：需要走隧道的目标 IPv4 / CIDR 列表 |
| `reject_quic` | `bool` | `'1'` | 仅对代理目标的 `UDP 443` 返回 `ICMP Port Unreachable` |
| `self_proxy` | `bool` | `'0'` | 是否代理路由器本机发起的 TCP 流量（`OUTPUT`） |
| `masquerade` | `bool` | `'0'` | 是否在 `POSTROUTING` 附加 `MASQUERADE` |
| `dns_enabled` | `bool` | `'0'` | 是否随服务托管启动 `dns2socks`（需同时开启 `local_enabled`） |
| `dns_port` | `port` | `'5335'` | `dns2socks` 在 `127.0.0.1` 的监听端口 |
| `dns_upstream` | `hostport` | `''` | `dns2socks` 远端上游 DNS（格式 `IP:PORT`，如 `10.10.0.53:53`） |

---

## 四、在线验证与常见问题排查

### 4.1 SSH 排查命令

```sh
# 1. 检查运行进程与监听端口
busybox ps -w | grep -E 's5tc|dns2socks'
netstat -tulnp | grep -E '1080|1081|5335'

# 2. 检查 ipset 成员与防火墙命中计数
ipset list s5tunnel_bypass
ipset list s5tunnel_proxy -t
iptables -t nat -L S5TUNNEL -n -v
iptables -t filter -L S5TUNNEL_QUIC -n -v

# 3. 查看系统日志与当前渲染配置
logread | grep -iE 's5tunnel|s5tc|dns2socks' | tail -n 30
cat /var/etc/s5tc.ini
```

### 4.2 注意事项
1. **不支持 `linux/386`**：`s5tc` 透明代理重定向不支持 32 位 x86（`386`），常见路由器架构（`x86_64`、`aarch64`、`arm`、`mips`、`mipsle`、`mips64le`）均正常支持。
2. **`fw3` 重载保活**：启动脚本会自动写入 `/var/etc/s5tunnel.include` 并注册 `firewall.s5tunnel`，在路由器执行防火墙重载后会自动恢复透明代理链。
3. **DDNS IP 变更**：服务端 IP 解析在服务启动或防火墙重载时执行；若总部使用 DDNS 域名且公网 IP 变更，请在界面重新“保存并应用”或执行 `/etc/init.d/s5tunnel reload` 刷新绕过集合。
4. **原生 IPv6 绕过**：本插件透明代理规则仅针对 IPv4。

---

## 五、自行打包（免 OpenWrt SDK）

如需基于仓库源码自行定制或为其他架构构建 `.ipk`，在标准 Linux（或仓库根目录 `make openwrt`）环境下无需安装 OpenWrt SDK：

```sh
# 方式 1：使用仓库根目录 Makefile 一键交叉编译并打包 3 个主流架构
make openwrt

# 方式 2：指定自定义的 s5tc 二进制、版本号与输出目录
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -ldflags "-s -w" -o /tmp/s5tc ./cmd/s5tc
sh ./gateway/openwrt/luci-lua/pack-ipk.sh \
  --version 1.1.0 \
  --arch aarch64_generic \
  --bin /tmp/s5tc \
  --out-dir ./packages
```

*(提示：`pack-ipk.sh` 默认在 `control` 中将 `Architecture` 设为 `all`，以便兼容诸如 `aarch64_cortex-a53` 等子架构变体；若需严格写入特定 `opkg` 架构名，可附加 `--pkg-arch <arch>` 参数。)*
