$ErrorActionPreference = 'Stop'
Set-Location -LiteralPath $PSScriptRoot
$exePath = Join-Path $PSScriptRoot 'pln-web.exe'
if (-not (Test-Path -LiteralPath $exePath)) { throw 'pln-web.exe belum dibangun.' }
if (-not (Test-Path -LiteralPath (Join-Path $PSScriptRoot 'data\go\state.enc'))) { throw 'Jalankan import-session.bat sekali sebelum memulai.' }
$health = $null
try { $health = Invoke-RestMethod 'http://127.0.0.1:8787/api/health' -TimeoutSec 2 } catch {}
if ($health.engine -ne 'go-direct') {
    $listener = Get-NetTCPConnection -LocalPort 8787 -State Listen -ErrorAction SilentlyContinue
    if ($listener) { throw 'Port 8787 dipakai server lain. Tutup backend lama dahulu, lalu jalankan lagi.' }
    Start-Process -FilePath $exePath -ArgumentList 'serve' -WorkingDirectory $PSScriptRoot -WindowStyle Hidden -RedirectStandardOutput (Join-Path $PSScriptRoot 'data\go\server.out.log') -RedirectStandardError (Join-Path $PSScriptRoot 'data\go\server.err.log')
    for ($attempt = 0; $attempt -lt 20; $attempt++) {
        Start-Sleep -Milliseconds 400
        try { $health = Invoke-RestMethod 'http://127.0.0.1:8787/api/health' -TimeoutSec 1; if ($health.engine -eq 'go-direct') { break } } catch {}
    }
    if ($health.engine -ne 'go-direct') { throw 'Server gagal dimulai. Lihat data\go\server.err.log.' }
}
Write-Host 'PLN Web Go aktif: http://127.0.0.1:8787/ (tanpa PLNMobile.exe)'
Start-Process 'http://127.0.0.1:8787/'
