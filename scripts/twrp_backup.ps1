param(
  [string]$Serial = "",
  [string]$AdbPath = "",
  [string]$BackupRoot = ".\twrp-backups",
  [switch]$DryRun
)

$ErrorActionPreference = "Continue"
[Console]::OutputEncoding = [System.Text.Encoding]::UTF8

if (-not $AdbPath -or -not (Test-Path $AdbPath)) {
  $cmd = Get-Command adb -ErrorAction SilentlyContinue
  if ($cmd) { $AdbPath = $cmd.Source } else { Write-Host "[ERROR] adb.exe not found in PATH. Pass -AdbPath <path>" -ForegroundColor Red; exit 1 }
}

if (-not $Serial) {
  $lines = (& $AdbPath devices) | Select-Object -Skip 1 | Where-Object { $_ -match '\S+\s+(device|recovery)' }
  if ($lines.Count -eq 1) {
    $Serial = ($lines[0] -split '\s+')[0]
  } elseif ($lines.Count -gt 1) {
    Write-Host "[ERROR] Multiple ADB devices detected. Please specify -Serial <id>" -ForegroundColor Red; exit 1
  } else {
    Write-Host "[ERROR] No ADB device detected. Check USB connection." -ForegroundColor Red; exit 1
  }
}

New-Item -ItemType Directory -Force -Path $BackupRoot | Out-Null
$BackupRoot = (Resolve-Path $BackupRoot).Path
$timestamp = Get-Date -Format "yyyyMMdd_HHmmss"
$backupName = "Android_TWRP_$timestamp"
$localTarget = Join-Path $BackupRoot $backupName
$logFile = Join-Path $BackupRoot "backup_$timestamp.log"

function Log([string]$msg, [string]$color = "White") {
  $line = "[$(Get-Date -Format 'HH:mm:ss')] $msg"
  Write-Host $line -ForegroundColor $color
  Add-Content -Path $logFile -Value $line -Encoding UTF8
}

function Invoke-AdbRaw([string[]]$ArgList) {
  $psi = New-Object System.Diagnostics.ProcessStartInfo
  $psi.FileName = $AdbPath
  $allArgs = @("-s", $Serial) + $ArgList
  $escaped = $allArgs | ForEach-Object {
    if ($_ -match '[\s"]') { '"' + ($_ -replace '"', '\"') + '"' } else { $_ }
  }
  $psi.Arguments = ($escaped -join " ")
  $psi.UseShellExecute = $false
  $psi.RedirectStandardOutput = $true
  $psi.RedirectStandardError = $true
  $psi.StandardOutputEncoding = [System.Text.Encoding]::UTF8
  $psi.StandardErrorEncoding = [System.Text.Encoding]::UTF8
  $p = [System.Diagnostics.Process]::Start($psi)
  $stdout = $p.StandardOutput.ReadToEnd()
  $stderr = $p.StandardError.ReadToEnd()
  $p.WaitForExit()
  return [PSCustomObject]@{ ExitCode = $p.ExitCode; StdOut = $stdout; StdErr = $stderr }
}

function Get-AdbState() {
  $r = Invoke-AdbRaw @("get-state")
  if ($r.ExitCode -eq 0) { return $r.StdOut.Trim() }
  return "offline"
}

