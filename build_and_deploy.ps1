param(
  [string]$Serial = "",
  [string]$ModuleDir = "",
  [string]$DefaultSyncEndpoint = "",
  [string]$Version = "",
  [switch]$PushConfig,
  [switch]$PushXray
)
$ErrorActionPreference = "Stop"
Push-Location $PSScriptRoot
try {
  if (-not $ModuleDir) {
    $ModuleDir = Join-Path $PSScriptRoot "magisk-module"
  }
  if (-not $Serial) {
    $lines = @((adb devices) | Select-Object -Skip 1 | Where-Object { $_ -match '\S+\s+device$' })
    if ($lines.Count -eq 1) {
      $Serial = ($lines[0] -split '\s+')[0]
      Write-Host "Auto-detected ADB device: $Serial"
    } elseif ($lines.Count -gt 1) {
      throw "Multiple ADB devices detected. Please pass -Serial <device_serial>."
    } else {
      throw "No online ADB device detected. Check USB debugging connection."
    }
  }

  Write-Host "[1/4] Running Go unit tests..."
  go test ./...
  if ($LASTEXITCODE -ne 0) { throw "go test failed" }

  Write-Host "[2/4] Cross-compiling s8-panel for linux/arm64..."
  $env:GOOS = "linux"
  $env:GOARCH = "arm64"
  $env:CGO_ENABLED = "0"
  $ver = $Version
  if (-not $ver) {
    $gitTag = (git describe --tags --always 2>$null | Out-String).Trim()
    if ($gitTag) { $ver = $gitTag } else { $ver = "dev" }
  }
  $ldflags = "-s -w -X main.Version=$ver"
  if ($DefaultSyncEndpoint) {
    $ldflags += " -X s8-panel/internal/syncer.DefaultEndpoint=$DefaultSyncEndpoint"
  }
  go build -trimpath -ldflags="$ldflags" -o "$ModuleDir\s8-panel" .
  if ($LASTEXITCODE -ne 0) { throw "go build failed" }
  Remove-Item Env:GOOS, Env:GOARCH, Env:CGO_ENABLED

  # Ensure service.sh keeps LF line endings before pushing to Android
  $svcPath = Join-Path $ModuleDir "service.sh"
  if (Test-Path $svcPath) {
    $svcText = [System.IO.File]::ReadAllText($svcPath) -replace "`r`n", "`n"
    [System.IO.File]::WriteAllText($svcPath, $svcText, (New-Object System.Text.UTF8Encoding $false))
  }

  Write-Host "[3/4] Pushing s8-panel, service.sh and rule-sets to device ($Serial)..."
  adb -s $Serial push "$ModuleDir\s8-panel" /data/local/tmp/s8-panel.new
  if (Test-Path $svcPath) {
    adb -s $Serial push $svcPath /data/local/tmp/service.sh.new
  }
  $uninstallPath = Join-Path $ModuleDir "uninstall.sh"
  if (Test-Path $uninstallPath) {
    adb -s $Serial push $uninstallPath /data/local/tmp/s8-uninstall.sh.new
    if ($LASTEXITCODE -ne 0) { throw "Failed to stage uninstall.sh" }
  }
  $logControlPath = Join-Path $ModuleDir "s8-debug.conf"
  if (Test-Path $logControlPath) {
    adb -s $Serial push $logControlPath /data/local/tmp/s8-debug.conf.new
  }
  $srsFiles = Get-ChildItem -Path $ModuleDir -Filter "*.srs" -ErrorAction SilentlyContinue
  foreach ($f in $srsFiles) {
    Write-Host "  Pushing rule-set $($f.Name)..."
    adb -s $Serial push $f.FullName "/data/local/tmp/$($f.Name).new"
  }
  $pushCfgFlag = "0"
  if ($PushConfig -and (Test-Path "$ModuleDir\s8-gateway.json")) {
    adb -s $Serial push "$ModuleDir\s8-gateway.json" /data/local/tmp/s8-gateway.json.new
    $pushCfgFlag = "1"
  }
  $xrayLocal = Join-Path $ModuleDir "xray"
  $pushXrayFlag = "0"
  if ((Test-Path $xrayLocal) -and ($PushXray -or -not (adb -s $Serial shell su -c "[ -x /data/adb/modules/s8_gateway/xray ] && echo OK" | Select-String -Quiet "OK"))) {
    Write-Host "  Pushing xray arm64 binary..."
    adb -s $Serial push $xrayLocal /data/local/tmp/xray.new
    $pushXrayFlag = "1"
  }

  Write-Host "[4/4] Installing and starting s8_gateway service + watchdog..."
  $script = @'
if [ -f /data/local/tmp/s8-watchdog.pid ]; then
  kill "$(cat /data/local/tmp/s8-watchdog.pid)" 2>/dev/null || true
fi
killall s8-sing-box s8-panel s8-xray 2>/dev/null || true
sleep 1
mkdir -p /data/adb/modules/s8_gateway
cp /data/local/tmp/s8-panel.new /data/adb/modules/s8_gateway/s8-panel
chmod 755 /data/adb/modules/s8_gateway/s8-panel
if [ -f /data/local/tmp/service.sh.new ]; then
  cp /data/local/tmp/service.sh.new /data/adb/modules/s8_gateway/service.sh
  chmod 755 /data/adb/modules/s8_gateway/service.sh
fi
if [ -f /data/local/tmp/s8-uninstall.sh.new ]; then
  cp /data/local/tmp/s8-uninstall.sh.new /data/adb/modules/s8_gateway/uninstall.sh
  chmod 755 /data/adb/modules/s8_gateway/uninstall.sh
  rm -f /data/local/tmp/s8-uninstall.sh.new
fi
if [ -f /data/local/tmp/s8-debug.conf.new ] && [ ! -f /data/adb/modules/s8_gateway/s8-debug.conf ]; then
  cp /data/local/tmp/s8-debug.conf.new /data/adb/modules/s8_gateway/s8-debug.conf
  chmod 600 /data/adb/modules/s8_gateway/s8-debug.conf
fi
for srs in /data/local/tmp/*.srs.new; do
  if [ -f "$srs" ]; then
    base="$(basename "$srs" .new)"
    cp "$srs" "/data/adb/modules/s8_gateway/$base"
    chmod 644 "/data/adb/modules/s8_gateway/$base"
    rm -f "$srs"
  fi
done
if [ "__PUSH_XRAY__" = "1" ] && [ -f /data/local/tmp/xray.new ]; then
  cp /data/local/tmp/xray.new /data/adb/modules/s8_gateway/xray
  chmod 755 /data/adb/modules/s8_gateway/xray
fi
if [ "__PUSH_CFG__" = "1" ] && [ -f /data/local/tmp/s8-gateway.json.new ]; then
  cp /data/local/tmp/s8-gateway.json.new /data/adb/modules/s8_gateway/s8-gateway.json
  chmod 600 /data/adb/modules/s8_gateway/s8-gateway.json
fi
rm -f /data/local/tmp/s8-panel.new /data/local/tmp/s8-gateway.json.new /data/local/tmp/service.sh.new /data/local/tmp/s8-debug.conf.new /data/local/tmp/xray.new

if [ -x /data/local/tmp/s8-sing-box ] && [ -f /data/adb/modules/s8_gateway/s8-gateway.json ]; then
  /data/local/tmp/s8-sing-box check -c /data/adb/modules/s8_gateway/s8-gateway.json
fi
/system/bin/setsid /system/bin/sh /data/adb/modules/s8_gateway/service.sh </dev/null >/dev/null 2>&1 &
sleep 8
echo "===WATCHDOG_PID==="
cat /data/local/tmp/s8-watchdog.pid 2>/dev/null || true
echo "===PROCESSES==="
ps -ef | grep -E 's8-sing-box|s8-panel|s8-xray|s8_gateway/service\.sh' | grep -v grep
'@
  $script = $script.Replace("__PUSH_CFG__", $pushCfgFlag).Replace("__PUSH_XRAY__", $pushXrayFlag)
  $script | adb -s $Serial shell su
} finally {
  Pop-Location
}
