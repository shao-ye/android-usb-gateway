# Android USB Gateway · 闲置安卓机变身便携软路由（USB + 热点 + 4G 双线透明代理）

<div align="center">

**[English](#english) ｜ [简体中文](#中文)**

[![下载](docs/badge-download.svg)](https://github.com/shao-ye/android-usb-gateway/releases/latest)
[![Telegram](https://img.shields.io/badge/Telegram-%E4%BA%A4%E6%B5%81%E7%BE%A4-26A5E4?style=for-the-badge&logo=telegram&logoColor=white)](https://t.me/AndroidUSBGateway)
[![GitHub Sponsors](https://img.shields.io/badge/GitHub_Sponsors-%E8%B5%9E%E5%8A%A9%E9%A1%B9%E7%9B%AE-EA4AAA?style=for-the-badge&logo=githubsponsors&logoColor=white)](https://github.com/sponsors/shao-ye)
[![License](https://img.shields.io/badge/License-MIT-34d399?style=for-the-badge)](LICENSE)
[![LINUX DO](https://img.shields.io/badge/LINUX-DO-FFB003.svg?style=for-the-badge&logo=data:image/svg%2bxml;base64,DQo8c3ZnIHhtbG5zPSJodHRwOi8vd3d3LnczLm9yZy8yMDAwL3N2ZyIgd2lkdGg9IjEwMCIgaGVpZ2h0PSIxMDAiPjxwYXRoIGQ9Ik00Ni44Mi0uMDU1aDYuMjVxMjMuOTY5IDIuMDYyIDM4IDIxLjQyNmM1LjI1OCA3LjY3NiA4LjIxNSAxNi4xNTYgOC44NzUgMjUuNDV2Ni4yNXEtMi4wNjQgMjMuOTY4LTIxLjQzIDM4LTExLjUxMiA3Ljg4NS0yNS40NDUgOC44NzRoLTYuMjVxLTIzLjk3LTIuMDY0LTM4LjAwNC0yMS40M1EuOTcxIDY3LjA1Ni0uMDU0IDUzLjE4di02LjQ3M0MxLjM2MiAzMC43ODEgOC41MDMgMTguMTQ4IDIxLjM3IDguODE3IDI5LjA0NyAzLjU2MiAzNy41MjcuNjA0IDQ2LjgyMS0uMDU2IiBzdHlsZT0ic3Ryb2tlOm5vbmU7ZmlsbC1ydWxlOmV2ZW5vZGQ7ZmlsbDojZWNlY2VjO2ZpbGwtb3BhY2l0eToxIi8+PHBhdGggZD0iTTQ3LjI2NiAyLjk1N3EyMi41My0uNjUgMzcuNzc3IDE1LjczOGE0OS43IDQ5LjcgMCAwIDEgNi44NjcgMTAuMTU3cS00MS45NjQuMjIyLTgzLjkzIDAgOS43NS0xOC42MTYgMzAuMDI0LTI0LjM4N2E2MSA2MSAwIDAgMSA5LjI2Mi0xLjUwOCIgc3R5bGU9InN0cm9rZTpub25lO2ZpbGwtcnVsZTpldmVub2RkO2ZpbGw6IzE5MTkxOTtmaWxsLW9wYWNpdHk6MSIvPjxwYXRoIGQ9Ik03Ljk4IDcwLjkyNmMyNy45NzctLjAzNSA1NS45NTQgMCA4My45My4xMTNRODMuNDI2IDg3LjQ3MyA2Ni4xMyA5NC4wODZxLTE4LjgxIDYuNTQ0LTM2LjgzMi0xLjg5OC0xNC4yMDMtNy4wOS0yMS4zMTctMjEuMjYyIiBzdHlsZT0ic3Ryb2tlOm5vbmU7ZmlsbC1ydWxlOmV2ZW5vZGQ7ZmlsbDojZjlhZjAwO2ZpbGwtb3BhY2l0eToxIi8+PC9zdmc+)](https://linux.do)

</div>

---

## 中文

**不用买软路由、不用刷 OpenWrt 旁路由——把闲置的已 Root 安卓手机连上任意 Wi-Fi 或使用物理 SIM / eSIM 流量，即可直接变身随身 OpenWrt 级透明代理路由器；插 USB 线可接管电脑与虚拟机，不插线也能直接开 Wi-Fi 共享热点给其他设备提供服务，对所连上游网络完全 0 入侵。**

![闲置安卓机 · 一机多端便携软路由全景原理图](https://image.5202021.xyz/api/rfile/android-usb-gateway-cartoon-zh-v141.jpg)

> [!TIP]
> **不影响手机原有系统，完全无损共存**：本项目仅以 Magisk / KernelSU / APatch 模块形式在后台运行，**不需要刷掉或替换原有安卓系统**。安装后手机照常可作为正常安卓机使用（装 App、通话、娱乐均不受影响，且不占用 Android `VpnService`），不想用了直接卸载模块即可彻底还原。

- **对上游网络 0 入侵，任意 Wi-Fi / SIM / eSIM 随连随用**：手机连家里、公司、酒店或咖啡馆的任意 Wi-Fi，或直接使用物理 SIM / eSIM 蜂窝流量均可独立运行，**无需改动上游路由器、网关或 DHCP 配置**，对所连网络完全零侵入、零副作用。
- **有线无线全场景，不插 USB 线也能独立服务**：插上 USB 线即接管电脑的透明代理、防污染 DNS 与规则分流（拔线即恢复）；**不插 USB 线时同样可开启 Wi-Fi 共享热点**（支持 RSDB 边连 5GHz Wi-Fi 边开 2.4GHz 热点），让周边手机、平板、笔记本零配置接入。
- **多设备、多虚拟机、多窗口独立出口并发运行**：可同时为**通过 USB 线**和 **Wi-Fi 共享热点**连接到手机的多台设备分别指定各自不同的代理节点，并支持**双线并发出站**（例如**设备 A 走手机所连的 Wi-Fi 网络流量，设备 B 走手机卡 SIM / eSIM 流量**，互不干扰）；如果电脑里还同时开了**多台虚拟机**或**多个指纹浏览器窗口**，同样可以为每一台虚拟机、每一个窗口分别绑定各自的独立代理出口（含原生 4G 直连端口），全部并行隔离运行。
- **像进 OpenWrt 后台一样可视化管理，还多了进阶玩法**：内置纯 Go 中英双语 Web 控制台，在透明路由之外原生支持**热点折叠树与远程开关 / 踢出拉黑**、**SIM / eSIM 4G 双线原生直连与防偷跑硬锁**、**单机多端口（SOCKS5/HTTP）供指纹浏览器多窗口分 IP**、**智能代理组多维评分无感热切换**、**面板一键在线热升级**、**Cloudflare 零知识加密云同步**与 **TWRP 离线整机备份**（兼容三星 S8 及 Android 9~15 通用）。

> 技术栈：纯 Go 标准库 Web 控制面（零第三方依赖，单 `linux/arm64` 静态二进制 + 内置 Mozilla Root CA）+ `sing-box` + `Xray` sidecar，零 Android `VpnService` 冲突。

![Web 控制台界面截图](https://image.5202021.xyz/api/rfile/android-usb-gateway-panel-v141.png)

### 一图看懂核心玩法

![Android USB Gateway 一台闲置手机解锁 6 种并发玩法](https://image.5202021.xyz/api/rfile/android-usb-gateway-scenarios-zh-v141.png)

### 核心特性

- **即插即用 USB RNDIS / NCM 透明网关**：通过 Magisk / KernelSU / APatch 模块常驻看门狗自动维持 USB 网络共享、固定虚拟 MAC (`02:42:42:00:00:01` / `02`) 与网关 IP (`192.168.42.129/24`)，PC 插线即走全局/分流透明代理，拔线即恢复。
- **按接入设备独立分配出口（宿主机 + 多虚拟机 + 手机本机硬件级隔离）**：
  - **多虚拟机一机多 IP 透明隔离**：在 Windows / Linux 宿主机上把多台 VMware / Hyper-V / VirtualBox 虚拟机网卡桥接到手机 USB 网卡，分配同网段不同静态 IP（如宿主机 `192.168.42.252`、虚拟机 A `192.168.42.10`、虚拟机 B `192.168.42.11`，网关/DNS 均填 `192.168.42.129`），即可在首页为每台机器**单独指定不同代理节点、智能代理组或 `direct` 直连**。
  - **系统级全协议零配置**：所有虚拟机与宿主机内部无需安装任何代理客户端，TCP/UDP 全流量透明走各自指定出口，彻底隔离环境；支持自动 ARP 发现、**「+ 手动分配 IP」提前预配未开机设备**、自定义备注，以及实时在线状态与活跃连接数监控。
  - **手机本机独立出口（零 `VpnService` 冲突）**：首页同时独立接管手机自身桌面应用（`uid ≥ 10000`，经内核 `TPROXY :12346`），可随时与电脑/虚拟机分开切换为直连或指定节点，不占用 Android VPN 通道。
- **手机 Wi-Fi 共享热点独立透明代理 + 远程管控（`v1.4.0` 新增）**：
  - **热点与电脑彻底独立分流**：自动接管 Android 9~15 热点接口（`swlan0` / `ap0` / `softap0` / `wlan1`）并走独立 `TPROXY :12347` 与独立防泄漏 DNS（`:15354`），连热点的手机/平板零配置全透明走专属出口，与 USB 主机互不干扰；支持三星等 RSDB 机型在不断家里 5GHz Wi-Fi 的前提下并发开启 2.4GHz 热点。
  - **折叠树形管理 + 远程一键开关 + 踢出拉黑**：首页 `S8 热点` 行支持一键远程开关手机热点、展开/折叠查看所有热点子设备、为单台手机单独覆写出口、或一键 **「踢出拉黑 / 解除拉黑」**（`iptables raw PREROUTING` 按 MAC 零字节拦截 + Clash API 秒掐连接 + `hostapd` 踢出）。
  - **按 MAC 自动追踪 IP 漂移**：为设备分配出口或备注后自动持久化绑定 MAC，哪怕 DHCP 租约过期或重开热点换了新 IP，后台每 5 秒自动将 `/32` 分流规则、DNS 防泄漏规则与备注无缝迁至新 IP，同时支持设备行一键删除配置与自动补全规则备注。
- **SIM 卡 4G 双线原生直连 + 防偷跑硬锁（`v1.4.0` 新增）**：
  - **家里 Wi-Fi + 手机卡 4G 双线并发**：在面板一键启用 `cellular-direct` 出口，同时保持 `wlan0` 与蜂窝 `rmnet_data*` 双在线，既可直接分配给热点设备拿运营商原生 4G IP，也可一键分配独立 `SOCKS5/HTTP` 多端口供指纹浏览器独占原生 4G 住宅 IP，并支持面板 **「重连 4G 换 IP」**（不掉电脑 Wi-Fi）。
  - **双保险防偷跑流量**：启用「硬锁主机仅走 Wi-Fi」后，所有常规代理、直连与 Xray 出站均硬绑定 `wlan0`，同时内核 `FORWARD` 链拦截 `rndis0/热点 → rmnet_data+`，即使家里断网，主机也绝不偷跑 1 字节手机卡流量。
- **节点出口 GeoIP 归属探测 + 代理组地区锁 + 订阅按区自动拆组与漂移清理（`v1.6.0` 新增）**：
  - **单次测速即拿真实出口归属地**：节点测速自动返回真实出口 IP、国家/地区国旗（ISO-2）、城市与运营商 ISP（如 `🇺🇸 US · Oklahoma City · AT&T`），同时透传展示在「节点管理」与「智能代理组」成员表中；支持在订阅分组行与代理组卡片一键批量「测速本组 / 测归属」。
  - **代理组地区锁（防跨国 IP 漂移风控）**：可为任意智能代理组绑定 `地区锁`（如 `US` / `JP` / `SG`），评分切换引擎严格只在同地区健康成员间切换；一旦检测到当前活跃节点出口国家漂移（如 `US → SG`），绕过冷却期立即熔断切回同地区节点。
  - **订阅按地区自动拆组 + 变更清缓存 + 漂移节点自动踢出**：订阅支持选择 **「按真实地区自动拆组并锁区」**（自动生成 `GLaDOS-US`、`GLaDOS-JP`、`GLaDOS-SG` 等独立锁区代理组，未探测的匿名节点绝不混入）；定时/手动更新订阅时，若节点后端地址变化自动作废旧归属缓存并后台重测，一旦某节点归属变更，自动将其从原锁区代理组（含手动锁区组）清理并迁移至新地区组。
- **订阅管理（三合一自动识别 + 代理拉取 + 折叠分组 + 定时更新，`v1.5.0` 新增）**：
  - **自动识别 3 大订阅格式**：直接贴入 `sing-box / SFA` 原生 JSON 订阅（无损保留 `AnyTLS` 等 1.14+ 协议）、`Shadowrocket` Base64 / 明文 URI 订阅（支持 `anytls://`）或 `Clash / Mihomo YAML` 订阅，纯 Go 零依赖解析，并自动解析 `Subscription-Userinfo` 展示已用流量与到期时间。
  - **隔离同步不碰自建节点**：每条订阅独立管理其名下节点，更新时保留原有端口映射、绝不覆盖手动自建或住宅代理节点；支持选现有代理/代理组拉取、关键词包含/排除过滤（如屏蔽 `X5` 高倍率节点）、自定义前缀、自动同步至智能代理组与 6h/12h/24h 后台定时更新。
- **链式代理（`detour` 前置中转）+ 住宅 `HTTP/HTTPS/SOCKS5` 链接导入（`v1.4.2` 新增）**：
  - **一键导入住宅/家宽代理**：批量导入全面支持 `http://`（含无密码 Token 鉴权）、`https://`、`socks://`、`socks5://`、`socks5h://`（含 Base64 凭据），并可在导入时一键统一指定前置代理。
  - **全链路链式代理与防坑保护**：节点列表可直接为任意落地节点指定前置中转（支持常规节点、Xray `vless-xhttp` 节点、**智能代理组自动故障转移**或 `cellular-direct` 4G 手机卡）；自动处理 `bind_interface` 互斥防偷跑、成环检测、删前置自动清理、`HTTP` 代理 DoH `443` 解析与端到端真实测速。
- **单机多端口独立出口（Mixed：SOCKS5 + HTTP，免本机代理软件）**：
  - 在「节点管理」中可为**任意节点、智能代理组或 `direct` 直连**一键自动分配（`20001+`）或自定义独立监听端口，**同一端口同时兼容 SOCKS5 与 HTTP 协议**，点击「复制」即可直填使用。
  - **与全局透明代理并行互不干扰**：电脑默认流量继续走 USB `TPROXY` 分流，而 BitBrowser / AdsPower / HubStudio 等指纹浏览器各窗口、虚拟机或脚本只需填入 `192.168.42.129:对应端口` 即可各自独占不同出口 IP，无需在电脑上运行任何代理软件。
  - **支持给「代理组」绑定固定端口**：把智能代理组映射到单个固定端口（如 `192.168.42.129:20010`），浏览器/应用侧配置永不改动，背后自动享受故障熔断与最优节点热切换。
  - **仅限 USB 内网访问**：所有独立端口仅监听/放行 `192.168.42.0/24` 与本机回环，不向 Wi-Fi 局域网暴露；`vless+xhttp` 等由 Xray sidecar 承载的节点同样统一暴露为标准端口。
- **智能代理组（滑动窗口多维评分 + 防抖滞回 + 无感热切换）**：
  - 突破传统 `urltest` 仅按单次最低延迟频繁抖动的局限，内置纯 Go 评分调度引擎，基于最近 10 次真实探测综合评估 **成功率 + 平均延迟 + 延迟抖动（Jitter）**，提供 **粘性稳态优先**（默认：成功率 65% / 延迟 25% / 抖动 10%）与 **低延迟优先**（45% / 45% / 10%）两种策略。
  - **故障秒级熔断 + 冷却防抖**：连续失败达到阈值（默认 2 次）立即熔断切至最高分健康节点；常规波动受冷却时间（默认 300s）与领先阈值（默认 +25%）保护，杜绝跨境网络抖动引起的频繁切换；长期高延迟或丢包自动降级切走。
  - **零中断热切换**：通过本机 Clash API 动态切换 `selector` 出口，**不重启 `sing-box`、不断开已有长连接**；支持随时手动点选「设为当前」并记录切换历史与原因。
  - **全链路复用**：代理组既可直接作为「概览」设备出口、「分流规则」目标/兜底出口（`final`），也可绑定独立 `mixed` 端口供指纹浏览器或程序调用。
- **双核联动（`sing-box` + `Xray` sidecar）**：
  - `sing-box` 负责 `TPROXY`（`12345` USB 客户端透明代理 / `12346` 手机本机透明代理）、防污染 DNS（`15353`）以及多端口 `mixed` 出口分发。
  - `Xray` sidecar 自动桥接 `vless+xhttp` 等协议，统一在 Web 面板管理、测速与热重载。
- **Android 9 ~ 15 全版本通用化（ConfigFS + 多网卡自适应）**：
  - 同时兼容 Android 9 传统 `android_usb` 与 **Android 10~15 ConfigFS**（`/config/usb_gadget/g1/functions/{rndis.*,ncm.*}` 固定虚拟 MAC + UDC 拔插检测）。
  - 自动探测 USB 共享网卡名（`rndis0` / `usb0` / `ncm0`）与上游 WAN 接口（`wlan0` / `rmnet_data*` / `ccmni*` / `eth0`），支持 Windows RNDIS 与原生 USB NCM 驱动。
  - 针对 Android 11~15 自动关闭 eBPF 共享卸载（`tether_offload_disabled=1`）、启用 `iptables -w 2` 锁等待并将转发规则插入 `FORWARD` 链首（绕过 `tetherctrl_FORWARD` 默认 `DROP`）。
- **纯 Go 零依赖 Web 管理控制台（`http://192.168.42.129:8090`，支持中英文一键切换）**：
  - **全界面中英双语即时切换**：顶部内置 `中文 | EN` 切换开关（自动识别浏览器语言并记忆偏好，支持 `?lang=en/zh`），零刷新即时切换全部页面、弹窗、状态标签与提示信息。
  - **设备与源 IP 分流**：自动发现接入设备，支持按源 IP / CIDR 一键分配出口节点或代理组，保存前自动执行 `sing-box check` 校验并热重启。
  - **批量导入与真连接测速**：一键批量导入 `vless://`、`vmess://`、`hysteria2://`、`tuic://`、`ss://`、`trojan://` 链接，支持单节点/全量真连接延迟与出口 IP 探测。
  - **实时连接与流量监控**：反代本机 Clash API（`127.0.0.1:9090`），实时查看连接明细、上下行速率与日志。
  - **面板内一键检查与在线热升级**：直接在 Web 控制台检查 GitHub Releases 最新版本，提供「仅升级面板 (~7 MB，3 秒热重启不断网)」与「全量升级含内核 (~32 MB)」两档模式，升级前强制校验 `SHA256SUMS.txt`、ARM64 ELF 头与 `sing-box check`，保留全部个人配置。
- **零知识端到端加密云同步 & 邀请码多账号体系（Cloudflare Workers + KV）**：
  - **换机 / 重装秒级无损恢复**：不用手动保管配置文件或复杂 Token，刷好新手机后输入 **账号 + 密码** 登录，即可拉取名下所有设备的最近 15 个版本一键恢复（自动校验 `xray -test` 与 `sing-box check`，失败自动回滚）。
  - **既可复用默认服务，也可自建当管理员**：省事可直接填入默认云同步地址凭邀请码注册使用；更在意数据自主权时，用 Cloudflare 免费额度 3 分钟部署自有同步域名即可成为**管理员**，通过**发放/停用/限次邀请码**严格控制哪些小号或朋友可以注册接入。
  - **真·零知识端到端加密**：所有节点与规则在手机本地先经密码派生密钥做 `gzip + AES-256-GCM` 加密再上传，云端只存密文——**服务端和管理员均无法解密任何用户的配置**，多账号完全隔离，同时支持离线本地加密/明文文件导入导出。
- **24/7 长期通电硬件保护**：自动启用三星 `store_mode=1` 零售护电模式（电量维持 60%~70% 不断电防鼓包），附可选横屏 AOD 桌面时钟解锁脚本。
- **TWRP 离线 USB 流式整机备份 / 恢复**：内置 PowerShell 自动化脚本，绕过 Android 9 `ext4 RO_COMPAT_QUOTA` 限制（`-o ro,noload` 只读挂载 + 8 核 `pigz` USB 直写 PC 硬盘 + `SHA256SUMS.txt` 校验）。

### 界面预览

> **首页「概览与设备分配」（见顶部主图）典型玩法**：
> 1. **宿主机 + 多台虚拟机各自独立出口 IP**：将 VMware / Hyper-V / VirtualBox 虚拟机网卡桥接到手机 USB 网卡并配置不同静态 IP（如 `.252` / `.10` / `.11`，网关与 DNS 统一填 `192.168.42.129`），在首页列表中为每台机器分别选定出口（例如宿主机走「美国代理组」、Win10 虚拟机走「日本节点」、另一台走 `direct` 直连），点击 **「保存生效」** 自动校验并热重载。
> 2. **未开机提前预配 & 备注管理**：点击 **「+ 手动分配 IP」** 可为尚未启动的虚拟机提前绑定好出口与备注，开机即生效；列表实时展示每台设备的在线状态、MAC 地址与活跃连接数。
> 3. **手机本机独立分流**：第一行「本机」可直接切换手机自身桌面应用的出口（`direct` 或任意节点/代理组），与 USB 下挂的电脑、虚拟机完全互不影响。

#### 节点管理、订阅同步与多端口映射（链式代理 + GeoIP 归属测速 + 折叠订阅组）

![节点管理、订阅同步与多端口映射](https://image.5202021.xyz/api/rfile/android-usb-gateway-nodes-v163-hd.png)

> **多端口独立出口用法**：
> 1. 点击右上角 **「自动分配端口 (20001+)」** 批量生成，或在单行输入端口后点 **「设端口」**（支持普通节点、智能代理组与 `direct`）。
> 2. **指纹浏览器多窗口分 IP**（BitBrowser / AdsPower / HubStudio 等）：代理类型选 `SOCKS5` 或 `HTTP`，主机填 `192.168.42.129`，端口填对应端口号（无需账密），各窗口即刻独立出口，且不干扰电脑默认的 USB 透明代理。
> 3. **终端 / 脚本 / 虚拟机指定出口**：直接指向 `socks5h://192.168.42.129:20001` 或 `http://192.168.42.129:20001`（例如 `curl -x socks5h://192.168.42.129:20001 https://ip.sb`）。

#### 智能代理组（多维评分 + 防抖滞回 + 无感热切换）

![智能代理组](https://image.5202021.xyz/api/rfile/android-usb-gateway-groups.png)

> **智能代理组用法与优势**：
> 1. 点击 **「+ 新建代理组」**，勾选多条同区域或备用线路，选择策略（**粘性稳态优先** 或 **低延迟优先**），按需调整探测周期、连续失败熔断次数、切换冷却时间与评分领先阈值。
> 2. 后台通过 Clash API 定时真连接探测并按滑动窗口（最近 10 次）计算综合得分：**单节点宕机秒级熔断切走，健康波动期防抖不乱跳，切换过程不重启 `sing-box`、不断开已有连接**。
> 3. 创建完成后，既可在 **「概览」** 分配给整台 PC/虚拟机、在 **「分流规则」** 设为目标/兜底出口，也可在 **「节点管理」** 为该代理组绑定一个固定 `mixed` 端口（客户端只配一次端口，永久享有高可用自动故障转移）。

#### 分流规则（域名后缀 / 目标 IP / 规则集 / 源 IP 分流）

![分流规则](https://image.5202021.xyz/api/rfile/android-usb-gateway-rules.png)

#### 零知识云端备份恢复 & 管理员邀请码管理

![云端备份恢复与邀请码管理](https://image.5202021.xyz/api/rfile/android-usb-gateway-sync.png)

> **设计初衷与两种用法**：
> - **为什么做这个功能**：闲置手机 24/7 当软路由，最怕遇到刷机重装、换备用机或误改规则后得重新导入几十条节点。开启云同步后，配置变更会自动防抖加密上传（每台设备保留最近 15 个历史版本），换机后无需保存任何 Token 或文件，直接输入 **账号 + 密码** 即可一键无损恢复。
> - **方式一 · 复用默认云同步地址（零部署、省心即用）**：在一键部署脚本或面板中直接选用默认云同步地址，使用邀请码注册账号即可立刻开始同步。所有数据都在手机本地先经 `AES-256-GCM` 端到端加密，**即使复用默认/他人搭建的服务端，对方也完全无法解密你的任何节点和配置**。
> - **方式二 · 用 Cloudflare Workers 免费自建专属地址（自己当管理员，凭邀请码开小号）**：如果更希望数据存在自己的 Cloudflare 账号下（或给多台机器 / 朋友共用），只需 3 分钟部署本仓库的 `cloudflare-worker/worker.js`（免费额度即可）并在面板填入自己的域名：
>   1. 配置为管理员的账号登录后，底部会自动解锁 **「管理员：邀请码与账号管理」** 面板；
>   2. 新账号**必须凭管理员发放的邀请码才能注册**（支持自定义邀请码、限制使用次数与有效期、随时停用或删除），彻底杜绝陌生人蹭容量；
>   3. 管理员既能管理小号/朋友的准入，也同样无法解密其他账号的配置密文，不同账号数据完全隔离。
> - **离线兜底**：即使不开启任何云同步，也支持在面板一键导出/导入本地加密备份文件或明文 JSON。

### 架构总览

```mermaid
flowchart LR
  PC["Windows / Linux / VM - USB RNDIS / NCM (192.168.42.x)"] -->|"TCP/UDP + DNS"| RNDIS["Android rndis0 / usb0 / ncm0 (192.168.42.129/24)"]
  RNDIS -->|"TPROXY :12345 / DNS :15353"| SB["sing-box (linux/arm64) - TPROXY + DNS + Mixed :20001+"]
  HS["Wi-Fi 共享热点终端 (192.168.43.x)"] -->|"TPROXY :12347 / DNS :15354"| SB
  APP["Android 本机应用 (可按包名豁免)"] -->|"OUTPUT mark 0x2 → :12346"| SB
  SB <-->|"VLESS-XHTTP 本地桥接"| XR["Xray sidecar (linux/arm64)"]
  SB -->|"wlan0 / 4G SIM 双线"| NET["Internet / Proxy Nodes"]
  PANEL["s8-panel Web 控制台 (:8090 仅限 USB 内网)"] <--> SB
  PANEL <-->|"AES-256-GCM E2EE"| CF["Cloudflare Workers + KV (零知识云同步)"]
```

### 目录结构

```text
.
├── main.go                           # s8-panel 入口（含版本注入与 -version 校验）
├── internal/
│   ├── balancer/                     # 节点测速与负载均衡调度
│   ├── config/                       # sing-box / Xray 配置读写、校验与快照打包
│   ├── server/                       # HTTP API、Clash API 反代与内嵌 Web 前端
│   ├── syncer/                       # 零知识 E2EE 云同步引擎（内置 Mozilla CA）
│   ├── sysinfo/                      # 电池、内存、多网卡 ARP 设备与系统指标采集
│   ├── updater/                      # 面板内在线检查与 SHA-256 校验热升级引擎
│   └── uri/                          # 代理分享链接解析器
├── cloudflare-worker/
│   ├── worker.js                     # Cloudflare Worker v3（多账号 + 管理员邀请码）
│   ├── wrangler.toml.example         # Worker 部署配置模板
│   └── README.md                     # 云同步后端部署说明
├── magisk-module/                    # Magisk / KernelSU / APatch 刷机模块源码模板
│   ├── module.prop
│   ├── customize.sh
│   ├── service.sh                    # Android 9-15 ConfigFS/TPROXY 看门狗与电池保护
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

### 快速开始

#### 方式一：已 Root 手机插电脑「一键全自动部署」（最推荐）

适用环境：已 Root（Magisk / KernelSU / APatch）并开启「USB 调试」的安卓手机（Android 9~15 均兼容），**电脑端无需提前装 Go、Git 或 ADB**。

以**管理员身份**打开 PowerShell，直接运行：

```powershell
# 一行远程命令自动部署（自动补齐 ADB -> 下载校验最新 Release -> 静默刷入 -> 重启 -> 自动配 Windows 网卡 -> 可选云同步恢复）
irm https://raw.githubusercontent.com/shao-ye/android-usb-gateway/main/scripts/install.ps1 | iex
```

或克隆/下载仓库后直接双击 `scripts\install.bat`（自动申请管理员权限），或在 PowerShell 中运行：

```powershell
.\scripts\install.ps1 -DryRun                              # 仅预检设备、Root、TPROXY，不做任何修改
.\scripts\install.ps1                                      # 完整一键部署（第 6 步可选：跳过 / 默认云同步地址 / 自定义地址）
.\scripts\install.ps1 -ZipPath .\android-usb-gateway-magisk-v1.3.2.zip  # 离线包部署
.\scripts\install.ps1 -Proxy http://127.0.0.1:10808        # 通过本地代理下载 GitHub Release
```

#### 方式二：手动下载 Magisk 模块包刷入

1. 在 [Releases](../../releases) 下载最新 `android-usb-gateway-magisk-vX.Y.Z.zip`（已由 GitHub Actions 自动打包 `s8-panel` + `sing-box` + `xray` + `geoip-cn.srs`）。
2. 在手机 Magisk / KernelSU / APatch 中「模块 → 从本地安装」刷入并重启手机。
3. 用 USB 数据线连接电脑，将电脑上识别到的 RNDIS / NCM 网卡设为静态 IP：
   - IP 地址：`192.168.42.252`（或 `192.168.42.x`）
   - 子网掩码：`255.255.255.0`
   - 默认网关：`192.168.42.129`
   - 首选 DNS：`192.168.42.129`
4. 浏览器打开 **`http://192.168.42.129:8090`**，导入节点、配置分流规则，或直接登录云端同步一键恢复历史配置。

#### 方式三：从源码编译并通过 ADB 热部署

环境要求：Go 1.22+、ADB（手机开启 USB 调试并具备 Root 权限）。

```powershell
# 运行单元测试 + 交叉编译 linux/arm64 + 自动推送至已连接设备并重启服务
.\build_and_deploy.ps1

# 可选：构建时注入默认云同步域名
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

### 安全说明

- Web 管理控制台默认仅允许本机回环（`127.0.0.1`）与 USB 内网网段（`192.168.42.0/24`）访问，且 `service.sh` 会在 `wlan+`、`rmnet_data+`、`ccmni+`、`eth+` 等外部接口自动 `DROP` 对 `8090`、`15353` 及 `20000:29999` 端口的入站请求。
- 本仓库不包含任何私人代理节点、密钥、Cloudflare KV ID 或设备序列号；请勿将包含个人节点的 `s8-gateway.json` 或 `cloudflare-worker/wrangler.toml` 提交到公开仓库（均已加入 `.gitignore`）。
- 可通过创建 `/data/adb/modules/s8_gateway/exempt-packages.txt`（每行一个 Android 包名）动态豁免不需要走透明代理的本机应用。

### 开源许可与内核说明

本项目采用 [MIT License](LICENSE) 开源。`s8-panel` Go 控制面全部基于 Go 标准库实现，并通过外部进程方式调用 `sing-box`（GPL-3.0）与 `Xray-core`（MPL-2.0）；GitHub Actions Release 打包流程会自动拉取上游官方 `sing-box` 与 `Xray-core` 二进制文件以便用户开箱即用。

### 💬 交流与反馈

欢迎加入 [Telegram 交流群](https://t.me/AndroidUSBGateway)，讨论使用问题、功能建议和版本更新。

### ❤️ 赞助支持

开源不易，如果这个项目帮到了你，可以请作者喝杯咖啡 ☕

国际用户可以通过 [GitHub Sponsors](https://github.com/sponsors/shao-ye) 支持项目（隐私赞助不会公开身份）：

[![GitHub Sponsors](https://img.shields.io/badge/GitHub_Sponsors-%E8%B5%9E%E5%8A%A9%E9%A1%B9%E7%9B%AE-EA4AAA?style=for-the-badge&logo=githubsponsors&logoColor=white)](https://github.com/sponsors/shao-ye)

中国大陆用户可以使用微信或支付宝：

[![请我喝杯咖啡](https://img.shields.io/badge/%E2%98%95_%E8%AF%B7%E6%88%91%E5%96%9D%E6%9D%AF%E5%92%96%E5%95%A1-%E5%BE%AE%E4%BF%A1%20%2F%20%E6%94%AF%E4%BB%98%E5%AE%9D-07C160?style=for-the-badge&logo=wechat&logoColor=white)](#-%E8%B5%9E%E5%8A%A9%E6%94%AF%E6%8C%81)

<details>
<summary>📱 点击展开微信赞赏码 / 支付宝收款码</summary>
<br>
<p>
  <img src="docs/donate-wechat.jpg" alt="微信赞赏码" height="260">
  <img src="docs/donate-alipay.png" alt="支付宝收款码" height="260">
</p>
</details>

### 免责声明

本项目仅用于在**本人自有设备**上对你**自己拥有合法使用权**的网络节点进行透明网关路由、端口分发与多环境调试等技术用途。使用者须严格遵守所在国家和地区的法律法规，并对自己的使用行为负全部责任。作者不对任何滥用行为承担责任。

---

## English

**Skip buying an x86 soft-router or flashing OpenWrt — connect a spare rooted Android phone to any Wi-Fi network or use its physical SIM / eSIM cellular data to turn it into a pocket OpenWrt-class transparent proxy router. Plug in USB for your PC & VMs, or run completely cable-free via Wi-Fi Hotspot for nearby phones, tablets & laptops — with zero intrusion on any upstream network.**

![Spare Android Pocket Soft-Router for All Devices](https://image.5202021.xyz/api/rfile/android-usb-gateway-cartoon-en-v141.jpg)

> [!TIP]
> **Non-Destructive Coexistence with Stock Android**: This project runs as a lightweight Magisk / KernelSU / APatch module in the background — **it does NOT wipe, flash over, or replace your Android OS**. Your phone remains a fully normal Android device (apps, calls, and media keep working with zero `VpnService` conflict), and uninstalling the module cleanly reverts everything.

- **Zero Intrusion on Upstream Networks (Any Wi-Fi / SIM / eSIM)**: Connect the phone to any home, office, hotel, or cafe Wi-Fi — or run directly over physical SIM / eSIM cellular data — with **zero changes to upstream routers, gateways, or DHCP**, leaving every host network completely untouched.
- **Works Both Wired & Cable-Free**: Plug in a USB cable to transparently route your PC with anti-pollution DNS and split routing (unplug to restore); **or run completely without a USB cable via Wi-Fi Hotspot** (supports RSDB concurrent 5 GHz upstream Wi-Fi + 2.4 GHz hotspot) so nearby phones, tablets, and laptops connect with zero proxy apps.
- **Concurrent Per-Device, Per-VM & Per-Profile Egress Isolation**: Assign distinct proxy nodes to multiple devices connected via **USB cable and Wi-Fi Hotspot at the same time**, with true **Dual-WAN concurrency** (for example, **Device A routes over the phone's Wi-Fi network while Device B routes over the phone's SIM / eSIM cellular data** simultaneously); if your connected PC also runs **multiple VMs or antidetect browser profiles**, every single VM and browser window can be bound to its own independent egress IP (including native 4G cellular ports) and run concurrently with full isolation.
- **OpenWrt-like Web Admin + Power Features Built In**: Includes a bilingual (ZH/EN) pure-Go Web control panel that goes beyond a traditional router — **hotspot client tree with remote toggle & MAC kick/block**, **SIM / eSIM 4G Dual-WAN direct egress with anti-leak Wi-Fi lock**, **per-node/per-group `SOCKS5/HTTP` multi-port egress for antidetect browsers**, **multi-factor scored Smart Proxy Groups with zero-drop hot-failover**, **1-click in-panel online upgrades**, **zero-knowledge Cloudflare Workers cloud sync**, and **offline TWRP USB-streaming backups** (Samsung Galaxy S8 & any rooted Android 9–15 `arm64-v8a` device).

> Tech stack: pure Go standard library control plane (zero third-party deps, single `linux/arm64` static binary with embedded Mozilla Root CA) + `sing-box` + `Xray` sidecar, with zero Android `VpnService` conflict.

![Web Control Panel Overview](https://image.5202021.xyz/api/rfile/android-usb-gateway-panel-en-v141.png)

### At a Glance: 6 Concurrent Workflows

![Android USB Gateway 6 Concurrent Workflows on One Spare Phone](https://image.5202021.xyz/api/rfile/android-usb-gateway-scenarios-en-v141.png)

### Highlights

- **Plug-and-Play USB RNDIS / NCM Transparent Gateway**: A persistent Magisk / KernelSU / APatch watchdog maintains USB tethering, pins the virtual MAC (`02:42:42:00:00:01` / `02`) and gateway IP (`192.168.42.129/24`), and routes connected PCs/VMs cleanly through `iptables TPROXY` — plug in to proxy, unplug to restore.
- **Per-Device Transparent Egress Assignment (Host + Multiple VMs + Phone Isolated)**:
  - **One Host, Multiple VMs, Independent Egress IPs**: Bridge VMware / Hyper-V / VirtualBox VMs to the phone's USB adapter on `192.168.42.0/24` with distinct static IPs (e.g. host `.252`, VM-A `.10`, VM-B `.11`; gateway & DNS `192.168.42.129`) and assign each machine its own node, Smart Proxy Group, or `direct` egress directly from the Overview dashboard — zero in-guest proxy software, full TCP/UDP transparent isolation.
  - **Auto-Discovery + Pre-Provisioning**: Automatically detects connected devices via ARP with live online state, MAC address, and active connection counts; supports **"+ Assign IP Manually"** to pre-configure offline VMs with custom labels before boot.
  - **Independent Phone Local Routing (Zero `VpnService` Conflict)**: Routes the Android device's own user apps (`uid ≥ 10000`) through kernel `TPROXY :12346` with its own independent outbound selector, without occupying Android's VPN slot.
- **Phone Wi-Fi Sharing Hotspot Transparent Proxy & Remote Control (New in `v1.4.0`)**:
  - **Independent Hotspot Egress**: Automatically captures Android 9–15 SoftAP / Wi-Fi Sharing interfaces (`swlan0` / `ap0` / `softap0` / `wlan1`) via dedicated `TPROXY :12347` and isolated DNS (`:15354`), giving connected phones/tablets zero-config transparent routing separate from the USB host PC (supports concurrent 5 GHz upstream Wi-Fi + 2.4 GHz RSDB hotspot on Samsung devices).
  - **Collapsible Client Tree, Remote Toggle & Kick/Block**: Toggle the phone's Wi-Fi Sharing hotspot directly from the Web console, expand/collapse connected hotspot clients under the hotspot row, override egress per client, or **Kick & Block / Unblock** unwanted MACs (kernel `raw PREROUTING` MAC drop + instant Clash connection termination + best-effort `hostapd` deauth).
  - **MAC-Based IP Drift Auto-Migration**: Automatically binds assigned devices by MAC so if DHCP reassigns a new IP after a lease refresh or hotspot restart, `/32` route rules, DNS detours, and labels migrate seamlessly within 5 seconds; includes 1-click device config removal and auto-populated rule notes.
- **SIM 4G Cellular Dual-WAN Direct Egress & Anti-Leak Wi-Fi Lock (New in `v1.4.0`)**:
  - **Concurrent Home Wi-Fi + SIM 4G**: Enable `cellular-direct` in one click to keep both `wlan0` and cellular `rmnet_data*` online simultaneously — assign native carrier 4G IPs to hotspot clients or bind a dedicated `SOCKS5/HTTP` mixed port for antidetect browser profiles, plus **1-click Rotate 4G IP** without dropping the host PC's Wi-Fi.
  - **Dual-Layer Zero-Leak Protection**: With **Lock host to Wi-Fi only** enabled, all regular proxies, `direct`, and Xray outbounds hard-bind to `wlan0` while kernel `FORWARD` drops `rndis0/hotspot → rmnet_data+`, guaranteeing zero cellular fallback even if home Wi-Fi goes down.
- **Real Exit GeoIP Probing, Proxy Group Region Lock & Subscription Region Auto-Splitting (New in `v1.6.0`)**:
  - **Single-Request GeoIP Attribution**: Node probes automatically return real exit IP, country flag / ISO-2 code, city, and ISP/Org (e.g. `🇺🇸 US · Oklahoma City · AT&T`), displayed across both **Nodes** and **Smart Proxy Groups** with one-click batch probing per subscription or group.
  - **Proxy Group Region Lock (Anti-Drift Protection)**: Lock any Smart Proxy Group to a country code (e.g. `US`, `JP`, `SG`) — failover strictly restricts candidates to matching-country members, and if the active member's real exit IP drifts to another country, it immediately fails over (bypassing cooldown) to protect antidetect browser / account sessions.
  - **Region Auto-Splitting, Cache Invalidation & Drift Eviction**: Subscriptions support **"Auto-Split by Verified Region + Region Lock"** (auto-creating `GLaDOS-US`, `GLaDOS-JP`, `GLaDOS-SG` while keeping unverified anonymous nodes isolated until probed). On manual or scheduled subscription updates, endpoint changes invalidate stale GeoIP cache, trigger lightweight background re-probing, and automatically evict drifted nodes from locked groups (both auto-split and manual).
- **Subscription Manager (3-in-1 Auto-Detect + Proxy Fetch + Collapsible Groups + Scheduled Sync, New in `v1.5.0`)**:
  - **Zero-Dependency 3-in-1 Parser**: Paste a native `sing-box / SFA` JSON subscription (losslessly preserving `AnyTLS` & 1.14+ options), `Shadowrocket` Base64 / URI subscription (incl. `anytls://`), or `Clash / Mihomo YAML` URL — auto-detects format and parses `Subscription-Userinfo` usage & expiry headers.
  - **Scoped Isolation & Power Filters**: Syncing updates only nodes owned by that subscription while keeping manual/residential nodes and existing port assignments intact; supports fetching via an existing proxy/group, include/exclude keyword filters (e.g. drop `X5` nodes), tag prefixes, auto-syncing into a Smart Proxy Group, and 6h/12h/24h background schedules.
- **Chained Proxying (`detour` Dialer Relay) & Residential `HTTP/HTTPS/SOCKS5` URI Import (New in `v1.4.2`)**:
  - **1-Click Residential Proxy Import**: Batch URI import now supports `http://` (including token-only auth with empty password), `https://`, `socks://`, `socks5://`, and `socks5h://` (including Base64 credentials), with an optional batch-wide upstream relay selector.
  - **Full-Stack Relay Chaining & Guardrails**: Assign an upstream relay (`detour`) per landing node directly in the Nodes table — supporting regular nodes, Xray `vless-xhttp` relays, **Smart Proxy Groups with auto-failover**, or `cellular-direct` 4G — with automatic `bind_interface` conflict stripping, cycle detection, cascade cleanup on deletion, DoH (`:443`) DNS resolution for HTTP proxies, and end-to-end latency/IP probing.
- **Per-Node & Per-Group Multi-Port Egress (`mixed` SOCKS5 + HTTP, Zero Desktop Client)**:
  - Assign a dedicated `mixed` port (`20001+`, one-click auto-assign or custom) to **any node, smart proxy group, or `direct`** — each port speaks both SOCKS5 and HTTP simultaneously and binds exclusively to the USB subnet (`192.168.42.129`) & loopback.
  - Runs **in parallel with USB `TPROXY`** without interfering with system-wide routing: ideal for **antidetect browsers** (BitBrowser, AdsPower, HubStudio — one unique egress IP per profile with zero desktop proxy client), VMs, or CLI tools (`curl -x socks5h://192.168.42.129:20001 https://ip.sb`).
  - **Bind a fixed port to a Smart Proxy Group** (e.g. `192.168.42.129:20010`) so client apps keep a static endpoint while automatically benefiting from health-scored failover behind the scenes.
  - **USB Subnet Only**: All dedicated ports listen/allow only `192.168.42.0/24` and loopback (never exposed on Wi-Fi LAN); `vless+xhttp` nodes bridged by the Xray sidecar expose the exact same standard port format.
- **Smart Proxy Groups (Sliding-Window Multi-Factor Scoring + Hysteresis + Hot-Failover)**:
  - Built-in pure-Go scoring engine (`internal/balancer`) evaluates members over a 10-sample sliding window combining **success rate, mean latency, and jitter** — supporting **Sticky Stability** (`65% / 25% / 10%`, default) and **Low Latency** (`45% / 45% / 10%`) modes.
  - **Circuit-breaker failover + anti-flap hysteresis**: immediately switches away after consecutive failures (default `2`), while cooldown (`300s`) and score-margin (`+25%`) guards prevent noisy flapping on cross-border jitter; chronically slow or lossy nodes degrade gracefully.
  - **Zero-downtime switching**: updates the `selector` live via local Clash API **without restarting `sing-box` or dropping active connections**; supports manual **"Use Now"** override with full switch history.
  - **Usable Everywhere**: Assign a Smart Proxy Group as a device egress, routing rule target, fallback (`final`), or bind it to its own dedicated `mixed` port.
- **Dual-Core Architecture (`sing-box` + `Xray` sidecar)**:
  - `sing-box` handles USB (`12345`) & local (`12346`) `TPROXY`, anti-pollution DNS (`15353`), and multi-port `mixed` egress.
  - `Xray` sidecar transparently bridges `vless+xhttp` nodes into the exact same panel, speed test, and multi-port workflow.
- **Android 9–15 Universal Support (ConfigFS + Multi-NIC Auto-Detection)**:
  - Dual-stack USB gadget MAC pinning for both legacy `android_usb` (Android 9) and modern **ConfigFS** (`/config/usb_gadget/g1/functions/{rndis.*,ncm.*}`, Android 10–15) with UDC hot-plug detection.
  - Auto-detects USB interfaces (`rndis0` / `usb0` / `ncm0`) and upstream WANs (`wlan0` / `rmnet_data*` / `ccmni*` / `eth0`), supporting both Windows RNDIS and native USB NCM drivers.
  - Disables Android 11–15 eBPF tether offload (`tether_offload_disabled=1`), enables `iptables -w 2`, and inserts `FORWARD` rules at chain head ahead of `tetherctrl_FORWARD`.
- **Pure-Go Embedded Web Control Panel (`http://192.168.42.129:8090`, Bilingual ZH/EN)**:
  - **Instant ZH/EN Switcher**: Built-in `中文 | EN` topbar toggle (auto-detects browser locale, remembers preference, supports `?lang=en/zh`) translating every tab, modal, badge, and prompt live without reloading.
  - **Per-Device & Source-IP Routing**: Auto-discovers connected devices, assigns egresses per source IP / CIDR, and runs `sing-box check` before hot-reloading.
  - **Batch URI Import & Real-Connection Probing**: Bulk import `vless://`, `vmess://`, `hysteria2://`, `tuic://`, `ss://`, and `trojan://` URIs with real-connection RTT & exit-IP probing.
  - **Live Connections & Logs**: Proxies the local Clash API (`127.0.0.1:9090`) to inspect active sessions, traffic counters, and gateway logs.
  - **In-Panel 1-Click Update Check & Hot Upgrade**: Checks GitHub Releases directly from the console with **"Upgrade Panel Only (~7 MB, 3s hot restart, zero drop)"** and **"Full Upgrade w/ Cores (~32 MB)"** modes — mandating `SHA256SUMS.txt`, ARM64 ELF header, and `sing-box check` validation while preserving all personal configs.
- **Zero-Knowledge E2EE Cloud Sync & Invite-Only Multi-Tenant System (Cloudflare Workers + KV)**:
  - **Effortless Re-Flash / Device Swap Recovery**: No config files or tokens to store manually — after flashing a new phone, just sign in with **Username + Password** to restore any of the last 15 snapshots per device (with automatic `xray -test` & `sing-box check` rollback protection).
  - **Reuse Default Endpoint OR Self-Host as Admin**: Use a default/shared sync endpoint immediately with zero setup, or deploy `cloudflare-worker/worker.js` to your own Cloudflare free-tier domain in 3 minutes to become the **Admin** — issuing, limiting, expiring, or revoking **invite codes** so only authorized accounts/friends can register.
  - **True End-to-End Zero-Knowledge Security**: Every snapshot is locally `gzip + AES-256-GCM` encrypted with keys derived from your password before upload — **neither the server nor any Admin can decrypt another user's nodes or rules**; offline encrypted/plain local file export & import are also built in.
- **24/7 Battery Protection & Offline TWRP Full Backup**:
  - Automatically enables Samsung retail `store_mode=1` (60%–70% charge cap) to prevent battery swelling (with optional landscape AOD desk-clock script).
  - Built-in PowerShell scripts bypass Android 9 `ext4 RO_COMPAT_QUOTA` (`-o ro,noload` + 8-core `pigz` USB streaming directly to PC storage + `SHA256SUMS.txt` verification).

### Console Previews

> **Overview & Device Egress Assignment (see hero screenshot above) — Key Workflows**:
> 1. **Host PC + Multiple Bridged VMs with Independent Egress IPs**: Bridge VMware / Hyper-V / VirtualBox VM NICs to the phone's USB adapter with distinct static IPs (`.252` / `.10` / `.11`; gateway & DNS `192.168.42.129`), pick a different outbound per machine (e.g. Host → `US-Auto`, Win10 VM → `direct`, Linux VM → `JP-Tokyo-VLESS`), and click **Apply** to validate and hot-reload.
> 2. **Pre-Provision Offline VMs & Live Monitoring**: Click **"+ Assign IP Manually"** to pre-bind egresses and labels for VMs before they even boot; view live online state, MAC addresses, and active connection counts per IP.
> 3. **Independent Phone Local Routing**: The top **"Local Phone"** row switches the phone's own user apps (`direct` or any node/group) completely independently from USB-attached PCs and VMs.

#### Nodes, Subscriptions & Multi-Port Egress (Chained Relay + GeoIP Probe + Collapsible Subscriptions)

![Nodes, Subscriptions & Multi-Port Egress](https://image.5202021.xyz/api/rfile/android-usb-gateway-nodes-en-v163-hd.png)

> **How to Use Multi-Port Egress**:
> 1. Click **"Auto-Assign Ports (20001+)"** for batch assignment or type a custom port and click **"Set"** (works for single nodes, Smart Proxy Groups, and `direct`).
> 2. **Antidetect Browsers (BitBrowser / AdsPower / HubStudio)**: Choose `SOCKS5` or `HTTP`, enter host `192.168.42.129` and the assigned port (no username/password needed) — every profile gets its own dedicated IP alongside the PC's transparent gateway.
> 3. **CLI / Scripts / VMs**: Point directly to `socks5h://192.168.42.129:20001` or `http://192.168.42.129:20001` (e.g. `curl -x socks5h://192.168.42.129:20001 https://ip.sb`).

#### Smart Proxy Groups (Multi-Factor Scoring + Anti-Flap Hysteresis + Hot-Failover)

![Smart Proxy Groups](https://image.5202021.xyz/api/rfile/android-usb-gateway-groups-en.png)

> **How to Use Smart Proxy Groups**:
> 1. Click **"+ New Group"**, pick regional/fallback members, choose **Sticky Stability** or **Low Latency**, and tune probe interval, circuit-breaker failure count, cooldown, and switch margin.
> 2. The background engine probes members via Clash API over a 10-sample sliding window: **downed nodes fail over in seconds, healthy jitter never flaps, and switches happen without restarting `sing-box` or dropping existing sessions**.
> 3. Reuse any group across **Overview** (device egress), **Rules** (target / `final`), or **Nodes** (bind a pinned `mixed` port like `:20010` so clients configure once and get automatic HA forever).

#### Routing Rules (Domain Suffix, Target CIDR, Rule-Set & Source IP)

![Routing Rules](https://image.5202021.xyz/api/rfile/android-usb-gateway-rules-en.png)

#### Zero-Knowledge E2EE Cloud Sync & Admin Invite Management

![Cloud Sync & Admin Invite Management](https://image.5202021.xyz/api/rfile/android-usb-gateway-sync-en.png)

> **Design Intent & Two Ways to Use It**:
> - **Why It Exists**: Running a spare phone 24/7 as a router means you may eventually re-flash, swap hardware, or break a routing rule — re-importing dozens of nodes manually is painful. Cloud Sync automatically uploads debounced encrypted snapshots (up to 15 versions per device), letting you restore any phone with just your **Username + Password** — no tokens or backup files to track.
> - **Option 1 · Reuse the Default Sync Endpoint (Zero Setup)**: Pick the default endpoint during one-click install or in the panel and register with an invite code to start syncing immediately. Because everything is encrypted locally with `AES-256-GCM` before leaving the phone, **even on a shared/default server, the operator cannot read any of your nodes or rules**.
> - **Option 2 · Self-Host on Cloudflare Workers Free Tier (Be Your Own Admin & Gate Sign-Ups with Invites)**: If you prefer full ownership of your encrypted storage (or want to share a private sync hub with extra accounts or friends), deploy `cloudflare-worker/worker.js` to your own domain in ~3 minutes and enter that URL in the panel:
>   1. Signing in with an Admin account unlocks the bottom **"Admin: Invite Codes & Accounts"** panel;
>   2. **New accounts can only register with an Admin-issued invite code** (configurable custom code, max uses, expiration, instant disable/delete), preventing unauthorized public sign-ups;
>   3. Accounts stay strictly isolated and zero-knowledge — even Admins cannot decrypt other users' configs.
> - **Offline Fallback**: Prefer staying 100% offline? Export or restore encrypted backup files or plain JSON locally at any time.

### Architecture

```mermaid
flowchart LR
  PC["Windows / Linux / VM - USB RNDIS / NCM (192.168.42.x)"] -->|"TCP/UDP + DNS"| RNDIS["Android rndis0 / usb0 / ncm0 (192.168.42.129/24)"]
  RNDIS -->|"TPROXY :12345 / DNS :15353"| SB["sing-box (linux/arm64) - TPROXY + DNS + Mixed :20001+"]
  HS["Wi-Fi Hotspot Clients (192.168.43.x)"] -->|"TPROXY :12347 / DNS :15354"| SB
  APP["Android User Apps (per-package bypass)"] -->|"OUTPUT mark 0x2 → :12346"| SB
  SB <-->|"VLESS-XHTTP Local Bridge"| XR["Xray sidecar (linux/arm64)"]
  SB -->|"wlan0 / 4G SIM Dual-WAN"| NET["Internet / Proxy Nodes"]
  PANEL["s8-panel Web Console (:8090 USB LAN only)"] <--> SB
  PANEL <-->|"AES-256-GCM E2EE"| CF["Cloudflare Workers + KV (Zero-Knowledge Sync)"]
```

### Project Structure

```text
.
├── main.go                           # s8-panel entry point (version injection & -version check)
├── internal/
│   ├── balancer/                     # Multi-factor scoring & Clash API hot-failover engine
│   ├── config/                       # sing-box / Xray config manager, validation & snapshot packager
│   ├── server/                       # HTTP API, Clash API reverse proxy & embedded bilingual Web UI
│   ├── syncer/                       # Zero-knowledge E2EE cloud sync engine (embedded Mozilla CA)
│   ├── sysinfo/                      # Battery, memory, multi-NIC ARP discovery & system metrics
│   ├── updater/                      # In-panel update check & SHA-256 verified hot-upgrade engine
│   └── uri/                          # Proxy share-link URI parser
├── cloudflare-worker/
│   ├── worker.js                     # Cloudflare Worker v3 (multi-account + admin invite codes)
│   ├── wrangler.toml.example         # Worker deployment template
│   └── README.md                     # Self-hosted cloud sync deployment guide
├── magisk-module/                    # Magisk / KernelSU / APatch module template
│   ├── module.prop
│   ├── customize.sh
│   ├── service.sh                    # Android 9–15 ConfigFS/TPROXY watchdog & battery protection
│   ├── uninstall.sh
│   ├── s8-gateway.example.json       # Minimal initial sing-box config template
│   └── optional/aod_landscape.sh     # Optional: Samsung S8 landscape AOD desk clock unlock
├── scripts/
│   ├── install.ps1                   # One-click Windows PC deployer (zero deps, silent flash, NIC setup, sync restore)
│   ├── install.bat                   # Double-click UAC launcher for Windows
│   ├── twrp_backup.ps1               # Offline TWRP USB-streaming full backup to PC
│   └── twrp_restore.ps1              # Offline TWRP SHA-256 verified full restore
├── build_and_deploy.ps1              # Local Go cross-compile + ADB hot-deploy script
└── .github/workflows/ci-and-release.yml  # CI unit tests & tagged Magisk ZIP release builder
```

### Quick Start

#### Option 1: One-Click Windows PC Deployer (Recommended)

Requirements: any rooted Android 9–15 phone (Magisk / KernelSU / APatch) with **USB Debugging** enabled. **No Go, Git, or pre-installed ADB needed on your PC.**

Open an **elevated PowerShell (Administrator)** and run:

```powershell
# One-liner remote deployer (auto-fetches ADB -> downloads & verifies latest Release -> flashes -> reboots -> configures Windows NIC -> optional Cloud Sync restore)
irm https://raw.githubusercontent.com/shao-ye/android-usb-gateway/main/scripts/install.ps1 | iex
```

Or clone/download the repo and double-click `scripts\install.bat` (auto-elevates), or run in PowerShell:

```powershell
.\scripts\install.ps1 -DryRun                                           # Pre-flight check only (no changes)
.\scripts\install.ps1                                                   # Full hands-free install (Step 6: skip / default sync / custom URL)
.\scripts\install.ps1 -ZipPath .\android-usb-gateway-magisk-v1.3.2.zip  # Offline ZIP install
.\scripts\install.ps1 -Proxy http://127.0.0.1:10808                     # Download GitHub Release via local proxy
```

#### Option 2: Flash Magisk Module ZIP Manually

1. Download the latest `android-usb-gateway-magisk-vX.Y.Z.zip` from [Releases](../../releases) (pre-bundled with `s8-panel` + `sing-box` + `xray` + `geoip-cn.srs`).
2. Install it via **Modules → Install from storage** in Magisk / KernelSU / APatch, then reboot.
3. Connect the phone via USB and assign a static IP to the PC's USB RNDIS / NCM adapter:
   - IP Address: `192.168.42.252` (or any `192.168.42.x`)
   - Subnet Mask: `255.255.255.0`
   - Default Gateway: `192.168.42.129`
   - Preferred DNS: `192.168.42.129`
4. Open **`http://192.168.42.129:8090`** in your browser to import nodes, configure routing rules, or restore from Cloud Sync.

#### Option 3: Build from Source & Hot-Deploy via ADB

Requirements: Go 1.22+, ADB (phone with USB debugging and Root).

```powershell
# Run unit tests + cross-compile linux/arm64 + push to connected device & restart service
.\build_and_deploy.ps1

# Optional: embed a default Cloud Sync endpoint at build time
.\build_and_deploy.ps1 -DefaultSyncEndpoint "https://sync.example.com"
```

### Self-Hosted Zero-Knowledge Cloud Sync (Cloudflare Workers Free Tier)

See [cloudflare-worker/README.md](cloudflare-worker/README.md) for full details:

```bash
cd cloudflare-worker
cp wrangler.toml.example wrangler.toml
# Fill in account_id, custom domain, KV namespace id, and ADMIN_USERS
npx wrangler deploy
```

### Offline TWRP Full Backup & Disaster Recovery

```powershell
# 1. Pre-flight check (does not reboot phone)
.\scripts\twrp_backup.ps1 -BackupRoot "D:\AndroidBackups" -DryRun

# 2. Stream full backup over USB (boots TWRP -> backs up boot/recovery/efs/system/data -> writes SHA256SUMS.txt -> reboots to gateway)
.\scripts\twrp_backup.ps1 -BackupRoot "D:\AndroidBackups"

# 3. One-click verified restore on device swap or recovery (verifies SHA-256 before flashing)
.\scripts\twrp_restore.ps1 -BackupFolder "D:\AndroidBackups\Android_TWRP_20261206_000000"
```

### Security Notes

- The Web control panel accepts connections only from loopback (`127.0.0.1`) and the USB subnet (`192.168.42.0/24`). `service.sh` automatically drops inbound packets to ports `8090`, `15353`, and `20000:29999` on external interfaces (`wlan+`, `rmnet_data+`, `ccmni+`, `eth+`).
- This repository contains zero personal proxy nodes, keys, Cloudflare KV IDs, or device serials; never commit personal `s8-gateway.json` or `cloudflare-worker/wrangler.toml` files (both are listed in `.gitignore`).
- Create `/data/adb/modules/s8_gateway/exempt-packages.txt` (one Android package name per line) to dynamically bypass local transparent proxying for specific apps.

### License & Cores

Licensed under the [MIT License](LICENSE). The `s8-panel` Go control plane is pure standard library code and invokes `sing-box` (GPL-3.0) and `Xray-core` (MPL-2.0) as separate external processes. GitHub Actions release bundles fetch official upstream `sing-box` and `Xray-core` binaries for user convenience.

### 💬 Community

Join the [Telegram group](https://t.me/AndroidUSBGateway) for support, feedback, and release updates.

### ❤️ Donate

If this project helps you, consider buying the author a coffee ☕

International supporters can use [GitHub Sponsors](https://github.com/sponsors/shao-ye) (private sponsorships never reveal identity):

[![GitHub Sponsors](https://img.shields.io/badge/GitHub_Sponsors-Support_this_project-EA4AAA?style=for-the-badge&logo=githubsponsors&logoColor=white)](https://github.com/sponsors/shao-ye)

Supporters in mainland China can use WeChat or Alipay:

[![Buy me a coffee](https://img.shields.io/badge/%E2%98%95_Buy_me_a_coffee-WeChat%20%2F%20Alipay-07C160?style=for-the-badge&logo=wechat&logoColor=white)](#-%EF%B8%8F-donate)

<details>
<summary>📱 Click to expand WeChat reward code / Alipay QR code</summary>
<br>
<p>
  <img src="docs/donate-wechat.jpg" alt="WeChat reward code" height="260">
  <img src="docs/donate-alipay.png" alt="Alipay QR code" height="260">
</p>
</details>

### Disclaimer

This project is intended solely for managing transparent routing, port fan-out, and multi-environment debugging on your **own hardware** with proxy nodes you are **legally entitled to use**. You are responsible for complying with the laws and regulations in your jurisdiction. The author assumes no liability for misuse.
