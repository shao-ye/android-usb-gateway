<#
.SYNOPSIS
  Android USB RNDIS Transparent Gateway - One-Click PC Deployer (Windows)
.DESCRIPTION
  Connect a rooted Android phone (e.g. Samsung Galaxy S8 with Magisk/KernelSU/APatch)
  via USB and run this script to perform a full, hands-free deployment:
    [1/6] Pre-flight check (auto-locate/download ADB, verify Root, arm64, TPROXY)
    [2/6] Download latest Magisk ZIP from GitHub Releases & verify SHA-256 (or use -ZipPath)
    [3/6] Headless module install (magisk --install-module / ksud / apd)
    [4/6] Optional optimizations (Samsung S8 landscape AOD, app exemption list)
    [5/6] Reboot phone & auto-configure Windows RNDIS static IP / Gateway / DNS / Metric
    [6/6] Wait for Web panel, optional Cloud Sync restore (Skip / Default / Custom URL), open UI
.EXAMPLE
  .\scripts\install.ps1 -DryRun
  .\scripts\install.ps1
  .\scripts\install.ps1 -ZipPath .\android-usb-gateway-magisk-v1.1.0.zip
  irm https://raw.githubusercontent.com/shao-ye/android-usb-gateway/main/scripts/install.ps1 | iex
#>
param(
  [string]$Serial = "",
  [string]$AdbPath = "",
  [string]$ZipPath = "",
  [string]$Version = "latest",
  [string]$Repo = "shao-ye/android-usb-gateway",
  [string]$Proxy = "",
  [string]$HostIP = "192.168.42.252",
  [string]$GatewayIP = "192.168.42.129",
  [int]$PanelPort = 8090,
  [string]$DefaultSyncEndpoint = "https://s8sync.20210708.xyz",
  [string]$SyncEndpoint = "",
  [string]$SyncUser = "",
  [string]$SyncPassword = "",
  [string]$SyncProfile = "",
  [string[]]$ExemptPackages = @(),
  [switch]$EnableLandscapeAOD,
  [switch]$SkipWinNet,
  [switch]$SkipSync,
  [switch]$NoBrowser,
  [switch]$DryRun
)

$ErrorActionPreference = "Continue"
[Console]::OutputEncoding = [System.Text.Encoding]::UTF8
[Net.ServicePointManager]::SecurityProtocol = [Net.SecurityProtocolType]::Tls12

$CacheRoot = Join-Path $env:LOCALAPPDATA "android-usb-gateway"
$PanelBase = "http://${GatewayIP}:${PanelPort}"
$FixedHostMac = "02-42-42-00-00-02"

function Write-Step([string]$msg) { Write-Host "`n==> $msg" -ForegroundColor Cyan }
function Write-Ok([string]$msg)   { Write-Host "  [OK] $msg" -ForegroundColor Green }
function Write-Warn([string]$msg) { Write-Host "  [WARN] $msg" -ForegroundColor Yellow }
function Write-Err([string]$msg)  { Write-Host "  [ERROR] $msg" -ForegroundColor Red }

function Test-IsAdmin() {
  $id = [Security.Principal.WindowsIdentity]::GetCurrent()
  $p = New-Object Security.Principal.WindowsPrincipal($id)
  return $p.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)
}

function Invoke-Adb([string[]]$ArgList, [string]$DevSerial = "") {
  $psi = New-Object System.Diagnostics.ProcessStartInfo
  $psi.FileName = $script:AdbExe
  $all = @()
  if ($DevSerial) { $all += @("-s", $DevSerial) }
  $all += $ArgList
  $escaped = $all | ForEach-Object {
    if ($_ -match '[\s"]') { '"' + ($_ -replace '"', '\"') + '"' } else { $_ }
  }
  $psi.Arguments = ($escaped -join " ")
  $psi.UseShellExecute = $false
  $psi.RedirectStandardOutput = $true
  $psi.RedirectStandardError = $true
  $psi.StandardOutputEncoding = [System.Text.Encoding]::UTF8
  $psi.StandardErrorEncoding = [System.Text.Encoding]::UTF8
  $p = [System.Diagnostics.Process]::Start($psi)
  $out = $p.StandardOutput.ReadToEnd()
  $err = $p.StandardError.ReadToEnd()
  $p.WaitForExit()
  return [PSCustomObject]@{ ExitCode = $p.ExitCode; StdOut = $out; StdErr = $err }
}

