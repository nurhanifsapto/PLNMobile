@echo off
cd /d "%~dp0"
call start-console.bat
if errorlevel 1 exit /b 1
"%~dp0cloudflared.exe" tunnel --url http://127.0.0.1:8787 --no-autoupdate --protocol http2
pause
