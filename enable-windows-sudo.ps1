$ErrorActionPreference = 'Continue'
Write-Host '=== Enable Windows sudo ===' -ForegroundColor Cyan

# Known keys used by Windows 11 sudo
$paths = @(
  'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Sudo',
  'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Policies\Sudo'
)

function Set-SudoEnabled {
  $key = 'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Sudo'
  if (-not (Test-Path $key)) { New-Item -Path $key -Force | Out-Null }
  # Enabled=1 turns it on; Mode: 0=disabled-ish, 1=force new window, 2=disable input, 3=inline (normal)
  New-ItemProperty -Path $key -Name 'Enabled' -PropertyType DWord -Value 1 -Force | Out-Null
  # Prefer inline mode (closest to Linux sudo)
  New-ItemProperty -Path $key -Name 'EnableSudo' -PropertyType DWord -Value 1 -Force | Out-Null
  try { New-ItemProperty -Path $key -Name 'Mode' -PropertyType DWord -Value 3 -Force | Out-Null } catch {}
  Write-Host "Set $key Enabled=1 Mode=3"
  Get-ItemProperty $key | Format-List
}

try {
  Set-SudoEnabled
} catch {
  Write-Host "Registry write failed: $_" -ForegroundColor Red
}

Write-Host ''
Write-Host 'Opening Developer Settings...' -ForegroundColor Yellow
Start-Process 'ms-settings:developers'

Write-Host ''
Write-Host 'After Settings opens: turn ON "Developer Mode" (if asked) and enable Sudo.' -ForegroundColor Yellow
Write-Host 'Then in a NEW terminal try: sudo whoami'
Write-Host ''
Write-Host 'Quick check now:'
& C:\Windows\System32\sudo.exe config 2>&1 | Out-String | Write-Host
pause
