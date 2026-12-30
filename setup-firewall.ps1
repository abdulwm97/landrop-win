param(
    [string]$ConfigPath = ""
)

$ErrorActionPreference = "Stop"

# Resolve config path before elevating so $env:APPDATA stays accurate for the invoking user.
if ([string]::IsNullOrWhiteSpace($ConfigPath)) {
    $portableConfig = Join-Path $PSScriptRoot "config.json"
    if (Test-Path -LiteralPath $portableConfig) {
        $ConfigPath = $portableConfig
    } else {
        $ConfigPath = Join-Path $env:APPDATA "LanDrop\config.json"
    }
}

$identity = [Security.Principal.WindowsIdentity]::GetCurrent()
$principal = New-Object Security.Principal.WindowsPrincipal($identity)
$isAdmin = $principal.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)

if (-not $isAdmin) {
    Write-Host "Requesting Administrator privileges to configure Windows Firewall..."
    $argsList = @(
        "-NoProfile",
        "-ExecutionPolicy", "Bypass",
        "-File", "`"$PSCommandPath`"",
        "-ConfigPath", "`"$ConfigPath`""
    )
    Start-Process -FilePath "powershell.exe" -ArgumentList $argsList -Verb RunAs -Wait
    exit $LASTEXITCODE
}

$port = 8787
if (Test-Path -LiteralPath $ConfigPath) {
    try {
        $cfg = Get-Content -LiteralPath $ConfigPath -Raw | ConvertFrom-Json
        if ($cfg.port -is [int] -or $cfg.port -is [long] -or ($cfg.port -as [int])) {
            $parsed = [int]$cfg.port
            if ($parsed -ge 1 -and $parsed -le 65535) {
                $port = $parsed
            }
        }
    } catch {
        Write-Warning "Could not parse $ConfigPath; falling back to default port $port."
    }
}

Write-Host "Removing any existing LanDrop firewall rules..."
Get-NetFirewallRule -DisplayName "LanDrop*" -ErrorAction SilentlyContinue | Remove-NetFirewallRule

Write-Host "Creating inbound TCP firewall rule for port $port on Private profile only..."
New-NetFirewallRule `
    -DisplayName "LanDrop (TCP-In)" `
    -Description "Allows LAN transfers between this PC and iPhone on Private networks only." `
    -Direction Inbound `
    -Action Allow `
    -Protocol TCP `
    -LocalPort $port `
    -Profile Private `
    -Enabled True | Out-Null

Write-Host ""
Write-Host "Done! LanDrop firewall rule is active:" -ForegroundColor Green
Write-Host "  DisplayName : LanDrop (TCP-In)"
Write-Host "  Protocol    : TCP"
Write-Host "  LocalPort   : $port"
Write-Host "  Profile     : Private (Public and Domain networks remain blocked)"
Write-Host "  ConfigPath  : $ConfigPath"
