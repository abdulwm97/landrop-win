$ErrorActionPreference = "Stop"

$identity = [Security.Principal.WindowsIdentity]::GetCurrent()
$principal = New-Object Security.Principal.WindowsPrincipal($identity)
$isAdmin = $principal.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)

if (-not $isAdmin) {
    Write-Host "Requesting Administrator privileges to remove the LanDrop firewall rule..."
    $argsList = @(
        "-NoProfile",
        "-ExecutionPolicy", "Bypass",
        "-File", "`"$PSCommandPath`""
    )
    Start-Process -FilePath "powershell.exe" -ArgumentList $argsList -Verb RunAs -Wait
    exit $LASTEXITCODE
}

$rules = @(Get-NetFirewallRule -DisplayName "LanDrop*" -ErrorAction SilentlyContinue)
if ($rules.Count -eq 0) {
    Write-Host "No LanDrop firewall rules were found."
    exit 0
}

$rules | Remove-NetFirewallRule
Write-Host "Removed $($rules.Count) LanDrop firewall rule(s)." -ForegroundColor Green
