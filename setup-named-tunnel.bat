@echo off
cd /d "%~dp0"
set CF="%USERPROFILE%\.cloudflared"
if not exist %CF% mkdir %CF%

echo ============================================================
echo  SETUP Cloudflare Named Tunnel - pln.gerbangdata.my.id
echo ============================================================
echo.
echo PRASYARAT (kerjakan dulu di browser):
echo  1. Login https://dash.cloudflare.com
echo  2. Add site: gerbangdata.my.id
echo  3. Cloudflare kasih 2 nameserver (contoh ada.ns.cloudflare.com)
echo  4. Di registrar .my.id ganti NS ke 2 nameserver itu
echo  5. Tunggu Active di Cloudflare (bisa 5 menit - beberapa jam)
echo.
echo Setelah domain Active, lanjut di window ini.
echo.
pause

if not exist "%~dp0cloudflared.exe" (
  echo Missing cloudflared.exe
  pause
  exit /b 1
)

echo.
echo [1/4] Login Cloudflare (browser akan terbuka)...
"%~dp0cloudflared.exe" tunnel login
if errorlevel 1 (
  echo Login gagal.
  pause
  exit /b 1
)

echo.
echo [2/4] Create tunnel "pln-console" (skip kalau sudah ada)...
"%~dp0cloudflared.exe" tunnel create pln-console
echo.

echo [3/4] Tulis config.yml ...
for /f "tokens=*" %%i in ('"%~dp0cloudflared.exe" tunnel list ^| findstr /i pln-console') do set LINE=%%i
echo Detected: %LINE%

REM Create config with placeholder UUID — user may need to paste tunnel id if create already existed
powershell -NoProfile -Command ^
  "$list = & '%~dp0cloudflared.exe' tunnel list 2>&1 | Out-String; " ^
  "$m = [regex]::Match($list, '([0-9a-fA-F-]{36})\s+pln-console'); " ^
  "if (-not $m.Success) { Write-Host 'Tunnel pln-console tidak ketemu. Cek: cloudflared tunnel list'; exit 1 }; " ^
  "$id = $m.Groups[1].Value; Write-Host ('Tunnel ID: ' + $id); " ^
  "$cred = Join-Path $env:USERPROFILE ('.cloudflared\' + $id + '.json'); " ^
  "$cfg = @\"`n`ntunnel: $id`ncredentials-file: $cred`n`ningress:`n  - hostname: pln.gerbangdata.my.id`n    service: http://127.0.0.1:8787`n  - service: http_status:404`n`n\"@; " ^
  "$path = Join-Path $env:USERPROFILE '.cloudflared\config.yml'; " ^
  "Set-Content -Path $path -Value $cfg -Encoding UTF8; " ^
  "Write-Host ('Wrote ' + $path); Get-Content $path"

if errorlevel 1 (
  echo Gagal tulis config.
  pause
  exit /b 1
)

echo.
echo [4/4] Route DNS CNAME pln.gerbangdata.my.id -> tunnel
"%~dp0cloudflared.exe" tunnel route dns pln-console pln.gerbangdata.my.id
if errorlevel 1 (
  echo Route DNS gagal. Pastikan domain gerbangdata.my.id sudah Active di Cloudflare.
  pause
  exit /b 1
)

echo.
echo SELESAI setup.
echo Jalankan: start-stable-tunnel.bat
echo URL tetap: https://pln.gerbangdata.my.id
echo.
pause