function Stream-AdbToFile([string]$RemoteCmd, [string]$OutPath, [string]$Label) {
  $psi = New-Object System.Diagnostics.ProcessStartInfo
  $psi.FileName = $AdbPath
  $psi.Arguments = "-s $Serial exec-out `"$($RemoteCmd -replace '"', '\"')`""
  $psi.UseShellExecute = $false
  $psi.RedirectStandardOutput = $true
  $psi.RedirectStandardError = $true

  $p = [System.Diagnostics.Process]::Start($psi)
  $errTask = $p.StandardError.ReadToEndAsync()
  $fs = [System.IO.File]::Open($OutPath, [System.IO.FileMode]::Create, [System.IO.FileAccess]::Write, [System.IO.FileShare]::None)
  $buf = New-Object byte[] 262144
  $total = [long]0
  $sw = [System.Diagnostics.Stopwatch]::StartNew()
  $lastReport = [long]0
  try {
    $src = $p.StandardOutput.BaseStream
    while (($read = $src.Read($buf, 0, $buf.Length)) -gt 0) {
      $fs.Write($buf, 0, $read)
      $total += $read
      $elapsed = $sw.ElapsedMilliseconds
      if ($elapsed - $lastReport -ge 3000) {
        $mb = [math]::Round($total / 1MB, 1)
        $speed = if ($elapsed -gt 0) { [math]::Round(($total / 1MB) / ($elapsed / 1000.0), 1) } else { 0 }
        Write-Host ("  [{0}] Written {1} MB ({2} MB/s)..." -f $Label, $mb, $speed) -ForegroundColor Gray
        $lastReport = $elapsed
      }
    }
  } finally {
    $fs.Flush()
    $fs.Close()
  }
  $p.WaitForExit()
  $stderrText = $errTask.GetAwaiter().GetResult()
  $sw.Stop()
  $mbFinal = [math]::Round($total / 1MB, 2)
  $secFinal = [math]::Round($sw.Elapsed.TotalSeconds, 1)
  if ($p.ExitCode -ne 0 -or $total -eq 0) {
    throw "$Label streaming backup failed (exit=$($p.ExitCode), bytes=$total, stderr=$($stderrText.Trim()))"
  }
  Log ("  [OK] {0} -> {1} MB ({2}s)" -f $Label, $mbFinal, $secFinal) "Green"
  return $total
}

Log "=== Starting TWRP Offline Full Backup ($backupName) ===" "Cyan"
$driveLetter = (Split-Path -Qualifier $BackupRoot).TrimEnd(':')
$drive = Get-PSDrive $driveLetter -ErrorAction SilentlyContinue
if ($drive) {
  $freeGB = [math]::Round($drive.Free / 1GB, 2)
  Log "${driveLetter}:\ free space: $freeGB GB" "Green"
  if ($freeGB -lt 15) {
    Log "Insufficient free space (< 15 GB) on ${driveLetter}:\ ($freeGB GB). Aborting." "Red"
    exit 1
  }
}

$initState = Get-AdbState
Log "Device $Serial ADB state: $initState" "Green"
if ($initState -ne "device" -and $initState -ne "recovery") {
  Log "Device $Serial not ready (state=$initState)." "Red"
  exit 1
}

if ($DryRun) {
  Log "[DryRun] Pre-flight check passed. Target: $localTarget" "Yellow"
  Remove-Item -Force -ErrorAction SilentlyContinue $logFile
  exit 0
}

$needRebootToAndroid = $false
$exitCode = 0
try {
  if ($initState -ne "recovery") {
    Log "[1/6] Rebooting device into TWRP Recovery..." "Yellow"
    $r = Invoke-AdbRaw @("reboot", "recovery")
    if ($r.ExitCode -ne 0) { throw "adb reboot recovery failed: $($r.StdErr)" }
    $needRebootToAndroid = $true
    Start-Sleep -Seconds 10
  } else {
    $needRebootToAndroid = $true
  }

  Log "[2/6] Waiting for TWRP Recovery (up to 120s)..." "Yellow"
  $ready = $false
  for ($i = 1; $i -le 60; $i++) {
    $st = Get-AdbState
    if ($st -eq "recovery") { $ready = $true; break }
    if (($i % 5) -eq 0) { Log "  Waiting for TWRP... (${i}/60, state: $st)" "Gray" }
    Start-Sleep -Seconds 2
  }
  if (-not $ready) { throw "Timed out waiting for TWRP Recovery (120s)." }
  Log "Entered TWRP Recovery! Waiting 8s for init..." "Green"
  Start-Sleep -Seconds 8

  New-Item -ItemType Directory -Force -Path $localTarget | Out-Null

  Log "[3/6] Streaming critical raw partitions (boot, recovery, efs, modem NV)..." "Yellow"
  $rawParts = @(
    @{ Name = "boot";     File = "boot.img";     MinBytes = 10MB },
    @{ Name = "recovery"; File = "recovery.img"; MinBytes = 10MB },
    @{ Name = "efs";      File = "efs.img";      MinBytes = 1MB },
    @{ Name = "modemst1"; File = "modemst1.img"; MinBytes = 64KB },
    @{ Name = "modemst2"; File = "modemst2.img"; MinBytes = 64KB },
    @{ Name = "fsc";      File = "fsc.img";      MinBytes = 1KB },
    @{ Name = "fsg";      File = "fsg.img";      MinBytes = 64KB }
  )
  foreach ($part in $rawParts) {
    $devPath = "/dev/block/bootdevice/by-name/$($part.Name)"
    $chk = Invoke-AdbRaw @("shell", "test -e $devPath && echo YES")
    if ($chk.StdOut.Trim() -ne "YES") { continue }
    $bytes = Stream-AdbToFile "dd if=$devPath bs=1048576 2>/dev/null" (Join-Path $localTarget $part.File) $part.File
    if ($bytes -lt $part.MinBytes) { throw "$($part.File) size unexpected ($bytes bytes)" }
  }

  Log "[4/6] Streaming compressed System partition (system.img.gz via pigz -1 -c -f)..." "Yellow"
  $null = Invoke-AdbRaw @("shell", "umount /system 2>/dev/null || true")
  $sysBytes = Stream-AdbToFile "dd if=/dev/block/bootdevice/by-name/system bs=1048576 2>/dev/null | /sbin/pigz -1 -c -f 2>/dev/null" (Join-Path $localTarget "system.img.gz") "system.img.gz"
  if ($sysBytes -lt 500MB) { throw "system.img.gz size unexpected ($sysBytes bytes)" }

  # Mount /data strictly read-only with ro,noload to bypass Android 9 RO_COMPAT_QUOTA on older TWRP kernels
  Log "[5/6] Mounting /data read-only (-o ro,noload) and streaming data.tar.gz..." "Yellow"
  $mnt = Invoke-AdbRaw @("shell", "mkdir -p /data && (mountpoint -q /data || mount -t ext4 -o ro,noload /dev/block/bootdevice/by-name/userdata /data) && ls /data/adb /data/data >/dev/null && echo MOUNT_OK")
  if ($mnt.StdOut -notmatch "MOUNT_OK") {
    throw "Failed to mount /data read-only: $($mnt.StdOut.Trim()) $($mnt.StdErr.Trim())"
  }
  $dataBytes = Stream-AdbToFile "tar -cpf - -C /data . 2>/dev/null | /sbin/pigz -1 -c -f 2>/dev/null" (Join-Path $localTarget "data.tar.gz") "data.tar.gz"
  $null = Invoke-AdbRaw @("shell", "umount /data 2>/dev/null || true")
  if ($dataBytes -lt 500MB) { throw "data.tar.gz size unexpected ($dataBytes bytes)" }

  Log "Verifying gzip headers and generating SHA256SUMS.txt..." "Yellow"
  foreach ($gz in @("system.img.gz", "data.tar.gz")) {
    $fp = Join-Path $localTarget $gz
    $hdr = [byte[]]::new(2)
    $s = [System.IO.File]::OpenRead($fp)
    $null = $s.Read($hdr, 0, 2)
    $s.Close()
    if ($hdr[0] -ne 0x1F -or $hdr[1] -ne 0x8B) { throw "$gz is not a valid gzip file" }
  }

  $allFiles = Get-ChildItem -Path $localTarget -File | Sort-Object Name
  $shaLines = @()
  $totalBytes = [long]0
  foreach ($f in $allFiles) {
    $h = (Get-FileHash -Path $f.FullName -Algorithm SHA256).Hash.ToLower()
    $shaLines += "$h  $($f.Name)"
    $totalBytes += $f.Length
  }
  $shaLines | Set-Content -Path (Join-Path $localTarget "SHA256SUMS.txt") -Encoding ASCII
  $totalGB = [math]::Round($totalBytes / 1GB, 2)
  Log "=== Full Backup Complete! $($allFiles.Count) files, $totalGB GB -> $localTarget ===" "Green"
} catch {
  Log "[ERROR] Backup failed: $($_.Exception.Message)" "Red"
  $exitCode = 1
} finally {
  if ($needRebootToAndroid) {
    Log "[6/6] Rebooting device back to Android..." "Yellow"
    for ($w = 0; $w -lt 15; $w++) {
      $cur = Get-AdbState
      if ($cur -eq "recovery" -or $cur -eq "device") {
        $null = Invoke-AdbRaw @("reboot")
        break
      }
      Start-Sleep -Seconds 2
    }
  }
}

Log "Waiting for gateway panel (http://192.168.42.129:8090) to come back online..." "Yellow"
for ($i = 0; $i -lt 40; $i++) {
  Start-Sleep -Seconds 3
  try {
    $r = Invoke-RestMethod -Uri "http://192.168.42.129:8090/api/status" -TimeoutSec 2 -ErrorAction Stop
    if ($r.ok -and $r.sing_box_running) {
      Log "Gateway online! sing-box PID=$($r.sing_box_pid), nodes=$($r.node_count), rules=$($r.rule_count)" "Green"
      break
    }
  } catch {}
}
exit $exitCode
