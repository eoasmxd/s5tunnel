# OpenWrt / LuCI 旁路网关插件使用指南

[English](openwrt.md) | 简体中文 · [返回项目主页](../README.zh.md)

`gateway/openwrt/luci-lua/` 提供面向 **OpenWrt / ImmortalWrt 18.06–21.02** 的轻量 LuCI 插件，将 `S5Tunnel Client` 静态二进制、守护脚本、透明代理规则与中英文界面打包为单一 `.ipk`。

> **版本提示**：OpenWrt 18.06–21.02（Lua LuCI + `fw3`）使用本插件；无 LuCI 固件或 OpenWrt 22.03+（`fw4` / `nftables`）请使用 Linux 发布包中的 `gateway/s5t-gw-openwrt.sh`，用法参见 [gateway.zh.md](gateway.zh.md)。

---

## 一、安装与卸载

GitHub Releases 提供三个主流架构的一体化包（均已内嵌 `/usr/bin/s5tc`）：

| OpenWrt 发布包 | 适用常见设备 |
| :--- | :--- |
| `luci-app-s5tunnel_<ver>_x86_64.ipk` | x86_64 软路由、工控机、PVE / ESXi 虚拟机 |
| `luci-app-s5tunnel_<ver>_aarch64_generic.ipk` | R2S / R4S / R5S、MT798x 等 ARM64 路由器 |
| `luci-app-s5tunnel_<ver>_mipsel_24kc.ipk` | MT7621 等小端 MIPS 硬路由（SoftFloat） |

```sh
# 仅缺少依赖（luci-base, ipset, resolveip）时需先执行 opkg update
opkg update
opkg install luci-app-s5tunnel_<ver>_<arch>.ipk

# 可选：需转发总部私有域名 DNS 时安装
opkg install dns2socks

# 卸载并自动清理服务与防火墙钩子
opkg remove luci-app-s5tunnel
```

升级覆盖安装时，`/etc/config/s5tunnel` 会自动保留原有配置。

---

## 二、快速配置：分支机构接入总部内网

安装后在路由器 Web 界面进入 **`服务 -> S5Tunnel`**（中英文自动切换）。

### 2.1 添加服务端节点
在 **服务端列表** 中点击添加并填写（支持多节点，按 PAC 匹配精确度与优先级选路）：
- **启用**：勾选开启
- **名称**：节点标识，不可重复
- **服务端地址**：填写总部 `S5Tunnel Server` 的域名或 IP，如 `hq.yourcompany.com`
- **服务端端口**：例如 `3017`
- **TLS SNI（可选）**：单独指定 TLS 握手 SNI 主机名，留空跟随服务端地址
- **连接密码**：与总部 `s5ts.ini` 中 `token` 一致
- **校验 TLS**：使用受信任 CA 证书时勾选，自签证书保持关闭
- **优先级**：数值越小优先级越高

### 2.2 基本设置与透明代理
- **启用**：勾选总开关（至少需启用一个服务端）
- **判死失败阈值 / 探活间隔**：保持默认 `10` 与 `5m`，按需调整
- **启用透明代理**：勾选开启，保持端口 `1081`
- **局域网接口**：勾选需要接管的入站接口，如 `br-lan` 或旁路由的 `eth0`
- **分流模式**：推荐选择 **网段模式（`subnet`）**，在 **代理目标网段** 中每行填写一个总部内网段，如 `10.10.0.0/16`
- **阻断 QUIC**：建议保持开启，促使浏览器快速回退 TCP
- **代理路由器本机流量 / 启用 `MASQUERADE`**：均默认关闭，仅旁路由状态防火墙丢弃异步直连包时按需开启 `MASQUERADE`

> 作为旁路由部署时，请将主路由 DHCP 下发的默认网关改为该旁路由 IP，或按需指定终端网关。

### 2.3 可选：解析总部私有域名（`DNS2SOCKS`）
1. 在 S5Tunnel 页面同时勾选 **启用本地混合代理** 与 **启用 DNS2SOCKS**，保持监听端口 `5335`，**上游 DNS 服务器** 填写总部内网 DNS，如 `10.10.0.53:53`。
2. 在 OpenWrt **`网络 -> DHCP/DNS -> 常规设置 -> DNS 转发`** 添加总部私有域规则：
   ```text
   /corp.local/127.0.0.1#5335
   ```
   若服务端地址使用域名，请确保该域名仍走本地直连 DNS，避免启动阶段解析死锁。

---

## 三、配置存储说明

所有持久化配置保存在 `/etc/config/s5tunnel` 中，包含全局 `main` 节与多节点 `server` 节（`config server`）；启动时由服务脚本以 `0600` 权限在内存盘渲染为 `/var/etc/s5tc.ini`，其中透明代理固定监听 `0.0.0.0`。

---

## 四、排查与注意事项

```sh
busybox ps -w | grep -E 's5tc|dns2socks'
netstat -tulnp | grep -E '1080|1081|5335'
ipset list s5tunnel_bypass
iptables -t nat -L S5TUNNEL -n -v
logread | grep -iE 's5tunnel|s5tc|dns2socks' | tail -n 30
cat /var/etc/s5tc.ini
```

- **不支持 `linux/386`**：透明代理重定向不支持 32 位 x86，其他常见路由器架构均支持。
- **防火墙重载保活**：启动脚本自动注册 `/var/etc/s5tunnel.include` 与 `firewall.s5tunnel`，`fw3` 重载后自动恢复透明代理链。
- **DDNS 刷新**：总部公网 IP 变更后，请重新“保存并应用”或执行 `/etc/init.d/s5tunnel reload` 刷新绕过集合。
- **IPv6 说明**：本插件透明代理仅作用于 IPv4。

---

## 五、自行打包（免 OpenWrt SDK）

构建 `.lmo` 翻译文件需要环境中已安装 **`python3`**（或 `python`）：

```sh
# 方式 1：根目录 Makefile 一键构建 3 个主流架构
make openwrt

# 方式 2：自定义二进制、版本与输出目录
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -ldflags "-s -w" -o /tmp/s5tc ./cmd/s5tc
sh ./gateway/openwrt/luci-lua/pack-ipk.sh \
  --version 1.1.0 \
  --arch aarch64_generic \
  --bin /tmp/s5tc \
  --out-dir ./packages
```

`pack-ipk.sh` 默认将 `control` 中的 `Architecture` 设为 `all` 以兼容子架构变体，如需严格写入特定架构可附加 `--pkg-arch <arch>`。
