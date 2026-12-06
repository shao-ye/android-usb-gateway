# Android USB RNDIS Transparent Gateway (`android-usb-gateway`)

将闲置的已 Root 安卓手机（如 Samsung Galaxy S8 / Android 9+）改造为**即插即用的 USB RNDIS 透明代理网关 + 多端口出口服务器**，零电脑端代理客户端、零 Android `VpnService` 冲突，附带零第三方依赖 Go Web 管理面板、零知识端到端加密云同步（Cloudflare Workers + KV）以及 TWRP 离线流式整机备份脚本。

---

## 核心特性

- **即插即用 USB RNDIS 透明网关**：通过 Magisk 模块常驻看门狗自动维持 `rndis,adb` 模式、固定虚拟 MAC (`02:42:42:00:00:01` / `02`) 与网关 IP (`192.168.42.129/24`)，PC 插上 USB 线即走全局/分流透明代理，拔线即恢复。
- **双核联动（`sing-box` + `Xray` sidecar）**：
  - `sing-box` 负责 `TPROXY`（`12345` USB 客户端透明代理 / `12346` 手机本机透明代理）、防污染 DNS（`15353`）以及多节点 `mixed`（SOCKS5 + HTTP）独立端口分配（`20001+`，适配指纹浏览器多窗口独立 IP）。
  - `Xray` sidecar 自动桥接 `vless+xhttp` 等协议，统一在 Web 面板管理与热更新。
- **零第三方依赖 Go Web 管理控制台（`http://192.168.42.129:8090`）**：
  - 仅依赖 Go 标准库，静态编译为单个 `linux/arm64` 二进制文件，内置 Mozilla Root CA（兼容 Android 9 严格 TLS 1.2+）。
  - **设备与源 IP 分流**：自动发现 `rndis0` 接入设备，支持按源 IP / CIDR 一键分配不同出口节点与排序规则，保存前自动执行 `sing-box check` 校验并热重启。
  - **节点导入与测速**：批量导入 `vless://`、`vmess://`、`hysteria2://`、`tuic://`、`ss://`、`trojan://` 链接，内置节点真连接测速与自动负载均衡组。
  - **实时连接与流量监控**：反代本机 Clash API（`127.0.0.1:9090`），实时查看连接明细、上下行速率与日志。
  - **面板内一键检查与在线热升级**：支持直接在 Web 控制台检查 GitHub Releases 最新版本，提供「仅升级面板 (~7 MB，3 秒热重启不断网)」与「全量升级含内核 (~32 MB)」两档模式，升级前强制校验 `SHA256SUMS.txt`、ARM64 ELF 头与 `sing-box check`，保留全部个人配置。
- **零知识端到端加密云同步（Cloudflare Workers + KV）**：
  - 采用「账号 + 密码」双派生零知识架构（本地 gzip + AES-256-GCM 加密，服务端无法解密任何节点与配置）。
  - 支持管理员动态生成/停用/删除邀请码、多账号完全隔离、每账号多设备（`profile`）各保留最近 15 个版本、变更自动防抖备份与本地加密文件导入/导出。
- **Android 9 ~ 15 全版本通用化（ConfigFS + 多网卡自适应）**：
  - 同时兼容 Android 9 传统 `android_usb` 与 **Android 10~15 ConfigFS**（`/config/usb_gadget/g1/functions/{rndis.*,ncm.*}` 固定虚拟 MAC + UDC 拔插检测）。
  - 自动探测 USB 共享网卡名（`rndis0` / `usb0` / `ncm0`）与上游 WAN 接口（`wlan0` / `rmnet_data*` / `ccmni*` / `eth0`），支持 Windows RNDIS 与 USB NCM 驱动。
  - 针对 Android 11~15 自动关闭 eBPF 共享卸载（`tether_offload_disabled=1`）、启用 `iptables -w 2` 锁等待并将转发规则插入 `FORWARD` 链首（绕过 `tetherctrl_FORWARD` 默认 `DROP`）。
