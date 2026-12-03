param([string]$Output = 'pln-web.exe')
$ErrorActionPreference = 'Stop'
Set-Location -LiteralPath $PSScriptRoot
$goExe = (Get-Command go.exe -ErrorAction SilentlyContinue).Source
if (-not $goExe) { $goExe = Join-Path $env:TEMP 'pln-go-toolchain\go\bin\go.exe' }
if (-not (Test-Path -LiteralPath $goExe)) { throw 'Go 1.27+ diperlukan untuk build. Runtime hasil build tidak memerlukan Go.' }
& $goExe test ./...
if ($LASTEXITCODE -ne 0) { throw 'Pengujian gagal.' }
& $goExe build -trimpath -o $Output .
if ($LASTEXITCODE -ne 0) { throw "Build gagal. Tutup $Output jika sedang berjalan." }