function Invoke-Download([string]$Url, [string]$OutFile) {
  $curlCmd = Get-Command curl.exe -ErrorAction SilentlyContinue
  if ($curlCmd) {
    $args = @("-fSL", "--connect-timeout", "15", "--max-time", "180", "-o", $OutFile)
    if ($Proxy) { $args += @("--proxy", $Proxy) }
    $args += $Url
    & $curlCmd.Source @args
    if ($LASTEXITCODE -eq 0 -and (Test-Path $OutFile) -and (Get-Item $OutFile).Length -gt 0) {
      return
    }
    throw "curl.exe 下载失败 (exit=$LASTEXITCODE): $Url"
  }
  $iwrParams = @{ Uri = $Url; OutFile = $OutFile; UseBasicParsing = $true; TimeoutSec = 180 }
  if ($Proxy) { $iwrParams.Proxy = $Proxy }
  Invoke-WebRequest @iwrParams
}

function Invoke-JsonGet([string]$Url) {
  $curlCmd = Get-Command curl.exe -ErrorAction SilentlyContinue
  if ($curlCmd) {
    $args = @("-fsSL", "--connect-timeout", "15", "--max-time", "30", "-H", "User-Agent: android-usb-gateway-installer")
    if ($Proxy) { $args += @("--proxy", $Proxy) }
    $args += $Url
    $raw = (& $curlCmd.Source @args) -join "`n"
    if ($LASTEXITCODE -eq 0 -and $raw) { return ($raw | ConvertFrom-Json) }
  }
  $irmParams = @{ Uri = $Url; TimeoutSec = 30; Headers = @{ "User-Agent" = "android-usb-gateway-installer" } }
  if ($Proxy) { $irmParams.Proxy = $Proxy }
  return Invoke-RestMethod @irmParams
}

function Ensure-Adb() {
  if ($AdbPath -and (Test-Path $AdbPath)) { return (Resolve-Path $AdbPath).Path }
  $inPath = Get-Command adb.exe -ErrorAction SilentlyContinue
  if ($inPath) { return $inPath.Source }

  $candidates = @(
    (Join-Path $CacheRoot "platform-tools\adb.exe"),
    "D:\tools\adb\platform-tools\adb.exe",
    "C:\platform-tools\adb.exe",
    (Join-Path $env:LOCALAPPDATA "Android\Sdk\platform-tools\adb.exe")
  )
  foreach ($c in $candidates) {
    if (Test-Path $c) { return $c }
  }

  if ($DryRun) {
    throw "未找到 adb.exe（DryRun 模式下不自动下载；正式运行时会自动下载 Google 官方 platform-tools）。"
  }
  Write-Warn "未检测到 adb.exe，正在自动下载 Google 官方 platform-tools (~6 MB)..."
  New-Item -ItemType Directory -Force -Path $CacheRoot | Out-Null
  $ptZip = Join-Path $CacheRoot "platform-tools-latest-windows.zip"
  Invoke-Download "https://dl.google.com/android/repository/platform-tools-latest-windows.zip" $ptZip
  Expand-Archive -Path $ptZip -DestinationPath $CacheRoot -Force
  Remove-Item -Force -ErrorAction SilentlyContinue $ptZip
  $dlAdb = Join-Path $CacheRoot "platform-tools\adb.exe"
  if (-not (Test-Path $dlAdb)) { throw "platform-tools 解压后仍未找到 adb.exe" }
  Write-Ok "已自动就绪: $dlAdb"
  return $dlAdb
}

function Read-PlainPassword([string]$Prompt) {
  $sec = Read-Host $Prompt -AsSecureString
  if (-not $sec) { return "" }
  $bstr = [Runtime.InteropServices.Marshal]::SecureStringToBSTR($sec)
  try { return [Runtime.InteropServices.Marshal]::PtrToStringAuto($bstr) }
  finally { [Runtime.InteropServices.Marshal]::ZeroFreeBSTR($bstr) }
}

