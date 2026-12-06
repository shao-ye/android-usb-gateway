@echo off
title Android USB Gateway - One-Click Installer
net session >nul 2>&1
if %errorlevel% neq 0 (
  echo Requesting Administrator privilege for Windows RNDIS adapter setup...
  powershell -NoProfile -Command "Start-Process -FilePath '%~f0' -Verb RunAs"
  exit /b
)
powershell -NoProfile -ExecutionPolicy Bypass -File "%~dp0install.ps1" %*
echo.
pause
