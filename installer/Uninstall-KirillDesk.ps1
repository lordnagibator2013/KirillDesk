<#
.SYNOPSIS
    Удаление KirillDesk и его ярлыков (Go native).
#>
param(
    [string]$InstallDir = "$env:LOCALAPPDATA\KirillDesk"
)

$ExePath = Join-Path $InstallDir "KirillDesk.exe"
if (-not (Test-Path $ExePath)) {
    $ExePath = Join-Path (Split-Path -Parent $PSScriptRoot) "KirillDesk.exe"
}
if (Test-Path $ExePath) {
    & $ExePath --uninstall
} else {
    Write-Host "KirillDesk.exe не найден в $InstallDir" -ForegroundColor Yellow
}