function Configure-WindowsRndis([string]$TargetHostIP, [string]$TargetGwIP) {
  Write-Host "  正在查找 Windows RNDIS 网卡 (固定 MAC: $FixedHostMac)..." -ForegroundColor Gray
  $adapter = $null
  for ($try = 1; $try -le 20; $try++) {
    $all = Get-NetAdapter -ErrorAction SilentlyContinue
    $adapter = $all | Where-Object { $_.MacAddress -eq $FixedHostMac } | Select-Object -First 1
    if (-not $adapter) {
      $adapter = $all | Where-Object { ($_.InterfaceDescription -match 'Remote NDIS|UsbNcm|USB NCM') -and $_.Status -eq 'Up' } | Select-Object -First 1
    }
    if ($adapter -and $adapter.Status -eq 'Up') { break }
    Start-Sleep -Seconds 2
  }
  if (-not $adapter) {
    Write-Warn "未检测到在线的 Windows RNDIS 网卡，请确认手机 USB 网络共享已开启或手动配置网卡 IP $TargetHostIP/24 网关 $TargetGwIP。"
    return $false
  }

  $alias = $adapter.Name
  $ifIdx = $adapter.ifIndex
  Write-Ok "定位到 RNDIS 网卡: $alias (ifIndex=$ifIdx, MAC=$($adapter.MacAddress))"

  # Check if already configured with desired IP & gateway
  $curIP = Get-NetIPAddress -InterfaceIndex $ifIdx -AddressFamily IPv4 -ErrorAction SilentlyContinue | Where-Object { $_.IPAddress -eq $TargetHostIP }
  $curGw = Get-NetRoute -InterfaceIndex $ifIdx -DestinationPrefix "0.0.0.0/0" -ErrorAction SilentlyContinue | Where-Object { $_.NextHop -eq $TargetGwIP }
  if ($curIP -and $curGw) {
    Write-Ok "Windows 网卡 [$alias] 已配置为 $TargetHostIP/24 -> $TargetGwIP，无需重复修改。"
  } else {
    Write-Host "  正在配置静态 IP $TargetHostIP/24、网关 $TargetGwIP (Metric=1)、DNS $TargetGwIP ..." -ForegroundColor Yellow
    & netsh interface ipv4 set address name="$alias" static $TargetHostIP 255.255.255.0 $TargetGwIP 1 | Out-Null
    & netsh interface ipv4 set dnsservers name="$alias" static $TargetGwIP primary validate=no | Out-Null
  }

  # Pin interface metric high priority (3) and disable IP forwarding on this adapter to avoid TUN loops
  Set-NetIPInterface -InterfaceIndex $ifIdx -AddressFamily IPv4 -InterfaceMetric 3 -Forwarding Disabled -PolicyStore ActiveStore -ErrorAction SilentlyContinue
  Set-NetIPInterface -InterfaceIndex $ifIdx -AddressFamily IPv4 -InterfaceMetric 3 -Forwarding Disabled -PolicyStore PersistentStore -ErrorAction SilentlyContinue
  Write-Ok "网卡 [$alias] 配置完成（IP=$TargetHostIP, 网关/DNS=$TargetGwIP, Metric=3, Forwarding=Disabled）"
  return $true
}

function Invoke-PanelApi([string]$Method, [string]$Path, $BodyObj = $null) {
  $url = "${PanelBase}${Path}"
  $params = @{
    Uri        = $url
    Method     = $Method
    TimeoutSec = 25
    ErrorAction = "Stop"
  }
  if ($null -ne $BodyObj) {
    $json = $BodyObj | ConvertTo-Json -Depth 10 -Compress
    $params.ContentType = "application/json; charset=utf-8"
    $params.Body = [System.Text.Encoding]::UTF8.GetBytes($json)
  }
  return Invoke-RestMethod @params
}

