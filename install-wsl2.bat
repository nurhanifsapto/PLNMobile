@echo off
:: Double-click this, then click YES on UAC
cd /d "%~dp0"
powershell.exe -NoProfile -ExecutionPolicy Bypass -Command "Start-Process powershell.exe -ArgumentList '-NoProfile -ExecutionPolicy Bypass -File \"%~dp0install-wsl2.ps1\"' -Verb RunAs"
