$ErrorActionPreference = 'Stop'
$expected = [System.IO.Path]::GetFullPath((Join-Path $PSScriptRoot 'pln-web.exe'))
$targets = @(Get-Process -Name 'pln-web' -ErrorAction SilentlyContinue | Where-Object { $_.Path -eq $expected })
if ($targets.Count -eq 0) {
    Write-Host 'Server PLN Go tidak sedang berjalan.'
    exit 0
}
foreach ($target in $targets) {
    Stop-Process -Id $target.Id -ErrorAction Stop
}
Write-Host 'Server PLN Go sudah berhenti. Auto refresh akan aktif lagi saat server dijalankan.'