function Invoke-InteractiveCloudRestore() {
  if ($SkipSync) {
    Write-Host "  已指定 -SkipSync，跳过云端配置恢复。" -ForegroundColor Gray
    return
  }

  $chosenEndpoint = $SyncEndpoint.Trim()
  if (-not $chosenEndpoint) {
    Write-Host ""
    Write-Host "  是否从云端同步恢复全部代理节点、分流规则与设备配置？" -ForegroundColor Cyan
    Write-Host "    [0] 跳过（直接打开 Web 面板手动配置）" -ForegroundColor Gray
    Write-Host "    [1] 使用默认云同步地址 ($DefaultSyncEndpoint)" -ForegroundColor Green
    Write-Host "    [2] 手动输入自定义 Cloudflare Worker 地址" -ForegroundColor Yellow
    $choice = (Read-Host "  请选择 [0/1/2]（直接回车默认跳过）").Trim()
    switch ($choice) {
      "1" { $chosenEndpoint = $DefaultSyncEndpoint }
      "2" {
        $chosenEndpoint = (Read-Host "  请输入云同步完整地址（例如 https://sync.example.com）").Trim()
        if (-not $chosenEndpoint) {
          Write-Warn "未输入地址，已跳过云端恢复。"
          return
        }
      }
      default {
        Write-Host "  已跳过云端恢复，稍后可随时在面板「云端备份与恢复」中登录恢复。" -ForegroundColor Gray
        return
      }
    }
  }

  $user = $SyncUser.Trim()
  if (-not $user) { $user = (Read-Host "  请输入云同步账号").Trim() }
  if (-not $user) { Write-Warn "账号为空，已跳过云端恢复。"; return }

  $pwd = $SyncPassword
  if (-not $pwd) { $pwd = Read-PlainPassword "  请输入云同步密码（输入隐藏）" }
  if (-not $pwd) { Write-Warn "密码为空，已跳过云端恢复。"; return }

  Write-Host "  正在登录云端同步 ($chosenEndpoint)..." -ForegroundColor Yellow
  try {
    $loginResp = Invoke-PanelApi "POST" "/api/sync/login" @{
      endpoint = $chosenEndpoint
      username = $user
      password = $pwd
      profile  = $SyncProfile
    }
  } catch {
    Write-Err "云端登录失败: $($_.Exception.Message)"
    Write-Warn "可稍后直接在浏览器面板 $PanelBase 中重试登录恢复。"
    return
  }

  if (-not $loginResp.ok) {
    Write-Err "云端登录失败: $($loginResp.error)"
    return
  }
  Write-Ok "云端登录成功！账号: $user"

  $profiles = @()
  if ($loginResp.profiles) { $profiles = @($loginResp.profiles) }
  $targetProfile = $SyncProfile.Trim()
  if (-not $targetProfile) {
    if ($profiles.Count -eq 1) {
      $targetProfile = $profiles[0].profile
      Write-Ok "自动选择唯一设备配置: $targetProfile"
    } elseif ($profiles.Count -gt 1) {
      Write-Host "  检测到多个云端设备配置：" -ForegroundColor Cyan
      for ($idx = 0; $idx -lt $profiles.Count; $idx++) {
        $pr = $profiles[$idx]
        Write-Host ("    [{0}] {1}  (最近备份: {2}, 快照数: {3})" -f ($idx + 1), $pr.profile, $pr.latest_at, $pr.count)
      }
      $pSel = (Read-Host "  请选择要恢复的设备编号（回车默认 1）").Trim()
      $pIdx = 0
      if ($pSel -match '^\d+$') { $pIdx = [int]$pSel - 1 }
      if ($pIdx -lt 0 -or $pIdx -ge $profiles.Count) { $pIdx = 0 }
      $targetProfile = $profiles[$pIdx].profile
    } else {
      Write-Warn "该账号下暂无历史云端快照，已保存登录状态，后续新增节点将自动同步。"
      return
    }
  }

  Write-Host "  正在拉取设备 [$targetProfile] 的云端快照列表..." -ForegroundColor Yellow
  try {
    $snapResp = Invoke-PanelApi "GET" ("/api/sync/snapshots?profile=" + [Uri]::EscapeDataString($targetProfile))
  } catch {
    Write-Err "获取快照列表失败: $($_.Exception.Message)"
    return
  }

  $snaps = @()
  if ($snapResp.snapshots) { $snaps = @($snapResp.snapshots) }
  if ($snaps.Count -eq 0) {
    Write-Warn "设备 [$targetProfile] 下暂无快照可恢复。"
    return
  }

  $latest = $snaps[0]
  Write-Host ("  最新快照: {0} | 时间: {1} | 节点: {2} | 规则: {3} | 备注: {4}" -f $latest.id, $latest.created_at, $latest.node_count, $latest.rule_count, $latest.note) -ForegroundColor Cyan
  Write-Host "  正在解密并恢复全部配置到手机网关..." -ForegroundColor Yellow
  try {
    $restResp = Invoke-PanelApi "POST" "/api/sync/restore" @{
      profile  = $targetProfile
      id       = $latest.id
      password = $pwd
    }
    if ($restResp.ok) {
      $sm = $restResp.summary
      Write-Ok ("云端恢复成功！已恢复 节点={0}, 规则={1}, 设备={2}, 独立端口={3}，网关已自动热重载！" -f $sm.node_count, $sm.rule_count, $sm.device_count, $sm.port_count)
    } else {
      Write-Err "云端恢复返回失败: $($restResp.error)"
    }
  } catch {
    Write-Err "云端恢复异常: $($_.Exception.Message)"
  }
}

