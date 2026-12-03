@echo off
cd /d "%~dp0"
call start-console.bat
if errorlevel 1 exit /b 1
if not exist "%USERPROFILE%\.cloudflared\config.yml" (
  echo Jalankan setup-named-tunnel.bat terlebih dahulu.
  pause
  exit /b 1
)
echo PLN Go: https://pln.gerbangdata.my.id
"%~dp0cloudflared.exe" tunnel --config "%USERPROFILE%\.cloudflared\config.yml" run
pause
