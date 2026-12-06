param(
  [Parameter(Mandatory=$true)]
  [string]$BackupFolder,
  [string]$Serial = "",
  [string]$AdbPath = "",
  [switch]$RestoreEFS
)

$ErrorActionPreference = "Continue"
[Console]::OutputEncoding = [System.Text.Encoding]::UTF8

if (-not (Test-Path $BackupFolder)) { Write-Host "[ERROR] Backup folder not found: $BackupFolder" -ForegroundColor Red; exit 1 }

if (-not $AdbPath -or -not (Test-Path $AdbPath)) {
  $cmd = Get-Command adb -ErrorAction SilentlyContinue
  if ($cmd) { $AdbPath = $cmd.Source } else { Write-Host "[ERROR] adb.exe not found in PATH." -ForegroundColor Red; exit 1 }
}

if (-not $Serial) {
  $lines = (& $AdbPath devices) | Select-Object -Skip 1 | Where-Object { $_ -match '\S+\s+(device|recovery)' }
  if ($lines.Count -eq 1) {
    $Serial = ($lines[0] -split '\s+')[0]
  } else {
    Write-Host "[ERROR] Please connect exactly one device or specify -Serial <id>." -ForegroundColor Red; exit 1
  }
}

function Get-AdbState() {
  $out = & $AdbPath -s $Serial get-state 2>$null
  if ($LASTEXITCODE -eq 0 -and $out) { return ($out | Out-String).Trim() }
  return "offline"
}

function Stream-FileToAdb([string]$InPath, [string]$RemoteCmd, [string]$Label) {
  Write-Host "  Restoring $Label ..." -ForegroundColor Yellow
  $psi = New-Object System.Diagnostics.ProcessStartInfo
  $psi.FileName = $AdbPath
  $psi.Arguments = "-s $Serial shell `"$($RemoteCmd -replace '"', '\"')`""
  $psi.UseShellExecute = $false
  $psi.RedirectStandardInput = $true
  $psi.RedirectStandardOutput = $true
  $psi.RedirectStandardError = $true
  $p = [System.Diagnostics.Process]::Start($psi)
  $outTask = $p.StandardOutput.ReadToEndAsync()
  $errTask = $p.StandardError.ReadToEndAsync()
  $fs = [System.IO.File]::OpenRead($InPath)
  try {
    $fs.CopyTo($p.StandardInput.BaseStream)
  } finally {
    $fs.Close()
    $p.StandardInput.Close()
  }
  $p.WaitForExit()
  if ($p.ExitCode -ne 0) {
    throw "$Label restore failed (exit=$($p.ExitCode)): $($errTask.GetAwaiter().GetResult())"
  }
  Write-Host "  [OK] $Label restored" -ForegroundColor Green
}

$shaFile = Join-Path $BackupFolder "SHA256SUMS.txt"
if (Test-Path $shaFile) {
  Write-Host "[1/5] Verifying SHA256SUMS.txt before touching the device..." -ForegroundColor Cyan
  foreach ($line in (Get-Content $shaFile)) {
    if ($line -match '^([a-f0-9]{64})\s+(.+)$') {
      $expect = $matches[1]; $fname = $matches[2].Trim()
      $fp = Join-Path $BackupFolder $fname
      if (-not (Test-Path $fp)) { throw "Missing backup file: $fname" }
      $got = (Get-FileHash -Path $fp -Algorithm SHA256).Hash.ToLower()
      if ($got -ne $expect) { throw "SHA-256 mismatch: $fname" }
      Write-Host "  [OK] $fname" -ForegroundColor Green
    }
  }
}

Write-Host "[2/5] Checking TWRP Recovery state ($Serial)..." -ForegroundColor Cyan
$st = Get-AdbState
if ($st -eq "device") {
  Write-Host "  Rebooting into TWRP..." -ForegroundColor Yellow
  & $AdbPath -s $Serial reboot recovery
  for ($i = 0; $i -lt 60; $i++) {
    Start-Sleep -Seconds 2
    if ((Get-AdbState) -eq "recovery") { $st = "recovery"; break }
  }
}
if ($st -ne "recovery") { throw "Please boot the device into TWRP Recovery first." }
Start-Sleep -Seconds 8

Write-Host "[3/5] Restoring Boot (Magisk) & System..." -ForegroundColor Cyan
& $AdbPath -s $Serial shell "umount /system 2>/dev/null || true"
Stream-FileToAdb (Join-Path $BackupFolder "boot.img") "dd of=/dev/block/bootdevice/by-name/boot bs=1048576" "boot.img"
Stream-FileToAdb (Join-Path $BackupFolder "system.img.gz") "/sbin/unpigz -c -f | dd of=/dev/block/bootdevice/by-name/system bs=1048576" "system.img.gz"

if ($RestoreEFS -and (Test-Path (Join-Path $BackupFolder "efs.img"))) {
  Stream-FileToAdb (Join-Path $BackupFolder "efs.img") "dd of=/dev/block/bootdevice/by-name/efs bs=1048576" "efs.img"
}

Write-Host "[4/5] Rebuilding /data ext4 and streaming data.tar.gz..." -ForegroundColor Cyan
& $AdbPath -s $Serial shell "umount /data 2>/dev/null || true; /sbin/mke2fs -t ext4 -F /dev/block/bootdevice/by-name/userdata && mkdir -p /data && mount -t ext4 /dev/block/bootdevice/by-name/userdata /data"
if ($LASTEXITCODE -ne 0) { throw "Failed to format/mount /data" }
Stream-FileToAdb (Join-Path $BackupFolder "data.tar.gz") "/sbin/unpigz -c -f | tar -xpf - -C /data" "data.tar.gz"
& $AdbPath -s $Serial shell "sync && umount /data 2>/dev/null || true"

Write-Host "[5/5] Full restore complete! Rebooting into Android..." -ForegroundColor Green
& $AdbPath -s $Serial reboot