# ==============================================================================
# Main Flow
# ==============================================================================
Write-Host "=================================================================" -ForegroundColor Cyan
Write-Host "  Android USB RNDIS 透明代理网关 - 电脑端一键部署工具" -ForegroundColor Cyan
Write-Host "  Repo: https://github.com/$Repo" -ForegroundColor DarkGray
Write-Host "=================================================================" -ForegroundColor Cyan

$isAdmin = Test-IsAdmin
if (-not $isAdmin -and -not $SkipWinNet -and -not $DryRun) {
  Write-Warn "当前非管理员权限，第 5 步自动配置 Windows RNDIS 网卡需要管理员权限。"
  Write-Warn "建议右键「以管理员身份运行」或双击 scripts\install.bat（自动提权）；也可以继续安装手机端，随后手动设置网卡 IP。"
}

# --- Step 1: Pre-flight ---
Write-Step "[1/6] 环境与设备预检"
$script:AdbExe = Ensure-Adb
Write-Ok "ADB: $script:AdbExe"

$devRes = Invoke-Adb @("devices")
$online = @()
foreach ($line in ($devRes.StdOut -split "`r?`n" | Select-Object -Skip 1)) {
  if ($line -match '^(\S+)\s+device\b') { $online += $matches[1] }
}
if ($online.Count -eq 0) {
  Write-Err "未检测到已授权的 ADB 设备。请用 USB 线连接手机、开启「USB 调试」并在手机上点击「允许调试」。"
  exit 1
}
if (-not $Serial) {
  if ($online.Count -eq 1) {
    $Serial = $online[0]
  } else {
    Write-Host "  检测到多台 ADB 设备：" -ForegroundColor Yellow
    for ($i = 0; $i -lt $online.Count; $i++) { Write-Host "    [$($i+1)] $($online[$i])" }
    $pick = (Read-Host "  请输入设备编号（默认 1）").Trim()
    $idx = if ($pick -match '^\d+$') { [int]$pick - 1 } else { 0 }
    if ($idx -lt 0 -or $idx -ge $online.Count) { $idx = 0 }
    $Serial = $online[$idx]
  }
}
Write-Ok "目标设备: $Serial"

$model   = (Invoke-Adb @("shell", "getprop ro.product.model") $Serial).StdOut.Trim()
$brand   = (Invoke-Adb @("shell", "getprop ro.product.brand") $Serial).StdOut.Trim()
$android = (Invoke-Adb @("shell", "getprop ro.build.version.release") $Serial).StdOut.Trim()
$sdk     = (Invoke-Adb @("shell", "getprop ro.build.version.sdk") $Serial).StdOut.Trim()
$abi     = (Invoke-Adb @("shell", "getprop ro.product.cpu.abi") $Serial).StdOut.Trim()
$cfgfs   = (Invoke-Adb @("shell", "getprop sys.usb.configfs") $Serial).StdOut.Trim()
$usbStack = if ($cfgfs -eq "1") { "ConfigFS" } else { "android_usb" }
Write-Ok "设备型号: $brand $model | Android $android (API $sdk) | ABI: $abi | USB: $usbStack"
if ($abi -notmatch 'arm64') {
  Write-Err "当前仅支持 arm64-v8a 设备（检测到: $abi）。"
  exit 1
}

$suCheck = Invoke-Adb @("shell", "su -c id") $Serial
if ($suCheck.StdOut -notmatch 'uid=0') {
  Write-Err "未获取到 Root 权限（su -c id 失败）。请先在手机 Magisk/KernelSU 中授予 Shell Root 权限。"
  exit 1
}
Write-Ok "Root 权限正常 (uid=0)"