- **24/7 长期通电硬件保护**：自动启用三星 `store_mode=1` 零售护电模式（电量维持 60%~70% 不断电防鼓包），附可选横屏 AOD 桌面时钟解锁脚本。
- **TWRP 离线 USB 流式整机备份 / 恢复**：内置 PowerShell 自动化脚本，绕过 Android 9 `ext4 RO_COMPAT_QUOTA` 限制（`-o ro,noload` 只读挂载 + 8 核 `pigz` USB 直写 PC 硬盘 + `SHA256SUMS.txt` 校验）。

---

## 架构总览

```mermaid
flowchart LR
  PC["Windows / Linux / VM<br/>USB RNDIS (192.168.42.x)"] -->|TCP/UDP + DNS| RNDIS["Android rndis0<br/>192.168.42.129/24"]
  RNDIS -->|iptables TPROXY :12345<br/>DNS REDIRECT :15353| SB["sing-box (linux/arm64)<br/>TPROXY + DNS + Mixed :20001+"]
  APP["Android 本机应用<br/>(可按包名豁免)"] -->|OUTPUT mark 0x2 -> :12346| SB
  SB <-->|VLESS-XHTTP 本地桥接| XR["Xray sidecar (linux/arm64)"]
  SB -->|wlan0 / 4G| NET["Internet / Proxy Nodes"]
  PANEL["s8-panel Web 控制台<br/>:8090 (仅限 192.168.42.0/24)"] <--> SB
  PANEL <-->|AES-256-GCM E2EE| CF["Cloudflare Workers + KV<br/>(零知识云同步)"]
```

---

## 目录结构

```text
.
├── main.go                           # s8-panel 入口
├── internal/
│   ├── balancer/                     # 节点测速与负载均衡调度
│   ├── config/                       # sing-box / Xray 配置读写、校验与快照打包
│   ├── server/                       # HTTP API、Clash API 反代与内嵌 Web 前端
│   ├── syncer/                       # 零知识 E2EE 云同步引擎（内置 Mozilla CA）
│   ├── sysinfo/                      # 电池、内存、ARP 设备与系统指标采集
│   └── uri/                          # 代理分享链接解析器
├── cloudflare-worker/
│   ├── worker.js                     # Cloudflare Worker v3（多账号 + 管理员邀请码）
│   ├── wrangler.toml.example         # Worker 部署配置模板
│   └── README.md                     # 云同步后端部署说明
├── magisk-module/                    # Magisk 刷机模块源码模板
│   ├── module.prop
│   ├── customize.sh
│   ├── service.sh                    # TPROXY + RNDIS 看门狗 + 电池保护主脚本
│   ├── uninstall.sh
│   ├── s8-gateway.example.json       # 初始最小化 sing-box 配置模板
│   └── optional/aod_landscape.sh     # 可选：三星 S8 横屏 AOD 时钟解锁
├── scripts/
│   ├── install.ps1                   # 电脑端一键全自动部署（零依赖、静默刷入、自动配网卡、云端恢复）
│   ├── install.bat                   # Windows 双击提权启动器
│   ├── twrp_backup.ps1               # TWRP 离线流式整机备份（USB 直写 PC）
│   └── twrp_restore.ps1              # TWRP 离线整机校验与一键恢复
├── build_and_deploy.ps1              # 本地 Go 交叉编译 + ADB 热部署脚本
└── .github/workflows/ci-and-release.yml  # CI 单元测试 & Tag 自动打包 Magisk ZIP
```

---

## 快速开始

### 方式一：已 Root 手机插电脑「一键全自动部署」（最推荐）

适用环境：已 Root（Magisk / KernelSU / APatch）并开启「USB 调试」的安卓手机（如 Samsung Galaxy S8，Android 9~15 均兼容），**电脑端无需提前装 Go、Git 或 ADB**。

以**管理员身份**打开 PowerShell，直接运行：

```powershell
# 一行远程命令自动部署（自动补齐 ADB -> 下载并校验最新 Release -> 静默刷入 -> 重启 -> 自动配 Windows RNDIS 网卡 -> 可选云同步恢复）
irm https://raw.githubusercontent.com/shao-ye/android-usb-gateway/main/scripts/install.ps1 | iex
```

