<#
.SYNOPSIS
    Быстрая консольная установка KirillDesk на Windows (один запуск — всё настроено).
.EXAMPLE
    powershell -ExecutionPolicy Bypass -File .\installer\Install-KirillDesk.ps1
#>
param(
    [string]$InstallDir = "$env:LOCALAPPDATA\KirillDesk",
    [switch]$NoAutostart,
    [switch]$NoLaunch
)

$ErrorActionPreference = "Stop"
$SourceDir = Split-Path -Parent $PSScriptRoot

$PyCmd = if (Get-Command py -ErrorAction SilentlyContinue) { "py" } else { "python" }
Write-Host "Установка KirillDesk в $InstallDir ..." -ForegroundColor Cyan

$pyCode = @"
from pathlib import Path
import sys
sys.path.insert(0, r'$SourceDir')
from installer.install_gui import run_install
run_install(
    Path(r'$InstallDir'),
    add_autostart=$(if ($NoAutostart) { 'False' } else { 'True' }),
    add_start_menu=True,
    launch_now=$(if ($NoLaunch) { 'False' } else { 'True' }),
)
print('KirillDesk успешно установлен!')
"@

$pyCode | & $PyCmd -