# Detect root manager CLI
$rootMgr = ""
$rmCheck = (Invoke-Adb @("shell", "su -c 'if command -v magisk >/dev/null 2>&1; then echo magisk; elif command -v ksud >/dev/null 2>&1; then echo ksud; elif command -v apd >/dev/null 2>&1; then echo apd; else echo none; fi'") $Serial).StdOut.Trim()
$rootMgr = $rmCheck
if ($rootMgr -eq "none" -or -not $rootMgr) {
  Write-Err "未检测到 Magisk / KernelSU / APatch 命令行工具。"
  exit 1
}
Write-Ok "Root 管理器: $rootMgr"

# Check kernel TPROXY capability
$tpCheck = Invoke-Adb @("shell", "su -c 'iptables -t mangle -L PREROUTING -n >/dev/null 2>&1 && (grep -qi tproxy /proc/net/ip_tables_targets 2>/dev/null || zcat /proc/config.gz 2>/dev/null | grep -q CONFIG_NETFILTER_XT_TARGET_TPROXY= || true) && echo TPROXY_OK'") $Serial
if ($tpCheck.StdOut -match 'TPROXY_OK') {
  Write-Ok "内核 iptables mangle / TPROXY 预检通过"
} else {
  Write-Warn "未能确认 TPROXY 模块状态，将尝试继续安装。"
}

$hasMod = (Invoke-Adb @("shell", "su -c '[ -d /data/adb/modules/s8_gateway ] && echo EXISTS || echo FRESH'") $Serial).StdOut.Trim()
if ($hasMod -eq "EXISTS") {
  Write-Ok "检测到已安装旧版 s8_gateway 模块（升级将自动保留现有节点与分流配置）"
} else {
  Write-Ok "检测到全新环境，将执行首次安装"
}

if ($DryRun) {
  Write-Host "`n[DryRun] 全部预检通过！未对手机和电脑做任何修改。" -ForegroundColor Green
  Write-Host "  去掉 -DryRun 即可开始正式一键部署。" -ForegroundColor Yellow
  exit 0
}

# --- Step 2: Obtain & verify Magisk ZIP ---
Write-Step "[2/6] 获取并校验 Magisk 安装包"
New-Item -ItemType Directory -Force -Path $CacheRoot | Out-Null
$localZip = ""
if ($ZipPath) {
  if (-not (Test-Path $ZipPath)) { Write-Err "指定的离线包不存在: $ZipPath"; exit 1 }
  $localZip = (Resolve-Path $ZipPath).Path
  Write-Ok "使用本地离线包: $localZip"
} else {
  $apiUrl = if ($Version -eq "latest") { "https://api.github.com/repos/$Repo/releases/latest" } else { "https://api.github.com/repos/$Repo/releases/tags/$Version" }
  Write-Host "  正在查询 GitHub Release ($Version)..." -ForegroundColor Gray
  try {
    $rel = Invoke-JsonGet $apiUrl
  } catch {
    Write-Err "查询 GitHub Releases 失败: $($_.Exception.Message)"
    Write-Warn "如网络受限，可传 -Proxy http://127.0.0.1:10808 或手工下载 ZIP 后传 -ZipPath <路径>。"
    exit 1
  }
  $tag = $rel.tag_name
  $zipAsset = $rel.assets | Where-Object { $_.name -match '^android-usb-gateway-magisk-.*\.zip$' } | Select-Object -First 1
  $shaAsset = $rel.assets | Where-Object { $_.name -eq 'SHA256SUMS.txt' } | Select-Object -First 1
  if (-not $zipAsset) { Write-Err "Release $tag 中未找到 Magisk ZIP 包。"; exit 1 }

  $localZip = Join-Path $CacheRoot $zipAsset.name
  $needDownload = $true
  if ((Test-Path $localZip) -and (Get-Item $localZip).Length -eq $zipAsset.size) {
    Write-Ok "命中本地缓存: $localZip"
    $needDownload = $false
  }
  if ($needDownload) {
    Write-Host ("  正在下载 {0} ({1} MB)..." -f $zipAsset.name, [math]::Round($zipAsset.size / 1MB, 1)) -ForegroundColor Yellow
    Invoke-Download $zipAsset.browser_download_url $localZip
    Write-Ok "下载完成: $localZip"
  }
  if ($shaAsset) {
    $shaFile = Join-Path $CacheRoot "SHA256SUMS-$tag.txt"
    try {
      Invoke-Download $shaAsset.browser_download_url $shaFile
      $expectLine = Get-Content $shaFile | Where-Object { $_ -match [regex]::Escape($zipAsset.name) } | Select-Object -First 1
      if ($expectLine -match '^([a-fA-F0-9]{64})') {
        $expect = $matches[1].ToLower()
        $got = (Get-FileHash -Path $localZip -Algorithm SHA256).Hash.ToLower()
        if ($got -ne $expect) {
          Remove-Item -Force -ErrorAction SilentlyContinue $localZip
          Write-Err "SHA-256 校验失败！期望=$expect 实际=$got"
          exit 1
        }
        Write-Ok "SHA-256 校验通过 ($($got.Substring(0,16))...)"
      }
    } catch {
      Write-Warn "跳过 SHA256SUMS.txt 校验: $($_.Exception.Message)"
    }
  }
}