或克隆/下载仓库后直接双击 `scripts\install.bat`（自动申请管理员权限），或在 PowerShell 中运行：

```powershell
.\scripts\install.ps1 -DryRun                              # 仅预检设备、Root、TPROXY，不做任何修改
.\scripts\install.ps1                                      # 完整一键部署（第 6 步提供：跳过 / 默认云同步地址 / 自定义地址）
.\scripts\install.ps1 -ZipPath .\android-usb-gateway-magisk-v1.1.0.zip  # 离线包部署
.\scripts\install.ps1 -Proxy http://127.0.0.1:10808        # 通过本地代理下载 GitHub Release
```

### 方式二：手动下载 Magisk 模块包刷入

1. 在 [Releases](../../releases) 下载最新 `android-usb-gateway-magisk-vX.Y.Z.zip`（已由 GitHub Actions 自动打包 `s8-panel` + `sing-box` + `xray` + `geoip-cn.srs`）。
2. 在手机 Magisk App 中「模块 → 从本地安装」刷入并重启手机。
3. 用 USB 数据线连接电脑，将电脑上识别到的 RNDIS 网卡设为静态 IP：
   - IP 地址：`192.168.42.252`（或 `192.168.42.x`）
   - 子网掩码：`255.255.255.0`
   - 默认网关：`192.168.42.129`
   - 首选 DNS：`192.168.42.129`
4. 浏览器打开 **`http://192.168.42.129:8090`**，导入节点、配置分流规则，或直接登录云端同步一键恢复历史配置。

### 方式三：从源码编译并通过 ADB 热部署

环境要求：Go 1.22+、ADB（手机开启 USB 调试并具备 Root 权限）。

```powershell
# 运行单元测试 + 交叉编译 linux/arm64 + 自动推送至已连接设备并重启服务
.\build_and_deploy.ps1

# 可选：构建时注入个人默认云同步域名
.\build_and_deploy.ps1 -DefaultSyncEndpoint "https://sync.example.com"
```

### 部署自建零知识云同步（Cloudflare Workers 免费额度即可）

详见 [cloudflare-worker/README.md](cloudflare-worker/README.md)：

```bash
cd cloudflare-worker
cp wrangler.toml.example wrangler.toml
# 填入 account_id、自定义域名、KV namespace id、ADMIN_USERS
npx wrangler deploy
```

### 离线 TWRP 整机备份与灾难恢复

```powershell
# 1. 预检（不重启手机）
.\scripts\twrp_backup.ps1 -BackupRoot "D:\AndroidBackups" -DryRun

# 2. 执行离线流式整机备份（自动进 TWRP -> 备份 boot/recovery/efs/system/data -> 生成 SHA256SUMS.txt -> 自动重启回网关）
.\scripts\twrp_backup.ps1 -BackupRoot "D:\AndroidBackups"

# 3. 换机或救砖一键恢复（先校验 SHA-256，再流式回写分区）
.\scripts\twrp_restore.ps1 -BackupFolder "D:\AndroidBackups\Android_TWRP_20261206_000000"
```

---

## 安全说明

- Web 管理控制台默认仅允许本机回环（`127.0.0.1`）与 USB 内网网段（`192.168.42.0/24`）访问，且 `service.sh` 会在 `wlan0` / `rmnet_data*` 外部接口自动 `DROP` 对 `8090`、`15353` 及 `20000:29999` 端口的入站请求。
- 本仓库不包含任何私人代理节点、密钥、Cloudflare KV ID 或设备序列号；请勿将包含个人节点的 `s8-gateway.json` 或 `cloudflare-worker/wrangler.toml` 提交到公开仓库（均已加入 `.gitignore`）。
- 可通过创建 `/data/adb/modules/s8_gateway/exempt-packages.txt`（每行一个 Android 包名）动态豁免不需要走透明代理的本机应用。

---

## License

[MIT License](LICENSE)
