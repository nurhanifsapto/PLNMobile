# Enable WSL2 prerequisites + install Ubuntu (Admin / UAC Yes required)
$ErrorActionPreference = 'Continue'
Write-Host '=== Enable VirtualMachinePlatform + WSL, then Ubuntu ===' -ForegroundColor Cyan

function Enable-FeatureSafe([string]$Name) {
  Write-Host "Enabling feature: $Name" -ForegroundColor Yellow
  $r = Enable-WindowsOptionalFeature -Online -FeatureName $Name -All -NoRestart
  Write-Host ("  RestartNeeded={0} State={1}" -f $r.RestartNeeded, $r.State)
  return [bool]$r.RestartNeeded
}

$needReboot = $false
try {
  $needReboot = (Enable-FeatureSafe 'VirtualMachinePlatform') -or $needReboot
  $needReboot = (Enable-FeatureSafe 'Microsoft-Windows-Subsystem-Linux') -or $needReboot
} catch {
  Write-Host "OptionalFeature failed: $_" -ForegroundColor Red
  Write-Host 'Falling back to: wsl --install --no-distribution'
  & wsl.exe --install --no-distribution --web-download
}

Write-Host ''
Write-Host 'Setting default WSL version to 2...' -ForegroundColor Yellow
& wsl.exe --set-default-version 2 2>&1 | Out-String | Write-Host

Write-Host ''
Write-Host 'Installing Ubuntu...' -ForegroundColor Yellow
& wsl.exe --install -d Ubuntu --web-download
Write-Host ("wsl --install Ubuntu exit: {0}" -f $LASTEXITCODE)

Write-Host ''
Write-Host '--- status ---' -ForegroundColor Cyan
& wsl.exe --status 2>&1 | Out-String | Write-Host
& wsl.exe -l -v 2>&1 | Out-String | Write-Host

Write-Host '--- firmware virtualization ---' -ForegroundColor Cyan
try {
  $cv = Get-CimInstance Win32_ComputerSystem | Select-Object HypervisorPresent
  Write-Host ("HypervisorPresent: {0}" -f $cv.HypervisorPresent)
} catch {}
try {
  systeminfo.exe | Select-String -Pattern 'Hyper-V|Virtualization' | ForEach-Object { Write-Host $_.Line }
} catch {}

Write-Host ''
if ($needReboot) {
  Write-Host 'REBOOT REQUIRED. Restart Windows, then open Ubuntu from Start.' -ForegroundColor Yellow
  $ans = Read-Host 'Reboot now? (y/N)'
  if ($ans -match '^(y|Y)') { shutdown.exe /r /t 5 /c 'WSL2 prerequisites enabled' }
} else {
  Write-Host 'If Ubuntu is listed but not running: open Ubuntu from Start and create username/password.' -ForegroundColor Yellow
  Write-Host 'If status still says virtualization not enabled: turn on VT-x/AMD-V in BIOS/UEFI, then reboot.' -ForegroundColor Yellow
}
pause