# --- Step 3: Headless install module ---
Write-Step "[3/6] 免触屏静默刷入模块 ($rootMgr)"
$remoteZip = "/data/local/tmp/android-usb-gateway-magisk.zip"
Write-Host "  正在推送安装包到手机..." -ForegroundColor Gray
$pushRes = Invoke-Adb @("push", $localZip, $remoteZip) $Serial
if ($pushRes.ExitCode -ne 0) { Write-Err "adb push 失败: $($pushRes.StdErr)"; exit 1 }

$installCmd = switch ($rootMgr) {
  "magisk" { "magisk --install-module $remoteZip" }
  "ksud"   { "ksud module install $remoteZip" }
  "apd"    { "apd module install $remoteZip" }
}
Write-Host "  正在执行: $installCmd" -ForegroundColor Yellow
$instRes = Invoke-Adb @("shell", "su -c '$installCmd'") $Serial
Write-Host $instRes.StdOut
if ($instRes.ExitCode -ne 0) {
  Write-Err "模块刷入失败 (exit=$($instRes.ExitCode)): $($instRes.StdErr)"
  exit 1
}
$null = Invoke-Adb @("shell", "su -c 'rm -f $remoteZip'") $Serial
Write-Ok "模块静默刷入成功！"

# --- Step 4: Optional optimizations ---
Write-Step "[4/6] 可选设备优化配置"
if (-not $EnableLandscapeAOD -and ($brand -match 'samsung') -and -not $SkipSync) {
  $aodAns = (Read-Host "  检测到三星设备，是否同时开启「横屏息屏桌面时钟 AOD」? [y/N]").Trim()
  if ($aodAns -match '^[yY]') { $EnableLandscapeAOD = $true }
}
if ($EnableLandscapeAOD) {
  $aodCmd = "mkdir -p /data/adb/post-fs-data.d && printf '#!/system/bin/sh\nsetprop debug.aod.landscape_mode 1\n' > /data/adb/post-fs-data.d/aod_landscape.sh && chmod 755 /data/adb/post-fs-data.d/aod_landscape.sh"
  $null = Invoke-Adb @("shell", "su -c `"$aodCmd`"") $Serial
  Write-Ok "已写入三星横屏 AOD 解锁脚本 (/data/adb/post-fs-data.d/aod_landscape.sh)"
} else {
  Write-Host "  跳过横屏 AOD 配置。" -ForegroundColor Gray
}

if ($ExemptPackages.Count -gt 0) {
  $joined = ($ExemptPackages -join "`n") + "`n"
  $tmpEx = Join-Path $CacheRoot "exempt-packages.txt"
  [System.IO.File]::WriteAllText($tmpEx, $joined, (New-Object System.Text.UTF8Encoding($false)))
  $null = Invoke-Adb @("push", $tmpEx, "/data/local/tmp/exempt-packages.txt") $Serial
  $null = Invoke-Adb @("shell", "su -c 'mkdir -p /data/adb/modules_update/s8_gateway /data/adb/modules/s8_gateway && cp /data/local/tmp/exempt-packages.txt /data/adb/modules/s8_gateway/exempt-packages.txt && ([ -d /data/adb/modules_update/s8_gateway ] && cp /data/local/tmp/exempt-packages.txt /data/adb/modules_update/s8_gateway/exempt-packages.txt || true) && rm -f /data/local/tmp/exempt-packages.txt'") $Serial
  Remove-Item -Force -ErrorAction SilentlyContinue $tmpEx
  Write-Ok "已写入免代理应用白名单: $($ExemptPackages -join ', ')"
}

# --- Step 5: Reboot & auto-configure Windows RNDIS adapter ---
Write-Step "[5/6] 重启手机并自动配置 Windows RNDIS 网卡"
Write-Host "  正在重启手机使新模块生效（约需 35~60 秒）..." -ForegroundColor Yellow
$null = Invoke-Adb @("reboot") $Serial
Start-Sleep -Seconds 10

$booted = $false
for ($i = 1; $i -le 60; $i++) {
  $st = (Invoke-Adb @("get-state") $Serial).StdOut.Trim()
  if ($st -eq "device") {
    $bc = (Invoke-Adb @("shell", "getprop sys.boot_completed") $Serial).StdOut.Trim()
    if ($bc -eq "1") { $booted = $true; break }
  }
  if (($i % 5) -eq 0) { Write-Host "  等待手机开机就绪... ($i/60)" -ForegroundColor Gray }
  Start-Sleep -Seconds 2
}
if (-not $booted) {
  Write-Warn "等待手机开机超时，请确认手机屏幕已正常进入系统。"
} else {
  Write-Ok "手机已开机！等待 RNDIS 网关看门狗拉起 rndis0 (12 秒)..."
  Start-Sleep -Seconds 12
}

if (-not $SkipWinNet) {
  if ($isAdmin) {
    $null = Configure-WindowsRndis -TargetHostIP $HostIP -TargetGwIP $GatewayIP
  } else {
    Write-Warn "当前非管理员权限，已跳过 Windows 网卡自动配置。"
    Write-Host "  请手动将 RNDIS 网卡设为: IP=$HostIP, 掩码=255.255.255.0, 网关=$GatewayIP, DNS=$GatewayIP" -ForegroundColor Yellow
  }
}

# --- Step 6: Wait for panel, optional Cloud Sync restore, verify & open browser ---
Write-Step "[6/6] 等待网关面板上线 & 云端配置恢复"
$panelReady = $false
for ($i = 1; $i -le 45; $i++) {
  try {
    $st = Invoke-RestMethod -Uri "${PanelBase}/api/status" -TimeoutSec 2 -ErrorAction Stop
    if ($st.ok) {
      Write-Ok ("Web 面板已上线！sing-box={0} (PID={1}), 当前节点={2}, 分流规则={3}" -f $st.sing_box_running, $st.sing_box_pid, $st.node_count, $st.rule_count)
      $panelReady = $true
      break
    }
  } catch {}
  if (($i % 5) -eq 0) { Write-Host "  等待 Web 面板 (${PanelBase}) 响应... ($i/45)" -ForegroundColor Gray }
  Start-Sleep -Seconds 2
}

if (-not $panelReady) {
  Write-Err "未能访问 $PanelBase，请检查 Windows RNDIS 网卡静态 IP 是否为 $HostIP/24 且网关为 $GatewayIP。"
  exit 1
}

# Interactive or flag-driven Cloud Sync restore (Option 0: Skip, Option 1: Default URL, Option 2: Custom URL)
Invoke-InteractiveCloudRestore

# Quick connectivity check
Write-Host "`n  正在做外网连通性自检..." -ForegroundColor Gray
$curlCmd = Get-Command curl.exe -ErrorAction SilentlyContinue
if ($curlCmd) {
  $chk1 = (& $curlCmd.Source -s -I --max-time 6 http://1.1.1.1 2>$null | Select-Object -First 1)
  if ($chk1 -match 'HTTP/') { Write-Ok "外网直连/代理通道正常 ($($chk1.Trim()))" }
  else { Write-Warn "外网自检暂未返回（若尚未导入代理节点，请先在面板导入节点或恢复云端快照）" }
}

Write-Host "`n=================================================================" -ForegroundColor Green
Write-Host "  部署全部完成！管理面板地址: $PanelBase" -ForegroundColor Green
Write-Host "=================================================================" -ForegroundColor Green

if (-not $NoBrowser) {
  Start-Process $PanelBase
}
